package linemanager

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

// LargeText keeps JSON payloads portable without MySQL TEXT's 64 KiB ceiling.
type LargeText string

func (LargeText) GormDataType() string { return "text" }
func (LargeText) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db.Dialector.Name() == "mysql" {
		return "LONGTEXT"
	}
	return "TEXT"
}

type ConfigHead struct {
	ID       int `gorm:"primaryKey"`
	Revision int64
	Payload  LargeText
}
type Version struct {
	ID        int64     `gorm:"primaryKey" json:"id"`
	CreatedAt int64     `json:"created_at"`
	ActorID   int       `json:"actor_id"`
	Note      string    `gorm:"type:text" json:"note"`
	Payload   LargeText `json:"-"`
}
type StateRecord struct {
	AutoDisabled        bool      `gorm:"-" json:"auto_disabled"`
	EffectiveMinSamples int       `gorm:"-" json:"effective_min_samples"`
	Key                 string    `gorm:"primaryKey;size:240" json:"key"`
	Scope               string    `gorm:"size:30" json:"scope"`
	LineID              string    `gorm:"size:120" json:"line_id"`
	Alias               string    `gorm:"size:200" json:"alias"`
	ChannelID           int       `gorm:"index" json:"channel_id"`
	Model               string    `gorm:"size:200" json:"model"`
	Status              string    `gorm:"size:30" json:"status"`
	Epoch               uint64    `json:"epoch"`
	Samples             int       `json:"samples"`
	Failures            int       `json:"failures"`
	SuccessRate         float64   `json:"success_rate"`
	UpdatedAt           int64     `json:"updated_at"`
	Reason              string    `gorm:"type:text" json:"reason"`
	ForceUntil          int64     `json:"force_until"`
	Payload             LargeText `json:"-"`
	NextProbe           int64     `json:"next_probe"`
}
type Trace struct {
	RegisteredNS     int64     `json:"-"`
	ClosedNS         int64     `gorm:"index" json:"-"`
	StartConcurrency *int64    `json:"start_concurrency,omitempty"`
	NodeID           string    `gorm:"size:100;index" json:"node_id,omitempty"`
	ID               string    `gorm:"primaryKey;size:100" json:"id"`
	CreatedAt        int64     `gorm:"index;index:idx_trace_backfill,priority:2" json:"created_at"`
	UserID           int       `gorm:"index" json:"user_id"`
	TokenID          int       `gorm:"index" json:"token_id"`
	Alias            string    `gorm:"index;size:200" json:"alias"`
	LineID           string    `gorm:"index;size:120" json:"line_id"`
	Revision         int64     `json:"revision"`
	GroupName        string    `gorm:"size:200;index" json:"group_name"`
	BindingSource    string    `gorm:"size:30" json:"binding_source"`
	Status           string    `gorm:"size:24;index" json:"status"`
	Quality          string    `gorm:"size:24" json:"quality"`
	ActualLineID     string    `gorm:"size:120;index" json:"actual_line_id"`
	AttemptsIndexed  bool      `gorm:"index:idx_trace_backfill,priority:1" json:"-"`
	DetailsExpired   bool      `json:"details_expired"`
	Success          bool      `gorm:"index" json:"success"`
	AttemptsCount    int       `json:"attempts_count"`
	FailuresCount    int       `json:"failures_count"`
	FirstPacketMS    *int64    `json:"first_packet_ms"`
	FirstTextMS      *int64    `json:"first_text_ms"`
	CompleteMS       int64     `json:"complete_ms"`
	InputTokens      int64     `json:"input_tokens"`
	OutputTokens     int64     `json:"output_tokens"`
	UsageSource      string    `gorm:"size:30" json:"usage_source"`
	ResponseWritten  bool      `json:"response_written"`
	Error            string    `gorm:"type:text" json:"error"`
	Payload          LargeText `json:"-"`
	Attempts         []Attempt `gorm:"-" json:"attempts,omitempty"`
}
type Attempt struct {
	Protocol           string              `gorm:"size:30" json:"protocol"`
	ResultState        string              `gorm:"size:30" json:"result_state"`
	TaskID             string              `gorm:"size:200" json:"task_id,omitempty"`
	UpstreamTaskID     string              `gorm:"size:200" json:"upstream_task_id,omitempty"`
	SessionEstablished bool                `json:"session_established"`
	Phase              string              `gorm:"size:24;index" json:"phase"`
	StartedMS          int64               `json:"started_ms"`
	Number             int                 `json:"number"`
	ChannelID          int                 `json:"channel_id"`
	Model              string              `gorm:"size:200;index" json:"model"`
	LineID             string              `gorm:"size:120;index" json:"line_id"`
	Alias              string              `gorm:"size:200" json:"alias"`
	ChannelName        string              `gorm:"type:text" json:"channel_name"`
	ReturnedModel      string              `gorm:"size:200;index" json:"returned_model"`
	UpstreamRequestID  string              `gorm:"size:200;index" json:"upstream_request_id"`
	UpstreamStatus     int                 `json:"upstream_status"`
	SelectionReason    string              `gorm:"size:80" json:"selection_reason"`
	Success            bool                `json:"success"`
	Status             int                 `json:"status"`
	Error              string              `gorm:"type:text" json:"error"`
	ErrorCode          string              `gorm:"size:120;index" json:"error_code"`
	ElapsedMS          int64               `json:"elapsed_ms"`
	FirstPacketMS      *int64              `json:"first_packet_ms"`
	FirstTextMS        *int64              `json:"first_text_ms"`
	InputTokens        int64               `json:"input_tokens"`
	OutputTokens       int64               `json:"output_tokens"`
	UsageSource        string              `json:"usage_source"`
	ResponseWritten    bool                `json:"response_written"`
	Quality            string              `json:"quality"`
	QualityReason      string              `json:"quality_reason"`
	Evidence           *healthkit.Evidence `gorm:"-" json:"-"`
}

