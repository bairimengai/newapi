package linemanager

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const maximumExportBytes = 32 << 20

type ExportJob struct {
	ID           uint64    `gorm:"primaryKey" json:"id"`
	ActorID      int       `gorm:"index" json:"actor_id"`
	RequestKey   string    `gorm:"size:64;uniqueIndex" json:"-"`
	CreatedAt    int64     `json:"created_at"`
	CutoffAt     int64     `json:"cutoff_at"`
	SnapshotAt   int64     `json:"snapshot_at"`
	CompletedAt  int64     `json:"completed_at"`
	ExpiresAt    int64     `gorm:"index" json:"expires_at"`
	Status       string    `gorm:"size:30;index" json:"status"`
	LeaseUntil   int64     `gorm:"index;default:0" json:"lease_until"`
	RunAttempts  int       `gorm:"default:0" json:"run_attempts"`
	MaxRows      int       `json:"max_rows"`
	TotalRows    int64     `json:"total_rows"`
	ExportedRows int64     `json:"exported_rows"`
	Bytes        int64     `json:"bytes"`
	Error        string    `gorm:"type:text" json:"error"`
	Filters      LargeText `json:"filters"`
	CSV          LargeText `json:"-"`
}

func (ExportJob) TableName() string { return "line_manager_export_jobs" }
func exportModels() []any           { return []any{&ExportJob{}} }

func HasActiveExports(db *gorm.DB) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var count int64
	err := db.WithContext(ctx).Model(&ExportJob{}).Where("status IN ?", []string{"queued", "running"}).Count(&count).Error
	return count > 0, err
}

