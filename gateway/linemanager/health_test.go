package linemanager

import (
	"context"
	"fmt"
	"sync"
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

func TestLayeredPoliciesKeepSharedChannelAndOtherLinesIndependent(t *testing.T) {
	m := testHealthManager(t)
	cfg := m.Snapshot().Config
	cfg.Policies.Enabled = true
	cfg.Policies.Shared = &EffectivePolicy{Quality: cfg.Quality, Health: cfg.Health, Recovery: cfg.Recovery}
	for _, id := range []string{"short", "long"} {
		cfg.Routing.Lines = append(cfg.Routing.Lines, routekit.Line{ID: id, Version: 1, Enabled: true, Pools: []routekit.Pool{{Alias: "a", Mode: routekit.Sequential, Channels: []routekit.Channel{{ID: 1, Enabled: true, ModelMode: routekit.Priority, Models: []routekit.Model{{Name: "m", Enabled: true}}}}}}})
	}
	strict := cfg.Quality
	strict.MinOutputTokens = 10
	cfg.Policies.Overrides = []PolicyOverride{{Scope: "line", LineID: "long", Quality: &strict}}
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "local policy")
	require.NoError(t, err)
	long := routekit.Target{LineID: "long", Alias: "a", ChannelID: 1, Model: "m"}
	short := routekit.Target{LineID: "short", Alias: "a", ChannelID: 1, Model: "m"}
	epochs := m.Epochs(long)
	output := int64(2)
	input := int64(4)
	evidence := &healthkit.Evidence{Completed: true, TextPresent: true, OutputTokens: &output, InputTokens: &input, UsageSource: "upstream"}
	m.ObserveRequest("local-fail", []Attempt{{LineID: "long", Alias: "a", ChannelID: 1, Model: "m", Quality: "failure", Evidence: evidence}}, epochs, m.Snapshot().Config)
	assert.False(t, m.EligibleState(long))
	assert.True(t, m.EligibleState(short))
	assert.Equal(t, "available", m.states["model:1:m"].Status, "the independent shared rule accepted short output")
	assert.Equal(t, 1, m.states["model:1:m"].Samples)
	localKey := HealthEntity{Scope: "route_candidate", LineID: "long", Alias: "a", ChannelID: 1, Model: "m"}.Key()
	assert.Equal(t, "disabled", m.states[localKey].Status)
	restarted, err := Open(m.db)
	require.NoError(t, err)
	assert.False(t, restarted.EligibleState(long))
	assert.True(t, restarted.EligibleState(short))
	// Force the candidate alone cannot bypass a manually stopped ancestor.
	ancestor := HealthEntity{Scope: "route_line", LineID: "long"}.Key()
	state, event := m.engine.Disable(ancestor, true, time.Now())
	m.mu.Lock()
	require.NoError(t, m.persistHealthLocked([]healthkit.State{state}, []healthkit.Event{*event}, "", ""))
	m.mu.Unlock()
	state, event = m.engine.Force(localKey, time.Time{}, time.Now())
	m.mu.Lock()
	require.NoError(t, m.persistHealthLocked([]healthkit.State{state}, []healthkit.Event{*event}, "", ""))
	m.mu.Unlock()
	assert.False(t, m.EligibleState(long))
}

func TestPolicyEpochChangesOnlyWhenEffectiveRuleChanges(t *testing.T) {
	m := testHealthManager(t)
	target := routekit.Target{ChannelID: 1, Model: "m"}
	epochs := m.Epochs(target)
	cfg := m.Snapshot().Config
	cfg.Notifications.MaxRetries++
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "unrelated publish")
	require.NoError(t, err)
	assert.Equal(t, epochs, m.Epochs(target), "non-policy publishing must not reset samples")
	previous := cfg
	cfg.Quality.MinOutputTokens = 10
	_, err = m.Publish(m.Snapshot().Revision, cfg, 1, "new quality")
	require.NoError(t, err)
	next := m.Epochs(target)
	assert.Greater(t, next["model:1:m"], epochs["model:1:m"])
	m.ObserveRequest("old-result", []Attempt{{ChannelID: 1, Model: "m", Quality: "failure"}}, epochs, previous)
	assert.Zero(t, m.states["model:1:m"].Samples)
	var windows []HealthWindow
	require.NoError(t, m.db.Where("key = ?", "model:1:m").Find(&windows).Error)
	require.NotEmpty(t, windows)
	assert.Equal(t, epochs["model:1:m"], windows[len(windows)-1].Epoch)
}

