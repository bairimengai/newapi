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
	CostCurrency          string              `json:"cost_currency"`
	CostContracts         []ProbeCostContract `json:"cost_contracts"`
	Timezone              string              `json:"timezone"`
	DailyCalls            int64               `json:"daily_calls"`
	DailyTokens           int64               `json:"daily_tokens"`
	DailyCostMicros       int64               `json:"daily_cost_micros"`
	TargetDailyCalls      int64               `json:"target_daily_calls"`
	TargetDailyTokens     int64               `json:"target_daily_tokens"`
	TargetDailyCostMicros int64               `json:"target_daily_cost_micros"`
	MaxOutputTokens       int64               `json:"max_output_tokens"`
	InputTokenReserve     int64               `json:"input_token_reserve"`
}

func DefaultProbeConfig() ProbeConfig {
	return ProbeConfig{CostCurrency: "USD", Timezone: "Asia/Shanghai", DailyCalls: 1000, TargetDailyCalls: 100, MaxOutputTokens: 64, InputTokenReserve: 4096}
}
func (p ProbeConfig) normalized() ProbeConfig {
	if p.CostCurrency == "" {
		p.CostCurrency = "USD"
	}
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
	if err := p.validateCostContracts(); err != nil {
		return err
	}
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
	ManualChannelOwner string
	MaxOutputTokens    int64
	InputTokenReserve  int64
	ChannelFingerprint string
}

func ProbeLimitsFromContext(ctx context.Context) (ProbeLimits, bool) {
	v, ok := ctx.Value(probeLimitsKey{}).(ProbeLimits)
	return v, ok
}
func ContextWithProbeLimits(ctx context.Context, limits ProbeLimits) context.Context {
	return context.WithValue(ctx, probeLimitsKey{}, limits)
}