func (m *Manager) CreateExportJob(actorID int, requestID string, filters map[string]string, maxRows int) (ExportJob, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := m.db.WithContext(ctx)
	var item ExportJob
	if actorID < 1 || requestID == "" || len(requestID) > 100 {
		return item, errors.New("invalid export actor or request ID")
	}
	if maxRows == 0 {
		maxRows = 100000
	}
	if maxRows < 1 || maxRows > 100000 {
		return item, errors.New("export row limit must be between 1 and 100000")
	}
	allowed := []string{"anomalies", "alias", "line_id", "actual_line_id", "group_name", "status", "request_id", "success", "user_id", "token_id", "revision", "channel_id", "start_time", "end_time", "min_first_text_ms", "min_complete_ms", "error_code", "model", "returned_model", "upstream_request_id", "error_keyword"}
	values := url.Values{}
	for key, value := range filters {
		if !slices.Contains(allowed, key) || len(value) > 500 {
			return item, errors.New("invalid export filter")
		}
		if value != "" {
			values.Set(key, value)
		}
	}
	queryContext := &gin.Context{Request: &http.Request{URL: &url.URL{RawQuery: values.Encode()}}}
	if _, err := traceQuery(queryContext, db); err != nil {
		return item, err
	}
	m.maintenanceMu.Lock()
	defer m.maintenanceMu.Unlock()
	coverage, err := traceFilterCoverage(queryContext, db)
	if err != nil {
		return item, err
	}
	if coverage.AttemptFilterIncomplete {
		return item, fmt.Errorf("export filter overlaps %d traces with expired attempt details; narrow the time window", coverage.ExpiredDetails)
	}
	key := notificationHash(fmt.Sprintf("export:%d:%s", actorID, requestID))
	err = db.Transaction(func(tx *gorm.DB) error {
		err := tx.Omit("CSV").First(&item, "request_key = ?", key).Error
		if err == nil {
			if item.Filters != LargeText(values.Encode()) || item.MaxRows != maxRows {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		now := time.Now().Unix()
		var own, active, retained int64
		if err = tx.Model(&ExportJob{}).Where("actor_id = ? AND status IN ?", actorID, []string{"queued", "running"}).Count(&own).Error; err != nil {
			return err
		}
		if err = tx.Model(&ExportJob{}).Where("status IN ?", []string{"queued", "running"}).Count(&active).Error; err != nil {
			return err
		}
		if err = tx.Model(&ExportJob{}).Where("expires_at > ?", now).Count(&retained).Error; err != nil {
			return err
		}
		if own > 0 || active >= 3 || retained >= 20 {
			return errors.New("export capacity is busy; finish queued jobs or wait for result expiry")
		}
		item = ExportJob{ActorID: actorID, RequestKey: key, CreatedAt: now, CutoffAt: now - 1, ExpiresAt: now + 86400, Status: "queued", MaxRows: maxRows, Filters: LargeText(values.Encode())}
		return tx.Create(&item).Error
	})
	return item, err
}

// Interrupted exports have no downloadable partial result. Startup records
// their failure explicitly; only never-started queued jobs may subsequently run.
func (m *Manager) RecoverExports() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return m.fencedMutation(ctx, func(tx *gorm.DB) error {
		return tx.Model(&ExportJob{}).Where("status = ?", "running").Updates(map[string]any{"status": "failed", "lease_until": 0, "error": "process ended before export completed; create a new job", "csv": "", "completed_at": time.Now().Unix()}).Error
	})
}

// Unknown usage is not a measured zero. Both CSV endpoints share this rule.
func TokenCSV(value int64, source string) string {
	if source != "upstream" && source != "estimated" {
		return ""
	}
	return strconv.FormatInt(value, 10)
}
func UsageCSVSource(source string) string {
	if source == "upstream" || source == "estimated" {
		return source
	}
	return "unknown"
}

type boundedCSVBuffer struct {
	bytes.Buffer
	maximum int
}

func (b *boundedCSVBuffer) Write(data []byte) (int, error) {
	if b.Len()+len(data) > b.maximum {
		return 0, errors.New("export exceeds 32 MiB; narrow the filter window")
	}
	return b.Buffer.Write(data)
}

func (m *Manager) buildExport(ctx context.Context, item *ExportJob) (string, error) {
	buffer := &boundedCSVBuffer{maximum: maximumExportBytes}
	_, _ = buffer.Write([]byte("\uFEFF"))
	writer := csv.NewWriter(buffer)
	err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		queryContext := &gin.Context{Request: &http.Request{URL: &url.URL{RawQuery: string(item.Filters)}}}
		coverage, err := traceFilterCoverage(queryContext, tx)
		if err != nil {
			return err
		}
		if coverage.AttemptFilterIncomplete {
			return fmt.Errorf("export filter overlaps %d traces with expired attempt details; no partial result is available", coverage.ExpiredDetails)
		}
		query, err := traceQuery(queryContext, tx)
		if err != nil {
			return err
		}
		query = query.Where("created_at <= ?", item.CutoffAt)
		if err = query.Session(&gorm.Session{}).Count(&item.TotalRows).Error; err != nil {
			return err
		}
		if item.TotalRows > int64(item.MaxRows) {
			return fmt.Errorf("export matched %d rows, exceeding limit %d; narrow the filter window", item.TotalRows, item.MaxRows)
		}
		if err = writer.Write([]string{"request_id", "created_at", "user_id", "token_id", "alias", "line_id", "actual_line_id", "revision", "status", "success", "attempts", "failures", "first_packet_ms", "first_text_ms", "complete_ms", "input_tokens", "output_tokens", "usage_source", "details_expired", "error"}); err != nil {
			return err
		}
		lastCreated, lastID := int64(0), ""
		for item.ExportedRows < item.TotalRows {
			if err = ctx.Err(); err != nil {
				return err
			}
			page := query.Session(&gorm.Session{}).Omit("Payload").Order("created_at ASC, id ASC").Limit(500)
			if item.ExportedRows > 0 {
				page = page.Where("created_at > ? OR (created_at = ? AND id > ?)", lastCreated, lastCreated, lastID)
			}
			var rows []Trace
			if err = page.Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) == 0 {
				return errors.New("export snapshot row count changed; no partial result is available")
			}
			for _, trace := range rows {
				packet, text := "", ""
				if trace.FirstPacketMS != nil {
					packet = strconv.FormatInt(*trace.FirstPacketMS, 10)
				}
				if trace.FirstTextMS != nil {
					text = strconv.FormatInt(*trace.FirstTextMS, 10)
				}
				if err = writer.Write([]string{csvCell(trace.ID), time.Unix(trace.CreatedAt, 0).UTC().Format(time.RFC3339), strconv.Itoa(trace.UserID), strconv.Itoa(trace.TokenID), csvCell(trace.Alias), csvCell(trace.LineID), csvCell(trace.ActualLineID), strconv.FormatInt(trace.Revision, 10), csvCell(trace.Status), strconv.FormatBool(trace.Success), strconv.Itoa(trace.AttemptsCount), strconv.Itoa(trace.FailuresCount), packet, text, strconv.FormatInt(trace.CompleteMS, 10), TokenCSV(trace.InputTokens, trace.UsageSource), TokenCSV(trace.OutputTokens, trace.UsageSource), UsageCSVSource(trace.UsageSource), strconv.FormatBool(trace.DetailsExpired), csvCell(safeIncidentText(trace.Error))}); err != nil {
					return err
				}
				item.ExportedRows++
				if item.ExportedRows > item.TotalRows || item.ExportedRows > int64(item.MaxRows) {
					return errors.New("export snapshot exceeded the counted row limit")
				}
				lastCreated, lastID = trace.CreatedAt, trace.ID
			}
		}
		writer.Flush()
		return writer.Error()
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return "", err
	}
	return buffer.String(), nil
}

