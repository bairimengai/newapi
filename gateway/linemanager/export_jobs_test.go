package linemanager

import (
	"context"
	"encoding/csv"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExportSnapshotFilterOwnershipExpiryAndFormulaSafety(t *testing.T) {
	m := testHealthManager(t)
	require.NoError(t, m.db.AutoMigrate(exportModels()...))
	now := time.Now().Add(-time.Minute).Unix()
	for _, trace := range []Trace{
		{ID: "=FORMULA()", CreatedAt: now, Alias: "a", Status: "success", Success: true, Attempts: []Attempt{{ChannelID: 1, Model: "chosen", ErrorCode: "wanted"}}},
		{ID: "must-not-match-other-attempt", CreatedAt: now, Alias: "a", Status: "success", Success: true, Attempts: []Attempt{{ChannelID: 1, Model: "other", ErrorCode: "wanted"}, {ChannelID: 2, Model: "chosen", ErrorCode: "other"}}},
	} {
		require.NoError(t, m.SaveTrace(trace))
	}
	filters := map[string]string{"alias": "a", "channel_id": "1", "model": "chosen", "error_code": "wanted"}
	item, err := m.CreateExportJob(9, "export-click-1", filters, 100000)
	require.NoError(t, err)
	duplicate, err := m.CreateExportJob(9, "export-click-1", filters, 100000)
	require.NoError(t, err)
	assert.Equal(t, item.ID, duplicate.ID)
	active, err := HasActiveExports(m.db)
	require.NoError(t, err)
	assert.True(t, active)
	_, err = m.CreateExportJob(9, "another-click", filters, 100000)
	require.Error(t, err)
	// Even if new matching data arrives before the worker, the frozen creation
	// cutoff excludes it. The read transaction supplies one consistent snapshot.
	require.NoError(t, m.SaveTrace(Trace{ID: "later", CreatedAt: item.CutoffAt + 1, Alias: "a", Attempts: []Attempt{{ChannelID: 1, Model: "chosen", ErrorCode: "wanted"}}}))
	require.NoError(t, m.RunOneExport())
	require.NoError(t, m.db.Omit("CSV").First(&item, item.ID).Error)
	assert.Equal(t, "completed", item.Status, item.Error)
	assert.EqualValues(t, 1, item.TotalRows)
	assert.EqualValues(t, 1, item.ExportedRows)
	content, err := m.ExportDownload(item.ID, 9, time.Now())
	require.NoError(t, err)
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(content, "\uFEFF"))).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "'=FORMULA()", rows[1][0])
	_, err = m.ExportDownload(item.ID, 10, time.Now())
	require.Error(t, err, "another administrator cannot fetch a private export URL")
	_, err = m.ExportDownload(item.ID, 9, time.Unix(item.ExpiresAt, 0))
	require.Error(t, err)
	active, err = HasActiveExports(m.db)
	require.NoError(t, err)
	assert.False(t, active)
	require.NoError(t, m.db.Create(&Trace{ID: "expired-detail", CreatedAt: now, Alias: "expired", DetailsExpired: true, AttemptsIndexed: true, Status: "success"}).Error)
	_, err = m.CreateExportJob(9, "expired-detail-filter", map[string]string{"alias": "expired", "model": "chosen"}, 100000)
	require.ErrorContains(t, err, "expired attempt details", "expired evidence must not silently disappear from filtered exports")
}

func TestExportLimitsFailuresAndInterruptedJobs(t *testing.T) {
	m := testHealthManager(t)
	require.NoError(t, m.db.AutoMigrate(exportModels()...))
	for i := range 2 {
		require.NoError(t, m.SaveTrace(Trace{ID: fmt.Sprintf("limit-%d", i), CreatedAt: time.Now().Add(-time.Hour).Unix(), Alias: "limit"}))
	}
	item, err := m.CreateExportJob(1, "limit", map[string]string{"alias": "limit"}, 1)
	require.NoError(t, err)
	require.NoError(t, m.RunOneExport())
	require.NoError(t, m.db.First(&item, item.ID).Error)
	assert.Equal(t, "failed", item.Status)
	assert.Contains(t, item.Error, "matched 2 rows")
	assert.EqualValues(t, 2, item.TotalRows)
	assert.Zero(t, item.ExportedRows)
	assert.Empty(t, item.CSV)
	_, err = m.ExportDownload(item.ID, 1, time.Now())
	require.Error(t, err)
	interrupted := ExportJob{ActorID: 1, RequestKey: "interrupted", Status: "running", ExpiresAt: time.Now().Add(time.Hour).Unix(), CSV: "partial"}
	require.NoError(t, m.db.Create(&interrupted).Error)
	require.NoError(t, m.RecoverExports())
	require.NoError(t, m.db.First(&interrupted, interrupted.ID).Error)
	assert.Equal(t, "failed", interrupted.Status)
	assert.Empty(t, interrupted.CSV)
	buffer := &boundedCSVBuffer{maximum: 4}
	_, err = buffer.Write([]byte("1234"))
	require.NoError(t, err)
	_, err = buffer.Write([]byte("5"))
	require.Error(t, err)
	assert.Equal(t, "1234", buffer.String(), "failed oversized writes do not append a partial record")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = m.buildExport(ctx, &ExportJob{CutoffAt: time.Now().Unix(), MaxRows: 100000})
	require.Error(t, err)
}

// The matrix calls this after all native-data preservation assertions.
func verifyExportDatabaseContract(t *testing.T, m *Manager) {
	t.Helper()
	alias := "matrix-export"
	for i := range 501 {
		require.NoError(t, m.SaveTrace(Trace{ID: fmt.Sprintf("matrix-export-%04d", i), CreatedAt: time.Now().Add(-time.Hour).Unix(), Alias: alias, Status: "success", Success: true}))
	}
	item, err := m.CreateExportJob(1, "matrix-export", map[string]string{"alias": alias}, 100000)
	require.NoError(t, err)
	require.NoError(t, m.RunOneExport())
	require.NoError(t, m.db.Omit("CSV").First(&item, item.ID).Error)
	assert.Equal(t, "completed", item.Status, item.Error)
	assert.EqualValues(t, 501, item.ExportedRows, "must span the 500-row page boundary without missing/duplicating IDs")
	content, err := m.ExportDownload(item.ID, 1, time.Now())
	require.NoError(t, err)
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(content, "\uFEFF"))).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 502)
	assert.Equal(t, "matrix-export-0000", rows[1][0])
	assert.Equal(t, "matrix-export-0500", rows[501][0])
	require.NoError(t, Migrate(m.db))
	repeated, err := m.CreateExportJob(1, "matrix-export", map[string]string{"alias": alias}, 100000)
	require.NoError(t, err)
	assert.Equal(t, item.ID, repeated.ID)
}
