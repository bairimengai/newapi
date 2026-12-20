package linemanager

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	mysqldriver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/healthkit"
)

// Roles use the same Go binary and authoritative database. A control process
// serves administration and background jobs, but never customer inference.
type clusterRuntime struct {
	role, namespace, node, boot string
	healthMu                    sync.Mutex
	healthFence                 *ClusterLease
	controllerMu                sync.RWMutex
	controller                  *ClusterLease
	controllerCtx               context.Context
	controllerCancel            context.CancelFunc
	activeJobs                  int
	controllerReady             bool
}

type ClusterLease struct {
	ID        string `gorm:"primaryKey;size:64" json:"-"`
	Owner     string `gorm:"size:100" json:"-"`
	Epoch     int64  `json:"epoch"`
	ExpiresAt int64  `gorm:"index" json:"expires_at"`
	Touched   int64  `json:"-"`
}

func (ClusterLease) TableName() string { return "line_manager_cluster_leases" }

type ClusterNode struct {
	ID        string `gorm:"primaryKey;size:64" json:"-"`
	Cluster   string `gorm:"size:100;index" json:"cluster"`
	Name      string `gorm:"size:100" json:"name"`
	Boot      string `gorm:"size:100" json:"-"`
	Role      string `gorm:"size:20" json:"role"`
	Revision  int64  `json:"revision"`
	Heartbeat int64  `gorm:"index" json:"heartbeat"`
	LastError string `gorm:"size:240" json:"last_error"`
}

func (ClusterNode) TableName() string { return "line_manager_cluster_nodes" }

type ClusterIdentity struct {
	ID        int    `gorm:"primaryKey"`
	Namespace string `gorm:"size:100"`
}

func (ClusterIdentity) TableName() string { return "line_manager_cluster_identity" }

var ErrCoordination = errors.New("shared routing coordination unavailable; request was not dispatched")
var ErrLeaseLost = errors.New("control lease expired or was superseded")

func ControlOnly() bool            { return os.Getenv("LINE_MANAGER_ROLE") == "control" }
func (m *Manager) clustered() bool { return m.cluster != nil }

