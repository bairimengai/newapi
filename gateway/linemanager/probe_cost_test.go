package linemanager

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"local/newapi/healthkit"
)

func probeCostFixture(t *testing.T) (*Manager, ProbeConfig, ProbeTask, HealthEntity) {
	t.Helper()
	m := testHealthManager(t)
	require.NoError(t, m.db.AutoMigrate(&model.Channel{}))
	channel := model.Channel{Id: 1, Type: 1, Key: "cost-fixture-key", Status: 1, Models: "m"}
	require.NoError(t, m.db.Create(&channel).Error)
	// Reload defaults so the contract matches the actual persisted channel.
	require.NoError(t, m.db.First(&channel, 1).Error)
	p := DefaultProbeConfig()
	p.CostCurrency = "USD"
	p.DailyCostMicros = 200
	p.CostContracts = []ProbeCostContract{{ChannelID: 1, Model: "m", ChannelFingerprint: probeChannelFingerprint(&channel), MaxCostMicros: 100, Reference: "fixture supplier all-outcomes cap", ValidUntil: time.Now().Unix() + 3600}}
	e := HealthEntity{Scope: "model", ChannelID: 1, Model: "m"}
	task := ProbeTask{ID: "cost-task", Key: e.Key(), Status: "running"}
	require.NoError(t, m.db.Create(&task).Error)
	return m, p, task, e
}

func TestProbeCostReservesAtomicallyAndUnknownCostSurvivesUsageSettlement(t *testing.T) {
	verifyProbeCostDatabase(t, testHealthManager(t))
}

// Shared by the unit suite and the real SQLite/MySQL/PostgreSQL upgrade matrix.
// A dedicated historical ledger day and newly allocated channel keep native
// baseline users, credentials, balances and routing records untouched.
func verifyProbeCostDatabase(t *testing.T, m *Manager) {
	t.Helper()
	require.NoError(t, m.db.AutoMigrate(&model.Channel{}))
	now := time.Date(1975, 4, 3, 12, 0, 0, 0, time.UTC)
	var prior int64
	require.NoError(t, m.db.Model(&ProbeBudgetLedger{}).Where("day = ?", "1975-04-03").Count(&prior).Error)
	require.Zero(t, prior, "fixture ledger day must be unused")
	channel := model.Channel{Type: 1, Key: "fixture-" + common.NewRequestId(), Status: 1, Models: "m"}
	require.NoError(t, m.db.Create(&channel).Error)
	require.NoError(t, m.db.First(&channel, channel.Id).Error)
	e := HealthEntity{Scope: "model", ChannelID: channel.Id, Model: "m"}
	task := ProbeTask{ID: "cost-" + common.NewRequestId(), Key: e.Key(), Status: "running"}
	require.NoError(t, m.db.Create(&task).Error)
	p := DefaultProbeConfig()
	p.CostContracts = []ProbeCostContract{{ChannelID: channel.Id, Model: "m", ChannelFingerprint: probeChannelFingerprint(&channel), MaxCostMicros: 100, Reference: "matrix supplier cap", ValidUntil: time.Now().Unix() + 3600}}
	var contractID string
	defer func() {
		require.NoError(t, m.db.Where("task_id = ?", task.ID).Delete(&ProbeAttempt{}).Error)
		require.NoError(t, m.db.Where("id = ?", task.ID).Delete(&ProbeTask{}).Error)
		require.NoError(t, m.db.Where("day = ?", "1975-04-03").Delete(&ProbeBudgetLedger{}).Error)
		if contractID != "" {
			require.NoError(t, m.db.Where("contract_id = ?", contractID).Delete(&ProbeCostReview{}).Error)
			require.NoError(t, m.db.Where("id = ?", contractID).Delete(&ProbeCostHold{}).Error)
		}
		require.NoError(t, m.db.Delete(&model.Channel{}, channel.Id).Error)
	}()
	p.DailyCostMicros = 100
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for n := range 2 {
		wg.Go(func() { _, err := m.reserveProbe(task, e, "m", channel.Id, n, p, now); results <- err })
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else {
			assert.ErrorIs(t, err, errProbeDailyBudget)
		}
	}
	require.Equal(t, 1, successes)
	var a ProbeAttempt
	require.NoError(t, m.db.First(&a, "task_id = ?", task.ID).Error)
	contractID = a.CostContractID
	input, output := int64(2), int64(3)
	require.NoError(t, m.completeProbe(a, healthkit.Evidence{UsageSource: "upstream", InputTokens: &input, OutputTokens: &output}, healthkit.Success))
	var ledger ProbeBudgetLedger
	require.NoError(t, m.db.First(&ledger, "id = ?", probeLedgerID(a.Day, "global")).Error)
	assert.Equal(t, int64(100), ledger.CostMicros)
	assert.Equal(t, int64(5), ledger.Tokens)
	require.Error(t, m.reconcileProbeCost(a.ID, 100, "CNY", "wrong currency", 1))
	require.Error(t, m.reconcileProbeCost(a.ID, -1, "USD", "invalid amount", 1))
	require.NoError(t, m.reconcileProbeCost(a.ID, 100, "USD", "verified supplier invoice equals cap", 1))
	require.Error(t, m.reconcileProbeCost(a.ID, 0, "USD", "duplicate", 1))
	require.NoError(t, m.db.First(&ledger, "id = ?", ledger.ID).Error)
	assert.Equal(t, int64(100), ledger.CostMicros)
	assert.Equal(t, int64(1), ledger.CostReconciliations)
	_, err := m.reserveProbe(task, e, "m", channel.Id, 5, p, now)
	assert.ErrorIs(t, err, errProbeDailyBudget)
	p.DailyCostMicros = 1000
	a, err = m.reserveProbe(task, e, "m", channel.Id, 6, p, now)
	require.NoError(t, err)
	require.NoError(t, m.completeProbe(a, healthkit.Evidence{}, healthkit.Unknown))
	require.NoError(t, m.reconcileProbeCost(a.ID, 150, "USD", "supplier charged above contractual cap", 1))
	var saved ProbeAttempt
	require.NoError(t, m.db.First(&saved, "id = ?", a.ID).Error)
	assert.Equal(t, int64(150), saved.AccountedCostMicros)
	_, err = m.reserveProbe(task, e, "m", channel.Id, 7, p, now)
	require.ErrorContains(t, err, "suspended")
	require.NoError(t, m.releaseProbeCostHold(a.CostContractID, "supplier dispute resolved and cap reconfirmed", 1))
	_, err = m.reserveProbe(task, e, "m", channel.Id, 8, p, now)
	require.NoError(t, err)
	var reviews []ProbeCostReview
	require.NoError(t, m.db.Where("contract_id = ?", contractID).Order("id").Find(&reviews).Error)
	require.Len(t, reviews, 3)
	assert.Equal(t, "supplier_bill", reviews[0].Action)
	assert.Equal(t, "release", reviews[2].Action)
	require.NoError(t, m.db.First(&ledger, "id = ?", ledger.ID).Error)
	assert.Equal(t, int64(350), ledger.CostMicros, "100 verified + 150 overcharge + 100 unknown reservation")
}