type AttemptRecord struct {
	ID        string `gorm:"primaryKey;size:150" json:"id"`
	TraceID   string `gorm:"size:100;index" json:"trace_id"`
	CreatedAt int64  `gorm:"index" json:"created_at"`
	Attempt   `gorm:"embedded"`
}

func (AttemptRecord) TableName() string { return "line_manager_attempts" }

type Incident struct {
	ID          uint64    `gorm:"primaryKey" json:"id"`
	CreatedAt   int64     `gorm:"index" json:"created_at"`
	Kind        string    `gorm:"size:40" json:"kind"`
	Key         string    `gorm:"size:240" json:"key"`
	RequestID   string    `gorm:"size:100" json:"request_id"`
	Detail      LargeText `json:"detail"`
	Delivery    string    `gorm:"size:30;index" json:"delivery"`
	Tries       int       `json:"tries"`
	NextAttempt int64     `json:"next_attempt"`
	Recipients  string    `gorm:"type:text" json:"-"`
	LastError   string    `gorm:"type:text" json:"last_error"`
}

func (ConfigHead) TableName() string  { return "line_manager_heads" }
func (Version) TableName() string     { return "line_manager_versions" }
func (StateRecord) TableName() string { return "line_manager_states" }
func (Trace) TableName() string       { return "line_manager_traces" }
func (Incident) TableName() string    { return "line_manager_incidents" }

type Manager struct {
	writers       *requestWriters
	cluster       *clusterRuntime
	execution     executionControl
	modelLimits   map[admissionModel]int
	maintenanceMu sync.Mutex
	// Standalone observations share the gate and serialize by channel.
	// Policy changes, probes and maintenance take the exclusive side.
	// Acquire before mu. Warm routing readers need neither writer lock.
	healthChanges     sync.RWMutex
	channelWrites     [64]sync.Mutex
	pendingMu         sync.Mutex
	pendingHealth     map[string]*observationBatch
	mu                sync.RWMutex
	db                *gorm.DB
	snapshot          Snapshot
	router            *routekit.Router
	states            map[string]StateRecord
	engine            *healthkit.Engine
	healthEntities    map[string]HealthEntity
	probeSeedRevision int64
	workerRunning     bool
	workerMu          sync.Mutex
	workerDone        chan struct{}
	stop              chan struct{}
}

