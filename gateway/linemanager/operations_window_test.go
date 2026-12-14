package linemanager

import (
	"context"
	"github.com/stretchr/testify/require"
	"local/newapi/healthkit"
	"testing"
)

func TestOperatorCheckLeavesDisabledCandidateStopped(t *testing.T) {
	m, _ := recoveryFixture(t, "")
	e := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "b", ChannelID: 3, Model: "m"}
	penalizeRecoveryEntity(t, m, e)
	_, tasks, err := m.createProbeBatch(ProbeBatchInput{RequestID: "operator-check", Target: &e, Mode: "check", Reason: "manual inspection"}, 1)
	require.NoError(t, err)
	m.runProbeBatches(context.Background(), func(context.Context, int, string) healthkit.Evidence {
		return healthkit.Evidence{Completed: true, TextPresent: true}
	})
	var attempt ProbeAttempt
	require.NoError(t, m.db.Where("task_id = ?", tasks[0].ID).First(&attempt).Error)
	require.Equal(t, "success", attempt.Outcome)
	require.Equal(t, "disabled", m.states[e.Key()].Status)
}

func TestOperatorRecoveryThresholdAndMaintenance(t *testing.T) {
	for _, tc := range []struct {
		name, mode            string
		maintenance, restores bool
	}{{"restore on second success", "restore", false, true}, {"inspection stays stopped", "inspect", false, false}, {"maintenance holds traffic", "restore", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := recoveryFixture(t, "")
			e := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "b", ChannelID: 3, Model: "m"}
			cfg := m.Snapshot().Config
			rule := cfg.Recovery
			rule.Mode, rule.Enabled, rule.Attempts, rule.Successes = tc.mode, true, 2, 2
			rule.Consecutive = true
			zero := 0
			rule.CooldownSeconds = &zero
			rule.ProbeIntervalMS = 0
			cfg.Maintenance = tc.maintenance
			cfg.Policies.Overrides = append(cfg.Policies.Overrides, PolicyOverride{Scope: "candidate", LineID: e.LineID, Alias: e.Alias, Model: e.Model, ChannelID: e.ChannelID, Recovery: &rule})
			_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "configure operator recovery")
			require.NoError(t, err)
			m.Epochs(e.Target())
			penalizeRecoveryEntity(t, m, e)
			probe := func(context.Context, int, string) healthkit.Evidence {
				return healthkit.Evidence{Completed: true, TextPresent: true}
			}
			m.runRecovery(context.Background(), probe)
			require.Equal(t, "disabled", m.states[e.Key()].Status)
			m.runRecovery(context.Background(), probe)
			require.Equal(t, tc.restores, m.states[e.Key()].Status == "available")
			require.Equal(t, tc.maintenance, m.InMaintenance())
		})
	}
}
