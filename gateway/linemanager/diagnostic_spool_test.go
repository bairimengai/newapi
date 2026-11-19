package linemanager

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticSpoolRecoversUnknownFinalWithoutReplayingRequests(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", directory)
	m := testHealthManager(t)
	final := Trace{ID: "spool-request-1", CreatedAt: time.Now().Unix(), UserID: 7, TokenID: 9, Revision: 2, Alias: "a", LineID: "daily", Status: "success", Success: true, AttemptsCount: 1, Attempts: []Attempt{{ChannelID: 3, Model: "m", Success: true, Quality: "success", Error: "Bearer secretkey sk-123456789", QualityReason: "api_key=othersecret"}}}
	require.NoError(t, m.ReserveTraceSpool(final.ID))
	require.NoError(t, m.StartTrace(final))
	require.NoError(t, m.db.Migrator().DropTable(&AttemptRecord{}))
	require.NoError(t, m.PersistFinalTrace(final), "a failed transaction must persist a final diagnostic for replay")
	status := m.SpoolStatus()
	assert.Equal(t, 1, status.Pending)
	assert.Zero(t, status.Reserved)
	assert.EqualValues(t, 1, status.WriteFailures)
	assert.Zero(t, status.Lost)
	path := filepath.Join(directory, notificationHash(final.ID)+".json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "secretkey")
	assert.NotContains(t, string(data), "othersecret")
	assert.NotContains(t, string(data), "sk-123456789")
	var envelope traceSpoolEnvelope
	require.NoError(t, common.Unmarshal(data, &envelope))
	assert.Equal(t, final.ID, envelope.Trace.ID)
	restarted, err := Open(m.db)
	require.NoError(t, err)
	var row Trace
	require.NoError(t, m.db.First(&row, "id = ?", final.ID).Error)
	assert.Equal(t, "unknown", row.Status)
	require.NoError(t, restarted.ReplayTraceSpool(10))
	require.NoError(t, m.db.First(&row, "id = ?", final.ID).Error)
	assert.Equal(t, "success", row.Status)
	assert.True(t, row.Success)
	assert.Zero(t, restarted.SpoolStatus().Pending)
	var attempts int64
	require.NoError(t, m.db.Model(&AttemptRecord{}).Where("trace_id = ?", final.ID).Count(&attempts).Error)
	assert.EqualValues(t, 1, attempts)
	// A crash after DB commit and before file removal must replay idempotently.
	require.NoError(t, os.WriteFile(path, data, 0600))
	third, err := Open(m.db)
	require.NoError(t, err)
	require.NoError(t, third.ReplayTraceSpool(10))
	require.NoError(t, m.db.Model(&AttemptRecord{}).Where("trace_id = ?", final.ID).Count(&attempts).Error)
	assert.EqualValues(t, 1, attempts)
	var states int64
	require.NoError(t, m.db.Model(&StateRecord{}).Count(&states).Error)
	assert.Zero(t, states, "replay must never submit health observations")
}

func TestDiagnosticSpoolAdmissionReservationsAreAtomic(t *testing.T) {
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", t.TempDir())
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_MAX_FILES", "2")
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_MAX_BYTES", "2048")
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_MAX_RECORD_BYTES", "1024")
	m := testHealthManager(t)
	var admitted atomic.Int32
	var workers sync.WaitGroup
	for _, id := range []string{"a", "b", "c", "d"} {
		workers.Go(func() {
			if m.ReserveTraceSpool(id) == nil {
				admitted.Add(1)
			}
		})
	}
	workers.Wait()
	assert.EqualValues(t, 2, admitted.Load())
	status := m.SpoolStatus()
	assert.Equal(t, 2, status.Reserved)
	assert.EqualValues(t, 2048, status.ReservedBytes)
	require.Error(t, m.AdmitDiagnostics())
	for _, id := range []string{"a", "b", "c", "d"} {
		m.ReleaseTraceSpool(id)
	}
	require.NoError(t, m.AdmitDiagnostics())
	require.NoError(t, m.ReserveTraceSpool("new"))
}

func TestDiagnosticSpoolKeepsCorruptOrConflictingRecords(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", directory)
	final := Trace{ID: "corrupt", UserID: 1, Status: "success", Success: true}
	path := filepath.Join(directory, notificationHash(final.ID)+".json")
	require.NoError(t, os.WriteFile(path, []byte("broken"), 0600))
	m := testHealthManager(t)
	require.Error(t, m.ReplayTraceSpool(10))
	assert.Zero(t, m.SpoolStatus().Pending)
	assert.Equal(t, 1, m.SpoolStatus().Quarantined)
	assert.EqualValues(t, 1, m.SpoolStatus().ReplayFailures)
	items, total, err := m.SpoolQuarantine(1, 100)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	path = filepath.Join(directory, "quarantine", items[0].ID+".json")
	require.FileExists(t, path)
	require.Error(t, m.RetrySpoolQuarantine(items[0].ID, 1, "retry without restored backup"))
	// An administrator repairs the envelope, but its identity must not overwrite
	// an unrelated unknown request row or disappear as a false successful replay.
	payload, err := common.Marshal(traceSpoolEnvelope{Version: 1, CreatedAt: time.Now().Unix(), Trace: final})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, payload, 0600))
	require.NoError(t, m.db.Create(&Trace{ID: final.ID, UserID: 2, Status: "unknown", Error: "process ended before a final diagnostic record"}).Error)
	require.Error(t, m.RetrySpoolQuarantine(items[0].ID, 1, "restored original record; identity still differs"))
	require.FileExists(t, path)
	var row Trace
	require.NoError(t, m.db.First(&row, "id = ?", final.ID).Error)
	assert.Equal(t, 2, row.UserID)
	assert.Equal(t, "unknown", row.Status)
	restarted, err := Open(m.db)
	require.NoError(t, err)
	assert.EqualValues(t, 2, restarted.SpoolStatus().ReplayFailures)
	assert.EqualValues(t, 1, restarted.SpoolStatus().QuarantineTotal)
	items, _, err = restarted.SpoolQuarantine(1, 100)
	require.NoError(t, err)
	assert.Equal(t, 2, items[0].Retries)
}