var Default *Manager
var ErrConflict = errors.New("configuration changed; reload before publishing")

func Migrate(db *gorm.DB) error {
	models := []any{&ConfigHead{}, &Version{}, &StateRecord{}, &Trace{}, &Incident{}, &AttemptRecord{}, &MaintenanceRun{}}
	models = append(models, presetModels()...)
	models = append(models, healthModels()...)
	models = append(models, notificationModels()...)
	models = append(models, exportModels()...)
	models = append(models, probeCostModels()...)
	models = append(models, &ClusterLease{}, &ClusterNode{}, &ClusterCursor{}, &ClusterAdmission{}, &ClusterIdentity{}, &CapacitySample{})
	if err := db.AutoMigrate(models...); err != nil {
		return err
	}
	// Model names are exact identifiers. MySQL's usual case-insensitive default
	// would merge model:1:abc with model:1:ABC and corrupt persisted health state.
	// PostgreSQL and SQLite already compare these text primary keys exactly.
	if db.Dialector.Name() == "mysql" {
		for _, table := range []string{"line_manager_states", "line_manager_traces", "line_manager_attempts", "line_manager_cluster_admissions"} {
			var collation string
			if err := db.Raw("SELECT TABLE_COLLATION FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?", table).Scan(&collation).Error; err != nil {
				return err
			}
			if collation != "utf8mb4_bin" {
				if err := db.Exec("ALTER TABLE " + table + " CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin").Error; err != nil {
					return err
				}
			}
		}
	}
	return nil
}
func Open(db *gorm.DB) (*Manager, error) {
	if err := Migrate(db); err != nil {
		return nil, err
	}
	var head ConfigHead
	err := db.First(&head, 1).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		payload, _ := common.Marshal(DefaultConfig())
		head = ConfigHead{ID: 1, Payload: LargeText(payload)}
		if err = db.Clauses(clause.OnConflict{DoNothing: true}).Create(&head).Error; err != nil {
			return nil, err
		}
		if err = db.First(&head, 1).Error; err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	var cfg Config
	if err = common.UnmarshalJsonStr(string(head.Payload), &cfg); err != nil {
		return nil, err
	}
	cfg.normalizeModelHealth()
	NormalizeNotificationSubscriptions(&cfg)
	if err = cfg.Validate(); err != nil {
		return nil, err
	}
	r, err := routekit.New(cfg.Routing)
	if err != nil {
		return nil, err
	}
	m := &Manager{db: db, modelLimits: physicalLimits(cfg), snapshot: Snapshot{Revision: head.Revision, Config: cfg}, router: r, states: map[string]StateRecord{}, stop: make(chan struct{})}
	if err = m.initCluster(); err != nil {
		return nil, err
	}
	if m.clustered() {
		r.SetCoordinator(m)
	}
	if err = m.InitTraceSpool(); err != nil {
		return nil, err
	}
	var states []StateRecord
	if err = db.Find(&states).Error; err != nil {
		return nil, err
	}
	for _, state := range states {
		m.states[state.Key] = state
	}
	if err = m.initHealth(); err != nil {
		return nil, err
	}
	if !m.clustered() {
		if err = m.RecoverExports(); err != nil {
			return nil, err
		}
	}
	// Single-instance startup cannot infer outcomes for interrupted requests.
	// Register uncertainty without replaying inference, billing or health samples.
	if !m.clustered() {
		if err = m.db.Model(&Trace{}).Where("status = ?", "running").Updates(map[string]any{"status": "unknown", "closed_ns": time.Now().UnixNano(), "error": "process ended before a final diagnostic record"}).Error; err != nil {
			return nil, err
		}
		if err = m.db.Model(&AttemptRecord{}).Where("phase = ?", "running").Updates(map[string]any{"phase": "unknown", "quality": "unknown", "error": "process ended before the attempt outcome was recorded"}).Error; err != nil {
			return nil, err
		}
		m.initRequestWriters()
	}
	return m, nil
}

// Relay only reads snapshot, router, modelLimits and states. Standalone
// requests must not queue behind Manager.mu during a probe, configuration
// change or manual health transaction. Management and cluster readers keep
// using the original lock. Writers publish to both under the same lock order.
func (m *Manager) relayLock() *sync.RWMutex {
	if m.writers != nil {
		return &m.writers.relayMu
	}
	return &m.mu
}

