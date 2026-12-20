package linemanager

import (
	"context"
	"fmt"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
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
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, m.FlushObservations(ctx))
	})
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

func TestRoutingReadsCommittedHealthDuringOtherChannelWrite(t *testing.T) {
	m := testHealthManager(t)
	first := routekit.Target{ChannelID: 1, Model: "one"}
	other := routekit.Target{ChannelID: 12, Model: "two"}
	epochs := m.Epochs(first)
	expected := m.Epochs(other)
	require.NotEmpty(t, expected)
	cfg := m.Snapshot().Config

	// Pause an actual penalty transaction. Routing should see the last
	// committed state until both the new window and its outbox entry commit.
	writing, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	require.NoError(t, m.db.Callback().Update().Before("gorm:update").Register("pause_health_write", func(tx *gorm.DB) {
		if tx.Statement.Table == (StateRecord{}).TableName() {
			close(writing)
			<-release
		}
	}))
	go func() {
		defer close(done)
		m.ObserveRequest("failed", []Attempt{{ChannelID: 1, Model: "one", Quality: "failure"}}, epochs, cfg)
	}()
	defer func() { unblock(); <-done }()
	select {
	case <-writing:
	case <-done:
		t.Fatal("missing health update")
	}
	read := make(chan map[string]uint64, 1)
	go func() {
		if !m.EligibleState(first) || !m.EligibleState(other) {
			read <- nil
			return
		}
		read <- m.Epochs(other)
	}()
	select {
	case got := <-read:
		require.Equal(t, expected, got)
	case <-time.After(3 * time.Second):
		t.Fatal("unrelated routing blocked on the health transaction")
	}
	unblock()
	<-done
	assert.False(t, m.EligibleState(first))
	assert.True(t, m.EligibleState(other))
}

func TestQueuedModelObservationsCommitOnce(t *testing.T) {
	manager := testHealthManager(t)
	target := routekit.Target{ChannelID: 9, Model: "hot"}
	epochs := manager.Epochs(target)
	config := manager.Snapshot().Config
	var writes atomic.Int32
	require.NoError(t, manager.db.Callback().Update().Before("gorm:update").Register("count_health_writes", func(tx *gorm.DB) {
		if tx.Statement.Table == (StateRecord{}).TableName() {
			writes.Add(1)
		}
	}))
	manager.channelWrites[9].Lock()
	release := sync.OnceFunc(manager.channelWrites[9].Unlock)
	var workers sync.WaitGroup
	defer func() { release(); workers.Wait() }()
	for index, item := range []struct{ id, quality string }{
		{"first", "success"}, {"first", "success"}, {"penalty", "failure"}, {"late", "success"},
	} {
		workers.Go(func() {
			manager.ObserveRequest(item.id, []Attempt{{ChannelID: 9, Model: "hot", Quality: item.quality}}, epochs, config)
		})
		require.Eventually(t, func() bool {
			manager.pendingMu.Lock()
			defer manager.pendingMu.Unlock()
			batch := manager.pendingHealth["model:9:hot"]
			return batch != nil && len(batch.requests) == index+1
		}, 3*time.Second, time.Millisecond)
	}
	release()
	workers.Wait()
	assert.EqualValues(t, 1, writes.Load())
	var incidents []Incident
	require.NoError(t, manager.db.Find(&incidents).Error)
	require.Len(t, incidents, 1)
	assert.Equal(t, "penalty", incidents[0].RequestID)
	restarted, err := Open(manager.db)
	require.NoError(t, err)
	state := restarted.engine.Snapshot("model:9:hot")
	assert.Equal(t, healthkit.Disabled, state.Phase)
	assert.Equal(t, 1, state.Successes)
	assert.Equal(t, 1, state.Failures)
	assert.NotContains(t, state.Seen, "late")
}