func TestProbeCostRejectsMissingExpiredOrChangedContractAndRetainsRestartReservations(t *testing.T) {
	m, p, task, e := probeCostFixture(t)
	missing := p
	missing.CostContracts = nil
	_, err := m.reserveProbe(task, e, "m", 1, 0, missing, time.Now())
	assert.ErrorIs(t, err, errProbeCostUnbounded)
	_, err = m.reserveProbe(task, e, "m", 1, 0, p, time.Now().Add(2*time.Hour))
	assert.ErrorIs(t, err, errProbeCostUnbounded)
	a, err := m.reserveProbe(task, e, "m", 1, 0, p, time.Now())
	require.NoError(t, err)
	restarted, err := Open(m.db)
	require.NoError(t, err)
	require.NoError(t, restarted.reconcileProbeCost(a.ID, 25, "USD", "invoice recovered after restart", 1))
	require.NoError(t, m.db.Model(&model.Channel{}).Where("id = ?", 1).Updates(&model.Channel{Key: "rotated"}).Error)
	_, err = m.reserveProbe(task, e, "m", 1, 1, p, time.Now())
	assert.ErrorIs(t, err, errProbeCostUnbounded)
	var changed model.Channel
	require.NoError(t, m.db.First(&changed, 1).Error)
	ctx := ContextWithProbeLimits(context.Background(), ProbeLimits{ChannelFingerprint: a.CostChannelFingerprint})
	assert.Error(t, ValidateProbeCostChannel(ctx, &changed))
}

func TestRetentionProtectsUnverifiedCostAfterKnownTokenUsage(t *testing.T) {
	m, p, task, e := probeCostFixture(t)
	a, err := m.reserveProbe(task, e, "m", 1, 0, p, time.Now())
	require.NoError(t, err)
	input, output := int64(2), int64(3)
	require.NoError(t, m.completeProbe(a, healthkit.Evidence{UsageSource: "upstream", InputTokens: &input, OutputTokens: &output}, healthkit.Success))
	require.NoError(t, m.db.Model(&ProbeTask{}).Where("id = ?", task.ID).Updates(map[string]any{"status": "completed", "finished_at": 1}).Error)
	var count int64
	require.NoError(t, archiveQuery(m.db, "probes", time.Now().Unix()).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, m.reconcileProbeCost(a.ID, 40, "USD", "verified bill", 1))
	require.NoError(t, archiveQuery(m.db, "probes", time.Now().Unix()).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}