func clusterKey(parts ...string) string {
	b, _ := common.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func databaseMillis(db *gorm.DB) (int64, error) {
	query := "SELECT CAST(strftime('%s','now') AS INTEGER)*1000 + CAST(substr(strftime('%f','now'),4,3) AS INTEGER)"
	switch db.Dialector.Name() {
	case "mysql":
		query = "SELECT CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(3))*1000 AS SIGNED)"
	case "postgres":
		query = "SELECT CAST(EXTRACT(EPOCH FROM clock_timestamp())*1000 AS BIGINT)"
	}
	var now int64
	err := db.Raw(query).Scan(&now).Error
	return now, err
}

const coordinationAttempts = 6

// coordinationTransaction is only for database coordination before dispatch,
// idempotent admission cleanup or diagnostic writes. Never retry an upstream
// call or settlement. Callbacks must not perform external I/O or
// publish in-memory state. Replay requires a successfully rolled-back body;
// Begin, rollback, and commit errors are never replayed.
func coordinationTransaction(ctx context.Context, db *gorm.DB, fn func(*gorm.DB) error) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for attempt := range coordinationAttempts {
		if err := ctx.Err(); err != nil {
			return err
		}
		retry := false
		err := func() error {
			tx := db.WithContext(ctx).Begin()
			if tx.Error != nil {
				return tx.Error
			}
			finished := false
			defer func() {
				if !finished {
					tx.Rollback()
				}
			}()
			if err := fn(tx); err != nil {
				rollbackErr := tx.Rollback().Error
				finished = true
				if rollbackErr != nil {
					return errors.Join(err, fmt.Errorf("coordination rollback failed: %w", rollbackErr))
				}
				retry = retryableCoordinationError(db.Dialector.Name(), err)
				return err
			}
			// A commit error can mean committed-but-acknowledgement-lost. Do not
			// replay, even if the driver reports a normally transient SQL code.
			return tx.Commit().Error
		}()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !retry || attempt == coordinationAttempts-1 {
			return err
		}
		timer := time.NewTimer((5 << attempt) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	panic("unreachable coordination retry limit")
}

func retryableCoordinationError(dialect string, err error) bool {
	if errors.Is(err, ErrConflict) {
		return true
	}
	switch dialect {
	case "mysql":
		var driverErr *mysqldriver.MySQLError
		return errors.As(err, &driverErr) && (driverErr.Number == 1213 || driverErr.Number == 1205)
	case "postgres":
		var driverErr interface{ SQLState() string }
		return errors.As(err, &driverErr) && (driverErr.SQLState() == "40001" || driverErr.SQLState() == "40P01")
	case "sqlite":
		var driverErr interface{ Code() int }
		return errors.As(err, &driverErr) && (driverErr.Code()&255 == 5 || driverErr.Code()&255 == 6)
	}
	return false
}

func (m *Manager) initCluster() error {
	return m.initDeployment(os.Getenv("LINE_MANAGER_ROLE"), os.Getenv("LINE_MANAGER_CLUSTER_ID"), os.Getenv("LINE_MANAGER_NODE_ID"))
}

func (m *Manager) initDeployment(role, namespace, node string) error {
	mode := "cluster"
	if role == "" || role == "standalone" {
		mode = "standalone"
	} else if role != "gateway" && role != "control" {
		return errors.New("LINE_MANAGER_ROLE must be standalone, gateway or control")
	}
	if mode == "cluster" && (namespace == "" || node == "" || len(namespace) > 100 || len(node) > 100 || strings.TrimSpace(namespace) != namespace || strings.TrimSpace(node) != node) {
		return errors.New("cluster and unique node IDs (1..100 characters) are required in cluster mode")
	}
	runtime := &clusterRuntime{role: role, namespace: namespace, node: node, boot: common.NewRequestId()}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := claimDeploymentMode(tx, mode); err != nil {
			return err
		}
		if mode == "standalone" {
			return nil
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ClusterIdentity{ID: 1, Namespace: namespace}).Error; err != nil {
			return err
		}
		var identity ClusterIdentity
		if err := tx.First(&identity, 1).Error; err != nil {
			return err
		}
		if identity.Namespace != namespace {
			return errors.New("database belongs to a different line-manager cluster")
		}
		now, err := databaseMillis(tx)
		if err != nil {
			return err
		}
		id := clusterKey(namespace, node)
		row := ClusterNode{ID: id, Cluster: namespace, Name: node, Role: role, Boot: runtime.boot, Revision: m.snapshot.Revision, Heartbeat: now}
		created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if created.Error != nil {
			return created.Error
		}
		if created.RowsAffected == 1 {
			return nil
		}
		updated := tx.Model(&ClusterNode{}).Where("id = ? AND heartbeat < ?", id, now-45000).Updates(map[string]any{"boot": row.Boot, "role": role, "revision": row.Revision, "heartbeat": now, "last_error": ""})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return errors.New("cluster node ID already has a live owner")
		}
		return nil
	})
	if err == nil && mode == "cluster" {
		m.cluster = runtime
	}
	return err
}

