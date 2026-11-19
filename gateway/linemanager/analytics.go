package linemanager

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/model"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type AnalyticsStatusCount struct {
	Status string `json:"status"`
	Count  int64  `json:"count"`
}
type AnalyticsOutcomeCount struct {
	Outcome string `json:"outcome"`
	Count   int64  `json:"count"`
}
type AnalyticsLatency struct {
	Samples int64  `json:"samples"`
	P50MS   *int64 `json:"p50_ms"`
	P95MS   *int64 `json:"p95_ms"`
	P99MS   *int64 `json:"p99_ms"`
}
type AnalyticsFailureReason struct {
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}
type AnalyticsChannel struct {
	FailureReasons        []AnalyticsFailureReason `gorm:"-" json:"failure_reasons"`
	NativeQuota           int64                    `json:"native_quota"`
	NativeQuotaShare      *float64                 `json:"native_quota_share"`
	ChannelID             int                      `json:"channel_id"`
	FirstAssignments      int64                    `json:"first_assignments"`
	FirstAssignmentShare  float64                  `gorm:"-" json:"first_assignment_share"`
	Attempts              int64                    `json:"attempts"`
	AttemptShare          float64                  `gorm:"-" json:"attempt_share"`
	SuccessfulAttempts    int64                    `json:"successful_attempts"`
	FailedAttempts        int64                    `json:"failed_attempts"`
	UnknownUsageAttempts  int64                    `json:"unknown_usage_attempts"`
	UpstreamInputTokens   int64                    `json:"upstream_input_tokens"`
	UpstreamOutputTokens  int64                    `json:"upstream_output_tokens"`
	EstimatedInputTokens  int64                    `json:"estimated_input_tokens"`
	EstimatedOutputTokens int64                    `json:"estimated_output_tokens"`
	ReportedTokenShare    *float64                 `gorm:"-" json:"reported_token_share"`

	// A subset of SuccessfulAttempts: the answer reached the caller but
	// failed its quality check. Adding it to FailedAttempts would double-count.
	DeliveredQualityFailures int64 `json:"delivered_quality_failures"`
}
type AnalyticsCoverage struct {
	ExpiredDetails          int64 `json:"expired_details"`
	UnindexedRequests       int64 `json:"unindexed_requests"`
	UnknownUsageAttempts    int64 `json:"unknown_usage_attempts"`
	AttemptsComplete        bool  `json:"attempts_complete"`
	AttemptFilterIncomplete bool  `json:"attempt_filter_incomplete"`
}
type AnalyticsResult struct {
	ErrorDistribution []AnalyticsErrorCount       `json:"error_distribution"`
	RetryDistribution []AnalyticsRetryCount       `json:"retry_distribution"`
	SwitchReasons     []AnalyticsStatusCount      `json:"switch_reasons"`
	RetriedRequests   int64                       `json:"retried_requests"`
	RescuedRequests   int64                       `json:"rescued_requests"`
	StartTime         int64                       `json:"start_time"`
	EndTime           int64                       `json:"end_time"`
	SnapshotAt        int64                       `json:"snapshot_at"`
	Requests          int64                       `json:"requests"`
	RequestStatuses   []AnalyticsStatusCount      `json:"request_statuses"`
	Attempts          int64                       `json:"attempts"`
	AttemptOutcomes   []AnalyticsOutcomeCount     `json:"attempt_outcomes"`
	FirstAssignments  int64                       `json:"first_assignments"`
	Channels          []AnalyticsChannel          `json:"channels"`
	Latencies         map[string]AnalyticsLatency `json:"latencies"`
	Coverage          AnalyticsCoverage           `json:"coverage"`
	Costs             map[string]string           `json:"costs"`
	Scope             string                      `json:"scope"`
	PercentileMethod  string                      `json:"percentile_method"`
	UsageSemantics    string                      `json:"usage_semantics"`
}

type AnalyticsErrorCount struct {
	Status    int    `json:"status"`
	ErrorCode string `json:"error_code"`
	Count     int64  `json:"count"`
}
type AnalyticsRetryCount struct {
	Attempts int   `json:"attempts"`
	Count    int64 `json:"count"`
}
type billingTraceIdentity struct {
	ID     string
	UserID int
}

