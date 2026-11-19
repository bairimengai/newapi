package linemanager

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ProbeCostContract is an administrator-verified SUPPLIER cap, not an assertion
// that the gateway can control a supplier's billing. It must cover every outcome
// (including failed and cancelled calls), hidden usage and fees. Currency units
// are millionths of the stated currency, independent of native model pricing.
type ProbeCostContract struct {
	ChannelID          int    `json:"channel_id"`
	Model              string `json:"model"`
	ChannelFingerprint string `json:"channel_fingerprint"`
	MaxCostMicros      int64  `json:"max_cost_micros"`
	Reference          string `json:"reference"`
	ValidUntil         int64  `json:"valid_until"`
}

type ProbeCostHold struct {
	ID             string `gorm:"primaryKey;size:64" json:"id"`
	Blocked        bool   `gorm:"default:false" json:"blocked"`
	Dispatches     int64  `gorm:"default:0" json:"dispatches"`
	CauseAttemptID string `gorm:"size:100" json:"cause_attempt_id"`
	BlockedAt      int64  `json:"blocked_at"`
	ReleasedAt     int64  `json:"released_at"`
}

type ProbeCostReview struct {
	ID         uint64 `gorm:"primaryKey" json:"id"`
	ContractID string `gorm:"size:64;index" json:"contract_id"`
	AttemptID  string `gorm:"size:100;index" json:"attempt_id"`
	Actor      int    `json:"actor"`
	Action     string `gorm:"size:30" json:"action"`
	CostMicros int64  `json:"cost_micros"`
	Currency   string `gorm:"size:3" json:"currency"`
	Reason     string `gorm:"type:text" json:"reason"`
	CreatedAt  int64  `gorm:"index" json:"created_at"`
}

func (ProbeCostHold) TableName() string   { return "line_manager_probe_cost_holds" }
func (ProbeCostReview) TableName() string { return "line_manager_probe_cost_reviews" }
func probeCostModels() []any              { return []any{&ProbeCostHold{}, &ProbeCostReview{}} }

func (p ProbeConfig) validateCostContracts() error {
	if len(p.CostCurrency) != 3 || p.CostCurrency != strings.ToUpper(p.CostCurrency) {
		return errors.New("probe cost currency must be an uppercase three-letter currency code")
	}
	for _, r := range p.CostCurrency {
		if r < 'A' || r > 'Z' {
			return errors.New("invalid probe cost currency")
		}
	}
	if len(p.CostContracts) > 1000 {
		return errors.New("too many probe cost contracts")
	}
	seen := map[string]bool{}
	for _, contract := range p.CostContracts {
		key := fmt.Sprintf("%d\x00%s", contract.ChannelID, contract.Model)
		fingerprint, err := hex.DecodeString(contract.ChannelFingerprint)
		if contract.ChannelID <= 0 || strings.TrimSpace(contract.Model) != contract.Model || contract.Model == "" || len(contract.Model) > 200 || len(fingerprint) != 32 || err != nil || contract.MaxCostMicros < 1 || contract.MaxCostMicros > 1000000000000 || strings.TrimSpace(contract.Reference) == "" || len(contract.Reference) > 1000 || contract.ValidUntil <= 0 || seen[key] {
			return errors.New("invalid or duplicate supplier cost contract")
		}
		seen[key] = true
	}
	return nil
}

