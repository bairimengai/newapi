package linemanager

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Disabled by default on upgrades; administrators preview the affected range
// before enabling expiry. Native bills, versions and health state are excluded.
type DiagnosticsConfig struct {
	Enabled          bool `json:"enabled"`
	DetailDays       int  `json:"detail_days"`
	SummaryDays      int  `json:"summary_days"`
	BatchSize        int  `json:"batch_size"`
	ProbeDays        int  `json:"probe_days"`
	NotificationDays int  `json:"notification_days"`
	HealthWindowDays int  `json:"health_window_days"`
	MaintenanceDays  int  `json:"maintenance_days"`
}

func DefaultDiagnostics() DiagnosticsConfig {
	return DiagnosticsConfig{DetailDays: 30, SummaryDays: 90, BatchSize: 500}
}
func (d DiagnosticsConfig) effective() DiagnosticsConfig {
	if d.DetailDays == 0 {
		d.DetailDays = 30
	}
	if d.SummaryDays == 0 {
		d.SummaryDays = 90
	}
	if d.BatchSize == 0 {
		d.BatchSize = 500
	}
	return d
}
func (d DiagnosticsConfig) Validate() error {
	for _, days := range []int{d.ProbeDays, d.NotificationDays, d.HealthWindowDays, d.MaintenanceDays} {
		if days < 0 || days > 3650 {
			return errors.New("archive retention must be zero (retain) or up to 3650 days")
		}
	}
	d = d.effective()
	if d.DetailDays < 1 || d.DetailDays > 3650 || d.SummaryDays < d.DetailDays || d.SummaryDays > 3650 || d.BatchSize < 1 || d.BatchSize > 2000 {
		return errors.New("invalid diagnostic retention or batch size")
	}
	return nil
}

type MaintenanceRun struct {
	ID        uint64 `gorm:"primaryKey" json:"id"`
	CreatedAt int64  `gorm:"index" json:"created_at"`
	Kind      string `gorm:"size:24" json:"kind"`
	Processed int    `json:"processed"`
	Error     string `gorm:"type:text" json:"error"`
}

func (MaintenanceRun) TableName() string { return "line_manager_maintenance" }

func (m *Manager) StartTrace(trace Trace) error {
	return m.StartTraceContext(context.Background(), trace)
}
func (m *Manager) StartTraceContext(parent context.Context, trace Trace) error {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	trace.RegisteredNS = time.Now().UnixNano()
	trace.Status = "running"
	trace.Payload = "[]"
	// Sample registered requests in the shared trace store, including this
	// transaction's insert. Retries update the same row.
	return m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&trace).Error; err != nil {
			return err
		}
		var running int64
		if err := tx.Model(&Trace{}).Where("status = ?", "running").Count(&running).Error; err != nil {
			return err
		}
		return tx.Model(&trace).UpdateColumn("start_concurrency", running).Error
	})
}

// Backfill is restartable and bounded. Preserve old JSON until retention;
// unknown fields stay empty rather than inferred from present-day channels.
func (m *Manager) BackfillAttempts(limit int) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db := m.db.WithContext(ctx)
	var rows []Trace
	if err := db.Where("(attempts_indexed = ? OR attempts_indexed IS NULL) AND (status IS NULL OR status <> ?)", false, "running").Order("created_at, id").Limit(min(2000, max(1, limit))).Find(&rows).Error; err != nil {
		return 0, err
	}
	count := 0
	for _, trace := range rows {
		if trace.Payload != "" {
			if err := common.UnmarshalJsonStr(string(trace.Payload), &trace.Attempts); err != nil {
				return count, err
			}
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := m.controllerFence(tx); err != nil {
				return err
			}
			if err := saveAttempts(tx, trace); err != nil {
				return err
			}
			updates := map[string]any{"attempts_indexed": true}
			if trace.Status == "" {
				status := "failed"
				if trace.Success {
					status = "success"
				}
				updates["status"] = status
			}
			return tx.Model(&Trace{}).Where("id = ?", trace.ID).Updates(updates).Error
		})
		if err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

type RetentionPreview struct {
	ProbeTasks        int64 `json:"probe_tasks"`
	NotificationCases int64 `json:"notification_cases"`
	HealthWindows     int64 `json:"health_windows"`
	MaintenanceRuns   int64 `json:"maintenance_runs"`
	DetailBefore      int64 `json:"detail_before"`
	SummaryBefore     int64 `json:"summary_before"`
	Details           int64 `json:"details"`
	Summaries         int64 `json:"summaries"`
}

