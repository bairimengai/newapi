package linemanager

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/healthkit"
)

type ProbeConfig struct {
	Timezone              string `json:"timezone"`
	DailyCalls            int64  `json:"daily_calls"`
	DailyTokens           int64  `json:"daily_tokens"`
	DailyCostMicros       int64  `json:"daily_cost_micros"`
	TargetDailyCalls      int64  `json:"target_daily_calls"`
	TargetDailyTokens     int64  `json:"target_daily_tokens"`
	TargetDailyCostMicros int64  `json:"target_daily_cost_micros"`
	MaxOutputTokens       int64  `json:"max_output_tokens"`
	InputTokenReserve     int64  `json:"input_token_reserve"`
}

func DefaultProbeConfig() ProbeConfig {
	return ProbeConfig{Timezone: "Asia/Shanghai", DailyCalls: 1000, TargetDailyCalls: 100, MaxOutputTokens: 64, InputTokenReserve: 4096}
}
func (p ProbeConfig) normalized() ProbeConfig {
	if p.Timezone == "" {
		p.Timezone = "Asia/Shanghai"
	}
	if p.MaxOutputTokens == 0 {
		p.MaxOutputTokens = 64
	}
	if p.InputTokenReserve == 0 {
		p.InputTokenReserve = 4096
	}
	return p
}
func (p ProbeConfig) Validate() error {
	p = p.normalized()
	if _, err := time.LoadLocation(p.Timezone); err != nil {
		return errors.New("invalid probe timezone")
	}
	for _, n := range []int64{p.DailyCalls, p.DailyTokens, p.DailyCostMicros, p.TargetDailyCalls, p.TargetDailyTokens, p.TargetDailyCostMicros} {
		if n < 0 || n > 1000000000000 {
			return errors.New("invalid probe budget; expected 0..1000000000000")
		}
	}
	if p.MaxOutputTokens < 1 || p.MaxOutputTokens > 4096 || p.InputTokenReserve < 1 || p.InputTokenReserve > 1000000 {
		return errors.New("invalid probe token reservation")
	}
	return nil
}

type probeLimitsKey struct{}
type ProbeLimits struct {
	MaxOutputTokens   int64
	InputTokenReserve int64
}

func ProbeLimitsFromContext(ctx context.Context) (ProbeLimits, bool) {
	v, ok := ctx.Value(probeLimitsKey{}).(ProbeLimits)
	return v, ok
}

type ProbeTask struct {
	ID           string `gorm:"primaryKey;size:100" json:"id"`
	Key          string `gorm:"size:240;index" json:"key"`
	Epoch        uint64 `json:"epoch"`
	Revision     int64  `json:"revision"`
	CreatedAt    int64  `gorm:"index" json:"created_at"`
	FinishedAt   int64  `json:"finished_at"`
	Status       string `gorm:"size:40;index" json:"status"`
	Planned      int    `json:"planned"`
	Actual       int    `json:"actual"`
	Successes    int    `json:"successes"`
	UnknownUsage int    `json:"unknown_usage"`
	Reason       string `gorm:"type:text" json:"reason"`
}
type ProbeAttempt struct {
	ID              string `gorm:"primaryKey;size:100" json:"id"`
	TaskID          string `gorm:"index;size:100" json:"task_id"`
	Key             string `gorm:"size:240;index" json:"key"`
	ChannelID       int    `json:"channel_id"`
	Model           string `gorm:"size:200" json:"model"`
	Day             string `gorm:"size:10;index" json:"day"`
	CreatedAt       int64  `gorm:"index" json:"created_at"`
	FinishedAt      int64  `json:"finished_at"`
	Status          string `gorm:"size:40" json:"status"`
	Outcome         string `gorm:"size:30" json:"outcome"`
	UsageSource     string `gorm:"size:30" json:"usage_source"`
	ReservedTokens  int64  `json:"reserved_tokens"`
	AccountedTokens int64  `json:"accounted_tokens"`
	InputTokens     *int64 `json:"input_tokens"`
	OutputTokens    *int64 `json:"output_tokens"`
	Reason          string `gorm:"type:text" json:"reason"`
}
type ProbeBudgetLedger struct {
	ID      string `gorm:"primaryKey;size:64" json:"id"`
	Day     string `gorm:"size:10;index" json:"day"`
	Scope   string `gorm:"size:250" json:"scope"`
	Calls   int64  `json:"calls"`
	Tokens  int64  `json:"tokens"`
	Unknown int64  `json:"unknown"`
}