func probeChannelFingerprint(channel *model.Channel) string {
	// Hash only. Never return or persist the underlying credentials in contracts.
	data, _ := common.Marshal([]any{channel.Id, channel.Type, channel.Key, channel.BaseURL, channel.OpenAIOrganization, channel.ModelMapping, channel.Setting, channel.ParamOverride, channel.HeaderOverride, channel.Other, channel.OtherSettings, channel.ChannelInfo.IsMultiKey})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// ValidateProbeCostChannel binds the eventual native probe to the channel
// configuration used by the supplier contract, closing the reservation/load race.
func ValidateProbeCostChannel(ctx context.Context, channel *model.Channel) error {
	limits, managed := ProbeLimitsFromContext(ctx)
	if managed && limits.ChannelFingerprint != "" && (channel == nil || probeChannelFingerprint(channel) != limits.ChannelFingerprint) {
		return errors.New("supplier cost contract channel changed before probe dispatch")
	}
	return nil
}

func (m *Manager) probeCostReservation(channelID int, name string, p ProbeConfig, now time.Time) (ProbeCostContract, string, error) {
	if p.DailyCostMicros == 0 && p.TargetDailyCostMicros == 0 {
		return ProbeCostContract{}, "", nil
	}
	var contract ProbeCostContract
	for _, candidate := range p.CostContracts {
		if candidate.ChannelID == channelID && candidate.Model == name {
			contract = candidate
			break
		}
	}
	if contract.MaxCostMicros <= 0 || contract.ValidUntil <= now.Unix() {
		return contract, "", errProbeCostUnbounded
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var channel model.Channel
	if err := m.db.WithContext(ctx).First(&channel, channelID).Error; err != nil {
		return contract, "", errProbeCostUnbounded
	}
	if probeChannelFingerprint(&channel) != contract.ChannelFingerprint {
		return contract, "", errProbeCostUnbounded
	}
	data, err := common.Marshal([]any{p.CostCurrency, contract})
	if err != nil {
		return contract, "", err
	}
	return contract, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func reserveProbeCostContract(tx *gorm.DB, a ProbeAttempt) error {
	if a.CostContractID == "" {
		return nil
	}
	hold := ProbeCostHold{ID: a.CostContractID}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&hold).Error; err != nil {
		return err
	}
	result := tx.Model(&ProbeCostHold{}).Where("id = ? AND blocked = ?", a.CostContractID, false).Update("dispatches", gorm.Expr("dispatches + 1"))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("supplier cost contract suspended after a reported overcharge")
	}
	return nil
}

// reconcileProbeCost records an actual supplier bill, even when it exceeds the
// promised cap. No model request or native billing is replayed. Unknown costs
// retain the whole reservation until this independent evidence is supplied.
func (m *Manager) reconcileProbeCost(id string, actual int64, currency, reason string, actor int) error {
	if actual < 0 || actual > 1000000000000 || strings.TrimSpace(reason) == "" || len(reason) > 1000 || actor <= 0 {
		return errors.New("verified supplier cost, currency and evidence reason required")
	}
	return m.healthTransaction(func(tx *gorm.DB) error {
		var a ProbeAttempt
		if err := tx.First(&a, "id = ?", id).Error; err != nil {
			return err
		}
		if a.Status == "reserved" || a.CostStatus != "reserved" || a.CostContractID == "" || a.CostCurrency != currency {
			return errors.New("only finished or interrupted cost reservations in the original currency can be reconciled")
		}
		// Lock the contract first, in the same order as dispatch reservation.
		if err := tx.Model(&ProbeCostHold{}).Where("id = ?", a.CostContractID).Update("dispatches", gorm.Expr("dispatches + 0")).Error; err != nil {
			return err
		}
		result := tx.Model(&ProbeAttempt{}).Where("id = ? AND cost_status = ?", a.ID, "reserved").Updates(map[string]any{"cost_status": "verified", "accounted_cost_micros": actual})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		for _, scope := range []string{"global", a.Key} {
			q := tx.Model(&ProbeBudgetLedger{}).Where("id = ? AND cost_currency = ? AND cost_micros >= ?", probeLedgerID(a.Day, scope), currency, a.AccountedCostMicros)
			if actual > a.AccountedCostMicros {
				q = q.Where("cost_micros <= ?", int64(math.MaxInt64)-(actual-a.AccountedCostMicros))
			}
			// The counter also makes a verified bill equal to its reservation a
			// changed row on MySQL, where RowsAffected excludes no-op updates.
			result = q.Updates(map[string]any{"cost_micros": gorm.Expr("cost_micros + ?", actual-a.AccountedCostMicros), "cost_reconciliations": gorm.Expr("cost_reconciliations + 1")})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("probe cost ledger mismatch; reservation retained")
			}
		}
		if actual > a.ReservedCostMicros {
			if err := tx.Model(&ProbeCostHold{}).Where("id = ?", a.CostContractID).Updates(map[string]any{"blocked": true, "blocked_at": time.Now().Unix(), "cause_attempt_id": a.ID}).Error; err != nil {
				return err
			}
		}
		return tx.Create(&ProbeCostReview{ContractID: a.CostContractID, AttemptID: a.ID, Actor: actor, Action: "supplier_bill", CostMicros: actual, Currency: currency, Reason: safeIncidentText(reason), CreatedAt: time.Now().Unix()}).Error
	})
}

