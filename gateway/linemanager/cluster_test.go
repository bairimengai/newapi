package linemanager

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

func TestClusterContracts(t *testing.T) {
	// A timed-out SQL operation may discard its SQLite connection. Production
	// uses a file database; an in-memory database with one connection would lose
	// every table and obscure the admission behavior under test.
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "cluster.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	verifyClusterContracts(t, db)
}

func TestClusterStatusContracts(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "status.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(&ClusterLease{}, &ClusterAdmission{}, &Notification{}, &NotificationDelivery{}, &NotificationCursor{}, &Incident{}, &Trace{}))
	verifyClusterStatusContracts(t, db)
}

func TestDeploymentModeContracts(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "mode.db")+"?_pragma=busy_timeout(10000)"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(6)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, Migrate(db))
	verifyDeploymentModeContracts(t, db)
}

// Reuses an already migrated extension fixture. This entrypoint deliberately
// performs no migration, native initialization, publication, or mail delivery.
func TestClusterStatusIntegration(t *testing.T) {
	if os.Getenv("NEWAPI_MATRIX_ALLOW") != "isolated-fixtures" {
		t.Skip("requires isolated three-database matrix fixtures")
	}
	require.Equal(t, "extension", os.Getenv("NEWAPI_MATRIX_SCENARIO"))
	engine := os.Getenv("NEWAPI_MATRIX_ENGINE")
	var dialect gorm.Dialector
	switch engine {
	case "sqlite":
		path, _, _ := strings.Cut(os.Getenv("SQLITE_PATH"), "?")
		require.True(t, strings.HasPrefix(filepath.Base(path), "matrix_") && strings.HasSuffix(path, "_sqlite_extension.sqlite"), "requires a matrix extension fixture")
		dialect = sqlite.Open(os.Getenv("SQLITE_PATH"))
	case "mysql":
		dialect = mysql.Open(os.Getenv("SQL_DSN"))
	case "postgres":
		dialect = postgres.Open(os.Getenv("SQL_DSN"))
	default:
		t.Fatal("unsupported matrix database engine")
	}
	db, err := gorm.Open(dialect, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(6)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	if engine != "sqlite" {
		query := "SELECT DATABASE()"
		if engine == "postgres" {
			query = "SELECT current_database()"
		}
		var name string
		require.NoError(t, db.Raw(query).Scan(&name).Error)
		require.True(t, strings.HasPrefix(name, "matrix_") && strings.HasSuffix(name, "_"+engine+"_extension"), "requires a matrix extension fixture")
	}
	for _, table := range []any{&ClusterLease{}, &ClusterAdmission{}, &Notification{}, &NotificationDelivery{}, &NotificationCursor{}, &Incident{}} {
		require.True(t, db.Migrator().HasTable(table), "fixture must already have the current schema")
	}
	t.Run("status", func(t *testing.T) {
		verifyClusterStatusContracts(t, db)
	})
	t.Run("deployment-mode", func(t *testing.T) {
		verifyDeploymentModeContracts(t, db)
	})
	t.Run("native-manual-channel-status", func(t *testing.T) {
		verifyManualNativeStatusDatabase(t, db)
	})
	t.Run("concurrent-admission", func(t *testing.T) {
		verifyConcurrentAdmissionDatabase(t, db)
	})
}

type coordinationSQLiteError int

func (e coordinationSQLiteError) Error() string { return "injected SQLite contention" }
func (e coordinationSQLiteError) Code() int     { return int(e) }

type coordinationFailurePool struct {
	gorm.ConnPool
	pool                   *sql.DB
	commitErr, rollbackErr error
}

func (p *coordinationFailurePool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &coordinationFailureTx{Tx: tx, commitErr: p.commitErr, rollbackErr: p.rollbackErr}, nil
}

type coordinationFailureTx struct {
	*sql.Tx
	commitErr, rollbackErr error
}

func (tx *coordinationFailureTx) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	return tx.commitErr
}

func (tx *coordinationFailureTx) Rollback() error {
	if err := tx.Tx.Rollback(); err != nil {
		return err
	}
	return tx.rollbackErr
}

