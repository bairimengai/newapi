package linemanager

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

func observedResult(id string, target routekit.Target, outcome healthkit.Outcome) Trace {
	return Trace{ID: id, ClosedNS: time.Now().UnixNano(), Attempts: []Attempt{{
		Number: 1, LineID: target.LineID, Alias: target.Alias, ChannelID: target.ChannelID, Model: target.Model,
		Phase: "completed", Quality: string(outcome), Success: outcome == healthkit.Success,
	}}}
}

func TestAsyncHealthCommitsIndependentCausesAndSkipsStaleSamples(t *testing.T) {
	m := testHealthManager(t)
	cfg := m.Snapshot().Config
	a := routekit.Target{ChannelID: 1, Model: "a"}
	b := routekit.Target{ChannelID: 1, Model: "b"}
	c := routekit.Target{ChannelID: 1, Model: "c"}
	aa, bb, cc := m.observationEpochs(a, cfg), m.observationEpochs(b, cfg), m.observationEpochs(c, cfg)
	require.Empty(t, m.States(), "tagging a cold request must not create persisted health rows")

	m.healthChanges.Lock()
	unlock := sync.OnceFunc(m.healthChanges.Unlock)
	defer unlock()
	submitted := make(chan struct{})
	go func() {
		defer close(submitted)
		m.queueHealth(observedResult("fail-a", a, healthkit.Failure), aa, cfg)
		m.queueHealth(observedResult("fail-b", b, healthkit.Failure), bb, cfg)
		rescued := observedResult("rescued", c, healthkit.Failure)
		rescued.Attempts = append(rescued.Attempts, observedResult("rescued", c, healthkit.Success).Attempts...)
		m.queueHealth(rescued, cc, cfg)
		m.queueHealth(rescued, cc, cfg)
	}()
	select {
	case <-submitted:
	case <-time.After(3 * time.Second):
		t.Fatal("observation producer waited on a health writer")
	}
	assert.True(t, m.eligibleForRelay(a))
	assert.True(t, m.eligibleForRelay(b))
	unlock()
	require.NoError(t, m.FlushObservations(t.Context()))
	assert.False(t, m.eligibleForRelay(a))
	assert.False(t, m.eligibleForRelay(b))
	assert.True(t, m.eligibleForRelay(c))
	m.queueHealth(observedResult("late-a", a, healthkit.Success), aa, cfg)
	stale := observedResult("old-c", c, healthkit.Failure)
	stale.ClosedNS = time.Now().Add(-time.Hour).UnixNano()
	m.queueHealth(stale, cc, cfg)
	require.NoError(t, m.FlushObservations(t.Context()))
	var events []Incident
	require.NoError(t, m.db.Where("kind = ?", "automatic_penalty").Order("request_id").Find(&events).Error)
	require.Len(t, events, 2)
	assert.Equal(t, "fail-a", events[0].RequestID)
	assert.Equal(t, "model:1:a", events[0].Key)
	assert.Equal(t, "fail-b", events[1].RequestID)
	assert.Equal(t, "model:1:b", events[1].Key)
	assert.Equal(t, 1, m.states["model:1:a"].Samples)
	assert.Equal(t, 1, m.states["model:1:c"].Samples)
	assert.Zero(t, m.states["model:1:c"].Failures)
}