func (m *Manager) releaseProbeCostHold(id, reason string, actor int) error {
	if len(id) != 64 || actor <= 0 || strings.TrimSpace(reason) == "" || len(reason) > 1000 {
		return errors.New("contract and review reason required")
	}
	return m.healthTransaction(func(tx *gorm.DB) error {
		result := tx.Model(&ProbeCostHold{}).Where("id = ? AND blocked = ?", id, true).Updates(map[string]any{"blocked": false, "released_at": time.Now().Unix()})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		return tx.Create(&ProbeCostReview{ContractID: id, Actor: actor, Action: "release", Reason: safeIncidentText(reason), CreatedAt: time.Now().Unix()}).Error
	})
}

func registerProbeCostHTTP(group *gin.RouterGroup) {
	group.GET("/probes/costs/channels/:id", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		var channel model.Channel
		if err := Default.db.WithContext(ctx).First(&channel, "id = ?", c.Param("id")).Error; err != nil {
			fail(c, errors.New("channel unavailable"))
			return
		}
		ok(c, gin.H{"channel_id": channel.Id, "channel_fingerprint": probeChannelFingerprint(&channel)})
	})
	group.GET("/probes/costs/reviews", func(c *gin.Context) {
		page, size, err := probePage(c)
		if err != nil {
			fail(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		q := Default.db.WithContext(ctx).Model(&ProbeCostReview{})
		if id := c.Query("contract_id"); id != "" {
			q = q.Where("contract_id = ?", id)
		}
		var total int64
		var rows []ProbeCostReview
		if err = q.Count(&total).Error; err == nil {
			err = q.Order("id DESC").Limit(size).Offset((page - 1) * size).Find(&rows).Error
		}
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"items": rows, "total": total, "page": page, "page_size": size})
	})
	group.GET("/probes/costs/holds", func(c *gin.Context) {
		page, size, err := probePage(c)
		if err != nil {
			fail(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		q := Default.db.WithContext(ctx).Model(&ProbeCostHold{}).Where("blocked = ?", true)
		var total int64
		var rows []ProbeCostHold
		if err = q.Count(&total).Error; err == nil {
			err = q.Order("blocked_at DESC, id").Limit(size).Offset((page - 1) * size).Find(&rows).Error
		}
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"items": rows, "total": total, "page": page, "page_size": size})
	})
	group.POST("/probes/costs/reconcile", func(c *gin.Context) {
		var input struct {
			ID         string `json:"id"`
			CostMicros *int64 `json:"cost_micros"`
			Currency   string `json:"currency"`
			Reason     string `json:"reason"`
		}
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &input); err != nil {
			fail(c, err)
			return
		}
		if input.CostMicros == nil {
			fail(c, errors.New("verified supplier cost required"))
			return
		}
		if err := Default.reconcileProbeCost(input.ID, *input.CostMicros, input.Currency, input.Reason, c.GetInt("id")); err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"reconciled": true})
	})
	group.POST("/probes/costs/release", func(c *gin.Context) {
		var input struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		}
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &input); err != nil {
			fail(c, err)
			return
		}
		if err := Default.releaseProbeCostHold(input.ID, input.Reason, c.GetInt("id")); err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"released": true})
	})
}