func TestCoordinationTransactions(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "coordination.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(&ClusterCursor{}, &ClusterLease{}, &ClusterAdmission{}))
	t.Run("driver-error-codes-only", func(t *testing.T) {
		for _, tc := range []struct {
			dialect string
			err     error
			want    bool
		}{
			{"mysql", &mysqldriver.MySQLError{Number: 1213}, true},
			{"mysql", &mysqldriver.MySQLError{Number: 1205}, true},
			{"mysql", &mysqldriver.MySQLError{Number: 1062}, false},
			{"postgres", &pgconn.PgError{Code: "40001"}, true},
			{"postgres", &pgconn.PgError{Code: "40P01"}, true},
			{"postgres", &pgconn.PgError{Code: "23505"}, false},
			{"sqlite", coordinationSQLiteError(5), true},
			{"sqlite", coordinationSQLiteError(517), true},
			{"sqlite", coordinationSQLiteError(6), true},
			{"sqlite", coordinationSQLiteError(19), false},
			{"mysql", errors.New("1213 deadlock"), false},
		} {
			assert.Equal(t, tc.want, retryableCoordinationError(tc.dialect, fmt.Errorf("wrapped: %w", tc.err)))
		}
	})
	for _, scenario := range []string{"rolled-back-body", "retry-limit", "nonretryable", "cancelled", "commit-unknown", "rollback-unknown"} {
		t.Run(scenario, func(t *testing.T) {
			row := ClusterCursor{ID: scenario}
			require.NoError(t, db.Create(&row).Error)
			txDB := db
			if scenario == "commit-unknown" || scenario == "rollback-unknown" {
				wrapper := &coordinationFailurePool{ConnPool: pool, pool: pool}
				if scenario == "commit-unknown" {
					wrapper.commitErr = coordinationSQLiteError(5)
				} else {
					wrapper.rollbackErr = errors.New("rollback acknowledgement lost")
				}
				txDB = db.Session(&gorm.Session{NewDB: true, Context: context.Background()})
				txDB.Statement.ConnPool = wrapper
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			err := coordinationTransaction(ctx, txDB, func(tx *gorm.DB) error {
				calls++
				var stored ClusterCursor
				if err := tx.First(&stored, "id = ?", row.ID).Error; err != nil {
					return err
				}
				assert.Zero(t, stored.Revision, "each retry must start after the previous write rolled back")
				if err := tx.Model(&ClusterCursor{}).Where("id = ?", row.ID).Update("revision", 1).Error; err != nil {
					return err
				}
				switch scenario {
				case "rolled-back-body":
					if calls == 2 {
						return nil
					}
				case "commit-unknown":
					return nil
				case "cancelled":
					cancel()
				case "nonretryable":
					return errors.New("permanent storage failure")
				}
				return coordinationSQLiteError(5)
			})
			wantCalls, wantRevision := 1, int64(0)
			switch scenario {
			case "rolled-back-body":
				require.NoError(t, err)
				wantCalls, wantRevision = 2, 1
			case "retry-limit":
				require.Error(t, err)
				wantCalls = coordinationAttempts
			case "commit-unknown":
				require.Error(t, err)
				wantRevision = 1
			case "cancelled":
				require.ErrorIs(t, err, context.Canceled)
			default:
				require.Error(t, err)
			}
			assert.Equal(t, wantCalls, calls)
			require.NoError(t, db.First(&row, "id = ?", row.ID).Error)
			assert.Equal(t, wantRevision, row.Revision)
		})
	}
	for _, operation := range []string{"cursor", "lease", "admission", "release"} {
		t.Run("rollback-and-retry-"+operation, func(t *testing.T) {
			namespace := "retry-" + common.NewRequestId()
			manager := &Manager{db: db, cluster: &clusterRuntime{namespace: namespace, boot: common.NewRequestId()}}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var release func()
			if operation == "release" {
				var err error
				release, err = manager.acquireSharedAdmission(ctx, 98713, ExecutionConfig{MaxInflightPerChannel: 1})
				require.NoError(t, err)
			}
			table := (ClusterAdmission{}).TableName()
			if operation == "cursor" {
				table = (ClusterCursor{}).TableName()
			} else if operation == "lease" {
				table = (ClusterLease{}).TableName()
			}
			calls := 0
			callback := "coordination-retry-" + namespace
			inject := func(tx *gorm.DB) {
				if tx.Statement.Table == table {
					calls++
					if calls == 1 {
						tx.AddError(coordinationSQLiteError(5))
					}
				}
			}
			var remove func() error
			switch operation {
			case "cursor":
				require.NoError(t, db.Callback().Update().After("gorm:update").Register(callback, inject))
				remove = func() error { return db.Callback().Update().Remove(callback) }
			case "release":
				require.NoError(t, db.Callback().Delete().After("gorm:delete").Register(callback, inject))
				remove = func() error { return db.Callback().Delete().Remove(callback) }
			default:
				require.NoError(t, db.Callback().Create().After("gorm:create").Register(callback, inject))
				remove = func() error { return db.Callback().Create().Remove(callback) }
			}
			t.Cleanup(func() { require.NoError(t, remove()) })
			switch operation {
			case "cursor":
				err := manager.mutateCursor(ctx, "one", func(row *ClusterCursor) error { row.Cursor++; return nil })
				require.NoError(t, err)
				var row ClusterCursor
				require.NoError(t, db.First(&row, "id = ?", clusterKey(namespace, "one")).Error)
				assert.Equal(t, int64(1), row.Revision)
				assert.Equal(t, 1, row.Cursor)
			case "lease":
				lease, err := manager.acquireClusterLease(ctx, "one", time.Second)
				require.NoError(t, err)
				assert.Equal(t, int64(1), lease.Epoch)
				manager.releaseClusterLease(lease)
			case "admission":
				var err error
				release, err = manager.acquireSharedAdmission(ctx, 98713, ExecutionConfig{MaxInflightPerChannel: 1})
				require.NoError(t, err)
				release()
			case "release":
				release()
			}
			assert.Equal(t, 2, calls, "only the rolled-back SQL mutation is retried")
			var remaining int64
			require.NoError(t, db.Model(&ClusterAdmission{}).Where("cluster = ?", namespace).Count(&remaining).Error)
			assert.Zero(t, remaining)
		})
	}
	t.Run("concurrent-admission", func(t *testing.T) { verifyConcurrentAdmissionDatabase(t, db) })
}

func verifyConcurrentAdmissionDatabase(t *testing.T, db *gorm.DB) {
	t.Helper()
	namespace := "admission-" + common.NewRequestId()
	managers := []*Manager{
		{db: db, cluster: &clusterRuntime{namespace: namespace, boot: common.NewRequestId()}},
		{db: db, cluster: &clusterRuntime{namespace: namespace, boot: common.NewRequestId()}},
	}
	t.Run("mixed-capacity", func(t *testing.T) { verifyMixedCapacity(t, managers[0], managers[1]) })
	t.Cleanup(func() {
		assert.NoError(t, db.Where("cluster = ?", namespace).Delete(&ClusterAdmission{}).Error)
		for _, channel := range []int{98711, 98712} {
			assert.NoError(t, db.Where("id = ?", clusterKey(namespace, fmt.Sprintf("admission/%d", channel))).Delete(&ClusterLease{}).Error)
		}
	})
	for range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		type outcome struct {
			release func()
			err     error
		}
		results := make(chan outcome, 4)
		start := make(chan struct{})
		for i := range 4 {
			go func() {
				<-start
				release, err := managers[i%2].acquireSharedAdmission(ctx, 98711+i/2, ExecutionConfig{MaxInflightPerChannel: 2, MaxQueuedPerChannel: 4})
				results <- outcome{release, err}
			}()
		}
		close(start)
		var failures []error
		var releases []func()
		for range 4 {
			result := <-results
			if result.err != nil {
				failures = append(failures, result.err)
			} else {
				releases = append(releases, result.release)
			}
		}
		var active int64
		assert.NoError(t, db.Model(&ClusterAdmission{}).Where("cluster = ? AND state = ?", namespace, "active").Count(&active).Error)
		for _, release := range releases {
			release()
		}
		cancel()
		require.Empty(t, failures)
		assert.Equal(t, int64(4), active)
		var remaining int64
		require.NoError(t, db.Model(&ClusterAdmission{}).Where("cluster = ?", namespace).Count(&remaining).Error)
		assert.Zero(t, remaining, "successful release cannot leave an occupied slot")
	}
}