func TestDiagnosticSpoolRecoversSyncedStagingAndKeepsPartialFiles(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", directory)
	final := Trace{ID: "staged-final", CreatedAt: time.Now().Unix(), Status: "success", Success: true}
	data, err := common.Marshal(traceSpoolEnvelope{Version: 1, CreatedAt: time.Now().Unix(), Trace: final})
	require.NoError(t, err)
	staging := filepath.Join(directory, ".spool-pending-123")
	require.NoError(t, os.WriteFile(staging, data, 0600))
	m := testHealthManager(t)
	require.NoFileExists(t, staging)
	require.FileExists(t, filepath.Join(directory, notificationHash(final.ID)+".json"))
	require.NoError(t, m.ReplayTraceSpool(10))
	var stored Trace
	require.NoError(t, m.db.First(&stored, "id = ?", final.ID).Error)
	assert.Equal(t, "success", stored.Status)
	partial := filepath.Join(directory, ".spool-pending-456")
	require.NoError(t, os.WriteFile(partial, []byte(`{"version":1`), 0600))
	restarted, err := Open(m.db)
	require.NoError(t, err)
	assert.Equal(t, 1, restarted.SpoolStatus().Pending)
	require.Error(t, restarted.ReplayTraceSpool(10))
	assert.Equal(t, 1, restarted.SpoolStatus().Quarantined)
	require.NoFileExists(t, partial)
}

func TestDiagnosticSpoolDisabledAndOversizeFailuresRemainVisible(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", "")
		m := testHealthManager(t)
		require.NoError(t, m.db.Migrator().DropTable(&Trace{}))
		require.Error(t, m.PersistFinalTrace(Trace{ID: "missing", Status: "failed"}))
		status := m.SpoolStatus()
		assert.False(t, status.Enabled)
		assert.False(t, status.Ready)
		assert.EqualValues(t, 1, status.Lost)
	})
	t.Run("oversize", func(t *testing.T) {
		t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", t.TempDir())
		t.Setenv("LINE_DIAGNOSTIC_SPOOL_MAX_RECORD_BYTES", "1024")
		m := testHealthManager(t)
		require.NoError(t, m.ReserveTraceSpool("oversize"))
		require.NoError(t, m.db.Migrator().DropTable(&Trace{}))
		require.Error(t, m.PersistFinalTrace(Trace{ID: "oversize", Status: "failed", Attempts: []Attempt{{Model: strings.Repeat("m", 2048)}}}))
		status := m.SpoolStatus()
		assert.Zero(t, status.Pending)
		assert.Zero(t, status.Reserved)
		assert.EqualValues(t, 1, status.Lost)
	})
}

