package linemanager

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

func testHealthManager(t *testing.T) *Manager {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:health-%s?mode=memory&cache=shared", t.Name())), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	m, err := Open(db)
	require.NoError(t, err)
	cfg := m.Snapshot().Config
	cfg.Health.InstantFailure = true
	cfg.Health.Scope = "model"
	_, err = m.Publish(0, cfg, 1, "health test")
	require.NoError(t, err)
	return m
}

func TestHealthAggregationRescuesOnlySameEntity(t *testing.T) {
	attempts := []Attempt{{ChannelID: 1, Model: "m1", Quality: "failure"}, {ChannelID: 1, Model: "m1", Quality: "failure"}, {ChannelID: 1, Model: "m2", Quality: "success"}, {ChannelID: 2, Model: "m3", Quality: "unknown"}}
	got := aggregateOutcomes(attempts, "both")
	assert.Equal(t, healthkit.Failure, got["model:1:m1"])
	assert.Equal(t, healthkit.Success, got["model:1:m2"])
	assert.Equal(t, healthkit.Success, got["channel:1"])
	assert.Equal(t, healthkit.Unknown, got["channel:2"])
	assert.NotContains(t, aggregateOutcomes(attempts, "model"), "channel:1")
}

func TestHealthStateOutboxPersistenceAndOldEpoch(t *testing.T) {
	m := testHealthManager(t)
	epochs := m.Epochs(routekit.Target{ChannelID: 1, Model: "m"})
	cfg := m.Snapshot().Config
	m.ObserveRequest("request-1", []Attempt{{ChannelID: 1, Model: "m", Quality: "failure"}}, epochs, cfg)
	state := m.states["model:1:m"]
	assert.Equal(t, "disabled", state.Status)
	assert.Equal(t, 1, state.Samples)
	assert.Equal(t, 1, state.Failures)
	var incidents []Incident
	require.NoError(t, m.db.Find(&incidents).Error)
	require.Len(t, incidents, 1)
	assert.Equal(t, "disabled", incidents[0].Delivery)
	m.ObserveRequest("request-1", []Attempt{{ChannelID: 1, Model: "m", Quality: "failure"}}, epochs, cfg)
	assert.Equal(t, 1, m.states["model:1:m"].Samples, "duplicate/late epoch must not count")
	restarted, err := Open(m.db)
	require.NoError(t, err)
	assert.Equal(t, "disabled", restarted.states["model:1:m"].Status)
	assert.Equal(t, 1, restarted.engine.Snapshot("model:1:m").Failures)
}

func TestHealthOutboxFailureRollsBackPenalty(t *testing.T) {
	m := testHealthManager(t)
	epochs := m.Epochs(routekit.Target{ChannelID: 1, Model: "m"})
	cfg := m.Snapshot().Config
	require.NoError(t, m.db.Migrator().DropTable(&Incident{}))
	m.ObserveRequest("request-1", []Attempt{{ChannelID: 1, Model: "m", Quality: "failure"}}, epochs, cfg)
	assert.Equal(t, "available", m.states["model:1:m"].Status)
	state := m.engine.Snapshot("model:1:m")
	assert.Equal(t, healthkit.Available, state.Phase)
	assert.False(t, state.Complete)
	var persisted StateRecord
	require.NoError(t, m.db.Where(clause.Eq{Column: "key", Value: "model:1:m"}).First(&persisted).Error)
	assert.Equal(t, "available", persisted.Status)
	require.NoError(t, m.db.AutoMigrate(&Incident{}))
	freshEpochs := m.Epochs(routekit.Target{ChannelID: 1, Model: "m"})
	assert.Greater(t, freshEpochs["model:1:m"], epochs["model:1:m"])
	assert.True(t, m.engine.Snapshot("model:1:m").Complete)
}