func TestLocalCandidateFailureDoesNotImplicitlyStopAliasOrLine(t *testing.T) {
	m := testHealthManager(t)
	cfg := m.Snapshot().Config
	cfg.Policies.Enabled = true
	cfg.Routing.Lines = []routekit.Line{{ID: "same-line", Version: 1, Enabled: true, Pools: []routekit.Pool{
		{Alias: "a", Mode: routekit.Sequential, Channels: []routekit.Channel{{ID: 1, Enabled: true, ModelMode: routekit.Priority, Models: []routekit.Model{{Name: "m", Enabled: true}}}, {ID: 2, Enabled: true, ModelMode: routekit.Priority, Models: []routekit.Model{{Name: "m", Enabled: true}}}}},
		{Alias: "b", Mode: routekit.Sequential, Channels: []routekit.Channel{{ID: 1, Enabled: true, ModelMode: routekit.Priority, Models: []routekit.Model{{Name: "m", Enabled: true}}}}},
	}}}
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "local only")
	require.NoError(t, err)
	a := routekit.Target{LineID: "same-line", Alias: "a", ChannelID: 1, Model: "m"}
	b := routekit.Target{LineID: "same-line", Alias: "b", ChannelID: 1, Model: "m"}
	alternate := routekit.Target{LineID: "same-line", Alias: "a", ChannelID: 2, Model: "m"}
	m.ObserveRequest("only-a-fails", []Attempt{{LineID: a.LineID, Alias: a.Alias, ChannelID: 1, Model: "m", Quality: "failure"}}, m.Epochs(a), m.Snapshot().Config)
	assert.False(t, m.EligibleState(a))
	assert.True(t, m.EligibleState(b))
	assert.True(t, m.EligibleState(alternate))
	lineKey := HealthEntity{Scope: "route_line", LineID: a.LineID}.Key()
	assert.Equal(t, "available", m.states[lineKey].Status)
	assert.Zero(t, m.states[lineKey].Samples)
	// A deliberate line-level rule does have line-wide consequences, and its
	// activation starts a new epoch even when its values equal inherited values.
	before := m.states[lineKey].Epoch
	cfg = m.Snapshot().Config
	h := cfg.Health
	cfg.Policies.Overrides = []PolicyOverride{{Scope: "line", LineID: a.LineID, Health: &h}}
	_, err = m.Publish(m.Snapshot().Revision, cfg, 1, "explicit line penalty")
	require.NoError(t, err)
	epochs := m.Epochs(b)
	assert.Greater(t, epochs[lineKey], before)
	m.ObserveRequest("explicit-line-fails", []Attempt{{LineID: b.LineID, Alias: b.Alias, ChannelID: 1, Model: "m", Quality: "failure"}}, epochs, m.Snapshot().Config)
	assert.Equal(t, "disabled", m.states[lineKey].Status)
	assert.False(t, m.EligibleState(alternate))
}

func TestProbeReservationsSurviveRestartAndDoNotOversubscribe(t *testing.T) {
	m := testHealthManager(t)
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	p := DefaultProbeConfig()
	p.DailyCalls = 1
	p.TargetDailyCalls = 1
	p.DailyTokens = 5000
	entity := HealthEntity{Scope: "model", ChannelID: 1, Model: "m"}
	task := ProbeTask{ID: "round-reservations", Key: entity.Key(), Status: "running", CreatedAt: now.Unix()}
	require.NoError(t, m.db.Create(&task).Error)
	results := make(chan error, 2)
	var attempts [2]ProbeAttempt
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			attempts[i], err = m.reserveProbe(task, entity, "m", 1, i, p, now)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else {
			assert.ErrorIs(t, err, errProbeDailyBudget)
		}
	}
	assert.Equal(t, 1, success)
	var reserved ProbeAttempt
	require.NoError(t, m.db.First(&reserved).Error)
	restarted, err := Open(m.db)
	require.NoError(t, err)
	var persisted ProbeAttempt
	require.NoError(t, m.db.First(&persisted, "id = ?", reserved.ID).Error)
	assert.Equal(t, "interrupted", persisted.Status)
	task.ID = "second-round"
	require.NoError(t, m.db.Create(&task).Error)
	_, err = restarted.reserveProbe(task, entity, "m", 1, 0, p, now)
	require.ErrorIs(t, err, errProbeDailyBudget)
	var ledgers []ProbeBudgetLedger
	require.NoError(t, m.db.Find(&ledgers).Error)
	require.Len(t, ledgers, 2)
	for _, ledger := range ledgers {
		assert.Equal(t, int64(1), ledger.Calls)
		assert.Equal(t, reserved.ReservedTokens, ledger.Tokens)
		assert.Equal(t, int64(1), ledger.Unknown)
	}
	require.NoError(t, restarted.reconcileProbeUsage(reserved.ID, 8, "vendor usage verified"))
	require.Error(t, restarted.reconcileProbeUsage(reserved.ID, 0, "duplicate release"))
	require.NoError(t, m.db.Find(&ledgers).Error)
	for _, ledger := range ledgers {
		assert.Equal(t, int64(8), ledger.Tokens)
		assert.Zero(t, ledger.Unknown)
		assert.Equal(t, int64(1), ledger.Calls)
	}
}