func verifyManualNativeStatusDatabase(t *testing.T, db *gorm.DB) {
	t.Helper()
	previousDB, previousType := model.DB, common.MainDatabaseType()
	previousCache, previousNode := common.MemoryCacheEnabled, common.NodeName
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseType(db.Dialector.Name()))
	common.MemoryCacheEnabled = true
	common.NodeName = "manual-status-" + common.NewRequestId()
	syntheticModel := "synthetic-cache-groups-" + common.NewRequestId()
	payload, err := common.Marshal(model.SyncTaskPayload{Node: common.NodeName})
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, db.Where("type = ? AND payload = ?", model.SyncTaskType(model.SyncTopicChannels), string(payload)).Delete(&model.SystemTask{}).Error)
		model.InitChannelCache()
		assert.NoError(t, db.Where("channel_id = ? AND model = ?", -1, syntheticModel).Delete(&model.Ability{}).Error)
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.MemoryCacheEnabled, common.NodeName = previousCache, previousNode
	})
	// Official matrix seeds may insert channels without their normal ability
	// rows. Cache initialization expects every enabled channel group to exist.
	// Supply only missing group placeholders, never edit a baseline ability.
	var groups []string
	require.NoError(t, db.Model(&model.Ability{}).Distinct().Pluck("group", &groups).Error)
	knownGroups := make(map[string]bool, len(groups))
	for _, group := range groups {
		knownGroups[group] = true
	}
	var channels []model.Channel
	require.NoError(t, db.Select("id", "group").Where("status = ?", common.ChannelStatusEnabled).Find(&channels).Error)
	for _, channel := range channels {
		for group := range strings.SplitSeq(channel.Group, ",") {
			if knownGroups[group] {
				continue
			}
			require.NoError(t, db.Create(&model.Ability{Group: group, Model: syntheticModel, ChannelId: -1, Enabled: false}).Error)
			knownGroups[group] = true
		}
	}
	for _, cacheState := range []string{"missing", "already-target"} {
		t.Run(cacheState, func(t *testing.T) {
			model.InitChannelCache()
			channel := model.Channel{Name: common.NodeName + "-" + cacheState, Key: "isolated-fixture-key", Status: common.ChannelStatusEnabled, Models: "manual-status-fixture", Group: "default"}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() {
				assert.NoError(t, db.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error)
				assert.NoError(t, db.Where("id = ?", channel.Id).Delete(&model.Channel{}).Error)
			})
			if cacheState == "missing" {
				cached, err := model.CacheGetChannel(channel.Id)
				require.Error(t, err)
				require.Nil(t, cached)
			} else {
				model.InitChannelCache()
				model.CacheUpdateChannelStatus(channel.Id, common.ChannelStatusManuallyDisabled)
			}
			require.True(t, model.UpdateChannelStatus(channel.Id, "", common.ChannelStatusManuallyDisabled, "manual operation"))
			stored, err := model.GetChannelById(channel.Id, false)
			require.NoError(t, err)
			assert.Equal(t, common.ChannelStatusManuallyDisabled, stored.Status)
			assert.Equal(t, "manual operation", stored.GetOtherInfo()["status_reason"])
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, common.ChannelStatusManuallyDisabled, cached.Status)
			var ability model.Ability
			require.NoError(t, db.Where("channel_id = ?", channel.Id).First(&ability).Error)
			assert.False(t, ability.Enabled)
		})
	}
}