func (m *Manager) acquireClusterLease(ctx context.Context, name string, ttl time.Duration) (*ClusterLease, error) {
	id := clusterKey(m.cluster.namespace, name)
	owner := m.cluster.boot + ":" + common.NewRequestId()
	for {
		var lease ClusterLease
		err := coordinationTransaction(ctx, m.db, func(tx *gorm.DB) error {
			now, err := databaseMillis(tx)
			if err != nil {
				return err
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ClusterLease{ID: id}).Error; err != nil {
				return err
			}
			result := tx.Model(&ClusterLease{}).Where("id = ? AND expires_at <= ?", id, now).Updates(map[string]any{"owner": owner, "epoch": gorm.Expr("epoch + 1"), "expires_at": now + ttl.Milliseconds(), "touched": now})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrLeaseLost
			}
			return tx.Where("id = ? AND owner = ?", id, owner).First(&lease).Error
		})
		if err == nil {
			return &lease, nil
		}
		if !errors.Is(err, ErrLeaseLost) {
			return nil, err
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func fenceLease(tx *gorm.DB, lease *ClusterLease) error {
	if lease == nil {
		return ErrLeaseLost
	}
	// Lock the fencing row inside the same transaction as the authoritative
	// mutation. A new owner cannot acquire it between validation and commit.
	q := tx.Where("id = ?", lease.ID)
	if tx.Dialector.Name() != "sqlite" {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var current ClusterLease
	if err := q.First(&current).Error; err != nil {
		return err
	}
	now, err := databaseMillis(tx)
	if err != nil {
		return err
	}
	if current.Owner != lease.Owner || current.Epoch != lease.Epoch || current.ExpiresAt <= now {
		return ErrLeaseLost
	}
	if tx.Dialector.Name() == "sqlite" {
		// Escalate the deferred transaction to a writer before dependent reads.
		return tx.Model(&ClusterLease{}).Where("id = ? AND owner = ? AND epoch = ?", lease.ID, lease.Owner, lease.Epoch).Update("touched", now).Error
	}
	return nil
}

func (m *Manager) releaseClusterLease(lease *ClusterLease) {
	if lease == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = m.db.WithContext(ctx).Model(&ClusterLease{}).Where("id = ? AND owner = ? AND epoch = ?", lease.ID, lease.Owner, lease.Epoch).Update("expires_at", 0).Error
}

func (m *Manager) refreshClusterConfig(ctx context.Context) error {
	if !m.clustered() {
		return nil
	}
	var head ConfigHead
	if err := m.db.WithContext(ctx).First(&head, 1).Error; err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if head.Revision > m.snapshot.Revision {
		var cfg Config
		if err := common.UnmarshalJsonStr(string(head.Payload), &cfg); err != nil {
			return err
		}
		cfg.normalizeModelHealth()
		NormalizeNotificationSubscriptions(&cfg)
		if err := cfg.Validate(); err != nil {
			return err
		}
		if err := m.router.Publish(cfg.Routing); err != nil {
			return err
		}
		m.modelLimits = physicalLimits(cfg)
		m.snapshot = Snapshot{Revision: head.Revision, Config: cfg}
	}
	return nil
}

func (m *Manager) loadClusterHealthLocked(ctx context.Context) error {
	var records []StateRecord
	if err := m.db.WithContext(ctx).Find(&records).Error; err != nil {
		return err
	}
	states := make([]healthkit.State, 0, len(records))
	next := make(map[string]StateRecord, len(records))
	for _, record := range records {
		var state healthkit.State
		if err := common.UnmarshalJsonStr(string(record.Payload), &state); err != nil {
			return err
		}
		if state.Key != record.Key {
			return errors.New("invalid shared health state")
		}
		states = append(states, state)
		next[record.Key] = record
		m.healthEntities[record.Key] = HealthEntity{Scope: record.Scope, LineID: record.LineID, Alias: record.Alias, ChannelID: record.ChannelID, Model: record.Model}
	}
	if err := m.engine.Restore(states); err != nil {
		return err
	}
	m.states = next
	return nil
}

// beginHealthChange serializes short state transitions only. Upstream network
// I/O is never performed with this lease held. The commit checks its generation.
func (m *Manager) beginHealthChange() (func(), error) {
	if !m.clustered() {
		m.healthChanges.Lock()
		return m.healthChanges.Unlock, nil
	}
	m.cluster.healthMu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	lease, err := m.acquireClusterLease(ctx, "health", 30*time.Second)
	if err == nil {
		err = m.refreshClusterConfig(ctx)
	}
	if err == nil {
		m.mu.Lock()
		err = m.loadClusterHealthLocked(ctx)
		m.mu.Unlock()
	}
	cancel()
	if err != nil {
		m.releaseClusterLease(lease)
		m.cluster.healthMu.Unlock()
		return nil, err
	}
	m.cluster.healthFence = lease
	return func() { m.cluster.healthFence = nil; m.releaseClusterLease(lease); m.cluster.healthMu.Unlock() }, nil
}

func (m *Manager) sharedStates(keys []string) ([]StateRecord, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var records []StateRecord
	err := m.db.WithContext(ctx).Where(clause.IN{Column: "key", Values: stringValues(keys)}).Find(&records).Error
	return records, err
}
func stringValues(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

func (m *Manager) controllerFence(tx *gorm.DB) error {
	if !m.clustered() || m.cluster.role != "control" {
		return nil
	}
	m.cluster.controllerMu.RLock()
	lease := m.cluster.controller
	m.cluster.controllerMu.RUnlock()
	return fenceLease(tx, lease)
}

func (m *Manager) fencedMutation(ctx context.Context, fn func(*gorm.DB) error) error {
	return m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := m.controllerFence(tx); err != nil {
			return err
		}
		return fn(tx)
	})
}

func (m *Manager) currentControllerEpoch() int64 {
	if !m.clustered() {
		return 0
	}
	m.cluster.controllerMu.RLock()
	defer m.cluster.controllerMu.RUnlock()
	if m.cluster.controller == nil {
		return 0
	}
	return m.cluster.controller.Epoch
}

func (m *Manager) clusterHeartbeat(ctx context.Context) error {
	now, err := databaseMillis(m.db.WithContext(ctx))
	if err != nil {
		return err
	}
	revision := m.Snapshot().Revision
	q := m.db.WithContext(ctx).Model(&ClusterNode{}).Where("id = ? AND boot = ?", clusterKey(m.cluster.namespace, m.cluster.node), m.cluster.boot).Updates(map[string]any{"heartbeat": now, "revision": revision, "last_error": ""})
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected == 0 {
		var count int64
		if err := m.db.WithContext(ctx).Model(&ClusterNode{}).Where("id = ? AND boot = ?", clusterKey(m.cluster.namespace, m.cluster.node), m.cluster.boot).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return ErrLeaseLost
		}
	}
	return nil
}

func (m *Manager) ClusterStatus(ctx context.Context) (gin.H, error) {
	if !m.clustered() {
		return gin.H{"mode": "standalone", "globally_coordinated": false, "revision": m.Snapshot().Revision, "nodes": []ClusterNode{}, "active_gateways": 0, "acknowledged_gateways": 0, "publication_state": "local"}, nil
	}
	now, err := databaseMillis(m.db.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	var nodes []ClusterNode
	if err = m.db.WithContext(ctx).Where("cluster = ?", m.cluster.namespace).Order("name").Find(&nodes).Error; err != nil {
		return nil, err
	}
	revision := m.Snapshot().Revision
	ready, active := 0, 0
	for _, node := range nodes {
		if node.Role == "gateway" && node.Heartbeat >= now-45000 {
			active++
			if node.Revision == revision && node.LastError == "" {
				ready++
			}
		}
	}
	state := "pending"
	if active > 0 && ready == active {
		state = "acknowledged"
	}
	return gin.H{"mode": "cluster", "role": m.cluster.role, "node": m.cluster.node, "globally_coordinated": true, "failure_mode": "reject", "nodes": nodes, "active_gateways": active, "acknowledged_gateways": ready, "revision": revision, "publication_state": state, "database_time": now}, nil
}

func RegisterCluster(group *gin.RouterGroup) {
	group.GET("/cluster", func(c *gin.Context) {
		state, err := Default.ClusterStatus(c.Request.Context())
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, state)
	})
}

func (m *Manager) clusterWork(ctx context.Context) (context.Context, func(), bool) {
	if !m.clustered() {
		return ctx, func() {}, true
	}
	m.cluster.controllerMu.Lock()
	defer m.cluster.controllerMu.Unlock()
	if m.cluster.role != "control" || m.cluster.controller == nil || !m.cluster.controllerReady || m.cluster.controllerCtx.Err() != nil {
		return nil, nil, false
	}
	m.cluster.activeJobs++
	return m.cluster.controllerCtx, func() { m.cluster.controllerMu.Lock(); m.cluster.activeJobs--; m.cluster.controllerMu.Unlock() }, true
}

func (m *Manager) startClusterCoordinator(ctx context.Context) {
	if !m.clustered() {
		return
	}
	go func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			m.coordinateCluster(ctx)
			select {
			case <-ctx.Done():
				m.cluster.controllerMu.Lock()
				lease := m.cluster.controller
				if m.cluster.controllerCancel != nil {
					m.cluster.controllerCancel()
				}
				m.cluster.controller = nil
				m.cluster.controllerMu.Unlock()
				m.releaseClusterLease(lease)
				return
			case <-ticker.C:
			}
		}
	}()
}