func (m *Manager) RunOneExport() error {
	now := time.Now().Unix()
	claimCtx, claimCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer claimCancel()
	var item ExportJob
	claimed := false
	err := m.fencedMutation(claimCtx, func(db *gorm.DB) error {
		if err := db.Model(&ExportJob{}).Where("expires_at <= ? AND status <> ?", now, "expired").Updates(map[string]any{"status": "expired", "lease_until": 0, "csv": "", "error": "export result expired"}).Error; err != nil {
			return err
		}
		// If both the result write and its failure marker were unavailable, the
		// persisted lease releases the job on a later worker tick. Retries only run
		// the frozen read-only export and are bounded, never inference requests.
		for _, exhausted := range []bool{true, false} {
			query := db.Model(&ExportJob{}).Where("status = ? AND lease_until <= ?", "running", now)
			updates := map[string]any{"lease_until": 0, "csv": "", "bytes": 0, "exported_rows": 0}
			if exhausted {
				query = query.Where("run_attempts >= ?", 3)
				updates["status"], updates["error"], updates["completed_at"] = "failed", "export result persistence lease expired after three attempts; create a new job", now
			} else {
				query = query.Where("run_attempts < ?", 3)
				updates["status"], updates["error"] = "queued", "previous export lease expired; retrying the frozen filters"
			}
			if err := query.Updates(updates).Error; err != nil {
				return err
			}
		}
		if err := db.Omit("CSV").Where("status = ?", "queued").Order("id ASC").First(&item).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		claim := db.Model(&ExportJob{}).Where("id = ? AND status = ? AND run_attempts = ?", item.ID, "queued", item.RunAttempts).Updates(map[string]any{"status": "running", "snapshot_at": now, "lease_until": now + 90, "run_attempts": item.RunAttempts + 1})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected != 1 {
			return nil
		}
		claimed = true
		return nil
	})
	if err != nil {
		return err
	}
	if !claimed {
		return nil
	}
	item.SnapshotAt = now
	item.RunAttempts++
	item.TotalRows, item.ExportedRows = 0, 0
	claimCancel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	content, buildErr := m.buildExport(ctx, &item)
	updates := map[string]any{"status": "completed", "lease_until": 0, "completed_at": time.Now().Unix(), "total_rows": item.TotalRows, "exported_rows": item.ExportedRows, "bytes": len(content), "csv": content, "error": ""}
	if buildErr != nil {
		updates["status"] = "failed"
		updates["exported_rows"] = 0
		updates["csv"] = ""
		updates["bytes"] = 0
		updates["error"] = safeIncidentText(buildErr.Error())
	}
	persistCtx, persistCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer persistCancel()
	if err := m.fencedMutation(persistCtx, func(tx *gorm.DB) error {
		return tx.Model(&ExportJob{}).Where("id = ? AND status = ? AND run_attempts = ?", item.ID, "running", item.RunAttempts).Updates(updates).Error
	}); err != nil {
		// For example, a database packet cap may be lower than our CSV cap.
		// Keep failure explicit rather than leaving a result-less job completed.
		persistCancel()
		failureCtx, failureCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer failureCancel()
		_ = m.fencedMutation(failureCtx, func(tx *gorm.DB) error {
			return tx.Model(&ExportJob{}).Where("id = ? AND status = ? AND run_attempts = ?", item.ID, "running", item.RunAttempts).Updates(map[string]any{"status": "failed", "lease_until": 0, "completed_at": time.Now().Unix(), "error": "export result could not be persisted; no download is available", "csv": "", "bytes": 0}).Error
		})
		return err
	}
	return nil
}

func (m *Manager) ExportDownload(id uint64, actorID int, now time.Time) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var item ExportJob
	if err := m.db.WithContext(ctx).Where("id = ? AND actor_id = ?", id, actorID).First(&item).Error; err != nil {
		return "", err
	}
	if item.ExpiresAt <= now.Unix() {
		return "", errors.New("export result expired")
	}
	if item.Status != "completed" {
		return "", errors.New("export is not complete")
	}
	return string(item.CSV), nil
}

func RegisterExports(group *gin.RouterGroup) {
	group.POST("/exports", func(c *gin.Context) {
		var input struct {
			RequestID string            `json:"request_id"`
			Filters   map[string]string `json:"filters"`
			MaxRows   int               `json:"max_rows"`
		}
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 16384), &input); err != nil {
			fail(c, err)
			return
		}
		item, err := Default.CreateExportJob(c.GetInt("id"), input.RequestID, input.Filters, input.MaxRows)
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, item)
	})
	group.GET("/exports", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		page, size := pagination(c)
		query := Default.db.WithContext(ctx).Model(&ExportJob{}).Where("actor_id = ?", c.GetInt("id"))
		var total int64
		if err := query.Count(&total).Error; err != nil {
			fail(c, err)
			return
		}
		var items []ExportJob
		if err := query.Omit("CSV").Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&items).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"items": items, "total": total})
	})
	group.GET("/exports/:id/download", func(c *gin.Context) {
		id, err := strconv.ParseUint(c.Param("id"), 10, 64)
		if err != nil || id == 0 {
			fail(c, errors.New("invalid export ID"))
			return
		}
		content, err := Default.ExportDownload(id, c.GetInt("id"), time.Now())
		if err != nil {
			fail(c, err)
			return
		}
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="line-traces-%d.csv"`, id))
		c.Data(http.StatusOK, "text/csv; charset=utf-8", []byte(content))
	})
}