func (ProbeTask) TableName() string         { return "line_manager_probe_tasks" }
func (ProbeAttempt) TableName() string      { return "line_manager_probe_attempts" }
func (ProbeBudgetLedger) TableName() string { return "line_manager_probe_budgets" }

var errProbeDailyBudget = errors.New("probe daily budget exhausted")
var errProbeCostUnbounded = errors.New("strict cost budget paused: upstream maximum cost cannot be proven")

func probeLedgerID(day, scope string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(day+"\x00"+scope)))
}

// reserveProbe commits both global and target reservations before network I/O.
// Unknown/crashed attempts retain their whole reservation across restarts.
// Money limits fail closed until an adapter can prove a maximum provider cost.
func (m *Manager) reserveProbe(task ProbeTask, entity HealthEntity, name string, channelID, number int, p ProbeConfig, now time.Time) (ProbeAttempt, error) {
	p = p.normalized()
	if p.DailyCostMicros > 0 || p.TargetDailyCostMicros > 0 {
		return ProbeAttempt{}, errProbeCostUnbounded
	}
	location, _ := time.LoadLocation(p.Timezone)
	day := now.In(location).Format("2006-01-02")
	key := entity.Key()
	attempt := ProbeAttempt{ID: fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d:%s", task.ID, number, channelID, name)))), TaskID: task.ID, Key: key, ChannelID: channelID, Model: name, Day: day, CreatedAt: now.Unix(), Status: "reserved", UsageSource: "unknown", ReservedTokens: p.MaxOutputTokens + p.InputTokenReserve, AccountedTokens: p.MaxOutputTokens + p.InputTokenReserve}
	err := m.healthTransaction(func(tx *gorm.DB) error {
		if err := tx.Create(&attempt).Error; err != nil {
			return err
		}
		for _, scope := range []string{"global", key} {
			ledger := ProbeBudgetLedger{ID: probeLedgerID(day, scope), Day: day, Scope: scope}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ledger).Error; err != nil {
				return err
			}
			maxCalls, maxTokens := p.DailyCalls, p.DailyTokens
			if scope != "global" {
				maxCalls, maxTokens = p.TargetDailyCalls, p.TargetDailyTokens
			}
			q := tx.Model(&ProbeBudgetLedger{}).Where("id = ? AND calls < ? AND tokens <= ?", ledger.ID, int64(1000000000000), int64(1000000000000)-attempt.ReservedTokens)
			if maxCalls > 0 {
				q = q.Where("calls < ?", maxCalls)
			}
			if maxTokens > 0 {
				q = q.Where("tokens <= ?", maxTokens-attempt.ReservedTokens)
			}
			result := q.Updates(map[string]any{"calls": gorm.Expr("calls + 1"), "tokens": gorm.Expr("tokens + ?", attempt.ReservedTokens), "unknown": gorm.Expr("unknown + 1")})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errProbeDailyBudget
			}
		}
		result := tx.Model(&ProbeTask{}).Where("id = ? AND status = ?", task.ID, "running").Update("actual", gorm.Expr("actual + 1"))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("probe task no longer running")
		}
		return nil
	})
	return attempt, err
}
func (m *Manager) completeProbe(attempt ProbeAttempt, evidence healthkit.Evidence, outcome healthkit.Outcome) error {
	known := evidence.UsageSource == "upstream" && evidence.InputTokens != nil && evidence.OutputTokens != nil && *evidence.InputTokens >= 0 && *evidence.OutputTokens >= 0 && *evidence.InputTokens <= 1000000000 && *evidence.OutputTokens <= 1000000000
	accounted := attempt.ReservedTokens
	status := "unknown_usage"
	if known {
		accounted = *evidence.InputTokens + *evidence.OutputTokens
		status = "completed"
	}
	return m.healthTransaction(func(tx *gorm.DB) error {
		values := map[string]any{"status": status, "finished_at": time.Now().Unix(), "outcome": string(outcome), "usage_source": evidence.UsageSource, "input_tokens": evidence.InputTokens, "output_tokens": evidence.OutputTokens, "accounted_tokens": accounted}
		if evidence.Error != "" {
			values["reason"] = safeIncidentText(evidence.Error)
		}
		if accounted > attempt.ReservedTokens {
			values["reason"] = "upstream usage exceeded reservation; provider limit is not a verified cost guarantee"
		}
		result := tx.Model(&ProbeAttempt{}).Where("id = ? AND status = ?", attempt.ID, "reserved").Updates(values)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if known {
			for _, scope := range []string{"global", attempt.Key} {
				if err := tx.Model(&ProbeBudgetLedger{}).Where("id = ?", probeLedgerID(attempt.Day, scope)).Updates(map[string]any{"tokens": gorm.Expr("tokens + ?", accounted-attempt.ReservedTokens), "unknown": gorm.Expr("unknown - 1")}).Error; err != nil {
					return err
				}
			}
		}
		updates := map[string]any{}
		if outcome == healthkit.Success {
			updates["successes"] = gorm.Expr("successes + 1")
		}
		if !known {
			updates["unknown_usage"] = gorm.Expr("unknown_usage + 1")
		}
		if len(updates) > 0 {
			return tx.Model(&ProbeTask{}).Where("id = ?", attempt.TaskID).Updates(updates).Error
		}
		return nil
	})
}