func (m *Manager) coordinateCluster(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	err := m.refreshClusterConfig(ctx)
	if err == nil {
		err = m.clusterHeartbeat(ctx)
	}
	m.cluster.controllerMu.Lock()
	lease := m.cluster.controller
	if lease != nil && err == nil {
		now, e := databaseMillis(m.db.WithContext(ctx))
		err = e
		if err == nil {
			q := m.db.WithContext(ctx).Model(&ClusterLease{}).Where("id = ? AND owner = ? AND epoch = ? AND expires_at > ?", lease.ID, lease.Owner, lease.Epoch, now).Updates(map[string]any{"expires_at": now + 15000, "touched": now})
			err = q.Error
			if err == nil && q.RowsAffected != 1 {
				err = ErrLeaseLost
			}
		}
	}
	if err != nil && lease != nil {
		m.cluster.controllerCancel()
		m.cluster.controller = nil
	}
	canAcquire := err == nil && m.cluster.role == "control" && m.cluster.controller == nil && m.cluster.activeJobs == 0
	m.cluster.controllerMu.Unlock()
	if !canAcquire {
		return
	}
	claimCtx, claimCancel := context.WithTimeout(ctx, 100*time.Millisecond)
	claimed, err := m.acquireClusterLease(claimCtx, "controller", 15*time.Second)
	claimCancel()
	if err != nil {
		return
	}
	m.cluster.controllerMu.Lock()
	m.cluster.controller = claimed
	m.cluster.controllerReady = false
	m.cluster.controllerCtx, m.cluster.controllerCancel = context.WithCancel(parent)
	// Block workers until recovery of the old generation is committed.
	readyCtx := m.cluster.controllerCtx
	m.cluster.controllerMu.Unlock()
	if err = m.recoverControllerGeneration(readyCtx); err != nil {
		m.cluster.controllerMu.Lock()
		m.cluster.controllerCancel()
		m.cluster.controller = nil
		m.cluster.controllerMu.Unlock()
		m.releaseClusterLease(claimed)
		common.SysError("line controller generation recovery: " + err.Error())
	} else {
		m.cluster.controllerMu.Lock()
		m.cluster.controllerReady = true
		m.cluster.controllerMu.Unlock()
	}
}