func TestRecoveryWindowAndCoverage(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Recovery.Timezone = "UTC"
	cfg.Recovery.StartHour = 23
	cfg.Recovery.EndHour = 2
	for _, tc := range []struct {
		hour int
		want bool
	}{{0, true}, {1, true}, {2, false}, {12, false}, {23, true}} {
		at := time.Date(2026, 1, 1, tc.hour, 0, 0, 0, time.UTC)
		assert.Equal(t, tc.want, recoveryWindow(cfg.Recovery, at), "hour %d", tc.hour)
	}
	cfg.Routing.Lines = []routekit.Line{{Enabled: true, Pools: []routekit.Pool{{Alias: "a", Channels: []routekit.Channel{{ID: 1, Enabled: true, Models: []routekit.Model{{Name: "x", Enabled: true}, {Name: "y", Enabled: true}, {Name: "off"}}}}}}}}
	assert.Equal(t, []string{"x", "y"}, recoveryModels(cfg, 1, ""))
	cfg.Routing.Lines[0].ID = "daily"
	assert.Equal(t, []string{"daily/a"}, affectedRoutes(cfg, "model:1:x"))
}

func TestFaultSwitchMailRecordAndEscaping(t *testing.T) {
	m := testHealthManager(t)
	previous := Attempt{ChannelID: 1, Model: "<old>", Number: 1, Quality: "failure", Status: 503, Error: "upstream Bearer topsecret sk-secretlongtoken"}
	current := Attempt{ChannelID: 2, Model: "new", Number: 2, Quality: "success", Success: true, ResponseWritten: true}
	m.RecordSwitch("r-1", previous, current)
	var records []Incident
	require.NoError(t, m.db.Find(&records).Error)
	require.Len(t, records, 1)
	_, body := incidentMail(records[0])
	assert.NotContains(t, body, "<old>")
	assert.NotContains(t, body, "topsecret")
	assert.NotContains(t, body, "sk-secretlongtoken")
	assert.Contains(t, body, "&lt;old&gt;")
	assert.Contains(t, body, "成功=true")
	previous.Success = true
	m.RecordSwitch("r-2", previous, current)
	var count int64
	require.NoError(t, m.db.Model(&Incident{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestSelectionExpiresForceWithoutWaitingForWorker(t *testing.T) {
	m := testHealthManager(t)
	target := routekit.Target{ChannelID: 1, Model: "m"}
	m.Epochs(target)
	state, event := m.engine.Force("model:1:m", time.Now().Add(-time.Second), time.Now().Add(-time.Minute))
	m.mu.Lock()
	err := m.persistHealthLocked([]healthkit.State{state}, []healthkit.Event{*event}, "", "")
	m.mu.Unlock()
	require.NoError(t, err)
	assert.True(t, m.EligibleState(target))
	assert.Equal(t, "available", m.states["model:1:m"].Status)
	assert.Greater(t, m.states["model:1:m"].Epoch, state.Epoch)
}

func TestManualProbeWorksWithAutomaticRecoveryOff(t *testing.T) {
	m := testHealthManager(t)
	require.NoError(t, m.db.AutoMigrate(&model.Channel{}))
	previousDB := model.DB
	model.DB = m.db
	t.Cleanup(func() { model.DB = previousDB })
	require.NoError(t, m.db.Create(&model.Channel{Id: 1, Status: 1, Name: "health-test", Key: "test-placeholder"}).Error)
	cfg := m.Snapshot().Config
	cfg.Recovery.Enabled = false
	cfg.Routing.Lines = []routekit.Line{{ID: "main", Version: 1, Enabled: true, Pools: []routekit.Pool{{Alias: "a", Mode: routekit.Sequential, Channels: []routekit.Channel{{ID: 1, Enabled: true, ModelMode: routekit.Priority, Models: []routekit.Model{{Name: "m", Enabled: true}}}}}}}}
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "probe configuration")
	require.NoError(t, err)
	epochs := m.Epochs(routekit.Target{ChannelID: 1, Model: "m"})
	m.ObserveRequest("failure", []Attempt{{ChannelID: 1, Model: "m", Quality: "failure"}}, epochs, m.Snapshot().Config)
	require.Equal(t, "disabled", m.states["model:1:m"].Status)
	require.NoError(t, m.Action("model:1:m", "probe", 0, "test explicit probe"))
	assert.Equal(t, int64(-1), m.states["model:1:m"].NextProbe)
	calls := 0
	m.runRecovery(context.Background(), func(context.Context, int, string) healthkit.Evidence {
		calls++
		return healthkit.Evidence{Completed: true, TextPresent: true}
	})
	assert.Equal(t, 2, calls)
	assert.Equal(t, "available", m.states["model:1:m"].Status)
	require.NoError(t, m.Action("model:1:m", "disable", 0, "manual"))
	require.Error(t, m.Action("model:1:m", "probe", 0, "must reject"))
}