func (m *Manager) RetentionPreview(d DiagnosticsConfig, now time.Time) (RetentionPreview, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.Validate(); err != nil {
		return RetentionPreview{}, err
	}
	d = d.effective()
	p := RetentionPreview{DetailBefore: now.Add(-time.Duration(d.DetailDays) * 24 * time.Hour).Unix(), SummaryBefore: now.Add(-time.Duration(d.SummaryDays) * 24 * time.Hour).Unix()}
	q := m.db.WithContext(ctx).Model(&Trace{}).Where("status <> ?", "running")
	if err := q.Session(&gorm.Session{}).Where("created_at < ? AND (details_expired = ? OR details_expired IS NULL)", p.DetailBefore, false).Count(&p.Details).Error; err != nil {
		return p, err
	}
	if err := q.Where("created_at < ?", p.SummaryBefore).Count(&p.Summaries).Error; err != nil {
		return p, err
	}
	for _, item := range []struct {
		kind  string
		days  int
		count *int64
	}{{"probes", d.ProbeDays, &p.ProbeTasks}, {"notifications", d.NotificationDays, &p.NotificationCases}, {"windows", d.HealthWindowDays, &p.HealthWindows}, {"maintenance", d.MaintenanceDays, &p.MaintenanceRuns}} {
		if item.days > 0 {
			if err := archiveQuery(m.db.WithContext(ctx), item.kind, now.Add(-time.Duration(item.days)*24*time.Hour).Unix()).Count(item.count).Error; err != nil {
				return p, err
			}
		}
	}
	return p, nil
}

func (m *Manager) CleanDiagnostics(d DiagnosticsConfig, now time.Time) (int, error) {
	m.maintenanceMu.Lock()
	defer m.maintenanceMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db := m.db.WithContext(ctx)
	active, err := HasActiveExports(db)
	if err != nil {
		return 0, err
	}
	if active {
		return 0, nil
	}
	if err := d.Validate(); err != nil {
		return 0, err
	}
	if !d.Enabled {
		return 0, nil
	}
	d = d.effective()
	p, err := m.RetentionPreview(d, now)
	if err != nil {
		return 0, err
	}
	var rows []Trace
	if err = db.Select("id", "created_at").Where("status <> ? AND created_at < ? AND ((details_expired = ? OR details_expired IS NULL) OR created_at < ?)", "running", p.DetailBefore, false, p.SummaryBefore).Order("created_at, id").Limit(d.BatchSize).Find(&rows).Error; err != nil {
		return 0, err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := m.controllerFence(tx); err != nil {
			return err
		}
		for _, row := range rows {
			if err := tx.Where("trace_id = ?", row.ID).Delete(&AttemptRecord{}).Error; err != nil {
				return err
			}
			if row.CreatedAt < p.SummaryBefore {
				if err := tx.Where("id = ?", row.ID).Delete(&Trace{}).Error; err != nil {
					return err
				}
			} else {
				if err := tx.Model(&Trace{}).Where("id = ?", row.ID).Updates(map[string]any{"payload": "[]", "details_expired": true, "attempts_indexed": true, "error": ""}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	archived, err := m.cleanArchives(db, d, now)
	return len(rows) + archived, err
}

func (m *Manager) RunDiagnosticMaintenance() {
	d := m.Snapshot().Config.Diagnostics.effective()
	n, err := m.BackfillAttempts(d.BatchSize)
	kind := "backfill"
	if err == nil && n == 0 && d.Enabled {
		kind = "retention"
		n, err = m.CleanDiagnostics(d, time.Now())
	}
	if n == 0 && err == nil {
		return
	}
	run := MaintenanceRun{CreatedAt: time.Now().Unix(), Kind: kind, Processed: n}
	if err != nil {
		run.Error = "diagnostic maintenance failed; inspect server logs"
		common.SysError("line diagnostics maintenance: " + err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e := m.db.WithContext(ctx).Create(&run).Error; e != nil {
		common.SysError("line maintenance audit write failed: " + e.Error())
	}
}

func RegisterDiagnostics(group *gin.RouterGroup) {
	group.GET("/diagnostics", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		db := Default.db.WithContext(ctx)
		// Disk compensation is still observable during a database outage.
		degraded := func() {
			ok(c, gin.H{"database_available": false, "pending_backfill": nil, "retention": nil, "runs": []MaintenanceRun{}, "spool": Default.SpoolStatus(), "execution": Default.ExecutionStatus()})
		}
		var pending int64
		if err := db.Model(&Trace{}).Where("attempts_indexed = ? OR attempts_indexed IS NULL", false).Count(&pending).Error; err != nil {
			degraded()
			return
		}
		var runs []MaintenanceRun
		if err := db.Order("id DESC").Limit(100).Find(&runs).Error; err != nil {
			degraded()
			return
		}
		preview, err := Default.RetentionPreview(Default.Snapshot().Config.Diagnostics, time.Now())
		if err != nil {
			degraded()
			return
		}
		ok(c, gin.H{"database_available": true, "pending_backfill": pending, "retention": preview, "runs": runs, "spool": Default.SpoolStatus(), "execution": Default.ExecutionStatus()})
	})
	group.POST("/diagnostics/preview", func(c *gin.Context) {
		var d DiagnosticsConfig
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &d); err != nil {
			fail(c, err)
			return
		}
		p, err := Default.RetentionPreview(d, time.Now())
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, p)
	})
}