func TestAsyncHealthRestartsOnlyIncompleteWindows(t *testing.T) {
	m := testHealthManager(t)
	cfg := m.Snapshot().Config
	a := routekit.Target{ChannelID: 1, Model: "a"}
	b := routekit.Target{ChannelID: 1, Model: "b"}
	aa, bb := m.observationEpochs(a, cfg), m.observationEpochs(b, cfg)
	m.queueHealth(observedResult("warm-a", a, healthkit.Success), aa, cfg)
	m.queueHealth(observedResult("warm-b", b, healthkit.Success), bb, cfg)
	require.NoError(t, m.FlushObservations(t.Context()))
	q := &m.writers.health
	budget := q.byteLimit
	q.byteLimit = 1
	m.queueHealth(observedResult("over-budget", a, healthkit.Success), aa, cfg)
	require.NoError(t, m.FlushObservations(t.Context()))
	q.byteLimit = budget
	assert.EqualValues(t, 1, q.stats().Dropped)
	assert.Zero(t, m.states["model:1:a"].Samples)
	assert.Greater(t, m.states["model:1:a"].Epoch, aa["model:1:a"])
	assert.Equal(t, 1, m.states["model:1:b"].Samples)
	assert.Equal(t, bb["model:1:b"], m.states["model:1:b"].Epoch)
	m.queueHealth(observedResult("late-failure", a, healthkit.Failure), aa, cfg)
	require.NoError(t, m.FlushObservations(t.Context()))
	assert.True(t, m.eligibleForRelay(a))

	// A failed outbox transaction cannot publish a penalty. Its sample
	// window must be discarded before processing further observations.
	aa = m.observationEpochs(a, cfg)
	require.NoError(t, m.db.Migrator().DropTable(&Incident{}))
	m.queueHealth(observedResult("rolled-back", a, healthkit.Failure), aa, cfg)
	require.NoError(t, m.FlushObservations(t.Context()))
	assert.EqualValues(t, 1, q.stats().Failed)
	assert.True(t, m.eligibleForRelay(a))
	assert.False(t, m.engine.Snapshot("model:1:a").Complete)
	require.NoError(t, m.db.AutoMigrate(&Incident{}))
	m.queueHealth(observedResult("late", a, healthkit.Failure), aa, cfg)
	m.queueHealth(observedResult("fresh", a, healthkit.Success), m.observationEpochs(a, cfg), cfg)
	require.NoError(t, m.FlushObservations(t.Context()))
	restarted, err := Open(m.db)
	require.NoError(t, err)
	state := restarted.engine.Snapshot("model:1:a")
	assert.True(t, state.Complete)
	assert.Equal(t, healthkit.Available, state.Phase)
	require.Len(t, state.Samples, 1)
	assert.Equal(t, "fresh", state.Samples[0].RequestID)
	assert.Contains(t, m.MonitorMetrics(t.Context()), "newapi_line_queue_dropped_total{queue=\"health\"} 1")
}

func TestAsyncDiagnosticOverflowNeverBlocksOrStrandsRunningTrace(t *testing.T) {
	m := runtimeSnapshotManager(t)
	q := &m.writers.diagnostics
	q.limit, q.byteLimit = 1, 4096
	c, _, err := beginSnapshotRequest(t, "vip", 7, []string{"vip"})
	require.NoError(t, err)
	r := RequestOf(c)
	require.NotNil(t, r)
	_, err = r.Next(c)
	require.NoError(t, err)
	id := c.GetString(common.RequestIdKey)
	running := r.progressTrace(c)
	running.Attempts = []Attempt{{Number: 1, Phase: "running", ChannelID: r.Target.ChannelID, Model: r.Target.Model}}
	require.NoError(t, r.saveProgress(running))
	require.NoError(t, m.FlushObservations(t.Context()))
	pending, err := m.TraceDetail(id)
	require.NoError(t, err)
	require.Len(t, pending.Attempts, 1)
	require.Equal(t, "running", pending.Status)
	second, channel, err := beginSnapshotRequest(t, "vip", 7, []string{"vip"})
	require.NoError(t, err)
	require.NotNil(t, channel)
	other := RequestOf(second)
	require.NotNil(t, other)
	_, err = other.Next(second)
	require.NoError(t, err)
	other.Attempts = observedResult("", other.Target, healthkit.Success).Attempts
	other.Finish(second)
	assert.EqualValues(t, 1, m.writers.active.Load())
	r.Attempts = observedResult("", r.Target, healthkit.Success).Attempts
	r.Attempts[0].ChannelName = strings.Repeat("x", q.byteLimit)
	r.Finish(c)
	r.Finish(c)
	require.NoError(t, m.FlushObservations(t.Context()))
	stored, err := m.TraceDetail(id)
	require.NoError(t, err)
	assert.Equal(t, "success", stored.Status)
	assert.True(t, stored.DetailsExpired)
	assert.Empty(t, stored.Attempts)
	assert.Equal(t, pending.RegisteredNS, stored.RegisteredNS)
	assert.GreaterOrEqual(t, stored.ClosedNS, stored.RegisteredNS)
	require.NotNil(t, stored.StartConcurrency)
	assert.EqualValues(t, 1, *stored.StartConcurrency)
	var attempts int64
	require.NoError(t, m.db.Model(&AttemptRecord{}).Where("phase = ?", "running").Count(&attempts).Error)
	assert.Zero(t, attempts)
	stats := q.stats()
	assert.Zero(t, stats.Reserved)
	assert.Zero(t, stats.Bytes)
	assert.GreaterOrEqual(t, stats.Dropped, uint64(2))
	assert.Zero(t, m.writers.active.Load())
	states := m.States()
	require.Len(t, states, 1)
	assert.Equal(t, 2, states[0].Samples, "diagnostic saturation must not discard health samples")
}