// exactLatency uses the full selected SQL population, not a page of records.
// Count and rank reads share the caller's stable read transaction.
func exactLatency(q *gorm.DB, column string) (AnalyticsLatency, error) {
	if column != "first_text_ms" && column != "complete_ms" {
		return AnalyticsLatency{}, errors.New("invalid latency column")
	}
	q = q.Where(column+" IS NOT NULL AND "+column+" >= 0 AND status NOT IN (?, ?) AND status IS NOT NULL AND status <> ?", "running", "unknown", "")
	result := AnalyticsLatency{}
	if err := q.Session(&gorm.Session{}).Count(&result.Samples).Error; err != nil {
		return result, err
	}
	if result.Samples == 0 {
		return result, nil
	}
	for i, p := range []int64{50, 95, 99} {
		// ceil(n*p/100)-1, without multiplying a potentially large row count.
		offset := (result.Samples/100)*p + ((result.Samples%100)*p+99)/100 - 1
		var values []int64
		if err := q.Session(&gorm.Session{}).Order(column+" ASC").Order("id ASC").Offset(int(offset)).Limit(1).Pluck(column, &values).Error; err != nil {
			return result, err
		}
		if len(values) != 1 {
			return result, errors.New("latency snapshot changed while reading")
		}
		v := values[0]
		switch i {
		case 0:
			result.P50MS = &v
		case 1:
			result.P95MS = &v
		case 2:
			result.P99MS = &v
		}
	}
	return result, nil
}
func (m *Manager) Analytics(c *gin.Context) (AnalyticsResult, error) {
	start, e1 := strconv.ParseInt(c.Query("start_time"), 10, 64)
	end, e2 := strconv.ParseInt(c.Query("end_time"), 10, 64)
	if e1 != nil || e2 != nil || start < 0 || end < start || end-start > 31*86400 {
		return AnalyticsResult{}, errors.New("analytics requires start_time and end_time within 31 days")
	}
	result := AnalyticsResult{StartTime: start, EndTime: end, SnapshotAt: time.Now().Unix(), RequestStatuses: []AnalyticsStatusCount{}, AttemptOutcomes: []AnalyticsOutcomeCount{}, Channels: []AnalyticsChannel{}, Latencies: map[string]AnalyticsLatency{}, Costs: map[string]string{"status": "unavailable", "reason": "aggregate native authoritative billing has not been linked; no estimated charge is substituted"}, Scope: "all attempts within matched requests; recovery probes excluded", PercentileMethod: "exact nearest rank over complete selected SQL population", UsageSemantics: "upstream and estimated usage are separate; unknown usage is excluded from token sums and retained in counts; shares use reported upstream tokens only"}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var options *sql.TxOptions
	var billingTraces []billingTraceIdentity
	if m.db.Dialector.Name() != "sqlite" {
		options = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q, err := traceQuery(c, tx)
		if err != nil {
			return err
		}
		// Fix the observation boundary even if the requested end time is future.
		q = q.Where("created_at <= ?", result.SnapshotAt)
		if err = q.Session(&gorm.Session{}).Count(&result.Requests).Error; err != nil {
			return err
		}
		if result.Requests <= 100000 {
			if err = q.Session(&gorm.Session{}).Select("id", "user_id").Scan(&billingTraces).Error; err != nil {
				return err
			}
		}
		if err = q.Session(&gorm.Session{}).Where("attempts_count > 1").Count(&result.RetriedRequests).Error; err != nil {
			return err
		}
		if err = q.Session(&gorm.Session{}).Where("attempts_count > 1 AND status = ?", "success").Count(&result.RescuedRequests).Error; err != nil {
			return err
		}
		if err = q.Session(&gorm.Session{}).Select("attempts_count AS attempts, COUNT(*) AS count").Group("attempts_count").Order("attempts_count").Scan(&result.RetryDistribution).Error; err != nil {
			return err
		}
		if err = q.Session(&gorm.Session{}).Select("COALESCE(NULLIF(status, ''), 'historical_unknown') AS status, COUNT(*) AS count").Group("COALESCE(NULLIF(status, ''), 'historical_unknown')").Order("status").Scan(&result.RequestStatuses).Error; err != nil {
			return err
		}
		if err = q.Session(&gorm.Session{}).Where("details_expired = ?", true).Count(&result.Coverage.ExpiredDetails).Error; err != nil {
			return err
		}
		filterCoverage, err := traceFilterCoverage(c, tx)
		if err != nil {
			return err
		}
		result.Coverage.ExpiredDetails = max(result.Coverage.ExpiredDetails, filterCoverage.ExpiredDetails)
		result.Coverage.AttemptFilterIncomplete = filterCoverage.AttemptFilterIncomplete
		if err = q.Session(&gorm.Session{}).Where("(attempts_indexed = ? OR attempts_indexed IS NULL) AND (status IS NULL OR status <> ?)", false, "running").Count(&result.Coverage.UnindexedRequests).Error; err != nil {
			return err
		}
		result.Coverage.AttemptsComplete = result.Coverage.ExpiredDetails == 0 && result.Coverage.UnindexedRequests == 0
		for _, column := range []string{"first_text_ms", "complete_ms"} {
			latency, err := exactLatency(q.Session(&gorm.Session{}), column)
			if err != nil {
				return err
			}
			key := "first_text"
			if column == "complete_ms" {
				key = "complete"
			}
			result.Latencies[key] = latency
		}
		// The trace subquery retains exactly the list/export filter, including all
		// same-attempt predicates. Summaries then describe the whole matching chain.
		a := tx.Model(&AttemptRecord{}).Where("trace_id IN (?)", q.Session(&gorm.Session{}).Select("id")).Where("phase IS NULL OR phase <> ?", "not_dispatched")
		if err = a.Session(&gorm.Session{}).Where("success = ? AND (phase IS NULL OR phase NOT IN ?)", false, []string{"running", "unknown"}).Select("status, COALESCE(error_code, '') AS error_code, COUNT(*) AS count").Group("status, error_code").Order("count DESC, status, error_code").Limit(1001).Scan(&result.ErrorDistribution).Error; err != nil {
			return err
		}
		if len(result.ErrorDistribution) > 1000 {
			return errors.New("too many error groups; narrow analytics filters")
		}
		if err = a.Session(&gorm.Session{}).Where("number > 1").Select("COALESCE(NULLIF(selection_reason, ''), 'unknown') AS status, COUNT(*) AS count").Group("COALESCE(NULLIF(selection_reason, ''), 'unknown')").Order("status").Scan(&result.SwitchReasons).Error; err != nil {
			return err
		}
		if err = a.Session(&gorm.Session{}).Count(&result.Attempts).Error; err != nil {
			return err
		}
		if err = a.Session(&gorm.Session{}).Select("COALESCE(NULLIF(quality, ''), 'unknown') AS outcome, COUNT(*) AS count").Group("COALESCE(NULLIF(quality, ''), 'unknown')").Order("outcome").Scan(&result.AttemptOutcomes).Error; err != nil {
			return err
		}
		const failedAttempt = `CASE WHEN success = ? OR phase IN ('running','unknown') OR quality IN ('unknown','cancelled') THEN 0 ELSE 1 END`
		columns := `channel_id, COUNT(*) AS attempts,
   SUM(CASE WHEN number = 1 THEN 1 ELSE 0 END) AS first_assignments,
   SUM(CASE WHEN success = ? THEN 1 ELSE 0 END) AS successful_attempts,
   SUM(CASE WHEN success = ? AND quality = 'failure' THEN 1 ELSE 0 END) AS delivered_quality_failures,
   SUM(` + failedAttempt + `) AS failed_attempts,
   SUM(CASE WHEN usage_source IN ('upstream','estimated') THEN 0 ELSE 1 END) AS unknown_usage_attempts,
   SUM(CASE WHEN usage_source = 'upstream' THEN input_tokens ELSE 0 END) AS upstream_input_tokens,
   SUM(CASE WHEN usage_source = 'upstream' THEN output_tokens ELSE 0 END) AS upstream_output_tokens,
   SUM(CASE WHEN usage_source = 'estimated' THEN input_tokens ELSE 0 END) AS estimated_input_tokens,
   SUM(CASE WHEN usage_source = 'estimated' THEN output_tokens ELSE 0 END) AS estimated_output_tokens`
		if err = a.Session(&gorm.Session{}).Select(columns, true, true, true).Group("channel_id").Order("channel_id").Limit(10001).Scan(&result.Channels).Error; err != nil {
			return err
		}
		if len(result.Channels) > 10000 {
			return errors.New("too many channel groups; narrow analytics filters")
		}
		// Count one primary cause per failed attempt, using the exact chart denominator.
		const primaryReason = `CASE WHEN COALESCE(quality_reason, '') <> '' THEN quality_reason WHEN status >= 400 OR COALESCE(error_code, '') <> '' THEN 'upstream_call_failed' ELSE 'failure_reason_unrecorded' END`
		var reasons []struct {
			ChannelID int
			Reason    string
			Count     int64
		}
		if err = a.Session(&gorm.Session{}).Where("("+failedAttempt+") = 1", true).
			Select("channel_id, " + primaryReason + " AS reason, COUNT(*) AS count").
			Group("channel_id, " + primaryReason).Order("channel_id, count DESC, reason").Scan(&reasons).Error; err != nil {
			return err
		}
		byChannel := make(map[int][]AnalyticsFailureReason)
		for _, row := range reasons {
			byChannel[row.ChannelID] = append(byChannel[row.ChannelID], AnalyticsFailureReason{Reason: row.Reason, Count: row.Count})
		}
		reportedTokens := int64(0)
		for _, channel := range result.Channels {
			result.FirstAssignments += channel.FirstAssignments
			result.Coverage.UnknownUsageAttempts += channel.UnknownUsageAttempts
			reportedTokens += channel.UpstreamInputTokens + channel.UpstreamOutputTokens
		}
		for i := range result.Channels {
			ch := &result.Channels[i]
			ch.FailureReasons = byChannel[ch.ChannelID]
			if result.Attempts > 0 {
				ch.AttemptShare = float64(ch.Attempts) / float64(result.Attempts)
			}
			if result.FirstAssignments > 0 {
				ch.FirstAssignmentShare = float64(ch.FirstAssignments) / float64(result.FirstAssignments)
			}
			if reportedTokens > 0 {
				share := float64(ch.UpstreamInputTokens+ch.UpstreamOutputTokens) / float64(reportedTokens)
				ch.ReportedTokenShare = &share
			}
		}
		return nil
	}, options)
	if err == nil {
		m.aggregateNativeBills(c.Request.Context(), billingTraces, &result)
	}
	return result, err
}