func TestConcurrentRetryChainsPreserveEachRequestOnce(t *testing.T) {
	m := testHealthManager(t)
	epochs := m.Epochs(routekit.Target{ChannelID: 1, Model: "one"})
	other := m.Epochs(routekit.Target{ChannelID: 12, Model: "two"})
	epochs["model:12:two"] = other["model:12:two"]
	cfg := m.Snapshot().Config
	a := Attempt{ChannelID: 1, Model: "one", Success: true}
	b := Attempt{ChannelID: 12, Model: "two", Success: true}
	var wg sync.WaitGroup
	wg.Go(func() { m.ObserveRequest("first", []Attempt{a, b}, epochs, cfg) })
	wg.Go(func() { m.ObserveRequest("second", []Attempt{b, a}, epochs, cfg) })
	wg.Go(func() { m.ObserveRequest("first", []Attempt{a, b}, epochs, cfg) })
	wg.Wait()
	restarted, err := Open(m.db)
	require.NoError(t, err)
	for _, key := range []string{"model:1:one", "model:12:two"} {
		assert.Equal(t, 2, m.states[key].Samples)
		assert.Equal(t, 2, restarted.engine.Snapshot(key).Successes)
	}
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
	require.NoError(t, m.FlushObservations(t.Context()))
	var records []Incident
	require.NoError(t, m.db.Find(&records).Error)
	require.Len(t, records, 1)
	subject, body := incidentMail(records[0])
	assert.Contains(t, subject, "渠道 1 / <old> → 渠道 2 / new")
	assert.Contains(t, body, "HTTP 503")
	assert.NotContains(t, body, "<old>")
	assert.NotContains(t, body, "topsecret")
	assert.NotContains(t, body, "sk-secretlongtoken")
	assert.Contains(t, body, "&lt;old&gt;")
	assert.Contains(t, body, "切换后本次尝试成功")
	previous.Success = true
	m.RecordSwitch("r-2", previous, current)
	require.NoError(t, m.FlushObservations(t.Context()))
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
	runRecoveryFixtureUntilIdle(t, m, func(context.Context, int, string) healthkit.Evidence {
		calls++
		return oneTokenProbeReply()
	})
	assert.Equal(t, 1, calls)
	assert.Equal(t, "available", m.states["model:1:m"].Status)
	require.NoError(t, m.Action("model:1:m", "disable", 0, "manual"))
	require.NoError(t, m.applyHealthAction("model:1:m", "probe_disabled", 0, "probe all", m.states["model:1:m"].Epoch))
	runRecoveryFixtureUntilIdle(t, m, func(context.Context, int, string) healthkit.Evidence { return oneTokenProbeReply() })
	require.Equal(t, "available", m.states["model:1:m"].Status)
	require.False(t, m.engine.Snapshot("model:1:m").Manual)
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
	require.NoError(t, m.db.Where(clause.Eq{Column: "key", Value: "model:1:m"}).Find(&windows).Error)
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
	// Legacy clients can submit an explicit line or channel penalty. A failed
	// candidate must still leave the other channel for the same alias eligible.
	cfg = m.Snapshot().Config
	h := cfg.Health
	h.Scope = "both"
	cfg.Policies.Overrides = []PolicyOverride{{Scope: "line", LineID: a.LineID, Health: &h}}
	saved, err := m.Publish(m.Snapshot().Revision, cfg, 1, "legacy scope")
	require.NoError(t, err)
	assert.True(t, saved.Config.Policies.Overrides[0].CandidateHealthOnly)
	assert.Equal(t, "model", saved.Config.Policies.Overrides[0].Health.Scope)
	m.ObserveRequest("candidate-fails", []Attempt{{LineID: b.LineID, Alias: b.Alias, ChannelID: 1, Model: "m", Quality: "failure"}}, m.Epochs(b), saved.Config)
	assert.False(t, m.EligibleState(b))
	assert.True(t, m.EligibleState(alternate))
	assert.Equal(t, "available", m.states[lineKey].Status)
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

// recoveryFixture creates only synthetic native channels, never real credentials.
func recoveryFixture(t *testing.T, coverage string) (*Manager, HealthEntity) {
	t.Helper()
	m := testHealthManager(t)
	require.NoError(t, m.db.AutoMigrate(&model.Channel{}, &model.User{}))
	require.NoError(t, m.db.Create(&model.User{Id: 1, Username: "probe-admin-fixture", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}).Error)
	previous := model.DB
	model.DB = m.db
	t.Cleanup(func() { model.DB = previous })
	for id := 1; id <= 3; id++ {
		require.NoError(t, m.db.Create(&model.Channel{Id: id, Status: 1, Name: "synthetic", Key: "placeholder"}).Error)
	}
	cfg := m.Snapshot().Config
	cfg.Policies.Enabled = true
	cfg.Recovery.CoverageMode = coverage
	cfg.Recovery.Enabled = false
	ch := func(id int) routekit.Channel {
		return routekit.Channel{ID: id, Enabled: true, ModelMode: routekit.Priority, Models: []routekit.Model{{Name: "m", Enabled: true}}}
	}
	cfg.Routing.Lines = []routekit.Line{{ID: "main", Version: 1, Enabled: true, Pools: []routekit.Pool{{Alias: "a", Mode: routekit.Sequential, Channels: []routekit.Channel{ch(1), ch(2)}}, {Alias: "b", Mode: routekit.Sequential, Channels: []routekit.Channel{ch(3)}}}}}
	cfg.Policies.Overrides = []PolicyOverride{{Scope: "line", LineID: "main", Health: &cfg.Health}}
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "coverage fixture")
	require.NoError(t, err)
	for _, target := range recoveryTargets(cfg, HealthEntity{Scope: "route_line", LineID: "main"}) {
		m.Epochs(target.route())
	}
	return m, HealthEntity{Scope: "route_line", LineID: "main"}
}

func runRecoveryFixtureUntilIdle(t *testing.T, m *Manager, probe func(context.Context, int, string) healthkit.Evidence) {
	t.Helper()
	for range 30 {
		m.runRecovery(context.Background(), probe)
		var queued int64
		require.NoError(t, m.db.Model(&ProbeTask{}).Where("batch_id = ? AND status = ?", "", "queued").Count(&queued).Error)
		if queued == 0 {
			return
		}
	}
	t.Fatal("small recovery fixture did not finish within its bounded probe plan")
}
func runProbeBatchFixtureUntilIdle(t *testing.T, m *Manager, probe func(context.Context, int, string) healthkit.Evidence) {
	t.Helper()
	for range 30 {
		m.runProbeBatches(context.Background(), probe)
		var queued int64
		require.NoError(t, m.db.Model(&ProbeTask{}).Where("batch_id <> ? AND status = ?", "", "queued").Count(&queued).Error)
		if queued == 0 {
			return
		}
	}
	t.Fatal("small batch fixture did not finish within its bounded probe plan")
}

