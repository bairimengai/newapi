package linemanager

import (
	"context"
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CapacitySample is one bounded, hourly sample of the primary database only.
// DiagnosticBytes is a logical estimate, never an allocated table size.
type CapacitySample struct {
	Hour            int64  `gorm:"primaryKey;autoIncrement:false" json:"hour"`
	ObservedAt      int64  `json:"observed_at"`
	DatabaseBytes   *int64 `json:"database_bytes"`
	DiagnosticBytes int64  `json:"diagnostic_bytes"`
	Records         int64  `json:"records"`
}

func (CapacitySample) TableName() string { return "line_manager_capacity_samples" }

type StorageCapacity struct {
	ObservedAt                     int64    `json:"observed_at"`
	DatabaseEngine                 string   `json:"database_engine"`
	DatabaseBytes                  *int64   `json:"database_bytes"`
	DatabaseSizeSource             string   `json:"database_size_source"`
	DatabaseSizeAvailable          bool     `json:"database_size_available"`
	DiagnosticEstimatedBytes       int64    `json:"diagnostic_estimated_bytes"`
	TraceRecords                   int64    `json:"trace_records"`
	AttemptRecords                 int64    `json:"attempt_records"`
	SampleRecords                  int      `json:"sample_records"`
	EstimateMethod                 string   `json:"estimate_method"`
	HistoryHours                   int64    `json:"history_hours"`
	NetGrowthBytesPerDay           *float64 `json:"net_growth_bytes_per_day"`
	ProjectedDiagnosticBytes30Days *int64   `json:"projected_diagnostic_bytes_30_days"`
}

func (m *Manager) StorageCapacity(ctx context.Context, now time.Time) (StorageCapacity, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	db := m.db.WithContext(ctx)
	result := StorageCapacity{ObservedAt: now.Unix(), DatabaseEngine: db.Dialector.Name(), EstimateMethod: "latest_200_per_kind_large_fields_byte_length_plus_fixed_row_allowance_excludes_indexes"}
	// Identifiers are fixed; no DSN, credentials, database names or paths escape.
	var size int64
	var sizeErr error
	switch db.Dialector.Name() {
	case "sqlite":
		var pages, pageSize int64
		sizeErr = db.Raw("PRAGMA page_count").Scan(&pages).Error
		if sizeErr == nil {
			sizeErr = db.Raw("PRAGMA page_size").Scan(&pageSize).Error
		}
		size = pages * pageSize
		result.DatabaseSizeSource = "sqlite_allocated_pages_excludes_wal"
	case "mysql":
		sizeErr = db.Raw("SELECT COALESCE(SUM(data_length + index_length), 0) FROM information_schema.tables WHERE table_schema = DATABASE()").Scan(&size).Error
		result.DatabaseSizeSource = "mysql_allocated_table_statistics"
	case "postgres":
		sizeErr = db.Raw("SELECT pg_database_size(current_database())").Scan(&size).Error
		result.DatabaseSizeSource = "postgres_database_size"
	default:
		sizeErr = errors.New("unsupported capacity engine")
	}
	if sizeErr == nil {
		result.DatabaseBytes = &size
		result.DatabaseSizeAvailable = true
	}
	if err := db.Model(&Trace{}).Count(&result.TraceRecords).Error; err != nil {
		return result, err
	}
	if err := db.Model(&AttemptRecord{}).Count(&result.AttemptRecords).Error; err != nil {
		return result, err
	}
	// Ask SQL for byte lengths, never fetch arbitrarily large diagnostic payloads
	// into the gateway heap. Fixed-size fields receive an explicit approximation.
	for _, item := range []struct {
		model  any
		count  int64
		fields []string
	}{
		{&Trace{}, result.TraceRecords, []string{"payload", "error", "alias", "line_id", "group_name"}},
		{&AttemptRecord{}, result.AttemptRecords, []string{"error", "model", "returned_model", "channel_name", "upstream_request_id", "quality_reason"}},
	} {
		query := "512"
		for _, field := range item.fields {
			column := "\"" + field + "\""
			if db.Dialector.Name() == "mysql" {
				column = "`" + field + "`"
			}
			expression := "LENGTH(CAST(" + column + " AS BLOB))"
			if db.Dialector.Name() == "mysql" || db.Dialector.Name() == "postgres" {
				expression = "OCTET_LENGTH(" + column + ")"
			}
			query += " + COALESCE(" + expression + ", 0)"
		}
		var samples []struct{ Bytes int64 }
		if err := db.Model(item.model).Select(query + " AS bytes").Order("created_at DESC, id DESC").Limit(200).Scan(&samples).Error; err != nil {
			return result, err
		}
		var sampleBytes int64
		for _, sample := range samples {
			sampleBytes += sample.Bytes
		}
		result.SampleRecords += len(samples)
		result.DiagnosticEstimatedBytes += estimateDiagnosticBytes(item.count, sampleBytes, len(samples))
	}
	var previous CapacitySample
	err := db.Where("hour >= ? AND hour <= ?", now.Add(-7*24*time.Hour).Unix(), now.Add(-time.Hour).Unix()).Order("hour ASC").First(&previous).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return result, err
	}
	if err == nil {
		applyCapacityGrowth(&result, previous)
	}
	return result, nil
}

func estimateDiagnosticBytes(count, sampleBytes int64, sampleCount int) int64 {
	if sampleCount == 0 || count == 0 {
		return 0
	}
	value := float64(sampleBytes) / float64(sampleCount) * float64(count)
	return int64(min(value, float64(math.MaxInt64/2)))
}

func applyCapacityGrowth(result *StorageCapacity, previous CapacitySample) {
	observed := previous.ObservedAt
	if observed == 0 {
		observed = previous.Hour
	}
	elapsed := result.ObservedAt - observed
	if elapsed < 3600 {
		return
	}
	result.HistoryHours = elapsed / 3600
	growth := float64(result.DiagnosticEstimatedBytes-previous.DiagnosticBytes) * 86400 / float64(elapsed)
	result.NetGrowthBytesPerDay = &growth
	// Net growth includes retention/deletions. Never forecast negative occupancy.
	projection := int64(min(max(0, float64(result.DiagnosticEstimatedBytes)+growth*30), float64(math.MaxInt64/2)))
	result.ProjectedDiagnosticBytes30Days = &projection
}

// CaptureCapacity is invoked by the elected maintenance worker. Multiple calls
// in an hour do not replace the observation used as the growth baseline.
func (m *Manager) CaptureCapacity(ctx context.Context, now time.Time) error {
	hour := now.Truncate(time.Hour).Unix()
	var count int64
	if err := m.db.WithContext(ctx).Model(&CapacitySample{}).Where("hour = ?", hour).Count(&count).Error; err != nil || count > 0 {
		return err
	}
	result, err := m.StorageCapacity(ctx, now)
	if err != nil {
		return err
	}
	row := CapacitySample{Hour: hour, ObservedAt: now.Unix(), DatabaseBytes: result.DatabaseBytes, DiagnosticBytes: result.DiagnosticEstimatedBytes, Records: result.TraceRecords + result.AttemptRecords}
	if err := m.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return err
	}
	return m.db.WithContext(ctx).Where("hour < ?", now.Add(-90*24*time.Hour).Unix()).Delete(&CapacitySample{}).Error
}

func RegisterCapacity(group *gin.RouterGroup) {
	group.GET("/capacity", func(c *gin.Context) {
		result, err := Default.StorageCapacity(c.Request.Context(), time.Now())
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Storage capacity is temporarily unavailable"})
			return
		}
		ok(c, result)
	})
}
