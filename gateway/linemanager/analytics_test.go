package linemanager

import (
	"github.com/QuantumNous/new-api/model"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnalyticsUsesWholeMatchingAttemptChainAndKnownSamples(t *testing.T) {
	m := testHealthManager(t)
	verifyAnalyticsDatabaseContract(t, m)
}

func verifyAnalyticsDatabaseContract(t *testing.T, m *Manager) {
	t.Helper()
	now := time.Now().Add(-time.Minute).Unix()
	first := int64(20)
	traces := []Trace{
		{ID: "analytics-rescued", CreatedAt: now, Status: "success", Success: true, CompleteMS: 40, FirstTextMS: &first, Attempts: []Attempt{{Number: 1, ChannelID: 1, Quality: "failure", QualityReason: "first_text_too_slow", Status: 503, UsageSource: "unknown"}, {Number: 2, ChannelID: 2, Quality: "success", Success: true, Status: 200, UsageSource: "upstream", InputTokens: 3, OutputTokens: 7}}},
		{ID: "analytics-failed", CreatedAt: now, Status: "failed", CompleteMS: 60, Attempts: []Attempt{{Number: 1, ChannelID: 1, Quality: "failure", Status: 503, UsageSource: "upstream", InputTokens: 2, OutputTokens: 1}}},
		{ID: "analytics-cancel", CreatedAt: now, Status: "cancelled", CompleteMS: 100, Attempts: []Attempt{{Number: 1, ChannelID: 3, Quality: "cancelled", Status: 499, UsageSource: "unknown"}}},
		{ID: "analytics-delivered-short", CreatedAt: now, Status: "success", Success: true, Quality: "failure", Attempts: []Attempt{{Number: 1, ChannelID: 4, Phase: "completed", Status: 200, Success: true, Quality: "failure", QualityReason: "output_tokens_below_minimum", ResponseWritten: true}}},
	}
	for _, trace := range traces {
		trace.Alias = "analytics-fixture"
		require.NoError(t, m.SaveTrace(trace))
	}
	t.Cleanup(func() {
		ids := make([]string, 0, len(traces))
		for _, trace := range traces {
			ids = append(ids, trace.ID)
		}
		assert.NoError(t, m.db.Where("trace_id IN ?", ids).Delete(&AttemptRecord{}).Error)
		assert.NoError(t, m.db.Where("id IN ?", ids).Delete(&Trace{}).Error)
	})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/analytics?start_time=1&end_time=2", nil)
	q := c.Request.URL.Query()
	q.Set("start_time", strconv.FormatInt(now-1, 10))
	q.Set("end_time", strconv.FormatInt(now+1, 10))
	q.Set("channel_id", "1")
	q.Set("alias", "analytics-fixture")
	c.Request.URL.RawQuery = q.Encode()
	result, err := m.Analytics(c)
	require.NoError(t, err)
	assert.Equal(t, int64(2), result.Requests)
	assert.Equal(t, int64(3), result.Attempts)
	assert.EqualValues(t, 1, result.RetriedRequests)
	assert.EqualValues(t, 1, result.RescuedRequests)
	require.NotEmpty(t, result.ErrorDistribution)
	assert.Equal(t, 503, result.ErrorDistribution[0].Status)
	assert.Equal(t, int64(2), result.FirstAssignments)
	require.Len(t, result.Channels, 2)
	assert.ElementsMatch(t, []AnalyticsFailureReason{{Reason: "first_text_too_slow", Count: 1}, {Reason: "upstream_call_failed", Count: 1}}, result.Channels[0].FailureReasons)
	assert.Empty(t, result.Channels[1].FailureReasons)
	assert.Zero(t, result.Channels[0].DeliveredQualityFailures)
	assert.Zero(t, result.Channels[1].DeliveredQualityFailures)
	assert.Equal(t, 1, result.Channels[0].ChannelID)
	assert.Equal(t, int64(2), result.Channels[0].FirstAssignments)
	assert.Equal(t, float64(1), result.Channels[0].FirstAssignmentShare)
	assert.InDelta(t, 2.0/3, result.Channels[0].AttemptShare, 0.0001)
	assert.Equal(t, int64(2), result.Channels[0].UpstreamInputTokens)
	assert.Equal(t, int64(1), result.Channels[0].UnknownUsageAttempts)
	require.NotNil(t, result.Channels[1].ReportedTokenShare)
	assert.InDelta(t, 10.0/13, *result.Channels[1].ReportedTokenShare, 0.0001)
	assert.True(t, result.Coverage.AttemptsComplete)
	assert.Equal(t, int64(1), result.Coverage.UnknownUsageAttempts)
	assert.Equal(t, int64(1), result.Latencies["first_text"].Samples)
	assert.Equal(t, int64(20), *result.Latencies["first_text"].P95MS)
	assert.Equal(t, int64(2), result.Latencies["complete"].Samples)
	assert.Equal(t, int64(40), *result.Latencies["complete"].P50MS)
	assert.Equal(t, int64(60), *result.Latencies["complete"].P99MS)
	assert.Contains(t, []string{"unavailable", "partial"}, result.Costs["status"])

	// Delivered text that fell below a quality threshold appears in anomaly
	// results without creating a failed dispatch, HTTP error, or retry.
	delivered, _ := gin.CreateTestContext(httptest.NewRecorder())
	delivered.Request = httptest.NewRequest("GET", "/analytics?"+q.Encode(), nil)
	filter := delivered.Request.URL.Query()
	filter.Set("channel_id", "4")
	filter.Set("anomalies", "true")
	filter.Set("status", "success")
	delivered.Request.URL.RawQuery = filter.Encode()
	short, err := m.Analytics(delivered)
	require.NoError(t, err)
	require.EqualValues(t, 1, short.Requests)
	require.Len(t, short.Channels, 1)
	assert.EqualValues(t, 1, short.Channels[0].SuccessfulAttempts)
	assert.EqualValues(t, 1, short.Channels[0].DeliveredQualityFailures)
	assert.Zero(t, short.Channels[0].FailedAttempts)
	assert.Zero(t, short.RetriedRequests)
	assert.Empty(t, short.ErrorDistribution)
	assert.Equal(t, []AnalyticsOutcomeCount{{Outcome: "failure", Count: 1}}, short.AttemptOutcomes)
	// Cleanup/indexing gaps are explicitly reported, never silently presented as
	// complete statistics. Request totals survive detail expiry.
	require.NoError(t, m.db.Model(&Trace{}).Where("id = ?", traces[0].ID).Update("details_expired", true).Error)
	require.NoError(t, m.db.Where("trace_id = ?", traces[0].ID).Delete(&AttemptRecord{}).Error)
	result, err = m.Analytics(c)
	require.NoError(t, err)
	assert.True(t, result.Coverage.AttemptFilterIncomplete)
	assert.False(t, result.Coverage.AttemptsComplete)
	assert.Equal(t, int64(1), result.Coverage.ExpiredDetails, "expired matching candidates cannot disappear from filter coverage")
	q.Del("channel_id")
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/analytics?"+q.Encode(), nil)
	result, err = m.Analytics(c)
	require.NoError(t, err)
	assert.Equal(t, int64(4), result.Requests)
	assert.False(t, result.Coverage.AttemptsComplete)
	assert.Equal(t, int64(1), result.Coverage.ExpiredDetails)
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/analytics?start_time=0&end_time=3000000", nil)
	_, err = m.Analytics(c)
	require.Error(t, err)
}

func TestAnalyticsLinksOnlyAuthoritativeBillsForMatchingOwner(t *testing.T) {
	m := testHealthManager(t)
	previous := model.LOG_DB
	model.LOG_DB = m.db
	t.Cleanup(func() { model.LOG_DB = previous })
	require.NoError(t, m.db.AutoMigrate(&model.Log{}))
	verifyAnalyticsNativeBillingContract(t, m)
}

func verifyAnalyticsNativeBillingContract(t *testing.T, m *Manager) {
	t.Helper()
	now := time.Now().Add(-time.Minute).Unix()
	for _, id := range []string{"bill-owner-a", "bill-owner-b"} {
		require.NoError(t, m.SaveTrace(Trace{ID: id, UserID: 87342, Alias: "billing-contract", CreatedAt: now, Status: "success", Success: true, Attempts: []Attempt{{ChannelID: 7, Phase: "completed", Success: true, Quality: "success"}}}))
	}
	bills := []model.Log{{RequestId: "bill-owner-a", UserId: 87342, Type: model.LogTypeConsume, Quota: 25, ChannelId: 7}, {RequestId: "bill-owner-a", UserId: 87343, Type: model.LogTypeConsume, Quota: 999, ChannelId: 7}, {RequestId: "bill-owner-b", UserId: 87342, Type: model.LogTypeTopup, Quota: 999, ChannelId: 7}}
	require.NoError(t, model.LOG_DB.Create(&bills).Error)
	t.Cleanup(func() {
		require.NoError(t, model.LOG_DB.Where("request_id IN ?", []string{"bill-owner-a", "bill-owner-b"}).Delete(&model.Log{}).Error)
		require.NoError(t, m.db.Where("trace_id IN ?", []string{"bill-owner-a", "bill-owner-b"}).Delete(&AttemptRecord{}).Error)
		require.NoError(t, m.db.Where("alias = ?", "billing-contract").Delete(&Trace{}).Error)
	})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/analytics?alias=billing-contract&start_time="+strconv.FormatInt(now-1, 10)+"&end_time="+strconv.FormatInt(now+1, 10), nil)
	result, err := m.Analytics(c)
	require.NoError(t, err)
	require.Equal(t, "partial", result.Costs["status"])
	require.Equal(t, "25", result.Costs["total_quota"])
	require.Equal(t, "1", result.Costs["unlinked_requests"])
	require.EqualValues(t, 25, result.Channels[0].NativeQuota)
}
