package linemanager

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"strconv"
	"strings"
)

// Attempt-level predicates apply to ONE attempt, not unrelated attempts in a
// request. Lists and exports use the same query builder.
func traceQuery(c *gin.Context, db *gorm.DB) (*gorm.DB, error) {
	q := db.Model(&Trace{})
	for _, f := range []string{"alias", "line_id", "actual_line_id", "group_name", "status"} {
		if v := c.Query(f); v != "" {
			q = q.Where(f+" = ?", v)
		}
	}
	if c.Query("anomalies") == "true" {
		q = q.Where("(failures_count > 0 OR quality = ? OR status IN ? OR (success = ? AND (status IS NULL OR status = '')))", "failure", []string{"failed", "interrupted", "cancelled", "unknown"}, false)
	}
	if v := c.Query("request_id"); v != "" {
		q = q.Where("id = ?", v)
	}
	if v := c.Query("success"); v != "" {
		if v != "true" && v != "false" {
			return nil, errors.New("invalid success filter")
		}
		q = q.Where("success = ?", v == "true")
	}
	numbers := map[string]int64{}
	for _, f := range []string{"user_id", "token_id", "revision", "channel_id", "start_time", "end_time", "min_first_text_ms", "min_complete_ms"} {
		if v := c.Query(f); v != "" {
			n, e := strconv.ParseInt(v, 10, 64)
			if e != nil || n < 0 {
				return nil, errors.New("invalid numeric trace filter")
			}
			numbers[f] = n
			switch f {
			case "channel_id":
			case "start_time":
				q = q.Where("created_at >= ?", n)
			case "end_time":
				q = q.Where("created_at <= ?", n)
			case "min_first_text_ms":
				q = q.Where("first_text_ms >= ?", n)
			case "min_complete_ms":
				q = q.Where("complete_ms >= ?", n)
			default:
				q = q.Where(f+" = ?", n)
			}
		}
	}
	start, hasStart := numbers["start_time"]
	end, hasEnd := numbers["end_time"]
	if hasStart && hasEnd && start > end {
		return nil, errors.New("start time must not be after end time")
	}
	a := db.Model(&AttemptRecord{}).Select("trace_id")
	hasAttempt := false
	if n, yes := numbers["channel_id"]; yes {
		hasAttempt = true
		a = a.Where("channel_id = ?", n)
	}
	for _, f := range []string{"error_code", "model", "returned_model", "upstream_request_id"} {
		if v := c.Query(f); v != "" {
			hasAttempt = true
			a = a.Where(f+" = ?", v)
		}
	}
	if v := c.Query("error_keyword"); v != "" {
		hasAttempt = true
		literal := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(v)
		a = a.Where("error LIKE ? ESCAPE '!'", "%"+literal+"%")
	}
	if hasAttempt {
		var legacy []Trace
		if err := q.Session(&gorm.Session{}).Where("(attempts_indexed = ? OR attempts_indexed IS NULL) AND (status IS NULL OR status <> ?)", false, "running").Limit(1001).Find(&legacy).Error; err != nil {
			return nil, err
		}
		if len(legacy) > 1000 {
			return nil, errors.New("historical attempt indexing is in progress; retry after maintenance completes")
		}
		ids := []string{}
		for _, t := range legacy {
			if t.Payload == "" {
				continue
			}
			var attempts []Attempt
			if err := common.UnmarshalJsonStr(string(t.Payload), &attempts); err != nil {
				return nil, errors.New("historical trace payload is invalid")
			}
			for _, candidate := range attempts {
				if matchesAttempt(c, candidate, numbers) {
					ids = append(ids, t.ID)
					break
				}
			}
		}
		if len(ids) > 0 {
			q = q.Where("id IN (?) OR id IN ?", a, ids)
		} else {
			q = q.Where("id IN (?)", a)
		}
	}
	return q, nil
}
func matchesAttempt(c *gin.Context, a Attempt, n map[string]int64) bool {
	if v, ok := n["channel_id"]; ok && int64(a.ChannelID) != v {
		return false
	}
	for f, v := range map[string]string{"error_code": a.ErrorCode, "model": a.Model, "returned_model": a.ReturnedModel, "upstream_request_id": a.UpstreamRequestID} {
		if wanted := c.Query(f); wanted != "" && wanted != v {
			return false
		}
	}
	return c.Query("error_keyword") == "" || strings.Contains(a.Error, c.Query("error_keyword"))
}

type TraceFilterCoverage struct {
	ExpiredDetails          int64 `json:"expired_details"`
	AttemptFilterIncomplete bool  `json:"attempt_filter_incomplete"`
}

func traceFilterCoverage(c *gin.Context, db *gorm.DB) (TraceFilterCoverage, error) {
	copy := c.Copy()
	copy.Request = c.Request.Clone(c.Request.Context())
	u := *c.Request.URL
	query := u.Query()
	has := false
	for _, key := range []string{"channel_id", "model", "returned_model", "upstream_request_id", "error_code", "error_keyword"} {
		if query.Get(key) != "" {
			has = true
		}
		query.Del(key)
	}
	u.RawQuery = query.Encode()
	copy.Request.URL = &u
	result := TraceFilterCoverage{}
	if !has {
		return result, nil
	}
	base, err := traceQuery(copy, db)
	if err != nil {
		return result, err
	}
	err = base.Where("details_expired = ?", true).Count(&result.ExpiredDetails).Error
	result.AttemptFilterIncomplete = result.ExpiredDetails > 0
	return result, err
}

func (m *Manager) TraceDetail(id string) (Trace, error) {
	var t Trace
	if err := m.db.First(&t, "id = ?", id).Error; err != nil {
		return t, err
	}
	if !t.DetailsExpired {
		if t.AttemptsIndexed {
			var rows []AttemptRecord
			if err := m.db.Where("trace_id = ?", id).Order("number").Find(&rows).Error; err != nil {
				return t, err
			}
			for _, row := range rows {
				t.Attempts = append(t.Attempts, row.Attempt)
			}
		} else if t.Payload != "" {
			if err := common.UnmarshalJsonStr(string(t.Payload), &t.Attempts); err != nil {
				return t, err
			}
		}
	}
	return t, nil
}

type NativeBill struct {
	ID               int    `json:"id"`
	Quota            int    `json:"quota"`
	ModelName        string `json:"model_name"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
}

func nativeBills(trace Trace) (string, []NativeBill) {
	if model.LOG_DB == nil {
		return "unavailable", nil
	}
	var bills []NativeBill
	err := model.LOG_DB.Model(&model.Log{}).Select("id", "quota", "model_name", "prompt_tokens", "completion_tokens").Where("request_id = ? AND type = ? AND user_id = ?", trace.ID, model.LogTypeConsume, trace.UserID).Order("id").Limit(100).Scan(&bills).Error
	if err != nil {
		return "unavailable", nil
	}
	if len(bills) == 0 {
		return "pending_or_not_recorded", nil
	}
	return "linked", bills
}