// Native billing may use a separate database. Read it AFTER the diagnostics
// snapshot to avoid nesting transactions on the same single-connection SQLite.
// The two observation times are explicit; missing/delayed bills are never zero.
func (m *Manager) aggregateNativeBills(parent context.Context, traces []billingTraceIdentity, result *AnalyticsResult) {
	if result.Requests > 100000 {
		result.Costs = map[string]string{"status": "limited", "reason": "narrow filters to at most 100000 requests for native billing aggregation"}
		return
	}
	if model.LOG_DB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	identities := map[string]int{}
	for _, trace := range traces {
		identities[trace.ID] = trace.UserID
	}
	linked := map[string]bool{}
	byChannel := map[int]int64{}
	var quota int64
	for offset := 0; offset < len(traces); offset += 500 {
		batch := traces[offset:min(offset+500, len(traces))]
		ids := make([]string, 0, len(batch))
		for _, trace := range batch {
			ids = append(ids, trace.ID)
		}
		var bills []struct {
			RequestID string
			UserID    int
			ChannelID int
			Quota     int64
		}
		err := model.LOG_DB.WithContext(ctx).Model(&model.Log{}).Select("request_id, user_id, channel_id, quota").Where("request_id IN ? AND type = ?", ids, model.LogTypeConsume).Limit(10001).Scan(&bills).Error
		if err != nil || len(bills) > 10000 {
			result.Costs = map[string]string{"status": "unavailable", "reason": "native billing query failed or exceeded the bounded result limit"}
			return
		}
		for _, bill := range bills {
			owner, exists := identities[bill.RequestID]
			if !exists || owner != bill.UserID {
				continue
			}
			if bill.Quota < 0 || bill.Quota > 2147483647 {
				result.Costs = map[string]string{"status": "unavailable", "reason": "native bill contains an out-of-range charge; review authoritative records"}
				return
			}
			quota += bill.Quota
			byChannel[bill.ChannelID] += bill.Quota
			linked[bill.RequestID] = true
		}
	}
	status := "linked"
	if len(linked) != len(traces) {
		status = "partial"
	}
	result.Costs = map[string]string{"status": status, "total_quota": fmt.Sprint(quota), "linked_requests": fmt.Sprint(len(linked)), "unlinked_requests": fmt.Sprint(len(traces) - len(linked)), "unit": "native_quota", "snapshot_at": fmt.Sprint(time.Now().Unix()), "reason": "authoritative recorded consume logs; unlinked requests may be delayed or unrecorded; this is not supplier cost"}
	for i := range result.Channels {
		ch := &result.Channels[i]
		ch.NativeQuota = byChannel[ch.ChannelID]
		if quota > 0 {
			share := float64(ch.NativeQuota) / float64(quota)
			ch.NativeQuotaShare = &share
		}
	}
}
func RegisterAnalytics(group *gin.RouterGroup) {
	group.GET("/analytics", func(c *gin.Context) {
		result, err := Default.Analytics(c)
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
	})
}