func TestAsyncSpoolRestoresOriginalTimesAndDoesNotReplayHealth(t *testing.T) {
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", t.TempDir())
	m := runtimeSnapshotManager(t)
	c, _, err := beginSnapshotRequest(t, "vip", 7, []string{"vip"})
	require.NoError(t, err)
	r := RequestOf(c)
	require.NotNil(t, r)
	_, err = r.Next(c)
	require.NoError(t, err)
	require.NoError(t, m.FlushObservations(t.Context()))
	var fail atomic.Bool
	fail.Store(true)
	require.NoError(t, m.db.Callback().Update().Before("gorm:update").Register("test:offline_trace", func(tx *gorm.DB) {
		if tx.Statement.Table == (Trace{}).TableName() && fail.Swap(false) {
			_ = tx.AddError(errors.New("trace update unavailable"))
		}
	}))
	r.Attempts = observedResult("", r.Target, healthkit.Success).Attempts
	first := int64(13)
	r.Attempts[0].FirstPacketMS = &first
	r.Attempts[0].Error = "Authorization=hidden-secret"
	before := time.Now().UnixNano()
	r.Finish(c)
	after := time.Now().UnixNano()
	first = 71
	r.Attempts[0].Success = false
	require.NoError(t, m.FlushObservations(t.Context()))
	assert.Equal(t, 1, m.SpoolStatus().Pending)
	restarted, err := Open(m.db)
	require.NoError(t, err)
	require.NoError(t, restarted.ReplayTraceSpool(10))
	require.NoError(t, restarted.ReplayTraceSpool(10))
	assert.Zero(t, restarted.SpoolStatus().Pending)
	detail, err := restarted.TraceDetail(c.GetString(common.RequestIdKey))
	require.NoError(t, err)
	assert.Equal(t, "success", detail.Status)
	assert.Equal(t, r.local.registered, detail.RegisteredNS)
	assert.GreaterOrEqual(t, detail.ClosedNS, before)
	assert.LessOrEqual(t, detail.ClosedNS, after)
	require.Len(t, detail.Attempts, 1)
	assert.True(t, detail.Attempts[0].Success)
	assert.NotContains(t, detail.Attempts[0].Error, "hidden-secret")
	require.NotNil(t, detail.Attempts[0].FirstPacketMS)
	assert.EqualValues(t, 13, *detail.Attempts[0].FirstPacketMS)
	states := restarted.States()
	require.Len(t, states, 1)
	assert.Equal(t, 1, states[0].Samples)
}