func TestPausedAutomaticProbesAllowExplicitDisabledProbe(t *testing.T) {
	m, line := recoveryFixture(t, "")
	cfg := m.Snapshot().Config
	cfg.AutomaticProbesPaused = true
	cfg.Recovery.Enabled = true
	zero := 0
	cfg.Recovery.CooldownSeconds = &zero
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "pause scheduled recovery")
	require.NoError(t, err)
	for _, target := range recoveryTargets(cfg, line) {
		m.Epochs(target.route())
	}
	target := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "b", ChannelID: 3, Model: "m"}
	penalizeRecoveryEntity(t, m, target)
	calls := 0
	probe := func(context.Context, int, string) healthkit.Evidence {
		calls++
		return oneTokenProbeReply()
	}
	m.runRecovery(context.Background(), probe)
	require.Zero(t, calls)
	epoch := m.states[target.Key()].Epoch
	require.ErrorIs(t, m.applyHealthAction(target.Key(), "probe_auto", 0, "test", epoch+1), errAutoEnableSkipped)
	require.NoError(t, m.applyHealthAction(target.Key(), "probe_auto", 0, "test", epoch))
	m.runRecovery(context.Background(), probe)
	require.Equal(t, 1, calls)
	require.Equal(t, "available", m.states[target.Key()].Status)
	cfg.AutomaticProbesPaused = false
	_, err = m.Publish(m.Snapshot().Revision, cfg, 1, "resume scheduled recovery")
	require.NoError(t, err)
	next := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "a", ChannelID: 1, Model: "m"}
	m.Epochs(routekit.Target{LineID: next.LineID, Alias: next.Alias, ChannelID: next.ChannelID, Model: next.Model})
	penalizeRecoveryEntity(t, m, next)
	m.runRecovery(context.Background(), probe)
	require.Equal(t, 2, calls)
	require.Equal(t, "available", m.states[next.Key()].Status)
}

func TestScheduledRecoveryOfSelectedManualDisables(t *testing.T) {
	m, line := recoveryFixture(t, "")
	cfg := m.Snapshot().Config
	cfg.Recovery.Enabled = true
	zero := 0
	cfg.Recovery.CooldownSeconds = &zero
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "schedule")
	require.NoError(t, err)
	for _, target := range recoveryTargets(cfg, line) {
		m.Epochs(target.route())
	}
	keys := []string{"channel:1", "model:1:m"}
	for _, key := range keys {
		require.NoError(t, m.Action(key, "enable", 0, "initialize observed state"))
		epoch := m.states[key].Epoch
		require.ErrorIs(t, m.applyHealthAction(key, "disable_selected", 0, "test", epoch+1), errAutoEnableSkipped)
		require.NoError(t, m.applyHealthAction(key, "disable_selected", 0, "test", epoch))
		require.True(t, m.engine.Snapshot(key).Manual)
	}
	calls := 0
	runRecoveryFixtureUntilIdle(t, m, func(context.Context, int, string) healthkit.Evidence {
		calls++
		return oneTokenProbeReply()
	})
	require.Equal(t, len(keys), calls)
	for _, key := range keys {
		require.Equal(t, healthkit.Available, m.engine.Snapshot(key).Phase)
	}
	var channel model.Channel
	require.NoError(t, m.db.First(&channel, 1).Error)
	require.Equal(t, common.ChannelStatusEnabled, channel.Status)
}

func TestManualProbeFailureKeepsTargetDisabled(t *testing.T) {
	m, _ := recoveryFixture(t, "")
	key := "model:1:m"
	require.NoError(t, m.Action(key, "disable", 0, "manual"))
	probe := func(evidence healthkit.Evidence) int {
		t.Helper()
		require.NoError(t, m.applyHealthAction(key, "probe_disabled", 0, "explicit", m.states[key].Epoch))
		calls := 0
		runRecoveryFixtureUntilIdle(t, m, func(context.Context, int, string) healthkit.Evidence {
			calls++
			return evidence
		})
		return calls
	}
	require.Positive(t, probe(healthkit.Evidence{Completed: true}))
	require.True(t, m.engine.Snapshot(key).Manual)
	require.Equal(t, healthkit.Disabled, m.engine.Snapshot(key).Phase)
	require.NoError(t, m.db.Model(&model.Channel{}).Where("id = ?", 1).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.Zero(t, probe(oneTokenProbeReply()))
	require.True(t, m.engine.Snapshot(key).Manual)
}

func TestProbeSlicesGiveAutomaticRecoveryATurnAndResumeAfterRestart(t *testing.T) {
	m, line := recoveryFixture(t, "")
	cfg := m.Snapshot().Config
	cfg.Recovery.Enabled = true
	zero := 0
	cfg.Recovery.CooldownSeconds = &zero
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "fair worker fixture")
	require.NoError(t, err)
	for _, target := range recoveryTargets(cfg, line) {
		m.Epochs(target.route())
	}
	candidate := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "b", ChannelID: 3, Model: "m"}
	penalizeRecoveryEntity(t, m, candidate)
	_, tasks, err := m.createProbeBatch(ProbeBatchInput{RequestID: "fair-large-inspection", Keys: []string{line.Key()}, Mode: "inspection", Reason: "synthetic fairness"}, 1)
	require.NoError(t, err)
	calls := 0
	probe := func(context.Context, int, string) healthkit.Evidence {
		calls++
		if calls > 2 {
			return oneTokenProbeReply()
		}
		return healthkit.Evidence{Completed: true}
	}
	m.runRecovery(context.Background(), probe)
	assert.Equal(t, 2, calls, "one explicit slice and one independent automatic slice must both run")
	var manual, automatic ProbeTask
	require.NoError(t, m.db.First(&manual, "id = ?", tasks[0].ID).Error)
	require.NoError(t, m.db.Where("batch_id = ? AND key = ?", "", candidate.Key()).First(&automatic).Error)
	assert.Equal(t, 1, manual.Actual)
	assert.Equal(t, 1, automatic.Actual)
	assert.Equal(t, "queued", manual.Status)
	assert.Equal(t, "queued", automatic.Status)
	assert.Zero(t, automatic.FinishedAt)
	automaticID := automatic.ID
	restarted, err := Open(m.db)
	require.NoError(t, err)
	restarted.runRecovery(context.Background(), probe)
	require.NoError(t, m.db.First(&automatic, "id = ?", automaticID).Error)
	assert.Equal(t, "recovered", automatic.Status)
	assert.Equal(t, 2, automatic.Actual, "restart resumes the same task and never repeats its reserved ordinal")
	assert.Equal(t, "available", restarted.states[candidate.Key()].Status)
	require.NoError(t, m.db.First(&manual, "id = ?", manual.ID).Error)
	assert.Equal(t, 2, manual.Actual)
	var ledger ProbeBudgetLedger
	require.NoError(t, m.db.Where("scope = ?", "global").First(&ledger).Error)
	assert.EqualValues(t, 4, ledger.Calls)
	assert.EqualValues(t, 2, ledger.Unknown, "unknown usage remains fully reserved across slice and restart")
	// A queued automatic round must not survive a later explicit enable forever.
	require.NoError(t, m.db.Model(&ProbeTask{}).Where("id = ?", automatic.ID).Update("status", "queued").Error)
	require.NoError(t, restarted.expireQueuedRecoveryTasks(restarted.Snapshot().Revision))
	require.NoError(t, m.db.First(&automatic, "id = ?", automatic.ID).Error)
	assert.Equal(t, "stale", automatic.Status)
}