// This helper runs only against the guarded isolated fixture DB or a local
// temporary DB. Restore identity rows, and never touch native baseline rows.
func verifyDeploymentModeContracts(t *testing.T, db *gorm.DB) {
	t.Helper()
	var original []ClusterIdentity
	require.NoError(t, db.Where("id IN ?", []int{1, deploymentModeIdentity}).Find(&original).Error)
	namespace := "mode-" + common.NewRequestId()
	t.Cleanup(func() {
		assert.NoError(t, db.Where("cluster = ?", namespace).Delete(&ClusterNode{}).Error)
		assert.NoError(t, db.Where("id IN ?", []int{1, deploymentModeIdentity}).Delete(&ClusterIdentity{}).Error)
		if len(original) > 0 {
			assert.NoError(t, db.Create(&original).Error)
		}
	})
	for _, first := range []string{"standalone", "gateway"} {
		t.Run(first+"-rejects-opposite-mode-even-after-heartbeat-expiry", func(t *testing.T) {
			require.NoError(t, db.Where("id IN ?", []int{1, deploymentModeIdentity}).Delete(&ClusterIdentity{}).Error)
			require.NoError(t, db.Where("cluster = ?", namespace).Delete(&ClusterNode{}).Error)
			firstManager := &Manager{db: db}
			require.NoError(t, firstManager.initDeployment(first, namespace, "first"))
			require.NoError(t, db.Model(&ClusterNode{}).Where("cluster = ?", namespace).Update("heartbeat", 0).Error)
			other := "gateway"
			if first == "gateway" {
				other = "standalone"
			}
			second := &Manager{db: db}
			require.ErrorIs(t, second.initDeployment(other, namespace, "second"), ErrDeploymentModeConflict)
			assert.Nil(t, second.cluster, "rejected startup must not enable a partial runtime")
		})
	}
	t.Run("legacy-cluster-identity-cannot-be-claimed-as-standalone", func(t *testing.T) {
		require.NoError(t, db.Where("id IN ?", []int{1, deploymentModeIdentity}).Delete(&ClusterIdentity{}).Error)
		require.NoError(t, db.Where("cluster = ?", namespace).Delete(&ClusterNode{}).Error)
		require.NoError(t, db.Create(&ClusterIdentity{ID: 1, Namespace: namespace}).Error)
		standalone := &Manager{db: db}
		require.ErrorIs(t, standalone.initDeployment("", "", ""), ErrDeploymentModeConflict)
		cluster := &Manager{db: db}
		require.NoError(t, cluster.initDeployment("gateway", namespace, "legacy"))
		var mode ClusterIdentity
		require.NoError(t, db.First(&mode, deploymentModeIdentity).Error)
		assert.Equal(t, "cluster", mode.Namespace)
	})
	t.Run("concurrent-opposite-startups-have-exactly-one-winner", func(t *testing.T) {
		require.NoError(t, db.Where("id IN ?", []int{1, deploymentModeIdentity}).Delete(&ClusterIdentity{}).Error)
		require.NoError(t, db.Where("cluster = ?", namespace).Delete(&ClusterNode{}).Error)
		start := make(chan struct{})
		results := make(chan error, 2)
		var wait sync.WaitGroup
		for _, role := range []string{"standalone", "gateway"} {
			wait.Go(func() {
				<-start
				m := &Manager{db: db}
				results <- m.initDeployment(role, namespace, role)
			})
		}
		close(start)
		wait.Wait()
		close(results)
		winners, rejected := 0, 0
		for err := range results {
			if err == nil {
				winners++
			} else {
				require.ErrorIs(t, err, ErrDeploymentModeConflict)
				rejected++
			}
		}
		assert.Equal(t, 1, winners)
		assert.Equal(t, 1, rejected)
	})
	t.Run("concurrent-compatible-cluster-nodes-both-register", func(t *testing.T) {
		require.NoError(t, db.Where("id IN ?", []int{1, deploymentModeIdentity}).Delete(&ClusterIdentity{}).Error)
		require.NoError(t, db.Where("cluster = ?", namespace).Delete(&ClusterNode{}).Error)
		start := make(chan struct{})
		results := make(chan error, 2)
		var wait sync.WaitGroup
		for _, node := range []string{"gateway-a", "gateway-b"} {
			wait.Go(func() {
				<-start
				m := &Manager{db: db}
				results <- m.initDeployment("gateway", namespace, node)
			})
		}
		close(start)
		wait.Wait()
		close(results)
		for err := range results {
			require.NoError(t, err)
		}
		var count int64
		require.NoError(t, db.Model(&ClusterNode{}).Where("cluster = ?", namespace).Count(&count).Error)
		assert.EqualValues(t, 2, count)
	})
	t.Run("offline-change-requires-drain-and-retains-cluster-identity", func(t *testing.T) {
		require.ErrorContains(t, ChangeDeploymentModeOffline(context.Background(), db, "cluster", "standalone"), "recent node heartbeat")
		require.NoError(t, db.Model(&ClusterNode{}).Where("cluster = ?", namespace).Update("heartbeat", 0).Error)
		require.NoError(t, ChangeDeploymentModeOffline(context.Background(), db, "cluster", "standalone"))
		var identity ClusterIdentity
		require.NoError(t, db.First(&identity, 1).Error)
		assert.Equal(t, namespace, identity.Namespace)
		standalone := &Manager{db: db}
		require.NoError(t, standalone.initDeployment("standalone", "", ""))
		require.NoError(t, ChangeDeploymentModeOffline(context.Background(), db, "standalone", "cluster"))
		var mode ClusterIdentity
		require.NoError(t, db.First(&mode, deploymentModeIdentity).Error)
		assert.Equal(t, "cluster", mode.Namespace)
	})
}

func TestDeploymentModeRejectsBeforeStartupRecovery(t *testing.T) {
	m := testHealthManager(t)
	require.NoError(t, m.db.Model(&ClusterIdentity{}).Where("id = ?", deploymentModeIdentity).Update("namespace", "cluster").Error)
	trace := Trace{ID: "mode-live-trace", Status: "running", Payload: "[]"}
	probe := ProbeAttempt{ID: "mode-live-probe", TaskID: "mode-live-task", Status: "reserved", CostStatus: "reserved", AccountedTokens: 100, AccountedCostMicros: 500}
	task := ProbeTask{ID: probe.TaskID, Status: "running"}
	require.NoError(t, m.db.Create(&trace).Error)
	require.NoError(t, m.db.Create(&probe).Error)
	require.NoError(t, m.db.Create(&task).Error)
	t.Setenv("LINE_MANAGER_ROLE", "standalone")
	_, err := Open(m.db)
	require.ErrorIs(t, err, ErrDeploymentModeConflict)
	require.NoError(t, m.db.First(&trace, "id = ?", trace.ID).Error)
	require.NoError(t, m.db.First(&probe, "id = ?", probe.ID).Error)
	require.NoError(t, m.db.First(&task, "id = ?", task.ID).Error)
	assert.Equal(t, "running", trace.Status)
	assert.Equal(t, "reserved", probe.Status)
	assert.Equal(t, "running", task.Status)
	assert.EqualValues(t, 100, probe.AccountedTokens)
	assert.EqualValues(t, 500, probe.AccountedCostMicros)
}

