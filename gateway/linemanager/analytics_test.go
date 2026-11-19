package linemanager

import (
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
		{ID: "analytics-rescued", CreatedAt: now, Status: "success", Success: true, CompleteMS: 40, FirstTextMS: &first, Attempts: []Attempt{{Number: 1, ChannelID: 1, Quality: "failure", Status: 503, UsageSource: "unknown"}, {Number: 2, ChannelID: 2, Quality: "success", Success: true, Status: 200, UsageSource: "upstream", InputTokens: 3, OutputTokens: 7}}},
		{ID: "analytics-failed", CreatedAt: now, Status: "failed", CompleteMS: 60, Attempts: []Attempt{{Number: 1, ChannelID: 1, Quality: "failure", Status: 503, UsageSource: "upstream", InputTokens: 2, OutputTokens: 1}}},
		{ID: "analytics-cancel", CreatedAt: now, Status: "cancelled", CompleteMS: 100, Attempts: []Attempt{{Number: 1, ChannelID: 3, Quality: "cancelled", Status: 499, UsageSource: "unknown"}}},
	}
	for _, trace := range traces {
		trace.Alias = "analytics-fixture"
		require.NoError(t, m.SaveTrace(trace))
	}
	t.Cleanup(func() {
		ids := []string{traces[0].ID, traces[1].ID, traces[2].ID}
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
	assert.Equal(t, int64(2), result.FirstAssignments)
	require.Len(t, result.Channels, 2)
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
	assert.Equal(t, "unavailable", result.Costs["status"])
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
	assert.Equal(t, int64(3), result.Requests)
	assert.False(t, result.Coverage.AttemptsComplete)
	assert.Equal(t, int64(1), result.Coverage.ExpiredDetails)
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/analytics?start_time=0&end_time=3000000", nil)
	_, err = m.Analytics(c)
	require.Error(t, err)
}