func TestProbeSliceSpacingDoesNotSleepOrBlockAnotherBatch(t *testing.T) {
	m, line := recoveryFixture(t, "")
	cfg := m.Snapshot().Config
	cfg.Recovery.ProbeIntervalMS = 60000
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "spacing fixture")
	require.NoError(t, err)
	for _, id := range []string{"spacing-one", "spacing-two"} {
		_, _, err = m.createProbeBatch(ProbeBatchInput{RequestID: id, Keys: []string{line.Key()}, Mode: "inspection", Reason: "synthetic spacing"}, 1)
		require.NoError(t, err)
	}
	calls := 0
	probe := func(context.Context, int, string) healthkit.Evidence {
		calls++
		return healthkit.Evidence{Completed: true, TextPresent: true}
	}
	m.runProbeBatches(context.Background(), probe)
	m.runProbeBatches(context.Background(), probe)
	m.runProbeBatches(context.Background(), probe)
	assert.Equal(t, 2, calls, "a sleeping interval is a persisted next-run time, while the other batch gets its turn")
	var tasks []ProbeTask
	require.NoError(t, m.db.Find(&tasks).Error)
	require.Len(t, tasks, 2)
	for _, task := range tasks {
		assert.Equal(t, 1, task.Actual)
		assert.Equal(t, "queued", task.Status)
		assert.Greater(t, task.NextRunAt, time.Now().UnixMilli())
		assert.Positive(t, task.LastSliceAt)
		assert.Zero(t, task.FinishedAt)
	}
}
func penalizeRecoveryEntity(t *testing.T, m *Manager, entity HealthEntity) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.engine.Snapshot(entity.Key())
	state, event, err := m.engine.Observe(entity.Key(), healthkit.Sample{RequestID: "synthetic-fault-" + entity.Key(), Epoch: state.Epoch, At: time.Now(), Outcome: healthkit.Failure})
	require.NoError(t, err)
	require.NotNil(t, event)
	require.NoError(t, m.persistHealthLocked([]healthkit.State{state}, []healthkit.Event{*event}, "", ""))
}
func oneTokenProbeReply() healthkit.Evidence {
	input, output := int64(4), int64(1)
	return healthkit.Evidence{Completed: true, TextPresent: true, UsageSource: "upstream", InputTokens: &input, OutputTokens: &output}
}