func TestAsyncFinalFailureWithFullSpoolClosesOnlyItsOwnTrace(t *testing.T) {
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", t.TempDir())
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_MAX_FILES", "1")
	m := runtimeSnapshotManager(t)
	require.NoError(t, m.enqueueSpool(traceSpoolEnvelope{Version: 1, CreatedAt: time.Now().Unix(), Trace: Trace{ID: "already-on-disk", Status: "failed"}}, ""))
	require.Error(t, m.AdmitDiagnostics())
	c, ch, err := beginSnapshotRequest(t, "vip", 7, []string{"vip"})
	require.NoError(t, err, "a full spool must not gate standalone dispatch")
	require.NotNil(t, ch)
	r := RequestOf(c)
	_, err = r.Next(c)
	require.NoError(t, err)
	running := r.progressTrace(c)
	running.Attempts = []Attempt{{Number: 1, Phase: "running"}}
	require.NoError(t, r.saveProgress(running))
	require.NoError(t, m.FlushObservations(t.Context()))
	var fail atomic.Bool
	fail.Store(true)
	require.NoError(t, m.db.Callback().Update().Before("gorm:update").Register("test:fail_final", func(tx *gorm.DB) {
		if tx.Statement.Table == (Trace{}).TableName() && fail.Swap(false) {
			_ = tx.AddError(errors.New("trace offline"))
		}
	}))
	r.Attempts = observedResult("", r.Target, healthkit.Success).Attempts
	r.Finish(c)
	require.NoError(t, m.FlushObservations(t.Context()))
	require.Equal(t, 1, m.writers.unclosedCount())
	assert.Equal(t, 1, m.SpoolStatus().Pending)
	assert.EqualValues(t, 1, m.SpoolStatus().Lost)
	// Neither an unrelated registration nor a late progress snapshot can
	// overwrite this request's terminal result.
	conflict := running
	conflict.RegisteredNS = r.local.registered + 1
	conflict.Status = "failed"
	require.ErrorIs(t, m.SaveTrace(conflict), ErrDiagnosticConflict)
	require.NoError(t, m.closeLostTraces(t.Context()))
	assert.Zero(t, m.writers.unclosedCount())
	detail, err := m.TraceDetail(running.ID)
	require.NoError(t, err)
	assert.Equal(t, "unknown", detail.Status)
	assert.Positive(t, detail.ClosedNS)
	require.Len(t, detail.Attempts, 1)
	assert.Equal(t, "unknown", detail.Attempts[0].Phase)
	running.RegisteredNS = r.local.registered
	require.ErrorIs(t, m.SaveTrace(running), ErrDiagnosticConflict)
	assert.True(t, m.eligibleForRelay(r.Target))
}

func TestAsyncHealthDiscardsOldRulesAndRespectsManualStops(t *testing.T) {
	m := runtimeSnapshotManager(t)
	target := routekit.Target{ChannelID: 1, Model: "actual-1"}
	key := "model:1:actual-1"
	old := m.Snapshot()
	epoch := m.observationEpochs(target, old.Config)
	cfg := m.Snapshot().Config
	cfg.Health.MinSamples++
	_, err := m.Publish(old.Revision, cfg, 1, "change health rule")
	require.NoError(t, err)
	m.queueHealth(observedResult("old-rule", target, healthkit.Failure), epoch, old.Config)
	require.NoError(t, m.FlushObservations(t.Context()))
	require.Empty(t, m.States())
	fresh := m.observationEpochs(target, cfg)
	m.queueHealth(observedResult("new-rule", target, healthkit.Success), fresh, cfg)
	require.NoError(t, m.FlushObservations(t.Context()))
	require.NoError(t, m.Action(key, "disable", 0, "operator"))
	m.queueHealth(observedResult("in-flight", target, healthkit.Success), fresh, cfg)
	require.NoError(t, m.FlushObservations(t.Context()))
	assert.False(t, m.eligibleForRelay(target))
	assert.True(t, m.engine.Snapshot(key).Manual)
	require.NoError(t, m.Action(key, "enable", 0, "operator"))
	now := time.Now()
	state, event := m.engine.Force(key, now.Add(-time.Minute), now.Add(-time.Hour))
	m.mu.Lock()
	err = m.persistHealthLocked([]healthkit.State{state}, []healthkit.Event{*event}, "", "")
	m.mu.Unlock()
	require.NoError(t, err)
	assert.True(t, m.eligibleForRelay(target))
	afterExpiry := m.observationEpochs(target, cfg)
	assert.Equal(t, state.Epoch+1, afterExpiry[key])
	assert.Equal(t, "forced", m.states[key].Status, "selection must not perform synchronous expiry SQL")
	m.queueHealth(observedResult("expired", target, healthkit.Success), afterExpiry, cfg)
	require.NoError(t, m.FlushObservations(t.Context()))
	assert.Equal(t, "available", m.states[key].Status)
	assert.Equal(t, afterExpiry[key], m.states[key].Epoch)
	assert.Equal(t, 1, m.states[key].Samples)
}

