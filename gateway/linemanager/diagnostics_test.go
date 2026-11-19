package linemanager

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"local/newapi/routekit"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDiagnosticLifecycleAndQueries(t *testing.T) { verifyDiagnostics(t, testHealthManager(t)) }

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
	trace, err := m.TraceDetail("no-eligible-request")
	require.NoError(t, err)
	require.Equal(t, "failed", trace.Status)
	require.Equal(t, "daily", trace.LineID)
	require.Zero(t, trace.AttemptsCount)
	var count int64
	require.NoError(t, m.db.Model(&Incident{}).Where("request_id = ? AND kind = ?", trace.ID, "no_backup").Count(&count).Error)
	require.EqualValues(t, 1, count)
}