func TestOneEligibleCandidateRestoresLineWithoutClearingItsOtherPenalties(t *testing.T) {
	for _, coverage := range []string{"", "all"} {
		t.Run("mode_"+coverage, func(t *testing.T) {
			m, line := recoveryFixture(t, coverage)
			bad := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "a", ChannelID: 1, Model: "m"}
			penalizeRecoveryEntity(t, m, bad)
			penalizeRecoveryEntity(t, m, line)
			require.NoError(t, m.Action(line.Key(), "probe", 0, "test"))
			calls := map[int]int{}
			runRecoveryFixtureUntilIdle(t, m, func(_ context.Context, id int, _ string) healthkit.Evidence {
				calls[id]++
				return oneTokenProbeReply()
			})
			assert.Zero(t, calls[1], "parent recovery must not bypass independently disabled candidate")
			assert.Equal(t, 1, calls[2]+calls[3])
			assert.Equal(t, "disabled", m.states[bad.Key()].Status)
			assert.Equal(t, "available", m.states[line.Key()].Status)
		})
	}
}
func TestProbeRestoresOnFirstValidTokenDespiteUserMinimum(t *testing.T) {
	for _, mode := range []string{"inspection", "recovery"} {
		t.Run(mode, func(t *testing.T) {
			m, line := recoveryFixture(t, "all")
			cfg := m.Snapshot().Config
			cfg.Quality.MinOutputTokens = 500
			cfg.Probes.MaxOutputTokens = 64
			_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "strict user quality")
			require.NoError(t, err)
			for _, target := range recoveryTargets(cfg, line) {
				m.Epochs(target.route())
			}
			penalizeRecoveryEntity(t, m, line)
			_, tasks, err := m.createProbeBatch(ProbeBatchInput{RequestID: "short-output", Keys: []string{line.Key()}, Mode: mode, Reason: "availability"}, 1)
			require.NoError(t, err)
			calls := 0
			reply := oneTokenProbeReply()
			runProbeBatchFixtureUntilIdle(t, m, func(context.Context, int, string) healthkit.Evidence {
				calls++
				return reply
			})
			assert.Equal(t, 1, calls)
			assert.Equal(t, "available", m.states[line.Key()].Status)
			var a ProbeAttempt
			require.NoError(t, m.db.Where("task_id = ?", tasks[0].ID).First(&a).Error)
			assert.Equal(t, "success", a.Outcome)
			assert.Equal(t, "output_tokens_below_minimum", healthkit.Assess(qualityRule(cfg.Quality), reply).Primary)
		})
	}
}
func TestProbeBatchPauseResumeCancelRetainsUnknownAndNeverReplays(t *testing.T) {
	m, line := recoveryFixture(t, "")
	input := ProbeBatchInput{RequestID: "batch-control", Keys: []string{line.Key()}, Mode: "inspection", Reason: "synthetic batch"}
	batch, tasks, err := m.createProbeBatch(input, 1)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	again, _, err := m.createProbeBatch(input, 1)
	require.NoError(t, err)
	assert.Equal(t, batch.ID, again.ID)
	conflict := input
	conflict.Reason = "different"
	_, _, err = m.createProbeBatch(conflict, 1)
	require.Error(t, err)
	calls := 0
	m.runProbeBatches(context.Background(), func(context.Context, int, string) healthkit.Evidence {
		calls++
		require.NoError(t, m.controlProbeBatch(batch.ID, "pause", "pause from first callback", 1))
		return healthkit.Evidence{Completed: true, TextPresent: true}
	})
	assert.Equal(t, 1, calls)
	var task ProbeTask
	require.NoError(t, m.db.First(&task, "id = ?", tasks[0].ID).Error)
	assert.Equal(t, "paused", task.Status)
	assert.Equal(t, 1, task.Actual)
	var attempt ProbeAttempt
	require.NoError(t, m.db.Where("task_id = ?", task.ID).First(&attempt).Error)
	assert.Equal(t, "unknown_usage", attempt.Status)
	require.NoError(t, m.controlProbeBatch(batch.ID, "resume", "continue", 1))
	m.runProbeBatches(context.Background(), func(context.Context, int, string) healthkit.Evidence {
		calls++
		require.NoError(t, m.controlProbeBatch(batch.ID, "cancel", "cancel from second callback", 1))
		return healthkit.Evidence{Completed: true, TextPresent: true}
	})
	assert.Equal(t, 2, calls, "resume advances beyond the already reserved ordinal")
	require.NoError(t, m.db.First(&task, "id = ?", task.ID).Error)
	assert.Equal(t, "cancelled", task.Status)
	assert.Equal(t, 2, task.Actual)
	var ledger ProbeBudgetLedger
	require.NoError(t, m.db.First(&ledger, "id = ?", probeLedgerID(attempt.Day, "global")).Error)
	assert.Equal(t, int64(2), ledger.Calls)
	assert.Equal(t, int64(2), ledger.Unknown)
	assert.Equal(t, 2*attempt.ReservedTokens, ledger.Tokens)
	assert.Equal(t, "available", m.states[line.Key()].Status, "unknown usage on an available line is not a user failure")
	require.Error(t, m.controlProbeBatch(batch.ID, "resume", "must reject cancelled batch", 1))
	restarted, err := Open(m.db)
	require.NoError(t, err)
	restarted.runProbeBatches(context.Background(), func(context.Context, int, string) healthkit.Evidence {
		t.Fatal("cancelled probes must never replay")
		return healthkit.Evidence{}
	})
	input.RequestID = "revoked-administrator"
	_, tasks, err = m.createProbeBatch(input, 1)
	require.NoError(t, err)
	require.NoError(t, m.db.Model(&model.User{}).Where("id = ?", 1).Update("role", common.RoleCommonUser).Error)
	m.runProbeBatches(context.Background(), func(context.Context, int, string) healthkit.Evidence {
		t.Fatal("revoked administrator must not dispatch a queued probe")
		return healthkit.Evidence{}
	})
	var revoked ProbeTask
	require.NoError(t, m.db.First(&revoked, "id = ?", tasks[0].ID).Error)
	assert.Equal(t, "permission_blocked", revoked.Status)
	assert.Zero(t, revoked.Actual)
}

func TestInspectionRecoveryRequiresEvidenceOfAUsableReply(t *testing.T) {
	zero, one := int64(0), int64(1)
	for _, tc := range []struct {
		name     string
		evidence healthkit.Evidence
		recovers bool
	}{
		{"complete text without reported usage", healthkit.Evidence{Completed: true, TextPresent: true}, true},
		{"reported zero with text", healthkit.Evidence{Completed: true, TextPresent: true, OutputTokens: &zero, UsageSource: "upstream"}, false},
		{"empty reply with missing usage", healthkit.Evidence{Completed: true}, false},
		{"usage only", healthkit.Evidence{Completed: true, OutputTokens: &one, UsageSource: "upstream"}, false},
		{"partial observation", healthkit.Evidence{Completed: true, TextPresent: true, ObservationIncomplete: true}, false},
		{"unfinished", healthkit.Evidence{TextPresent: true, OutputTokens: &one, UsageSource: "upstream"}, false},
		{"upstream error", healthkit.Evidence{Completed: true, TextPresent: true, Error: "provider error", Attribution: "upstream"}, false},
		{"cancelled", healthkit.Evidence{Completed: true, TextPresent: true, Cancelled: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := recoveryFixture(t, "")
			entity := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "b", ChannelID: 3, Model: "m"}
			penalizeRecoveryEntity(t, m, entity)
			_, tasks, err := m.createProbeBatch(ProbeBatchInput{RequestID: "validate-reply", Keys: []string{entity.Key()}, Mode: "inspection", Reason: "availability"}, 1)
			require.NoError(t, err)
			m.runProbeBatches(context.Background(), func(context.Context, int, string) healthkit.Evidence {
				return tc.evidence
			})
			var attempt ProbeAttempt
			require.NoError(t, m.db.Where("task_id = ?", tasks[0].ID).First(&attempt).Error)
			assert.Equal(t, tc.recovers, attempt.Outcome == "success")
			assert.Equal(t, tc.recovers, m.states[entity.Key()].Status == "available")
			if tc.evidence.OutputTokens == nil {
				assert.Nil(t, attempt.OutputTokens)
				assert.Equal(t, "unknown_usage", attempt.Status)
				assert.Equal(t, attempt.ReservedTokens, attempt.AccountedTokens)
			}
		})
	}
}