type ProbeTask struct {
	ControllerEpoch int64  `gorm:"default:0" json:"controller_epoch"`
	DetailsExpired  bool   `json:"details_expired"`
	ID              string `gorm:"primaryKey;size:100" json:"id"`
	BatchID         string `gorm:"size:100;index" json:"batch_id"`
	Mode            string `gorm:"size:20" json:"mode"`
	Key             string `gorm:"size:240;index" json:"key"`
	Epoch           uint64 `json:"epoch"`
	Revision        int64  `json:"revision"`
	CreatedAt       int64  `gorm:"index" json:"created_at"`
	FinishedAt      int64  `json:"finished_at"`
	NextRunAt       int64  `gorm:"index;default:0" json:"next_run_at"`
	LastSliceAt     int64  `gorm:"default:0" json:"last_slice_at"`
	Manual          bool   `json:"manual"`
	Status          string `gorm:"size:40;index" json:"status"`
	Planned         int    `json:"planned"`
	Actual          int    `json:"actual"`
	Successes       int    `json:"successes"`
	UnknownUsage    int    `json:"unknown_usage"`
	Reason          string `gorm:"type:text" json:"reason"`
}
type ProbeBatch struct {
	ID          string `gorm:"primaryKey;size:100" json:"id"`
	Actor       int    `json:"actor"`
	Fingerprint string `gorm:"size:64" json:"-"`
	Mode        string `gorm:"size:20" json:"mode"`
	Status      string `gorm:"size:30;index" json:"status"`
	Revision    int64  `json:"revision"`
	CreatedAt   int64  `gorm:"index" json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
	FinishedAt  int64  `json:"finished_at"`
	Total       int    `json:"total"`
	Dispatches  int    `json:"dispatches"`
	Reason      string `gorm:"type:text" json:"reason"`
}

func (ProbeBatch) TableName() string { return "line_manager_probe_batches" }

type ProbeAttempt struct {
	ControllerEpoch        int64  `gorm:"default:0" json:"controller_epoch"`
	CostContractID         string `gorm:"size:64" json:"cost_contract_id"`
	CostChannelFingerprint string `gorm:"size:64" json:"cost_channel_fingerprint"`
	CostCurrency           string `gorm:"size:3" json:"cost_currency"`
	CostStatus             string `gorm:"size:20" json:"cost_status"`
	ReservedCostMicros     int64  `gorm:"default:0" json:"reserved_cost_micros"`
	AccountedCostMicros    int64  `gorm:"default:0" json:"accounted_cost_micros"`
	ID                     string `gorm:"primaryKey;size:100" json:"id"`
	TaskID                 string `gorm:"index;size:100" json:"task_id"`
	Key                    string `gorm:"size:240;index" json:"key"`
	ChannelID              int    `json:"channel_id"`
	Model                  string `gorm:"size:200" json:"model"`
	LineID                 string `gorm:"size:120" json:"line_id"`
	Alias                  string `gorm:"size:200" json:"alias"`
	PolicyVersion          int64  `json:"policy_version"`
	QualityReason          string `gorm:"size:200" json:"quality_reason"`
	Day                    string `gorm:"size:10;index" json:"day"`
	CreatedAt              int64  `gorm:"index" json:"created_at"`
	FinishedAt             int64  `json:"finished_at"`
	Status                 string `gorm:"size:40" json:"status"`
	Outcome                string `gorm:"size:30" json:"outcome"`
	UsageSource            string `gorm:"size:30" json:"usage_source"`
	ReservedTokens         int64  `json:"reserved_tokens"`
	AccountedTokens        int64  `json:"accounted_tokens"`
	InputTokens            *int64 `json:"input_tokens"`
	OutputTokens           *int64 `json:"output_tokens"`
	Reason                 string `gorm:"type:text" json:"reason"`
}
type ProbeBudgetLedger struct {
	CostCurrency        string `gorm:"size:3" json:"cost_currency"`
	CostMicros          int64  `gorm:"default:0" json:"cost_micros"`
	CostReconciliations int64  `gorm:"default:0" json:"cost_reconciliations"`
	ID                  string `gorm:"primaryKey;size:64" json:"id"`
	Day                 string `gorm:"size:10;index" json:"day"`
	Scope               string `gorm:"size:250" json:"scope"`
	Calls               int64  `json:"calls"`
	Tokens              int64  `json:"tokens"`
	Unknown             int64  `json:"unknown"`
}

func (ProbeTask) TableName() string         { return "line_manager_probe_tasks" }
func (ProbeAttempt) TableName() string      { return "line_manager_probe_attempts" }
func (ProbeBudgetLedger) TableName() string { return "line_manager_probe_budgets" }

var errProbeDailyBudget = errors.New("probe daily budget exhausted")
var errProbeCostUnbounded = errors.New("strict cost budget paused: upstream maximum cost cannot be proven")

func probeLedgerID(day, scope string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(day+"\x00"+scope)))
}
func probeAttemptID(taskID string, number, channelID int, name string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d:%s", taskID, number, channelID, name))))
}

// reserveProbe commits both global and target reservations before network I/O.
// Unknown/crashed attempts retain their whole reservation across restarts.
// Money limits fail closed until an adapter can prove a maximum provider cost.
func (m *Manager) reserveProbe(task ProbeTask, entity HealthEntity, name string, channelID, number int, p ProbeConfig, now time.Time, targets ...recoveryTarget) (ProbeAttempt, error) {
	p = p.normalized()
	contract, contractID, err := m.probeCostReservation(channelID, name, p, now)
	if err != nil {
		return ProbeAttempt{}, err
	}
	location, _ := time.LoadLocation(p.Timezone)
	day := now.In(location).Format("2006-01-02")
	key := entity.Key()
	attempt := ProbeAttempt{ID: probeAttemptID(task.ID, number, channelID, name), TaskID: task.ID, Key: key, ChannelID: channelID, Model: name, Day: day, CreatedAt: now.Unix(), Status: "reserved", UsageSource: "unknown", ReservedTokens: p.MaxOutputTokens + p.InputTokenReserve, AccountedTokens: p.MaxOutputTokens + p.InputTokenReserve}
	attempt.ControllerEpoch = m.currentControllerEpoch()
	if contractID != "" {
		attempt.CostContractID, attempt.CostCurrency, attempt.CostStatus = contractID, p.CostCurrency, "reserved"
		attempt.CostChannelFingerprint = contract.ChannelFingerprint
		attempt.ReservedCostMicros, attempt.AccountedCostMicros = contract.MaxCostMicros, contract.MaxCostMicros
	}
	if len(targets) > 0 {
		attempt.LineID = targets[0].LineID
		attempt.Alias = targets[0].Alias
		attempt.PolicyVersion = policyVersion(targets[0].Policy)
	}
	err = m.healthTransaction(func(tx *gorm.DB) error {
		if err := reserveProbeCostContract(tx, attempt); err != nil {
			return err
		}
		if task.BatchID != "" {
			result := tx.Model(&ProbeBatch{}).Where("id = ? AND status = ?", task.BatchID, "active").Updates(map[string]any{"updated_at": now.Unix(), "dispatches": gorm.Expr("dispatches + 1")})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("probe batch no longer active")
			}
		}
		if err := tx.Create(&attempt).Error; err != nil {
			return err
		}
		for _, scope := range []string{"global", key} {
			ledger := ProbeBudgetLedger{ID: probeLedgerID(day, scope), Day: day, Scope: scope}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ledger).Error; err != nil {
				return err
			}
			maxCalls, maxTokens, maxCost := p.DailyCalls, p.DailyTokens, p.DailyCostMicros
			if scope != "global" {
				maxCalls, maxTokens, maxCost = p.TargetDailyCalls, p.TargetDailyTokens, p.TargetDailyCostMicros
			}
			q := tx.Model(&ProbeBudgetLedger{}).Where("id = ? AND calls < ? AND tokens <= ?", ledger.ID, int64(1000000000000), int64(1000000000000)-attempt.ReservedTokens)
			if maxCalls > 0 {
				q = q.Where("calls < ?", maxCalls)
			}
			if maxTokens > 0 {
				q = q.Where("tokens <= ?", maxTokens-attempt.ReservedTokens)
			}
			values := map[string]any{"calls": gorm.Expr("calls + 1"), "tokens": gorm.Expr("tokens + ?", attempt.ReservedTokens), "unknown": gorm.Expr("unknown + 1")}
			if contractID != "" {
				q = q.Where("cost_micros <= ?", int64(1000000000000)-attempt.ReservedCostMicros).Where("(cost_currency = ? OR cost_currency = '' OR cost_currency IS NULL)", p.CostCurrency)
				if maxCost > 0 {
					q = q.Where("cost_micros <= ?", maxCost-attempt.ReservedCostMicros)
				}
				values["cost_micros"], values["cost_currency"] = gorm.Expr("cost_micros + ?", attempt.ReservedCostMicros), p.CostCurrency
			}
			result := q.Updates(values)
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
func (m *Manager) completeProbe(attempt ProbeAttempt, evidence healthkit.Evidence, outcome healthkit.Outcome, reasons ...string) error {
	known := evidence.UsageSource == "upstream" && evidence.InputTokens != nil && evidence.OutputTokens != nil && *evidence.InputTokens >= 0 && *evidence.OutputTokens >= 0 && *evidence.InputTokens <= 1000000000 && *evidence.OutputTokens <= 1000000000
	accounted := attempt.ReservedTokens
	status := "unknown_usage"
	if known {
		accounted = *evidence.InputTokens + *evidence.OutputTokens
		status = "completed"
	}
	cfg := m.Snapshot().Config.Notifications
	return m.healthTransaction(func(tx *gorm.DB) error {
		values := map[string]any{"status": status, "finished_at": time.Now().Unix(), "outcome": string(outcome), "usage_source": evidence.UsageSource, "input_tokens": evidence.InputTokens, "output_tokens": evidence.OutputTokens, "accounted_tokens": accounted}
		if len(reasons) > 0 {
			values["quality_reason"] = safeIncidentText(reasons[0])
		}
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
				if err := adjustProbeLedger(tx, attempt.Day, scope, attempt.ReservedTokens, accounted); err != nil {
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
			if err := tx.Model(&ProbeTask{}).Where("id = ?", attempt.TaskID).Updates(updates).Error; err != nil {
				return err
			}
		}
		if len(notificationGroups(cfg, "probe_completed")) > 0 {
			now := time.Now().Unix()
			event := Incident{CreatedAt: now, NextAttempt: now, Kind: "probe_completed", Key: attempt.Key, Detail: LargeText(outcome)}
			if err := prepareIncident(&event, cfg); err != nil {
				return err
			}
			return tx.Create(&event).Error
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
			if err := adjustProbeLedger(tx, a.Day, scope, a.AccountedTokens, tokens); err != nil {
				return err
			}
		}
		if a.Status == "unknown_usage" {
			return tx.Model(&ProbeTask{}).Where("id = ? AND unknown_usage > ?", a.TaskID, 0).Update("unknown_usage", gorm.Expr("unknown_usage - 1")).Error
		}
		return nil
	})
}
func adjustProbeLedger(tx *gorm.DB, day, scope string, previous, actual int64) error {
	result := tx.Model(&ProbeBudgetLedger{}).Where("id = ? AND unknown > ? AND tokens >= ? AND tokens <= ?", probeLedgerID(day, scope), 0, previous, int64(1000000000000)-max(int64(0), actual-previous)).Updates(map[string]any{"tokens": gorm.Expr("tokens + ?", actual-previous), "unknown": gorm.Expr("unknown - 1")})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("probe ledger mismatch; reservation retained for reconciliation")
	}
	return nil
}
func registerProbeHTTP(group *gin.RouterGroup) {
	registerProbeBatchHTTP(group)
	registerProbeCostHTTP(group)
	group.GET("/probes/tasks", func(c *gin.Context) {
		page, size, err := probePage(c)
		if err != nil {
			fail(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		var rows []ProbeTask
		q := Default.db.WithContext(ctx).Model(&ProbeTask{})
		if key := c.Query("key"); key != "" {
			q = q.Where(clause.Eq{Column: "key", Value: key})
		}
		for _, field := range []string{"batch_id", "status"} {
			if value := c.Query(field); value != "" {
				q = q.Where(clause.Eq{Column: field, Value: value})
			}
		}
		var total int64
		if err = q.Count(&total).Error; err == nil {
			err = q.Order("created_at DESC, id DESC").Offset((page - 1) * size).Limit(size).Find(&rows).Error
		}
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"success": true, "data": rows, "meta": gin.H{"total": total, "page": page, "page_size": size}})
	})
	group.GET("/probes/tasks/:id", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		db := Default.db.WithContext(ctx)
		var task ProbeTask
		if err := db.First(&task, "id = ?", c.Param("id")).Error; err != nil {
			fail(c, err)
			return
		}
		var attempts []ProbeAttempt
		if err := db.Where("task_id = ?", task.ID).Order("created_at, id").Limit(200).Find(&attempts).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"task": task, "attempts": attempts, "attempts_limit": 200, "attempts_truncated": task.Actual > len(attempts)})
	})
	group.GET("/probes/attempts", func(c *gin.Context) {
		page, size, err := probePage(c)
		if err != nil {
			fail(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		q := Default.db.WithContext(ctx).Model(&ProbeAttempt{})
		if revision := c.Query("revision"); revision != "" {
			task := Default.db.Model(&ProbeTask{}).Select("id").Where("revision = ?", revision)
			if epoch := c.Query("epoch"); epoch != "" {
				task = task.Where("epoch = ?", epoch)
			}
			q = q.Where("task_id IN (?)", task)
		}
		for _, field := range []string{"task_id", "status", "cost_status", "line_id", "alias", "channel_id", "model"} {
			if value := c.Query(field); value != "" {
				q = q.Where(clause.Eq{Column: field, Value: value})
			}
		}
		var total int64
		var rows []ProbeAttempt
		if err = q.Count(&total).Error; err == nil {
			err = q.Order("created_at DESC, id DESC").Offset((page - 1) * size).Limit(size).Find(&rows).Error
		}
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"items": rows, "total": total, "page": page, "page_size": size})
	})
	group.GET("/probes/budgets", func(c *gin.Context) {
		page, size, err := probePage(c)
		if err != nil {
			fail(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		var rows []ProbeBudgetLedger
		cfg := Default.Snapshot().Config.Probes.normalized()
		loc, _ := time.LoadLocation(cfg.Timezone)
		day := time.Now().In(loc).Format("2006-01-02")
		if requested := c.Query("day"); requested != "" {
			if _, err = time.Parse("2006-01-02", requested); err != nil {
				fail(c, errors.New("day must be YYYY-MM-DD"))
				return
			}
			day = requested
		}
		q := Default.db.WithContext(ctx).Model(&ProbeBudgetLedger{}).Where("day = ?", day)
		if scope := c.Query("scope"); scope != "" {
			q = q.Where("scope = ?", scope)
		}
		var total int64
		if err = q.Count(&total).Error; err == nil {
			err = q.Order("scope").Offset((page - 1) * size).Limit(size).Find(&rows).Error
		}
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"config": cfg, "ledgers": rows, "day": day, "total": total, "page": page, "page_size": size, "token_accounting": "reserved_then_known_usage; unknown remains reserved", "strict_cost_supported": true, "cost_accounting": "supplier_contract_cap_reserved; independent_verified_bill_required; not_a_gateway_enforced_supplier_charge_limit"})
	})
	group.POST("/probes/reconcile", func(c *gin.Context) {
		var input struct {
			ID     string `json:"id"`
			Tokens *int64 `json:"tokens"`
			Reason string `json:"reason"`
		}
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &input); err != nil {
			fail(c, err)
			return
		}
		if strings.TrimSpace(input.Reason) == "" || input.Tokens == nil {
			fail(c, errors.New("reconciliation reason required"))
			return
		}
		if err := Default.reconcileProbeUsage(input.ID, *input.Tokens, fmt.Sprintf("actor %d: %s", c.GetInt("id"), input.Reason)); err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"reconciled": true})
	})
}