func TestDiagnosticSpoolPoisonRecordDoesNotBlockHealthyEvidence(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", directory)
	badName := notificationHash("bad") + ".json"
	require.NoError(t, os.WriteFile(filepath.Join(directory, badName), []byte("broken JSON"), 0600))
	good := Trace{ID: "good-after-bad", CreatedAt: time.Now().Unix(), Status: "success", Success: true}
	data, err := common.Marshal(traceSpoolEnvelope{Version: 1, CreatedAt: time.Now().Unix(), Trace: good})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(directory, notificationHash(good.ID)+".json"), data, 0600))
	m := testHealthManager(t)
	require.Error(t, m.ReplayTraceSpool(10), "quarantine is visible while valid evidence continues")
	var row Trace
	require.NoError(t, m.db.First(&row, "id = ?", good.ID).Error)
	assert.True(t, row.Success)
	assert.Equal(t, 1, m.SpoolStatus().Quarantined)
	assert.Zero(t, m.SpoolStatus().Pending)
	restarted, err := Open(m.db)
	require.NoError(t, err)
	assert.EqualValues(t, 1, restarted.SpoolStatus().Replayed)
	assert.EqualValues(t, 1, restarted.SpoolStatus().QuarantineTotal)
	assert.Equal(t, "persistent_since_spool_creation", restarted.SpoolStatus().CounterScope)
}

func TestDiagnosticSpoolLostCounterSurvivesRestart(t *testing.T) {
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", t.TempDir())
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_MAX_RECORD_BYTES", "1024")
	m := testHealthManager(t)
	require.NoError(t, m.db.Migrator().DropTable(&Trace{}))
	require.Error(t, m.PersistFinalTrace(Trace{ID: "oversize-persistent", Status: "failed", Attempts: []Attempt{{Model: strings.Repeat("m", 2048)}}}))
	restarted, err := Open(m.db)
	require.NoError(t, err)
	assert.EqualValues(t, 1, restarted.SpoolStatus().Lost)
	assert.EqualValues(t, 1, restarted.SpoolStatus().WriteFailures)
}

func TestDiagnosticQuarantineRetryRestoresOnlyOriginalEvidence(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", directory)
	final := Trace{ID: "repairable", UserID: 9, Status: "failed", UsageSource: "unknown"}
	name := notificationHash(final.ID) + ".json"
	require.NoError(t, os.WriteFile(filepath.Join(directory, name), []byte("corrupt"), 0600))
	m := testHealthManager(t)
	require.Error(t, m.ReplayTraceSpool(10))
	items, _, err := m.SpoolQuarantine(1, 100)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Error(t, m.RetrySpoolQuarantine("../outside", 1, "invalid id"))
	data, err := common.Marshal(traceSpoolEnvelope{Version: 1, CreatedAt: time.Now().Unix(), Trace: final})
	require.NoError(t, err)
	// Only an independently restored backup file is read; the API accepts no
	// replacement JSON and cannot manufacture an inference result.
	require.NoError(t, os.WriteFile(filepath.Join(directory, "quarantine", items[0].ID+".json"), data, 0600))
	require.NoError(t, m.RetrySpoolQuarantine(items[0].ID, 1, "restored exact local test backup"))
	var row Trace
	require.NoError(t, m.db.First(&row, "id = ?", final.ID).Error)
	assert.Equal(t, 9, row.UserID)
	assert.Equal(t, "failed", row.Status)
	assert.Zero(t, m.SpoolStatus().Quarantined)
	assert.Zero(t, m.SpoolStatus().Bytes)
	var healthRows int64
	require.NoError(t, m.db.Model(&StateRecord{}).Count(&healthRows).Error)
	assert.Zero(t, healthRows)
}

func TestDiagnosticMissingFileCountsGapOnceAcrossRestart(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", directory)
	final := Trace{ID: "missing-file", Status: "failed"}
	data, err := common.Marshal(traceSpoolEnvelope{Version: 1, CreatedAt: time.Now().Unix(), Trace: final})
	require.NoError(t, err)
	path := filepath.Join(directory, notificationHash(final.ID)+".json")
	require.NoError(t, os.WriteFile(path, data, 0600))
	m := testHealthManager(t)
	require.NoError(t, os.Remove(path))
	require.Error(t, m.ReplayTraceSpool(10))
	assert.EqualValues(t, 1, m.SpoolStatus().Lost)
	restarted, err := Open(m.db)
	require.NoError(t, err)
	require.NoError(t, restarted.ReplayTraceSpool(10))
	assert.EqualValues(t, 1, restarted.SpoolStatus().Lost)
}