func TestInspectionInFlightCannotUndoManualDisable(t *testing.T) {
	m, _ := recoveryFixture(t, "")
	target := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "a", ChannelID: 1, Model: "m"}
	penalizeRecoveryEntity(t, m, target)
	input := ProbeBatchInput{RequestID: "manual-during-probe", Keys: []string{target.Key()}, Mode: "inspection", Reason: "availability"}
	_, _, err := m.createProbeBatch(input, 1)
	require.NoError(t, err)
	m.runProbeBatches(context.Background(), func(context.Context, int, string) healthkit.Evidence {
		require.NoError(t, m.Action(target.Key(), "disable", 0, "manual override"))
		return oneTokenProbeReply()
	})
	state := m.engine.Snapshot(target.Key())
	assert.True(t, state.Manual)
	assert.Equal(t, healthkit.Disabled, state.Phase)
	input.RequestID = "manually-disabled"
	_, _, err = m.createProbeBatch(input, 1)
	require.NoError(t, err)
	runProbeBatchFixtureUntilIdle(t, m, func(context.Context, int, string) healthkit.Evidence { return oneTokenProbeReply() })
	require.Equal(t, healthkit.Available, m.engine.Snapshot(target.Key()).Phase)
}

func TestRecoveryEmptyAliasAndCooldownConfiguration(t *testing.T) {
	m, line := recoveryFixture(t, "")
	cfg := m.Snapshot().Config
	cfg.Routing.Lines[0].Pools[1].Channels[0].Enabled = false
	zero := 0
	cfg.Recovery.CooldownSeconds = &zero
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "disabled entry")
	require.NoError(t, err)
	for _, target := range recoveryTargets(cfg, line) {
		m.Epochs(target.route())
	}
	penalizeRecoveryEntity(t, m, line)
	require.NoError(t, m.Action(line.Key(), "probe", 0, "coverage"))
	runRecoveryFixtureUntilIdle(t, m, func(context.Context, int, string) healthkit.Evidence {
		return oneTokenProbeReply()
	})
	assert.Equal(t, "available", m.states[line.Key()].Status, "a usable candidate restores the line despite an empty alias")
	assert.Zero(t, healthRule(cfg, 1).CooldownSeconds)
	cfg.Recovery.CooldownSeconds = nil
	assert.Equal(t, 60, healthRule(cfg, 1).CooldownSeconds, "legacy missing cooldown keeps 60 seconds")
	negative := -1
	cfg.Recovery.CooldownSeconds = &negative
	assert.Error(t, cfg.Validate())
}

func TestRecoveryBatchResumeAfterRestartRetainsEpochAndAttempts(t *testing.T) {
	m, line := recoveryFixture(t, "")
	penalizeRecoveryEntity(t, m, line)
	batch, tasks, err := m.createProbeBatch(ProbeBatchInput{RequestID: "restart-coverage", Keys: []string{line.Key()}, Mode: "recovery", Reason: "restart fixture"}, 1)
	require.NoError(t, err)
	calls := 0
	m.runProbeBatches(context.Background(), func(context.Context, int, string) healthkit.Evidence {
		calls++
		require.NoError(t, m.controlProbeBatch(batch.ID, "pause", "pause before restart", 1))
		return healthkit.Evidence{Completed: true}
	})
	require.Equal(t, 1, calls)
	before := m.engine.Snapshot(line.Key())
	require.Equal(t, healthkit.Disabled, before.Phase)
	restarted, err := Open(m.db)
	require.NoError(t, err)
	after := restarted.engine.Snapshot(line.Key())
	assert.Equal(t, before.Phase, after.Phase)
	assert.Equal(t, before.Epoch, after.Epoch)
	require.NoError(t, restarted.controlProbeBatch(batch.ID, "resume", "continue after restart", 1))
	runProbeBatchFixtureUntilIdle(t, restarted, func(context.Context, int, string) healthkit.Evidence {
		calls++
		return oneTokenProbeReply()
	})
	assert.Equal(t, "available", restarted.states[line.Key()].Status)
	var task ProbeTask
	require.NoError(t, m.db.First(&task, "id = ?", tasks[0].ID).Error)
	assert.Equal(t, "recovered", task.Status)
	assert.Equal(t, 2, calls, "resume continues after the persisted unsuccessful attempt")
	assert.Equal(t, calls, task.Actual)
	assert.Less(t, calls, task.Planned, "a successful probe ends the remaining plan")
}

