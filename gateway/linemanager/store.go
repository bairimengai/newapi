package linemanager

import (
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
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
	Key         string    `gorm:"primaryKey;size:240" json:"key"`
	ChannelID   int       `gorm:"index" json:"channel_id"`
	Model       string    `gorm:"size:200" json:"model"`
	Status      string    `gorm:"size:30" json:"status"`
	Epoch       uint64    `json:"epoch"`
	Samples     int       `json:"samples"`
	Failures    int       `json:"failures"`
	SuccessRate float64   `json:"success_rate"`
	UpdatedAt   int64     `json:"updated_at"`
	Reason      string    `gorm:"type:text" json:"reason"`
	ForceUntil  int64     `json:"force_until"`
	Payload     LargeText `json:"-"`
	NextProbe   int64     `json:"next_probe"`
}
type Trace struct {
	ID              string    `gorm:"primaryKey;size:100" json:"id"`
	CreatedAt       int64     `gorm:"index" json:"created_at"`
	UserID          int       `gorm:"index" json:"user_id"`
	TokenID         int       `gorm:"index" json:"token_id"`
	Alias           string    `gorm:"index;size:200" json:"alias"`
	LineID          string    `gorm:"index;size:120" json:"line_id"`
	Revision        int64     `json:"revision"`
	Success         bool      `gorm:"index" json:"success"`
	AttemptsCount   int       `json:"attempts_count"`
	FailuresCount   int       `json:"failures_count"`
	FirstPacketMS   *int64    `json:"first_packet_ms"`
	FirstTextMS     *int64    `json:"first_text_ms"`
	CompleteMS      int64     `json:"complete_ms"`
	InputTokens     int64     `json:"input_tokens"`
	OutputTokens    int64     `json:"output_tokens"`
	UsageSource     string    `gorm:"size:30" json:"usage_source"`
	ResponseWritten bool      `json:"response_written"`
	Error           string    `gorm:"type:text" json:"error"`
	Payload         LargeText `json:"-"`
	Attempts        []Attempt `gorm:"-" json:"attempts,omitempty"`
}
type Attempt struct {
	StartedMS       int64  `json:"started_ms"`
	Number          int    `json:"number"`
	ChannelID       int    `json:"channel_id"`
	Model           string `json:"model"`
	LineID          string `json:"line_id"`
	Success         bool   `json:"success"`
	Status          int    `json:"status"`
	Error           string `json:"error"`
	ErrorCode       string `json:"error_code"`
	ElapsedMS       int64  `json:"elapsed_ms"`
	FirstPacketMS   *int64 `json:"first_packet_ms"`
	FirstTextMS     *int64 `json:"first_text_ms"`
	InputTokens     int64  `json:"input_tokens"`
	OutputTokens    int64  `json:"output_tokens"`
	UsageSource     string `json:"usage_source"`
	ResponseWritten bool   `json:"response_written"`
	Quality         string `json:"quality"`
	QualityReason   string `json:"quality_reason"`
}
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
	mu            sync.RWMutex
	db            *gorm.DB
	snapshot      Snapshot
	router        *routekit.Router
	states        map[string]StateRecord
	engine        *healthkit.Engine
	workerRunning bool
	stop          chan struct{}
}

var Default *Manager
var ErrConflict = errors.New("configuration changed; reload before publishing")

func Migrate(db *gorm.DB) error {
	if err := db.AutoMigrate(&ConfigHead{}, &Version{}, &StateRecord{}, &Trace{}, &Incident{}); err != nil {
		return err
	}
	// Model names are exact identifiers. MySQL's usual case-insensitive default
	// would merge model:1:abc with model:1:ABC and corrupt persisted health state.
	// PostgreSQL and SQLite already compare these text primary keys exactly.
	if db.Dialector.Name() == "mysql" {
		var collation string
		if err := db.Raw("SELECT TABLE_COLLATION FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?", (StateRecord{}).TableName()).Scan(&collation).Error; err != nil {
			return err
		}
		if collation != "utf8mb4_bin" {
			return db.Exec("ALTER TABLE line_manager_states CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin").Error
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
		if err = db.Create(&head).Error; err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	var cfg Config
	if err = common.UnmarshalJsonStr(string(head.Payload), &cfg); err != nil {
		return nil, err
	}
	if err = cfg.Validate(); err != nil {
		return nil, err
	}
	r, err := routekit.New(cfg.Routing)
	if err != nil {
		return nil, err
	}
	m := &Manager{db: db, snapshot: Snapshot{Revision: head.Revision, Config: cfg}, router: r, states: map[string]StateRecord{}, stop: make(chan struct{})}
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
	return m, nil
}
func (m *Manager) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return Snapshot{Revision: m.snapshot.Revision, Config: cloneConfig(m.snapshot.Config)}
}
func (m *Manager) Publish(expected int64, cfg Config, actor int, note string) (Snapshot, error) {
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
	err = m.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&ConfigHead{}).Where("id = ? AND revision = ?", 1, expected).Updates(map[string]any{"revision": expected + 1, "payload": string(payload)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		return tx.Create(&Version{ID: expected + 1, CreatedAt: time.Now().Unix(), ActorID: actor, Note: note, Payload: LargeText(payload)}).Error
	})
	if err != nil {
		return Snapshot{}, err
	}
	// Config was validated before committing; Publish only swaps a valid snapshot.
	if err = m.router.Publish(cfg.Routing); err != nil {
		return Snapshot{}, err
	}
	m.snapshot = Snapshot{Revision: expected + 1, Config: cloneConfig(cfg)}
	return Snapshot{Revision: expected + 1, Config: cloneConfig(cfg)}, nil
}

func (m *Manager) SaveTrace(trace Trace) error {
	payload, err := common.Marshal(trace.Attempts)
	if err != nil {
		return err
	}
	trace.Payload = LargeText(payload)
	return m.db.Create(&trace).Error
}