func TestDeploymentModeOfflineMigration(t *testing.T) {
	m := testHealthManager(t)
	now, err := databaseMillis(m.db)
	require.NoError(t, err)
	for _, row := range []any{
		&ClusterNode{ID: "mode-active-node", Heartbeat: now},
		&ClusterLease{ID: "mode-active-lease", ExpiresAt: now + 60000},
		&ClusterAdmission{ID: "mode-active-admission", ExpiresAt: now + 60000},
		&Trace{ID: "mode-active-trace", Status: "running"},
		&AttemptRecord{ID: "mode-active-attempt", Attempt: Attempt{Phase: "running"}},
		&ProbeAttempt{ID: "mode-active-probe", Status: "reserved"},
		&ProbeTask{ID: "mode-active-task", Status: "running"},
		&ExportJob{Status: "running"},
		&Notification{Status: "sending"},
	} {
		require.NoError(t, m.db.Create(row).Error)
		require.ErrorContains(t, ChangeDeploymentModeOffline(context.Background(), m.db, "standalone", "cluster"), "offline mode migration refused")
		var mode ClusterIdentity
		require.NoError(t, m.db.First(&mode, deploymentModeIdentity).Error)
		assert.Equal(t, "standalone", mode.Namespace)
		require.NoError(t, m.db.Delete(row).Error)
	}
	unknown := ProbeAttempt{ID: "mode-unknown-cost", Status: "interrupted", CostStatus: "reserved", AccountedTokens: 100, AccountedCostMicros: 500}
	require.NoError(t, m.db.Create(&unknown).Error)
	require.NoError(t, ChangeDeploymentModeOffline(context.Background(), m.db, "standalone", "cluster"))
	cluster := &Manager{db: m.db}
	require.NoError(t, cluster.initDeployment("gateway", "mode-migrated", "gateway"))
	require.ErrorIs(t, m.initDeployment("standalone", "", ""), ErrDeploymentModeConflict)
	require.NoError(t, m.db.Model(&ClusterNode{}).Where("cluster = ?", "mode-migrated").Update("heartbeat", 0).Error)
	require.NoError(t, ChangeDeploymentModeOffline(context.Background(), m.db, "cluster", "standalone"))
	require.NoError(t, m.initDeployment("standalone", "", ""))
	var identity ClusterIdentity
	require.NoError(t, m.db.First(&identity, 1).Error)
	assert.Equal(t, "mode-migrated", identity.Namespace, "offline mode changes retain cluster namespace")
	require.NoError(t, m.db.First(&unknown, "id = ?", unknown.ID).Error)
	assert.Equal(t, "reserved", unknown.CostStatus)
	assert.EqualValues(t, 500, unknown.AccountedCostMicros)
	assert.EqualValues(t, 100, unknown.AccountedTokens)
}

// Inserts only namespace-isolated admission/lease fixtures and cleans them up.
// Native baseline records and existing notification history stay untouched.
func verifyClusterStatusContracts(t *testing.T, db *gorm.DB) {
	t.Helper()
	namespace := "status-" + common.NewRequestId()
	a := &Manager{db: db, workerRunning: true, cluster: &clusterRuntime{role: "gateway", namespace: namespace, node: "gateway-a"}}
	b := &Manager{db: db, cluster: &clusterRuntime{role: "control", namespace: namespace, node: "control-b"}}
	leaseID := clusterKey(namespace, "controller")
	t.Cleanup(func() {
		assert.NoError(t, db.Where("cluster IN ?", []string{namespace, namespace + "-other"}).Delete(&ClusterAdmission{}).Error)
		assert.NoError(t, db.Where("id = ?", leaseID).Delete(&ClusterLease{}).Error)
		traceSpools.Delete(a)
		traceSpools.Delete(b)
	})

	t.Run("shared-admission-and-node-counters-remain-distinct", func(t *testing.T) {
		now, err := databaseMillis(db)
		require.NoError(t, err)
		rows := []ClusterAdmission{
			{ID: namespace + "-active-a", Cluster: namespace, ChannelID: 99701, State: "active", ExpiresAt: now + 60000},
			{ID: namespace + "-active-b", Cluster: namespace, ChannelID: 99702, State: "active", ExpiresAt: now + 60000},
			{ID: namespace + "-queued", Cluster: namespace, ChannelID: 99701, State: "queued", ExpiresAt: now + 60000},
			{ID: namespace + "-expired", Cluster: namespace, ChannelID: 99701, State: "active", ExpiresAt: now - 1},
			{ID: namespace + "-foreign", Cluster: namespace + "-other", ChannelID: 99701, State: "active", ExpiresAt: now + 60000},
		}
		require.NoError(t, db.Create(&rows).Error)
		tracePrefix := namespace + "-traffic-"
		t.Cleanup(func() {
			assert.NoError(t, db.Where("id IN ?", []string{tracePrefix + "current", tracePrefix + "old", tracePrefix + "future"}).Delete(&Trace{}).Error)
		})
		previous, err := a.traffic(t.Context())
		require.NoError(t, err)
		require.NoError(t, db.Create(&[]Trace{
			{ID: tracePrefix + "current", CreatedAt: now/1000 - 5, AttemptsCount: 2},
			{ID: tracePrefix + "old", CreatedAt: now/1000 - 120},
			{ID: tracePrefix + "future", CreatedAt: now/1000 + 120},
		}).Error)
		for i, manager := range []*Manager{a, b} {
			manager.execution.selections = int64(11 + i)
			manager.execution.rejected = int64(i)
			manager.execution.channels = map[int]*channelAdmission{99701: {active: 40 + i, queued: 50 + i}}
			active, queued, countErr := manager.SharedAdmissionCounts(context.Background())
			require.NoError(t, countErr)
			assert.EqualValues(t, 2, active)
			assert.EqualValues(t, 1, queued)
			traffic, err := manager.traffic(t.Context())
			require.NoError(t, err)
			assert.Equal(t, previous.RequestsLastMinute+1, traffic.RequestsLastMinute)
			assert.Equal(t, []channelTraffic{{99701, 1, 1}, {99702, 1, 0}}, traffic.Channels)
			assert.EqualValues(t, 2, traffic.Inflight)
			assert.EqualValues(t, 1, traffic.Queued)
			assert.False(t, traffic.RedistributionSupported)
			status := manager.ExecutionStatus()
			assert.Equal(t, false, status["single_instance"])
			assert.Equal(t, "cluster", status["admission_scope"])
			assert.Equal(t, true, status["admission_available"])
			assert.EqualValues(t, 2, status["limited_channel_inflight"])
			assert.EqualValues(t, 1, status["channel_queued"])
			assert.EqualValues(t, 11+i, status["selections"])
			assert.EqualValues(t, i, status["admission_rejections"])
			assert.Equal(t, "node_since_process_start", status["counter_scope"])
		}
		local := &Manager{db: db}
		local.execution.channels = map[int]*channelAdmission{101: {queued: 7}, 99: {active: 3}}
		traffic, err := local.traffic(t.Context())
		require.NoError(t, err)
		assert.Equal(t, previous.RequestsLastMinute+1, traffic.RequestsLastMinute)
		assert.Equal(t, []channelTraffic{{99, 3, 0}, {101, 0, 7}}, traffic.Channels)
		assert.EqualValues(t, 3, traffic.Inflight)
		assert.EqualValues(t, 7, traffic.Queued)
		assert.True(t, traffic.RedistributionSupported)
	})

	t.Run("mail-worker-uses-database-controller-lease", func(t *testing.T) {
		status, err := a.NotificationStatus(time.Now())
		require.NoError(t, err)
		assert.False(t, status.SingleInstance)
		assert.False(t, status.WorkerRunning, "a gateway spool worker is not the mail controller")
		assert.Equal(t, "stopped", status.WorkerState)
		assert.Equal(t, "cluster_controller_lease", status.WorkerScope)
		assert.Equal(t, "cluster_database", status.CounterScope)
		now, err := databaseMillis(db)
		require.NoError(t, err)
		lease := ClusterLease{ID: leaseID, Owner: "control-b", Epoch: 1, ExpiresAt: now + 60000}
		require.NoError(t, db.Create(&lease).Error)
		status, err = a.NotificationStatus(time.Now().Add(24 * time.Hour))
		require.NoError(t, err)
		assert.True(t, status.WorkerRunning, "caller clock must not prematurely expire a valid DB lease")
		assert.Equal(t, "running", status.WorkerState)
		assert.Equal(t, lease.ExpiresAt, status.WorkerLeaseExpiresAt)
		require.NoError(t, db.Model(&ClusterLease{}).Where("id = ?", leaseID).Update("expires_at", now-1).Error)
		status, err = a.NotificationStatus(time.Now().Add(-24 * time.Hour))
		require.NoError(t, err)
		assert.False(t, status.WorkerRunning, "caller clock must not revive an expired DB lease")
		assert.Equal(t, "stopped", status.WorkerState)
		assert.Zero(t, status.WorkerLeaseExpiresAt)
	})

	t.Run("diagnostic-spools-report-only-their-node", func(t *testing.T) {
		for i, manager := range []*Manager{a, b} {
			t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", t.TempDir())
			for n := range i + 1 {
				require.NoError(t, manager.ReserveTraceSpool(fmt.Sprintf("status-%d", n)))
			}
		}
		for i, manager := range []*Manager{a, b} {
			status := manager.SpoolStatus()
			assert.True(t, status.Ready)
			assert.False(t, status.SingleInstance)
			assert.Equal(t, manager.cluster.node, status.Node)
			assert.Equal(t, "node", status.StorageScope)
			assert.Equal(t, "node_persistent_since_spool_creation", status.CounterScope)
			assert.Equal(t, i+1, status.Reserved, "another node's spool reservation is not local backlog")
		}
	})

	t.Run("unavailable-database-does-not-claim-zero-usage-or-running-worker", func(t *testing.T) {
		callback := "status-unavailable-" + namespace
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Table == (ClusterAdmission{}).TableName() || tx.Statement.Table == (ClusterLease{}).TableName() {
				tx.AddError(errors.New("status storage unavailable"))
			}
		}))
		defer db.Callback().Query().Remove(callback)
		_, _, err := a.SharedAdmissionCounts(context.Background())
		require.Error(t, err)
		_, err = a.traffic(t.Context())
		require.Error(t, err)
		status := a.ExecutionStatus()
		assert.Equal(t, false, status["admission_available"])
		assert.Nil(t, status["limited_channel_inflight"])
		assert.Nil(t, status["channel_queued"])
		assert.EqualValues(t, 11, status["selections"], "local process counters remain valid")
		mail, err := a.NotificationStatus(time.Now())
		require.Error(t, err)
		assert.False(t, mail.WorkerRunning)
		assert.Equal(t, "unavailable", mail.WorkerState)
	})
}