func TestAsyncRelayReadsCommittedStateDuringManualSQL(t *testing.T) {
	m := runtimeSnapshotManager(t)
	c, _, err := beginSnapshotRequest(t, "vip", 7, []string{"vip"})
	require.NoError(t, err)
	r := RequestOf(c)
	_, err = r.Next(c)
	require.NoError(t, err)
	target, expected := r.Target, r.Epochs
	r.Finish(c)
	require.NoError(t, m.FlushObservations(t.Context()))
	require.Subset(t, m.Epochs(target), expected)
	key := (HealthEntity{Scope: "model", ChannelID: target.ChannelID, Model: target.Model}).Key()
	pool, err := m.db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(2)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	pause := sync.OnceFunc(func() { close(entered); <-release })
	require.NoError(t, m.db.Callback().Update().Before("gorm:update").Register("test:hold_manual", func(tx *gorm.DB) {
		if tx.Statement.Table == (StateRecord{}).TableName() {
			pause()
		}
	}))
	go func() { done <- m.Action(key, "disable", 0, "manual stop") }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("manual action did not reach the state write: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("manual action did not reach the state write")
	}
	ready := make(chan map[string]uint64, 1)
	go func() {
		if m.InMaintenance() || !m.eligibleForRelay(target) || m.Deprioritized(target) {
			ready <- nil
			return
		}
		ready <- m.observationEpochs(target, r.Config)
	}()
	select {
	case got := <-ready:
		assert.Equal(t, expected, got)
	case <-time.After(3 * time.Second):
		unblock()
		<-done
		t.Fatal("routing reader waited for an uncommitted manual transaction")
	}
	unblock()
	require.NoError(t, <-done)
	assert.False(t, m.eligibleForRelay(target))
}

func TestAsyncShutdownIsBoundedAndDrainsAdmittedWork(t *testing.T) {
	m := testHealthManager(t)
	m.StartWorker(nil)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	pause := sync.OnceFunc(func() { close(entered); <-release })
	require.NoError(t, m.db.Callback().Query().Before("gorm:query").Register("test:pause_trace", func(tx *gorm.DB) {
		if tx.Statement.Table == (Trace{}).TableName() {
			pause()
		}
	}))
	job := diagnosticWrite{trace: Trace{ID: "accepted", Status: "success", Success: true}}
	q := &m.writers.diagnostics
	q.put(nil, job, traceBytes(job.trace), 0, true)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("writer did not start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, m.Shutdown(ctx), context.Canceled)
	job.trace.ID = "too-late"
	assert.Nil(t, q.put(nil, job, traceBytes(job.trace), 0, true))
	unblock()
	ctx, finish := context.WithTimeout(t.Context(), 3*time.Second)
	defer finish()
	require.NoError(t, m.Shutdown(ctx))
	assert.False(t, q.stats().Busy)
	var traces []Trace
	require.NoError(t, m.db.Find(&traces).Error)
	require.Len(t, traces, 1)
	assert.Equal(t, "accepted", traces[0].ID)
}
