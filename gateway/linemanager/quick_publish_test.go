package linemanager

import (
	"testing"

	"github.com/stretchr/testify/require"
	"local/newapi/healthkit"
)

func TestQuickPublishRestoresOnlyPromotedCandidate(t *testing.T) {
	for _, edit := range []string{"enable", "promote", "sole"} {
		t.Run(edit, func(t *testing.T) {
			m, _ := recoveryFixture(t, "")
			exact := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "a", ChannelID: 1, Model: "m"}
			cfg := m.Snapshot().Config
			other := cloneConfig(cfg).Routing.Lines[0]
			other.ID = "entry"
			cfg.Routing.Lines = append(cfg.Routing.Lines, other)
			if edit == "enable" {
				cfg.Routing.Lines[0].Pools[0].Channels[0].Enabled = false
			}
			_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "initial")
			require.NoError(t, err)
			unrelated := exact
			unrelated.LineID = "entry"
			penalizeRecoveryEntity(t, m, exact)
			m.Epochs(unrelated.Target())
			penalizeRecoveryEntity(t, m, unrelated)
			snap := m.Snapshot()
			channels := snap.Config.Routing.Lines[0].Pools[0].Channels
			switch edit {
			case "enable":
				channels[0].Enabled = true
			case "promote":
				channels[0].Priority = 100
			case "sole":
				channels[1].Enabled = false
			}
			preview := m.quickHealthPreview(snap.Config)
			require.Len(t, preview, 1)
			require.Contains(t, preview[0], "main / a / #1 / m")
			_, err = m.publish(snap.Revision, snap.Config, 1, "quick", true)
			require.NoError(t, err)
			restarted, err := Open(m.db)
			require.NoError(t, err)
			require.True(t, restarted.EligibleState(exact.Target()))
			require.False(t, restarted.EligibleState(unrelated.Target()))
		})
	}
}

func TestQuickPublishRollsBackAndRespectsRestrictions(t *testing.T) {
	for _, problem := range []string{"manual", "native", "outbox"} {
		t.Run(problem, func(t *testing.T) {
			m, _ := recoveryFixture(t, "")
			e := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "a", ChannelID: 1, Model: "m"}
			penalizeRecoveryEntity(t, m, e)
			snap := m.Snapshot()
			snap.Config.Routing.Lines[0].Pools[0].Channels[0].Priority = 100
			switch problem {
			case "manual":
				require.NoError(t, m.applyHealthAction(e.Key(), "disable", 0, "manual", 0))
			case "native":
				require.NoError(t, m.db.Exec("UPDATE channels SET status=2 WHERE id=1").Error)
			case "outbox":
				require.NoError(t, m.db.Migrator().DropTable(&Incident{}))
			}
			epoch := m.states[e.Key()].Epoch
			_, err := m.publish(snap.Revision, snap.Config, 1, "quick", true)
			require.Error(t, err)
			require.False(t, m.EligibleState(e.Target()))
			require.Equal(t, epoch, m.engine.Snapshot(e.Key()).Epoch)
			var head ConfigHead
			require.NoError(t, m.db.First(&head, 1).Error)
			require.Equal(t, snap.Revision, head.Revision)
		})
	}
}

func TestQuickStatusSaveUnchangedRouting(t *testing.T) {
	m, _ := recoveryFixture(t, "")
	e := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "a", ChannelID: 1, Model: "m"}
	penalizeRecoveryEntity(t, m, e)
	other := HealthEntity{Scope: "route_candidate", LineID: "main", Alias: "a", ChannelID: 2, Model: "m"}
	penalizeRecoveryEntity(t, m, other)
	for _, phase := range []healthkit.Phase{healthkit.Available, healthkit.Deprioritized, healthkit.Disabled, healthkit.Available} {
		snap := m.Snapshot()
		edit := candidateEdit{HealthEntity: e, Epoch: m.states[e.Key()].Epoch, Status: phase}
		_, err := m.publish(snap.Revision, snap.Config, 1, "quick edit", true, edit)
		require.NoError(t, err)
		require.Equal(t, string(phase), m.states[e.Key()].Status)
		require.False(t, m.EligibleState(other.Target()))
		_, err = m.publish(snap.Revision+1, snap.Config, 1, "stale edit", true, edit)
		require.ErrorIs(t, err, ErrConflict)
	}
}