// The three-database matrix can call this after its native-row assertions. All
// cluster identities are isolated, and config is restored through publication.
// No global environment variables or background workers are changed.
func verifyClusterContracts(t *testing.T, db *gorm.DB) {
	t.Helper()
	a, err := Open(db)
	require.NoError(t, err)
	b, err := Open(db)
	require.NoError(t, err)
	original := a.Snapshot().Config
	namespace := "test-" + common.NewRequestId()
	now, err := databaseMillis(db)
	require.NoError(t, err)
	for i, manager := range []*Manager{a, b} {
		name := fmt.Sprintf("gateway-%d", i+1)
		manager.cluster = &clusterRuntime{role: "gateway", namespace: namespace, node: name, boot: common.NewRequestId()}
		manager.router.SetCoordinator(manager)
		require.NoError(t, db.Create(&ClusterNode{ID: clusterKey(namespace, name), Cluster: namespace, Name: name, Role: "gateway", Boot: manager.cluster.boot, Heartbeat: now, Revision: manager.Snapshot().Revision}).Error)
	}
	t.Cleanup(func() {
		a.cluster, b.cluster = nil, nil
		a.router.SetCoordinator(nil)
		_, restoreErr := a.Publish(a.Snapshot().Revision, original, 1, "restore cluster contract fixture")
		assert.NoError(t, restoreErr)
		assert.NoError(t, db.Where("cluster = ?", namespace).Delete(&ClusterNode{}).Error)
		assert.NoError(t, db.Where("cluster = ?", namespace).Delete(&ClusterAdmission{}).Error)
	})

	config := a.Snapshot().Config
	config.Routing = routekit.Config{
		Bindings: routekit.Bindings{Global: "cluster-contract-line"},
		Lines: []routekit.Line{{ID: "cluster-contract-line", Enabled: true, Pools: []routekit.Pool{{
			Alias: "cluster-alias", Mode: routekit.Sequential,
			Channels: []routekit.Channel{
				{ID: 99101, Enabled: true, Weight: 1, ModelMode: routekit.Rotate, Models: []routekit.Model{{Name: "model-a", Enabled: true}, {Name: "model-b", Enabled: true}}},
				{ID: 99102, Enabled: true, Weight: 3, ModelMode: routekit.Rotate, Models: []routekit.Model{{Name: "model-a", Enabled: true}, {Name: "model-b", Enabled: true}}},
			},
		}}}},
	}
	_, err = a.Publish(a.Snapshot().Revision, config, 1, "cluster contract fixture")
	require.NoError(t, err)
	require.NoError(t, b.refreshClusterConfig(context.Background()))

	t.Run("sequential-and-model-rotation-are-shared", func(t *testing.T) {
		want := []struct {
			channel int
			model   string
		}{{99101, "model-a"}, {99102, "model-a"}, {99101, "model-b"}, {99102, "model-b"}, {99101, "model-a"}, {99102, "model-a"}}
		for i, expected := range want {
			router := []*Manager{a, b}[i%2].router
			session, beginErr := router.Begin(routekit.Request{Alias: "cluster-alias", Group: "default", Authorized: true}, nil)
			require.NoError(t, beginErr)
			target, nextErr := session.Next(context.Background())
			require.NoError(t, nextErr)
			assert.Equal(t, expected.channel, target.ChannelID)
			assert.Equal(t, expected.model, target.Model)
			require.NoError(t, session.Record(routekit.Result{Attempt: target.Attempt, Success: true}))
		}
	})

	t.Run("weighted-distribution-is-global-under-concurrent-nodes", func(t *testing.T) {
		cfg := a.Snapshot().Config
		cfg.Routing.Lines[0].Pools[0].Mode = routekit.Weighted
		_, publishErr := a.Publish(a.Snapshot().Revision, cfg, 1, "weighted cluster fixture")
		require.NoError(t, publishErr)
		require.NoError(t, b.refreshClusterConfig(context.Background()))
		// Two complete 1:3 cycles, split across independent manager/router objects.
		start := make(chan struct{})
		targets := make(chan routekit.Target, 8)
		errs := make(chan error, 8)
		var wait sync.WaitGroup
		for i := range 8 {
			manager := []*Manager{a, b}[i%2]
			wait.Go(func() {
				<-start
				session, e := manager.router.Begin(routekit.Request{Alias: "cluster-alias", Authorized: true}, nil)
				if e != nil {
					errs <- e
					return
				}
				target, e := session.Next(context.Background())
				if e != nil {
					errs <- e
					return
				}
				targets <- target
			})
		}
		close(start)
		wait.Wait()
		close(errs)
		close(targets)
		for e := range errs {
			require.NoError(t, e)
		}
		counts := map[int]int{}
		for target := range targets {
			counts[target.ChannelID]++
		}
		assert.Equal(t, map[int]int{99101: 2, 99102: 6}, counts)
	})

	t.Run("admission-limit-is-shared-and-independent-per-channel", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		limits := ExecutionConfig{MaxInflightPerChannel: 1, MaxQueuedPerChannel: 0}
		release, acquireErr := a.acquireSharedAdmission(ctx, 99201, limits)
		require.NoError(t, acquireErr)
		defer release()
		_, acquireErr = b.acquireSharedAdmission(ctx, 99201, limits)
		require.ErrorContains(t, acquireErr, "capacity exhausted")
		other, acquireErr := b.acquireSharedAdmission(ctx, 99202, limits)
		require.NoError(t, acquireErr, "a different channel has its own limit")
		other()
	})

	t.Run("queued-timeout-cleans-only-the-waiting-slot", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		limits := ExecutionConfig{MaxInflightPerChannel: 1, MaxQueuedPerChannel: 1, QueueTimeoutMS: 1}
		release, acquireErr := a.acquireSharedAdmission(ctx, 99203, limits)
		require.NoError(t, acquireErr)
		defer release()
		_, acquireErr = b.acquireSharedAdmission(ctx, 99203, limits)
		assert.ErrorContains(t, acquireErr, "queue timed out")
		var queued int64
		require.NoError(t, db.Model(&ClusterAdmission{}).Where("cluster = ? AND channel_id = ? AND state = ?", namespace, 99203, "queued").Count(&queued).Error)
		assert.Zero(t, queued, "timed-out callers cannot leave queue slots occupied")
		var active int64
		require.NoError(t, db.Model(&ClusterAdmission{}).Where("cluster = ? AND channel_id = ? AND state = ?", namespace, 99203, "active").Count(&active).Error)
		assert.Equal(t, int64(1), active, "a waiting caller's timeout cannot release the active request")
	})

	t.Run("released-slot-is-reacquired-without-applying-a-queue-deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		limits := ExecutionConfig{MaxInflightPerChannel: 1, MaxQueuedPerChannel: 1, QueueTimeoutMS: 1}
		release, acquireErr := a.acquireSharedAdmission(ctx, 99204, limits)
		require.NoError(t, acquireErr)
		defer release()
		release()
		var occupied int64
		require.NoError(t, db.Model(&ClusterAdmission{}).Where("cluster = ? AND channel_id = ?", namespace, 99204).Count(&occupied).Error)
		require.Zero(t, occupied, "the first release must be committed before requesting a new slot")
		// Use a fresh caller budget: no time consumed by the previous request may
		// be mistaken for time this second caller spent queued.
		freshCtx, freshCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer freshCancel()
		releaseAgain, acquireErr := b.acquireSharedAdmission(freshCtx, 99204, limits)
		require.NoError(t, acquireErr)
		defer releaseAgain()
	})

	t.Run("old-health-generation-cannot-commit", func(t *testing.T) {
		ctx := context.Background()
		oldLease, leaseErr := a.acquireClusterLease(ctx, "health", time.Minute)
		require.NoError(t, leaseErr)
		require.NoError(t, db.Model(&ClusterLease{}).Where("id = ?", oldLease.ID).Update("expires_at", 0).Error)
		newLease, leaseErr := b.acquireClusterLease(ctx, "health", time.Minute)
		require.NoError(t, leaseErr)
		defer b.releaseClusterLease(newLease)
		require.Greater(t, newLease.Epoch, oldLease.Epoch)
		a.cluster.healthFence = oldLease
		defer func() { a.cluster.healthFence = nil }()
		key := "channel:99301"
		require.NoError(t, a.engine.Configure(key, healthkit.DefaultRule(), time.Now()))
		state := a.engine.Snapshot(key)
		a.mu.Lock()
		writeErr := a.persistHealthLocked([]healthkit.State{state}, nil, "old-holder", "must not commit")
		a.mu.Unlock()
		require.ErrorIs(t, writeErr, ErrLeaseLost)
		var count int64
		require.NoError(t, db.Model(&StateRecord{}).Where(map[string]any{"key": key}).Count(&count).Error)
		assert.Zero(t, count)
		a.releaseClusterLease(oldLease)
		var current ClusterLease
		require.NoError(t, db.First(&current, "id = ?", newLease.ID).Error)
		assert.Equal(t, newLease.Owner, current.Owner)
		assert.Greater(t, current.ExpiresAt, int64(0), "old release cannot revoke the new holder")
	})

	t.Run("old-controller-generation-cannot-mutate", func(t *testing.T) {
		ctx := context.Background()
		a.cluster.role, b.cluster.role = "control", "control"
		defer func() {
			a.cluster.role, b.cluster.role = "gateway", "gateway"
			a.cluster.controller, b.cluster.controller = nil, nil
		}()
		oldLease, leaseErr := a.acquireClusterLease(ctx, "controller", time.Minute)
		require.NoError(t, leaseErr)
		a.cluster.controller = oldLease
		require.NoError(t, db.Model(&ClusterLease{}).Where("id = ?", oldLease.ID).Update("expires_at", 0).Error)
		newLease, leaseErr := b.acquireClusterLease(ctx, "controller", time.Minute)
		require.NoError(t, leaseErr)
		b.cluster.controller = newLease
		defer b.releaseClusterLease(newLease)
		id := "cluster-controller-" + namespace
		writeErr := a.fencedMutation(ctx, func(tx *gorm.DB) error { return tx.Create(&ProbeTask{ID: id, Status: "completed"}).Error })
		require.ErrorIs(t, writeErr, ErrLeaseLost)
		var count int64
		require.NoError(t, db.Model(&ProbeTask{}).Where("id = ?", id).Count(&count).Error)
		assert.Zero(t, count)
		require.NoError(t, b.fencedMutation(ctx, func(tx *gorm.DB) error { return tx.Create(&ProbeTask{ID: id, Status: "completed"}).Error }))
		require.NoError(t, db.Where("id = ?", id).Delete(&ProbeTask{}).Error)
	})

	t.Run("publication-remains-pending-until-live-gateways-ack", func(t *testing.T) {
		ctx := context.Background()
		cfg := a.Snapshot().Config
		_, publishErr := a.Publish(a.Snapshot().Revision, cfg, 1, "ack fixture")
		require.NoError(t, publishErr)
		require.NoError(t, a.clusterHeartbeat(ctx))
		status, statusErr := a.ClusterStatus(ctx)
		require.NoError(t, statusErr)
		assert.Equal(t, "pending", status["publication_state"])
		assert.Equal(t, 1, status["acknowledged_gateways"])
		require.NoError(t, b.refreshClusterConfig(ctx))
		require.NoError(t, b.clusterHeartbeat(ctx))
		status, statusErr = a.ClusterStatus(ctx)
		require.NoError(t, statusErr)
		assert.Equal(t, "acknowledged", status["publication_state"])
		assert.Equal(t, 2, status["acknowledged_gateways"])
		assert.Equal(t, a.Snapshot().Revision, b.Snapshot().Revision)
	})

	t.Run("recovery-preserves-other-active-node-requests", func(t *testing.T) {
		ctx := context.Background()
		liveID, deadID := "cluster-live-"+namespace, "cluster-dead-"+namespace
		traces := []Trace{{ID: liveID, NodeID: b.cluster.boot, Status: "running", Payload: "[]"}, {ID: deadID, NodeID: "dead-" + namespace, Status: "running", Payload: "[]"}}
		require.NoError(t, db.Create(&traces).Error)
		attempts := []AttemptRecord{{ID: liveID + "-1", TraceID: liveID, Attempt: Attempt{Phase: "running"}}, {ID: deadID + "-1", TraceID: deadID, Attempt: Attempt{Phase: "running"}}}
		require.NoError(t, db.Create(&attempts).Error)
		require.NoError(t, b.clusterHeartbeat(ctx))
		require.NoError(t, a.recoverExpiredNodes(ctx))
		var live, dead Trace
		require.NoError(t, db.First(&live, "id = ?", liveID).Error)
		require.NoError(t, db.First(&dead, "id = ?", deadID).Error)
		assert.Equal(t, "running", live.Status)
		assert.Equal(t, "unknown", dead.Status)
		var liveAttempt, deadAttempt AttemptRecord
		require.NoError(t, db.First(&liveAttempt, "id = ?", liveID+"-1").Error)
		require.NoError(t, db.First(&deadAttempt, "id = ?", deadID+"-1").Error)
		assert.Equal(t, "running", liveAttempt.Phase)
		assert.Equal(t, "unknown", deadAttempt.Phase)
		require.NoError(t, db.Where("trace_id IN ?", []string{liveID, deadID}).Delete(&AttemptRecord{}).Error)
		require.NoError(t, db.Where("id IN ?", []string{liveID, deadID}).Delete(&Trace{}).Error)
	})

	t.Run("database-coordination-failure-never-falls-back-to-local", func(t *testing.T) {
		// Inject a query failure at the DB boundary while caller context remains
		// usable. This detects an accidental fallback to a local routing cursor.
		callback := "cluster-unavailable-" + namespace
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Table == (ClusterCursor{}).TableName() || tx.Statement.Table == (ClusterLease{}).TableName() {
				tx.AddError(errors.New("coordinator storage unavailable"))
			}
		}))
		defer db.Callback().Query().Remove(callback)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cfg := a.router.Config()
		line, pool := cfg.Lines[0], cfg.Lines[0].Pools[0]
		_, pickErr := a.PickChannel(ctx, line, pool, pool.Channels)
		require.Error(t, pickErr)
		assert.ErrorIs(t, pickErr, ErrCoordination)
		_, orderErr := b.ModelOrder(ctx, line, pool, pool.Channels[0], pool.Channels[0].Models)
		require.Error(t, orderErr)
		_, admissionErr := b.acquireSharedAdmission(ctx, 99401, ExecutionConfig{MaxInflightPerChannel: 1})
		require.Error(t, admissionErr)
		var active int64
		require.NoError(t, db.Model(&ClusterAdmission{}).Where("cluster = ? AND channel_id = ?", namespace, 99401).Count(&active).Error)
		assert.Zero(t, active)
	})
}