func TestProbeHTTPPaginationReconcileAndMissingTokenIsRejected(t *testing.T) {
	m, line := recoveryFixture(t, "")
	previous := Default
	Default = m
	t.Cleanup(func() { Default = previous })
	engine := gin.New()
	registerProbeHTTP(engine.Group("/"))
	for i := 0; i < 3; i++ {
		_, _, err := m.createProbeBatch(ProbeBatchInput{RequestID: fmt.Sprintf("http-%d", i), Keys: []string{line.Key()}, Mode: "inspection", Reason: "fixture"}, 1)
		require.NoError(t, err)
	}
	response := matrixHTTP(t, engine, "GET", "/probes/tasks?page=2&page_size=2", nil)
	var list struct {
		Success bool        `json:"success"`
		Data    []ProbeTask `json:"data"`
		Meta    struct {
			Total    int64 `json:"total"`
			Page     int   `json:"page"`
			PageSize int   `json:"page_size"`
		} `json:"meta"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &list))
	require.True(t, list.Success)
	assert.Equal(t, int64(3), list.Meta.Total)
	assert.Equal(t, 2, list.Meta.Page)
	require.Len(t, list.Data, 1)
	response = matrixHTTP(t, engine, "GET", "/probes/tasks?page_size=201", nil)
	assert.Contains(t, response.Body.String(), `"success":false`)
	response = matrixHTTP(t, engine, "GET", "/probes/budgets?day=not-a-date", nil)
	assert.Contains(t, response.Body.String(), `"success":false`)
	task := ProbeTask{ID: "http-unknown", Key: line.Key(), Status: "running"}
	require.NoError(t, m.db.Create(&task).Error)
	a, err := m.reserveProbe(task, line, "m", 1, 0, DefaultProbeConfig(), time.Now())
	require.NoError(t, err)
	require.NoError(t, m.completeProbe(a, healthkit.Evidence{}, healthkit.Unknown))
	response = matrixHTTP(t, engine, "POST", "/probes/reconcile", gin.H{"id": a.ID, "reason": "missing tokens"})
	assert.Contains(t, response.Body.String(), `"success":false`)
	response = matrixHTTP(t, engine, "GET", "/probes/attempts?status=unknown_usage&page_size=1", nil)
	assert.Contains(t, response.Body.String(), `"total":1`)
	response = matrixHTTP(t, engine, "POST", "/probes/reconcile", gin.H{"id": a.ID, "tokens": 7, "reason": "verified by vendor"})
	assert.Contains(t, response.Body.String(), `"success":true`)
	var ledger ProbeBudgetLedger
	require.NoError(t, m.db.First(&ledger, "id = ?", probeLedgerID(a.Day, "global")).Error)
	assert.Equal(t, int64(7), ledger.Tokens)
	assert.Zero(t, ledger.Unknown)
}

func TestNativeHealthContextAndCASPreserveConcurrentManualDisable(t *testing.T) {
	m := testHealthManager(t)
	require.NoError(t, m.db.AutoMigrate(&model.Channel{}))
	previous := model.DB
	model.DB = m.db
	t.Cleanup(func() { model.DB = previous })
	channel := model.Channel{Id: 1, Status: common.ChannelStatusAutoDisabled, Key: "placeholder", Name: "CAS fixture"}
	require.NoError(t, m.db.Create(&channel).Error)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	written, err := model.UpdateChannelOtherInfoContext(ctx, 1, func(*model.Channel) (map[string]any, error) {
		t.Fatal("cancelled DB context reached mutation")
		return nil, nil
	})
	assert.ErrorIs(t, err, context.Canceled)
	assert.False(t, written)
	lock := model.GetChannelPollingLock(1)
	lock.Lock()
	assert.ErrorIs(t, model.LockChannelMutexContext(ctx, lock), context.Canceled)
	lock.Unlock()
	var modified atomic.Bool
	require.NoError(t, m.db.Callback().Query().After("gorm:query").Register("test:manual_status_only", func(tx *gorm.DB) {
		if tx.Statement.Table == "channels" && modified.CompareAndSwap(false, true) {
			require.NoError(t, m.db.Model(&model.Channel{}).Where("id = ?", 1).Update("status", common.ChannelStatusManuallyDisabled).Error)
		}
	}))
	t.Cleanup(func() { _ = m.db.Callback().Query().Remove("test:manual_status_only") })
	written, err = model.UpdateChannelOtherInfoContext(context.Background(), 1, func(c *model.Channel) (map[string]any, error) {
		if c.Status == common.ChannelStatusManuallyDisabled {
			return nil, nil
		}
		return map[string]any{"status": common.ChannelStatusEnabled}, nil
	})
	require.NoError(t, err)
	assert.False(t, written)
	var stored model.Channel
	require.NoError(t, m.db.First(&stored, 1).Error)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, stored.Status)
	stored.SetOtherInfo(map[string]any{"status_reason": nativeHealthOwner + "channel:1:1"})
	require.NoError(t, m.db.Model(&model.Channel{}).Where("id = ?", 1).Update("other_info", stored.OtherInfo).Error)
	for _, phase := range []healthkit.Phase{healthkit.Available, healthkit.Disabled, healthkit.Forced} {
		state := healthkit.State{Key: "channel:1", Epoch: 2, Phase: phase}
		m.states[state.Key] = StateRecord{Key: state.Key, Epoch: state.Epoch, Status: string(state.Phase)}
		m.syncNativeHealth(state, false)
		require.NoError(t, m.db.First(&stored, 1).Error)
		assert.Equal(t, common.ChannelStatusManuallyDisabled, stored.Status, "old owner marker must not override status-only manual stop")
	}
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
	verifyProbeBatchDatabaseContract(t, restarted)
}

func verifyProbeBatchDatabaseContract(t *testing.T, m *Manager) {
	t.Helper()
	batch := ProbeBatch{ID: "matrix-batch", Status: "active", Mode: "inspection", Total: 1, CreatedAt: 1, UpdatedAt: 1}
	entity := HealthEntity{Scope: "model", ChannelID: 98765, Model: "batch-matrix"}
	task := ProbeTask{ID: "matrix-batch-task", BatchID: batch.ID, Mode: "inspection", Key: entity.Key(), Status: "queued"}
	require.NoError(t, m.db.Create(&batch).Error)
	require.NoError(t, m.db.Create(&task).Error)
	require.NoError(t, m.controlProbeBatch(batch.ID, "pause", "matrix pause", 1))
	_, err := m.reserveProbe(task, entity, entity.Model, entity.ChannelID, 0, DefaultProbeConfig(), time.Date(2040, 3, 2, 12, 0, 0, 0, time.UTC))
	require.Error(t, err)
	require.NoError(t, m.controlProbeBatch(batch.ID, "resume", "matrix resume", 1))
	require.NoError(t, m.db.Model(&ProbeTask{}).Where("id = ?", task.ID).Update("status", "running").Error)
	a, err := m.reserveProbe(task, entity, entity.Model, entity.ChannelID, 0, DefaultProbeConfig(), time.Date(2040, 3, 2, 12, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.NoError(t, m.completeProbe(a, healthkit.Evidence{}, healthkit.Unknown))
	task.NextRunAt = time.Now().Add(time.Minute).UnixMilli()
	require.NoError(t, m.finishProbeSlice(task, "queued", "matrix fair slice"))
	require.NoError(t, Migrate(m.db))
	var sliced ProbeTask
	require.NoError(t, m.db.First(&sliced, "id = ?", task.ID).Error)
	assert.Equal(t, "queued", sliced.Status)
	assert.Equal(t, task.NextRunAt, sliced.NextRunAt)
	assert.Positive(t, sliced.LastSliceAt)
	assert.Zero(t, sliced.FinishedAt)
	staleAuto := ProbeTask{ID: "matrix-stale-auto-slice", Key: "model:98765:removed", Status: "queued", Revision: m.Snapshot().Revision}
	require.NoError(t, m.db.Create(&staleAuto).Error)
	require.NoError(t, m.expireQueuedRecoveryTasks(m.Snapshot().Revision))
	require.NoError(t, m.db.First(&staleAuto, "id = ?", staleAuto.ID).Error)
	assert.Equal(t, "stale", staleAuto.Status)
	require.NoError(t, m.controlProbeBatch(batch.ID, "cancel", "matrix cancel", 1))
	var ledger ProbeBudgetLedger
	require.NoError(t, m.db.First(&ledger, "id = ?", probeLedgerID(a.Day, "global")).Error)
	assert.Equal(t, int64(1), ledger.Calls)
	assert.Equal(t, int64(1), ledger.Unknown)
	require.NoError(t, m.reconcileProbeUsage(a.ID, 9, "matrix reconciliation"))
	batch.ID = "matrix-batch-finished"
	require.NoError(t, m.db.Create(&batch).Error)
	require.NoError(t, m.finishProbeBatches())
	var finished ProbeBatch
	require.NoError(t, m.db.First(&finished, "id = ?", batch.ID).Error)
	assert.Equal(t, "completed", finished.Status)
	var cancelled ProbeBatch
	require.NoError(t, m.db.First(&cancelled, "id = ?", "matrix-batch").Error)
	assert.Equal(t, "cancelled", cancelled.Status)
	previous := Default
	Default = m
	defer func() { Default = previous }()
	engine := gin.New()
	registerProbeHTTP(engine.Group("/"))
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest("GET", "/probes/tasks?batch_id=matrix-batch&page=1&page_size=1", nil))
	assert.Contains(t, response.Body.String(), `"total":1`)
	assert.Contains(t, response.Body.String(), `"status":"cancelled"`)
}
func TestEnableFilteredAutoDisabled(t *testing.T) {
	m := testHealthManager(t)
	require.NoError(t, m.db.AutoMigrate(&model.Channel{}))
	old := model.DB
	model.DB = m.db
	t.Cleanup(func() { model.DB = old })
	require.NoError(t, m.db.Create(&model.Channel{Id: 1, Status: common.ChannelStatusEnabled, Key: "fixture"}).Error)
	const key = "model:1:m"
	penalize := func(id string) uint64 {
		epochs := m.Epochs(routekit.Target{ChannelID: 1, Model: "m"})
		m.ObserveRequest(id, []Attempt{{ChannelID: 1, Model: "m", Quality: "failure"}}, epochs, m.Snapshot().Config)
		return m.states[key].Epoch
	}
	enable := func(epoch uint64) error { return m.applyHealthAction(key, "enable_auto", 0, "batch", epoch) }
	first := penalize("one")
	require.True(t, m.states[key].automaticallyDisabled())
	require.NoError(t, enable(first))
	require.Equal(t, "available", m.states[key].Status)
	require.ErrorIs(t, enable(first), errAutoEnableSkipped)
	next := penalize("two")
	require.ErrorIs(t, enable(first), errAutoEnableSkipped)
	require.NoError(t, m.db.Model(&model.Channel{}).Where("id = 1").Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.ErrorIs(t, enable(next), errAutoEnableSkipped)
	require.NoError(t, m.db.Model(&model.Channel{}).Where("id = 1").Update("status", common.ChannelStatusEnabled).Error)
	require.NoError(t, m.Action(key, "disable", 0, "manual"))
	require.False(t, m.states[key].automaticallyDisabled())
	require.ErrorIs(t, enable(m.states[key].Epoch), errAutoEnableSkipped)
	require.Equal(t, "disabled", m.states[key].Status)
}
