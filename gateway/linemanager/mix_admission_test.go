package linemanager

import (
	"context"
	"github.com/stretchr/testify/require"
	"local/newapi/routekit"
	"testing"
	"time"
)

func TestMixedCapacity(t *testing.T) { m := &Manager{}; verifyMixedCapacity(t, m, m) }
func verifyMixedCapacity(t *testing.T, first, second *Manager) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	a := routekit.Target{LineID: "line", Alias: "entry", MixGroup: "g", Model: "same", ChannelID: 98715, MaxInflight: 1}
	b := a
	b.ChannelID++
	b.Model = "b"
	choices := []routekit.Target{a, b}
	cfg := ExecutionConfig{MaxInflightPerChannel: 2, MaxQueuedPerChannel: 1, QueueTimeoutMS: 5000}
	// A single outside this group shares A's actual upstream quota.
	single := a
	single.MixGroup = ""
	_, freeSingle, err := first.reserveAdmission(ctx, []routekit.Target{single}, cfg, false)
	require.NoError(t, err)
	defer freeSingle()
	chosen, freeB, err := second.reserveAdmission(ctx, choices, cfg, false)
	require.NoError(t, err)
	require.Equal(t, b, chosen)
	defer freeB()
	type admission struct {
		t       routekit.Target
		release func()
		err     error
	}
	waiter := make(chan admission, 1)
	go func() { t, r, e := second.reserveAdmission(ctx, choices, cfg, false); waiter <- admission{t, r, e} }()
	require.Eventually(t, func() bool {
		data, e := first.mixTraffic(ctx, "line", "entry")
		return e == nil && len(data.Groups) == 1 && data.Groups[0].Queued == 1 && data.Groups[0].Inflight == 1
	}, 3*time.Second, 5*time.Millisecond)
	_, _, err = first.reserveAdmission(ctx, choices, cfg, false)
	require.ErrorContains(t, err, "capacity exhausted")
	freeSingle()
	r := <-waiter
	require.NoError(t, r.err)
	defer r.release()
	require.Equal(t, a, r.t)
	data, err := first.mixTraffic(ctx, "line", "entry")
	require.NoError(t, err)
	require.Equal(t, []mixGroupTraffic{{ID: "g", Inflight: 2}}, data.Groups)
}

// Exercise Begin -> NextForRelay, including the credential and physical model
// mapping after an admission-time exchange.
func TestMixedRelaySelectsAvailableSiblingBeforeDispatch(t *testing.T) {
	m := runtimeSnapshotManager(t)
	cfg := m.Snapshot().Config
	l := &cfg.Routing.Lines[0]
	pool := &l.Pools[0]
	extra := cfg.Routing.Lines[1].Pools[0].Channels[0]
	pool.Channels = append(pool.Channels, extra)
	pool.Channels[0].Models[0].MaxInflight = 1
	pool.Channels[1].Models[0].MaxInflight = 1
	a := routekit.CandidateRef{ChannelID: 1, Model: "actual-1"}
	b := routekit.CandidateRef{ChannelID: 2, Model: "actual-2"}
	pool.MixGroups = []routekit.MixGroup{{ID: "pair", Weight: 1, Members: []routekit.MixMember{{CandidateRef: a, Weight: 1}, {CandidateRef: b, Weight: 1}}}}
	cfg.Routing.Bindings.Tokens = map[string]string{"7": "global"}
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "mixed admission test")
	require.NoError(t, err)
	c, initial, err := beginSnapshotRequest(t, "vip", 7, []string{"vip"})
	require.NoError(t, err)
	r := RequestOf(c)
	defer r.Finish(c)
	chosen := r.Target
	chosen.MixGroup = "" // another request occupies this physical model.
	_, release, err := m.reserveAdmission(c.Request.Context(), []routekit.Target{chosen}, cfg.Execution, false)
	require.NoError(t, err)
	defer release()
	actual, err := r.NextForRelay(c)
	require.NoError(t, err)
	require.NotEqual(t, initial.Id, actual.Id)
	require.Equal(t, actual.Id, r.Target.ChannelID)
	require.Equal(t, r.Target.Model, c.GetString(TargetModelKey))
	require.Equal(t, 1, r.Target.Attempt)
	data, err := m.mixTraffic(c.Request.Context(), "global", "a")
	require.NoError(t, err)
	require.Equal(t, []mixGroupTraffic{{ID: "pair", Inflight: 1}}, data.Groups)
	require.Len(t, data.Models, 2)
	for _, row := range data.Models {
		require.Equal(t, 1, row.Inflight)
		require.Equal(t, 1, row.EffectiveLimit)
	}
}