// reconcileProbeUsage accepts a verified vendor usage count, never a replay.
// It deliberately does not change the health outcome or recovery phase.
func (m *Manager) reconcileProbeUsage(id string, tokens int64, reason string) error {
	if tokens < 0 || tokens > 2000000000 || reason == "" || len(reason) > 1000 {
		return errors.New("verified tokens and reconciliation reason required")
	}
	return m.healthTransaction(func(tx *gorm.DB) error {
		var a ProbeAttempt
		if err := tx.First(&a, "id = ?", id).Error; err != nil {
			return err
		}
		if a.Status != "unknown_usage" && a.Status != "interrupted" {
			return errors.New("only unknown completed or interrupted probes can be reconciled")
		}
		result := tx.Model(&ProbeAttempt{}).Where("id = ? AND status = ?", id, a.Status).Updates(map[string]any{"status": "reconciled", "accounted_tokens": tokens, "usage_source": "administrator_verified", "reason": safeIncidentText(reason)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		for _, scope := range []string{"global", a.Key} {
			if err := tx.Model(&ProbeBudgetLedger{}).Where("id = ?", probeLedgerID(a.Day, scope)).Updates(map[string]any{"tokens": gorm.Expr("tokens + ?", tokens-a.AccountedTokens), "unknown": gorm.Expr("unknown - 1")}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
func registerProbeHTTP(group *gin.RouterGroup) {
	group.GET("/probes/tasks", func(c *gin.Context) {
		var rows []ProbeTask
		q := Default.db.Order("created_at DESC").Limit(200)
		if key := c.Query("key"); key != "" {
			q = q.Where("key = ?", key)
		}
		if err := q.Find(&rows).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, rows)
	})
	group.GET("/probes/tasks/:id", func(c *gin.Context) {
		var task ProbeTask
		if err := Default.db.First(&task, "id = ?", c.Param("id")).Error; err != nil {
			fail(c, err)
			return
		}
		var attempts []ProbeAttempt
		if err := Default.db.Where("task_id = ?", task.ID).Order("created_at, id").Find(&attempts).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"task": task, "attempts": attempts})
	})
	group.GET("/probes/budgets", func(c *gin.Context) {
		var rows []ProbeBudgetLedger
		cfg := Default.Snapshot().Config.Probes.normalized()
		loc, _ := time.LoadLocation(cfg.Timezone)
		day := time.Now().In(loc).Format("2006-01-02")
		if err := Default.db.Where("day = ?", day).Order("scope").Limit(2000).Find(&rows).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"config": cfg, "ledgers": rows, "token_accounting": "reserved_then_known_usage; unknown remains reserved", "strict_cost_supported": false})
	})
	group.POST("/probes/reconcile", func(c *gin.Context) {
		var input struct {
			ID     string `json:"id"`
			Tokens int64  `json:"tokens"`
			Reason string `json:"reason"`
		}
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &input); err != nil {
			fail(c, err)
			return
		}
		if strings.TrimSpace(input.Reason) == "" {
			fail(c, errors.New("reconciliation reason required"))
			return
		}
		if err := Default.reconcileProbeUsage(input.ID, input.Tokens, fmt.Sprintf("actor %d: %s", c.GetInt("id"), input.Reason)); err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"reconciled": true})
	})
}