func TestProbeUnknownUsageAndStrictCostDoNotReleaseReservations(t *testing.T) {
	m := testHealthManager(t)
	p := DefaultProbeConfig()
	entity := HealthEntity{Scope: "model", ChannelID: 1, Model: "m"}
	task := ProbeTask{ID: "unknown", Key: entity.Key(), Status: "running"}
	require.NoError(t, m.db.Create(&task).Error)
	attempt, err := m.reserveProbe(task, entity, "m", 1, 0, p, time.Now())
	require.NoError(t, err)
	require.NoError(t, m.completeProbe(attempt, healthkit.Evidence{Completed: true, TextPresent: true, UsageSource: "unknown"}, healthkit.Success))
	var ledger ProbeBudgetLedger
	require.NoError(t, m.db.First(&ledger, "id = ?", probeLedgerID(attempt.Day, "global")).Error)
	assert.Equal(t, attempt.ReservedTokens, ledger.Tokens)
	assert.Equal(t, int64(1), ledger.Unknown)
	p.DailyCostMicros = 1
	_, err = m.reserveProbe(task, entity, "m", 1, 1, p, time.Now())
	assert.ErrorIs(t, err, errProbeCostUnbounded)
	var count int64
	require.NoError(t, m.db.Model(&ProbeAttempt{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

// verifyHealthProbeDatabaseContract is also run by the three-dialect upgrade
// matrix; all records are isolated fixtures and no upstream request is made.
func verifyHealthProbeDatabaseContract(t *testing.T, m *Manager) {
	t.Helper()
	now := time.Date(2040, 3, 1, 12, 0, 0, 0, time.UTC)
	entity := HealthEntity{Scope: "route_candidate", LineID: "matrix", Alias: "a", ChannelID: 17, Model: "ModelCase"}
	p := DefaultProbeConfig()
	p.Timezone = "UTC"
	p.DailyCalls = 1
	p.TargetDailyCalls = 1
	p.DailyTokens = 20000
	task := ProbeTask{ID: "matrix-probe-round", Key: entity.Key(), Status: "running", CreatedAt: now.Unix()}
	require.NoError(t, m.db.Create(&task).Error)
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := m.reserveProbe(task, entity, "ModelCase", 17, i, p, now)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	succeeded := 0
	for err := range results {
		if err == nil {
			succeeded++
		}
	}
	require.Equal(t, 1, succeeded, "parallel reservations must admit exactly one configured call")
	var first ProbeAttempt
	require.NoError(t, m.db.Where("task_id = ?", task.ID).First(&first).Error)
	input, output := int64(3), int64(5)
	require.NoError(t, m.completeProbe(first, healthkit.Evidence{InputTokens: &input, OutputTokens: &output, UsageSource: "upstream"}, healthkit.Success))
	require.NoError(t, m.completeProbe(first, healthkit.Evidence{InputTokens: &input, OutputTokens: &output, UsageSource: "upstream"}, healthkit.Success), "duplicate completion must be idempotent")
	p.DailyCalls = 2
	p.TargetDailyCalls = 2
	unknown, err := m.reserveProbe(task, entity, "ModelCase", 17, 2, p, now)
	require.NoError(t, err)
	restarted, err := Open(m.db)
	require.NoError(t, err)
	var restored ProbeAttempt
	require.NoError(t, restarted.db.First(&restored, "id = ?", unknown.ID).Error)
	assert.Equal(t, "interrupted", restored.Status)
	var ledger ProbeBudgetLedger
	require.NoError(t, restarted.db.First(&ledger, "id = ?", probeLedgerID("2040-03-01", "global")).Error)
	assert.Equal(t, int64(2), ledger.Calls)
	assert.Equal(t, int64(8)+unknown.ReservedTokens, ledger.Tokens)
	assert.Equal(t, int64(1), ledger.Unknown)
	second := ProbeTask{ID: "matrix-probe-second", Key: entity.Key(), Status: "running", CreatedAt: now.Unix()}
	require.NoError(t, restarted.db.Create(&second).Error)
	_, err = restarted.reserveProbe(second, entity, "ModelCase", 17, 0, p, now)
	assert.ErrorIs(t, err, errProbeDailyBudget)
	require.NoError(t, restarted.reconcileProbeUsage(unknown.ID, 10, "fixture vendor count verified"))
	require.NoError(t, restarted.db.First(&ledger, "id = ?", probeLedgerID("2040-03-01", "global")).Error)
	assert.Equal(t, int64(18), ledger.Tokens)
	assert.Zero(t, ledger.Unknown)
	assert.Equal(t, int64(2), ledger.Calls)
}