func (m *Manager) recoverControllerGeneration(ctx context.Context) error {
	if !m.clustered() || m.cluster.role != "control" {
		return ErrLeaseLost
	}
	if err := m.healthTransaction(func(tx *gorm.DB) error {
		if err := tx.Model(&ProbeAttempt{}).Where("status = ?", "reserved").Updates(map[string]any{"status": "interrupted", "reason": "previous controller lease ended before confirmed completion"}).Error; err != nil {
			return err
		}
		return tx.Model(&ProbeTask{}).Where("status = ?", "running").Updates(map[string]any{"status": "interrupted", "reason": "previous controller lease ended; unresolved budgets retained", "finished_at": time.Now().Unix()}).Error
	}); err != nil {
		return err
	}
	return m.RecoverExports()
}

func (m *Manager) recoverExpiredNodes(ctx context.Context) error {
	if !m.clustered() {
		return nil
	}
	return m.healthTransaction(func(tx *gorm.DB) error {
		now, err := databaseMillis(tx)
		if err != nil {
			return err
		}
		live := tx.Model(&ClusterNode{}).Select("boot").Where("cluster = ? AND heartbeat >= ?", m.cluster.namespace, now-45000)
		traces := tx.Model(&Trace{}).Select("id").Where("status = ? AND node_id <> ? AND node_id NOT IN (?)", "running", "", live)
		if err := tx.Model(&AttemptRecord{}).Where("trace_id IN (?) AND phase = ?", traces, "running").Updates(map[string]any{"phase": "unknown", "quality": "unknown", "error": "process ended before the attempt outcome was recorded"}).Error; err != nil {
			return err
		}
		return tx.Model(&Trace{}).Where("status = ? AND node_id <> ? AND node_id NOT IN (?)", "running", "", live).Updates(map[string]any{"status": "unknown", "closed_ns": time.Now().UnixNano(), "error": "process ended before a final diagnostic record"}).Error
	})
}