func (m *Manager) publishRoutingLocked(next Snapshot) error {
	limits := physicalLimits(next.Config)
	if w := m.writers; w != nil {
		w.relayMu.Lock()
		defer w.relayMu.Unlock()
	}
	if err := m.router.Publish(next.Config.Routing); err != nil {
		return err
	}
	m.modelLimits, m.snapshot = limits, next
	return nil
}

func (m *Manager) publishRecordsLocked(records []StateRecord) {
	if w := m.writers; w != nil {
		w.relayMu.Lock()
		defer w.relayMu.Unlock()
	}
	for _, record := range records {
		m.states[record.Key] = record
	}
}

func (m *Manager) InMaintenance() bool {
	lock := m.relayLock()
	lock.RLock()
	defer lock.RUnlock()
	return m.snapshot.Config.Maintenance
}

func (m *Manager) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return Snapshot{Revision: m.snapshot.Revision, Config: cloneConfig(m.snapshot.Config)}
}
func (m *Manager) Publish(expected int64, cfg Config, actor int, note string) (Snapshot, error) {
	return m.publish(expected, cfg, actor, note, false)
}
func (m *Manager) publish(expected int64, cfg Config, actor int, note string, quick bool, edits ...candidateEdit) (Snapshot, error) {
	if len(edits) > 0 && !quick {
		return Snapshot{}, errors.New("candidate changes require quick publish")
	}
	if quick || !m.clustered() {
		end, err := m.beginHealthChange()
		if err != nil {
			return Snapshot{}, err
		}
		defer end()
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := m.refreshClusterConfig(ctx)
		cancel()
		if err != nil {
			return Snapshot{}, err
		}
	}
	cfg.normalizeModelHealth()
	NormalizeNotificationSubscriptions(&cfg)
	if err := cfg.Validate(); err != nil {
		return Snapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if expected != m.snapshot.Revision {
		return Snapshot{}, ErrConflict
	}
	for i := range cfg.Routing.Lines {
		cfg.Routing.Lines[i].Version = expected + 1
	}
	payload, err := common.Marshal(cfg)
	if err != nil {
		return Snapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	save := func(tx *gorm.DB) error {
		result := tx.Model(&ConfigHead{}).Where("id = ? AND revision = ?", 1, expected).Updates(map[string]any{"revision": expected + 1, "payload": string(payload)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		if m == Default {
			if err := validateNewAliases(tx, m.snapshot.Config.Routing, cfg.Routing); err != nil {
				return err
			}
		}
		return tx.Create(&Version{ID: expected + 1, CreatedAt: time.Now().Unix(), ActorID: actor, Note: note, Payload: LargeText(payload)}).Error
	}
	var promoted []HealthEntity
	if quick {
		promoted = quickPromotions(m.snapshot.Config, cfg)
	}
	if len(promoted) > 0 || len(edits) > 0 {
		err = m.commitQuickLocked(cfg, promoted, actor, save, edits)
	} else {
		err = m.db.WithContext(ctx).Transaction(save)
	}
	if err != nil {
		return Snapshot{}, err
	}
	// Config was validated before committing; Publish only swaps a valid snapshot.
	if err = m.publishRoutingLocked(Snapshot{Revision: expected + 1, Config: cloneConfig(cfg)}); err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Revision: expected + 1, Config: cloneConfig(cfg)}, nil
}

func (m *Manager) SaveTrace(trace Trace) error {
	return m.saveTrace(trace, false)
}
func (m *Manager) RestoreFinalTrace(trace Trace) error {
	return m.saveTrace(trace, true)
}

func (m *Manager) diagnosticTransaction(fn func(*gorm.DB) error) error {
	if m.writers != nil {
		// Concurrent writers can invalidate a SQLite snapshot between SELECT
		// and UPDATE. Retry only confirmed rollbacks within one time budget.
		return coordinationTransaction(context.Background(), m.db, fn)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return m.db.WithContext(ctx).Transaction(fn)
}

func (m *Manager) saveTrace(trace Trace, recovered bool) error {
	if len(trace.Attempts) > 0 {
		trace.AttemptsCount = len(trace.Attempts)
		trace.FailuresCount = 0
		for _, a := range trace.Attempts {
			if a.Phase == "not_dispatched" {
				trace.AttemptsCount--
				continue
			}
			if !a.Success && a.Phase != "running" && a.Phase != "unknown" {
				trace.FailuresCount++
			}
		}
	}
	payload, err := common.Marshal(trace.Attempts)
	if err != nil {
		return err
	}
	trace.Payload = LargeText(payload)
	trace.AttemptsIndexed = true
	if trace.Status == "" {
		trace.Status = "failed"
		if trace.Success {
			trace.Status = "success"
		}
	}
	initial := trace
	return m.diagnosticTransaction(func(tx *gorm.DB) error {
		trace := initial
		var existing Trace
		found := tx.Where("id = ?", trace.ID).Limit(1).Find(&existing)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected != 0 {
			// A standalone snapshot can arrive without a prior INSERT. Never
			// overwrite another registration with the same diagnostic ID.
			if existing.RegisteredNS != 0 && trace.RegisteredNS != 0 && trace.RegisteredNS != existing.RegisteredNS {
				return fmt.Errorf("%w: conflicting registration", ErrDiagnosticConflict)
			}
			trace.StartConcurrency = existing.StartConcurrency
			trace.RegisteredNS = existing.RegisteredNS
			closed := trace.ClosedNS
			trace.ClosedNS = existing.ClosedNS
			if existing.Status == "running" && trace.Status != "running" {
				trace.ClosedNS = closed
				if trace.ClosedNS == 0 {
					trace.ClosedNS = time.Now().UnixNano()
				}
			}
			interrupted := existing.Error == "process ended before a final diagnostic record" || existing.Error == lostDiagnostic && initial.RegisteredNS != 0
			canRecover := recovered && existing.Status == "unknown" && interrupted && existing.UserID == trace.UserID && existing.TokenID == trace.TokenID && existing.Revision == trace.Revision && existing.Alias == trace.Alias && existing.LineID == trace.LineID
			if canRecover && closed != 0 {
				trace.ClosedNS = closed
			}
			if existing.Status != "running" && !canRecover {
				left, right := existing, trace
				left.Attempts = nil
				right.Attempts = nil
				leftJSON, _ := common.Marshal(left)
				rightJSON, _ := common.Marshal(right)
				if string(leftJSON) != string(rightJSON) || existing.Payload != trace.Payload {
					return fmt.Errorf("%w: conflicting final trace already exists", ErrDiagnosticConflict)
				}
				return nil
			}
			result := tx.Model(&Trace{}).Where("id = ? AND status = ?", trace.ID, existing.Status).Select("*").Updates(&trace)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return errors.New("trace finalization changed concurrently")
			}
		} else {
			if err := tx.Create(&trace).Error; err != nil {
				return err
			}
		}
		if trace.DetailsExpired && len(trace.Attempts) == 0 {
			// A compact terminal summary supersedes any running snapshot.
			return tx.Model(&AttemptRecord{}).Where("trace_id = ? AND phase = ?", trace.ID, "running").
				Updates(map[string]any{"phase": "unknown", "quality": "unknown"}).Error
		}
		return saveAttempts(tx, trace)
	})
}

func saveAttempts(tx *gorm.DB, trace Trace) error {
	for i, attempt := range trace.Attempts {
		attempt.Number = i + 1
		row := AttemptRecord{ID: fmt.Sprintf("%s:%d", trace.ID, attempt.Number), TraceID: trace.ID, CreatedAt: trace.CreatedAt, Attempt: attempt}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		// A reserved attempt can advance to its observed result. Already final
		// attempts stay immutable; request-level finalization checks identity.
		if attempt.Phase != "running" {
			if err := tx.Model(&AttemptRecord{}).Where("id = ? AND phase IN ?", row.ID, []string{"running", "unknown"}).Select("*").Updates(&row).Error; err != nil {
				return err
			}
		}
	}
	return nil
}
