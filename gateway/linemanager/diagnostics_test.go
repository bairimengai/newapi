package linemanager

import (
	"context"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"local/newapi/routekit"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDiagnosticLifecycleAndQueries(t *testing.T) { verifyDiagnostics(t, testHealthManager(t)) }

func TestExtendedRetentionProtectsPendingSpendAndNotifications(t *testing.T) {
	verifyExtendedRetentionContract(t, testHealthManager(t))
}

func verifyExtendedRetentionContract(t *testing.T, m *Manager) {
	t.Helper()
	now := time.Now()
	old := now.Add(-60 * 24 * time.Hour).Unix()
	tasks := []ProbeTask{{ID: "retention-known", CreatedAt: old, FinishedAt: old, Status: "completed"}, {ID: "retention-unknown", CreatedAt: old, FinishedAt: old, Status: "completed"}}
	require.NoError(t, m.db.Create(&tasks).Error)
	probes := []ProbeAttempt{{ID: "retention-attempt-known", TaskID: tasks[0].ID, CreatedAt: old, Status: "completed"}, {ID: "retention-attempt-unknown", TaskID: tasks[1].ID, CreatedAt: old, Status: "unknown_usage"}}
	require.NoError(t, m.db.Create(&probes).Error)
	cases := []NotificationCase{{ID: "retention-resolved", CreatedAt: old, UpdatedAt: old, Status: "resolved"}, {ID: "retention-pending", CreatedAt: old, UpdatedAt: old, Status: "resolved"}}
	require.NoError(t, m.db.Create(&cases).Error)
	notifications := []Notification{{CaseID: cases[0].ID, CreatedAt: old, Status: "smtp_accepted"}, {CaseID: cases[1].ID, CreatedAt: old, Status: "pending"}}
	require.NoError(t, m.db.Create(&notifications).Error)
	require.NoError(t, m.db.Create(&NotificationDelivery{NotificationID: notifications[0].ID, StartedAt: old, Status: "smtp_accepted"}).Error)
	window := HealthWindow{ID: "retention-window", ArchivedAt: old, Payload: "{}"}
	require.NoError(t, m.db.Create(&window).Error)
	maintenance := MaintenanceRun{CreatedAt: old, Kind: "retention-test"}
	require.NoError(t, m.db.Create(&maintenance).Error)
	cfg := DefaultDiagnostics()
	cfg.Enabled = true
	cfg.ProbeDays = 30
	cfg.NotificationDays = 30
	cfg.HealthWindowDays = 30
	cfg.MaintenanceDays = 30
	cfg.BatchSize = 1
	preview, err := m.RetentionPreview(cfg, now)
	require.NoError(t, err)
	require.EqualValues(t, 1, preview.ProbeTasks)
	require.EqualValues(t, 1, preview.NotificationCases)
	for range 10 {
		_, err := m.cleanArchives(m.db, cfg, now)
		require.NoError(t, err)
	}
	var count int64
	require.NoError(t, m.db.Model(&ProbeTask{}).Where("id = ?", tasks[0].ID).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, m.db.Model(&ProbeAttempt{}).Where("id = ?", probes[1].ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, m.db.Model(&NotificationCase{}).Where("id = ?", cases[0].ID).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, m.db.Model(&Notification{}).Where("id = ?", notifications[1].ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, m.db.Where("id IN ?", []string{tasks[0].ID, tasks[1].ID}).Delete(&ProbeTask{}).Error)
	require.NoError(t, m.db.Where("id IN ?", []string{probes[0].ID, probes[1].ID}).Delete(&ProbeAttempt{}).Error)
	require.NoError(t, m.db.Where("id IN ?", []string{cases[0].ID, cases[1].ID}).Delete(&NotificationCase{}).Error)
	require.NoError(t, m.db.Where("id IN ?", []uint64{notifications[0].ID, notifications[1].ID}).Delete(&Notification{}).Error)
}

func TestAttemptProgressSurvivesRestartWithoutInventingOutcome(t *testing.T) {
	m := testHealthManager(t)
	trace := Trace{ID: "progress-crash", CreatedAt: time.Now().Unix(), UserID: 7, Alias: "a", Status: "running"}
	require.NoError(t, m.StartTrace(Trace{ID: "overlapping-request"}))
	require.NoError(t, m.StartTrace(trace))
	trace.Attempts = []Attempt{{Phase: "completed", Number: 1, ChannelID: 1, Model: "m", Quality: "failure", ErrorCode: "rate", Status: 429, UsageSource: "unknown"}, {Phase: "running", Number: 2, ChannelID: 2, Model: "n", Quality: "unknown", UsageSource: "unknown"}}
	trace.AttemptsCount = 2
	require.NoError(t, m.SaveTrace(trace))
	restarted, err := Open(m.db)
	require.NoError(t, err)
	detail, err := restarted.TraceDetail(trace.ID)
	require.NoError(t, err)
	require.Equal(t, "unknown", detail.Status)
	require.NotNil(t, detail.StartConcurrency)
	require.EqualValues(t, 2, *detail.StartConcurrency)
	require.Len(t, detail.Attempts, 2)
	require.Equal(t, "completed", detail.Attempts[0].Phase)
	require.Equal(t, 429, detail.Attempts[0].Status)
	require.Equal(t, "unknown", detail.Attempts[1].Phase)
	require.False(t, detail.Attempts[1].Success)
	trace.Status = "success"
	trace.Success = true
	trace.Attempts[1] = Attempt{Phase: "completed", Number: 2, ChannelID: 2, Model: "n", Quality: "success", Success: true, Status: 200, UsageSource: "upstream", OutputTokens: 4}
	require.NoError(t, restarted.RestoreFinalTrace(trace))
	detail, err = restarted.TraceDetail(trace.ID)
	require.NoError(t, err)
	require.Equal(t, "completed", detail.Attempts[1].Phase)
	require.EqualValues(t, 4, detail.Attempts[1].OutputTokens)
}

func startedTextAttempt(t *testing.T) (*gin.Context, *Request) {
	t.Helper()
	m := testHealthManager(t)
	previousDB := model.DB
	model.DB = m.db
	t.Cleanup(func() { model.DB = previousDB })
	require.NoError(t, m.db.AutoMigrate(&model.Channel{}))
	channel := &model.Channel{Id: 1, Status: common.ChannelStatusEnabled, Key: "fixture-key", Group: "default"}
	require.NoError(t, m.db.Create(channel).Error)
	cfg := m.Snapshot().Config
	cfg.Routing = routekit.Config{Bindings: routekit.Bindings{Global: "daily"}, Lines: []routekit.Line{{ID: "daily", Enabled: true, Pools: []routekit.Pool{{Alias: "a", Mode: "sequential", Channels: []routekit.Channel{{ID: 1, Enabled: true, ModelMode: routekit.Priority, Models: []routekit.Model{{Name: "m", Enabled: true}}}}}}}}}
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "unfinished fixture")
	require.NoError(t, err)
	session, err := m.router.Begin(routekit.Request{Alias: "a", Group: "default", Authorized: true}, nil)
	require.NoError(t, err)
	target, err := session.Next(context.Background())
	require.NoError(t, err)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Set(common.RequestIdKey, "unfinished-attempt")
	authorizeDispatchFixture(t, m, c)
	r := &Request{Manager: m, Session: session, Config: cfg, Target: target, Started: time.Now(), Alias: "a", Group: "default", Channels: map[int]*model.Channel{1: channel}, context: c.Request.Context(), Epochs: m.Epochs(target)}
	require.NoError(t, m.StartTrace(r.traceBase(c)))
	require.NoError(t, r.StartAttempt(c))
	return c, r
}

func TestStartedAttemptWithoutResultFinishesUnknownAndNeverPenalizesChannel(t *testing.T) {
	c, r := startedTextAttempt(t)
	m := r.Manager
	r.Finish(c)
	detail, err := m.TraceDetail("unfinished-attempt")
	require.NoError(t, err)
	require.Equal(t, "unknown", detail.Status)
	require.Equal(t, 1, detail.AttemptsCount)
	require.Zero(t, detail.FailuresCount)
	require.Len(t, detail.Attempts, 1)
	require.Equal(t, "unknown", detail.Attempts[0].Phase)
	for _, state := range m.States() {
		require.NotEqual(t, "disabled", state.Status)
	}
	require.Empty(t, m.execution.channels)
}

func TestDeadlineAttributionAndChannelHealth(t *testing.T) {
	for _, tc := range []struct {
		name           string
		upstreamStatus int
		attemptTimeout bool
		lineTimeout    bool
		wantPenalty    bool
	}{
		{name: "line deadline before headers", lineTimeout: true},
		{name: "line deadline during stream", upstreamStatus: 200, lineTimeout: true},
		{name: "confirmed upstream error at line deadline", upstreamStatus: 503, lineTimeout: true, wantPenalty: true},
		{name: "independent upstream timer", attemptTimeout: true, wantPenalty: true},
		{name: "upstream timeout before line deadline", attemptTimeout: true, lineTimeout: true, wantPenalty: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := startedTextAttempt(t)
			o := StartObservation(c, true)
			o.upstreamStatus = tc.upstreamStatus
			if tc.upstreamStatus == 200 {
				_, err := c.Writer.WriteString("data: partial\n\n")
				require.NoError(t, err)
			}
			if tc.attemptTimeout {
				r.execution.timeout("upstream first response timeout")
			}
			if tc.lineTimeout {
				expired, cancel := context.WithDeadline(r.context, time.Now().Add(-time.Second))
				defer cancel()
				r.context = expired
				if !tc.attemptTimeout {
					c.Request = c.Request.WithContext(expired)
				}
			}
			apiErr := types.NewErrorWithStatusCode(context.DeadlineExceeded, types.ErrorCodeDoRequestFailed, 504, types.ErrOptionWithSkipRetry())
			retry := r.Record(c, o, apiErr, nil)
			o.Restore(c)
			r.Finish(c)
			if tc.lineTimeout {
				assert.False(t, retry)
			}
			assert.Empty(t, r.Manager.execution.channels)
			require.Len(t, r.Attempts, 1)
			assert.False(t, r.Attempts[0].Success)
			assert.Equal(t, !tc.wantPenalty, r.Manager.EligibleState(r.Target))
			state := r.Manager.engine.Snapshot("model:1:m")
			if tc.wantPenalty {
				assert.Equal(t, 1, state.Failures)
				assert.Equal(t, "upstream_error", r.Attempts[0].QualityReason)
			} else {
				assert.Zero(t, state.ValidSamples())
				assert.Equal(t, 1, state.Excluded)
				assert.Equal(t, "line_deadline", r.Attempts[0].QualityReason)
			}
		})
	}
}

func TestMonitorAnomaliesIncludeRecoveredAttempts(t *testing.T) {
	m := testHealthManager(t)
	rows := []Trace{
		{ID: "ok", Status: "success", Success: true},
		{ID: "recovered", Status: "success", Success: true, FailuresCount: 1},
		{ID: "rejected", Status: "failed"},
		{ID: "active", Status: "running"},
	}
	require.NoError(t, m.db.Create(&rows).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/traces?anomalies=true", nil)
	q, err := traceQuery(c, m.db)
	require.NoError(t, err)
	var ids []string
	require.NoError(t, q.Pluck("id", &ids).Error)
	require.ElementsMatch(t, []string{"recovered", "rejected"}, ids)
}

func TestTraceFiltersIgnoreUnrelatedLegacyRows(t *testing.T) {
	m := testHealthManager(t)
	legacy := make([]Trace, 1001)
	for i := range legacy {
		legacy[i] = Trace{ID: fmt.Sprintf("unrelated-%d", i), Alias: "other", Payload: "[]"}
	}
	require.NoError(t, m.db.CreateInBatches(&legacy, 100).Error)
	require.NoError(t, m.SaveTrace(Trace{ID: "matched", Alias: "wanted", Attempts: []Attempt{{ChannelID: 9}}}))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/traces?alias=wanted&channel_id=9", nil)
	q, err := traceQuery(c, m.db)
	require.NoError(t, err)
	var n int64
	require.NoError(t, q.Count(&n).Error)
	require.EqualValues(t, 1, n)
}

// Also called by the real three-dialect migration matrix.
func verifyDiagnostics(t *testing.T, m *Manager) {
	verifyConcurrencyWindow(t, m)
	t.Helper()
	now := time.Now()
	trace := Trace{ID: "diagnostics-test-request", CreatedAt: now.Unix(), Alias: "a", LineID: "daily", GroupName: "default", Revision: 2}
	require.NoError(t, m.StartTrace(trace))
	trace.Status = "interrupted"
	trace.Attempts = []Attempt{{ChannelID: 1, Model: "Model-A", ErrorCode: "rate", Error: "limit 100%_", Quality: "failure"}, {ChannelID: 2, Model: "Model-B", ErrorCode: "disconnect", Quality: "failure"}}
	require.NoError(t, m.SaveTrace(trace))
	require.NoError(t, m.SaveTrace(trace))
	detail, err := m.TraceDetail(trace.ID)
	require.NoError(t, err)
	require.Len(t, detail.Attempts, 2)
	require.Equal(t, 1, detail.Attempts[0].Number)
	require.Equal(t, "interrupted", detail.Status)
	for path, want := range map[string]int{"?channel_id=1&error_code=rate": 1, "?channel_id=1&error_code=disconnect": 0, "?model=Model-B": 1, "?model=model-a": 0, "?error_keyword=100%25_": 1, "?status=success": 0} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/"+path, nil)
		q, e := traceQuery(c, m.db)
		require.NoError(t, e)
		var n int64
		require.NoError(t, q.Where("id = ?", trace.ID).Count(&n).Error)
		require.EqualValues(t, want, n, path)
	}
	legacy := Trace{ID: "diagnostics-legacy", CreatedAt: now.Unix(), Success: true}
	payload, err := common.Marshal(trace.Attempts)
	require.NoError(t, err)
	legacy.Payload = LargeText(payload)
	require.NoError(t, m.db.Create(&legacy).Error)
	n, err := m.BackfillAttempts(50)
	require.NoError(t, err)
	require.Positive(t, n)
	n, err = m.BackfillAttempts(50)
	require.NoError(t, err)
	require.Zero(t, n)
	detail, err = m.TraceDetail(legacy.ID)
	require.NoError(t, err)
	require.Len(t, detail.Attempts, 2)
	require.Equal(t, "success", detail.Status)
	old := Trace{ID: "diagnostics-expiry", CreatedAt: now.Add(-40 * 24 * time.Hour).Unix(), Success: true, Attempts: trace.Attempts}
	require.NoError(t, m.SaveTrace(old))
	d := DefaultDiagnostics()
	d.Enabled = true
	d.BatchSize = 1
	n, err = m.CleanDiagnostics(d, now)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	detail, err = m.TraceDetail(old.ID)
	require.NoError(t, err)
	require.True(t, detail.DetailsExpired)
	require.Empty(t, detail.Attempts)
	require.NoError(t, m.db.Model(&Trace{}).Where("id = ?", old.ID).Update("created_at", now.Add(-100*24*time.Hour).Unix()).Error)
	n, err = m.CleanDiagnostics(d, now)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	_, err = m.TraceDetail(old.ID)
	require.Error(t, err)
	// Leave shared matrix totals unchanged.
	require.NoError(t, m.db.Where("trace_id IN ?", []string{trace.ID, legacy.ID}).Delete(&AttemptRecord{}).Error)
	require.NoError(t, m.db.Where("id IN ?", []string{trace.ID, legacy.ID}).Delete(&Trace{}).Error)
}

func TestObserverIdentifiersAndUnknownInputs(t *testing.T) {
	o := &Observer{started: time.Now()}
	o.inspect([]byte(`{"model":"returned","choices":[{"message":{"content":"ok"}}],"usage":{"completion_tokens":1}}`))
	require.Equal(t, "returned", o.returnedModel)
	require.Nil(t, o.Evidence(true).InputTokens)
	require.Equal(t, "abc", boundedIdentifier("a\nb\rc"))
	require.LessOrEqual(t, len(boundedIdentifier(string(make([]rune, 300)))), 200)
}

func TestBoundRequestWithoutEligibleChannelStillHasTrace(t *testing.T) {
	m := testHealthManager(t)
	oldDefault, oldDB := Default, model.DB
	Default = m
	model.DB = m.db
	t.Cleanup(func() { Default = oldDefault; model.DB = oldDB })
	require.NoError(t, m.db.AutoMigrate(&model.Channel{}))
	cfg := m.Snapshot().Config
	cfg.Routing = routekit.Config{Bindings: routekit.Bindings{Global: "daily"}, Lines: []routekit.Line{{ID: "daily", Version: 1, Enabled: true, Pools: []routekit.Pool{{Alias: "a", Mode: "sequential", Channels: []routekit.Channel{{ID: 999, Enabled: true, ModelMode: routekit.Priority, Models: []routekit.Model{{Name: "m", Enabled: true}}}}}}}}}
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "no eligible candidate fixture")
	require.NoError(t, err)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Set(common.RequestIdKey, "no-eligible-request")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyTokenId, 2)
	common.SetContextKey(c, constant.ContextKeyUserId, 1)
	_, err = Begin(c, "a", []string{"default"})
	require.ErrorIs(t, err, routekit.ErrExhausted)
	require.NoError(t, m.FlushObservations(t.Context()))
	trace, err := m.TraceDetail("no-eligible-request")
	require.NoError(t, err)
	require.Equal(t, "failed", trace.Status)
	require.Equal(t, "daily", trace.LineID)
	require.Zero(t, trace.AttemptsCount)
	var count int64
	require.NoError(t, m.db.Model(&Incident{}).Where("request_id = ? AND kind = ?", trace.ID, "no_backup").Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func verifyConcurrencyWindow(t *testing.T, m *Manager) {
	t.Helper()
	now := time.Now()
	at := func(seconds int) int64 { return now.Add(time.Duration(seconds) * time.Second).UnixNano() }
	rows := []Trace{
		{ID: "window-expired", UserID: 123, RegisteredNS: at(-80), ClosedNS: at(-60), Status: "success"},
		{ID: "window-boundary", UserID: 123, RegisteredNS: at(-80), ClosedNS: at(-55), Status: "success", AttemptsCount: 3},
		{ID: "window-old", UserID: 123, RegisteredNS: at(-65), Status: "running"},
		{ID: "window-short", UserID: 123, RegisteredNS: at(-58), ClosedNS: at(-58) + 1, Status: "success"},
		{ID: "window-next", UserID: 123, RegisteredNS: at(-58) + 1, ClosedNS: at(-54), Status: "cancelled"},
		{ID: "window-other", UserID: 124, RegisteredNS: at(-70), Status: "running"},
	}
	require.NoError(t, m.db.Create(&rows).Error)
	defer func() {
		for _, row := range rows {
			require.NoError(t, m.db.Where("id = ?", row.ID).Delete(&Trace{}).Error)
		}
	}()
	userID := 123
	scoped, err := m.concurrency(context.Background(), concurrencyFilter{UserID: &userID}, now)
	require.NoError(t, err)
	require.Equal(t, concurrencyStats{Current: 1, Peak: 3, Successful1m: 2}, scoped)
	global, err := m.concurrency(context.Background(), concurrencyFilter{}, now)
	require.NoError(t, err)
	require.GreaterOrEqual(t, global.Peak, 4)
	next, err := m.concurrency(context.Background(), concurrencyFilter{UserID: &userID}, now.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, concurrencyStats{Current: 1, Peak: 1}, next)
}

func TestModelConcurrencyTracksDispatchAndRetry(t *testing.T) {
	m := testHealthManager(t)
	now := time.Now()
	start := now.Add(-30 * time.Second)
	user := 143
	for _, trace := range []Trace{
		{ID: "retried", Alias: "public", UserID: user, RegisteredNS: start.UnixNano(), ClosedNS: now.Add(-5 * time.Second).UnixNano(), Status: "success", Attempts: []Attempt{
			{Model: "A", Phase: "completed", ElapsedMS: 4000},
			{Model: "A", Phase: "completed", StartedMS: 4000, ElapsedMS: 1000},
			{Model: "B", ReturnedModel: "actual", Phase: "completed", Success: true, StartedMS: 5000, ElapsedMS: 20000},
		}},
		{ID: "switched", Alias: "public", UserID: user, RegisteredNS: start.UnixNano(), Status: "running", Attempts: []Attempt{
			{Model: "A", Phase: "completed", ElapsedMS: 2000},
			{Model: "B", Phase: "running", StartedMS: 2000},
		}},
		{ID: "other", Alias: "another", UserID: 144, RegisteredNS: start.UnixNano(), Status: "running", Attempts: []Attempt{{Model: "A", Phase: "running"}}},
	} {
		require.NoError(t, m.SaveTrace(trace))
	}
	for _, tc := range []struct {
		filter concurrencyFilter
		want   concurrencyStats
	}{
		{concurrencyFilter{UserID: &user, Model: "A"}, concurrencyStats{Peak: 2}},
		{concurrencyFilter{Alias: "public", Model: "B"}, concurrencyStats{Current: 1, Peak: 2, Successful1m: 1}},
		{concurrencyFilter{Model: "B", ReturnedModel: "actual"}, concurrencyStats{Peak: 1, Successful1m: 1}},
		{concurrencyFilter{Alias: "another", UserID: &user}, concurrencyStats{}},
		{concurrencyFilter{Alias: "public"}, concurrencyStats{Current: 1, Peak: 2, Successful1m: 1}},
	} {
		got, err := m.concurrency(context.Background(), tc.filter, now)
		require.NoError(t, err)
		require.Equal(t, tc.want, got, "%+v", tc.filter)
	}
}
