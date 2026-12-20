package linemanager

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"local/newapi/routekit"
)

func runtimeSnapshotManager(t *testing.T) *Manager {
	t.Helper()
	m := testHealthManager(t)
	require.NoError(t, m.db.AutoMigrate(&model.Channel{}))
	priorDB, priorManager := model.DB, Default
	model.DB = m.db
	t.Cleanup(func() { model.DB, Default = priorDB, priorManager })
	groups := []string{"vip,standard", "vip", "standard", "forbidden"}
	lines := []routekit.Line{}
	for index, name := range []string{"global", "vip", "standard", "unrelated"} {
		id := index + 1
		baseURL := fmt.Sprintf("https://before-%d.invalid", id)
		headers := `{"X-Setting":"before"}`
		require.NoError(t, m.db.Create(&model.Channel{Id: id, Type: 1, Status: 1, Name: name, Group: groups[index], Models: "a", Key: fmt.Sprintf("key-%d", id), BaseURL: &baseURL, HeaderOverride: &headers}).Error)
		lines = append(lines, routekit.Line{ID: name, Version: 1, Enabled: true, Pools: []routekit.Pool{{Alias: "a", Mode: routekit.Sequential, Channels: []routekit.Channel{{ID: id, Enabled: true, Weight: 1, ModelMode: routekit.Priority, Models: []routekit.Model{{Name: fmt.Sprintf("actual-%d", id), Enabled: true}}}}}}})
	}
	cfg := m.Snapshot().Config
	cfg.Routing = routekit.Config{Lines: lines, Bindings: routekit.Bindings{Global: "global", Groups: map[string]string{"vip": "vip", "standard": "standard", "forbidden": "unrelated"}, Tokens: map[string]string{}}}
	// Seed a legacy snapshot before attaching the live manager. Existing
	// aliases may share a name across bindings, but new aliases may not.
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "runtime fixture")
	require.NoError(t, err)
	Default = m
	return m
}

func beginSnapshotRequest(t *testing.T, group string, token int, allowed []string) (*gin.Context, *model.Channel, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"a"}`))
	common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	common.SetContextKey(c, constant.ContextKeyTokenId, token)
	channel, err := Begin(c, "a", allowed)
	if request := RequestOf(c); request != nil {
		t.Cleanup(func() { request.Finish(c) })
	}
	return c, channel, err
}

func TestAutoGroupBindingUsesAllowedOrderAndTokenPriority(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		allowed                         []string
		tokenBinding                    string
		clearGroups                     bool
		wantLine, wantGroup, wantSource string
		wantChannel                     int
	}{
		{"allowed order", []string{"standard", "vip"}, "", false, "standard", "standard", "group", 3},
		{"token overrides groups", []string{"vip", "standard"}, "global", false, "global", "vip", "token", 1},
		{"global resolves effective group", []string{"vip", "standard"}, "", true, "global", "vip", "global", 1},
		{"unallowed binding ignored", []string{"vip"}, "", false, "vip", "vip", "group", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := runtimeSnapshotManager(t)
			cfg := m.Snapshot().Config
			if tc.tokenBinding != "" {
				cfg.Routing.Bindings.Tokens = map[string]string{"7": tc.tokenBinding}
			}
			if tc.clearGroups {
				cfg.Routing.Bindings.Groups = map[string]string{}
			}
			_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "binding test")
			require.NoError(t, err)
			c, ch, err := beginSnapshotRequest(t, "auto", 7, tc.allowed)
			require.NoError(t, err)
			require.NotNil(t, ch)
			r := RequestOf(c)
			require.NotNil(t, r)
			assert.Equal(t, tc.wantLine, r.Session.Metadata().BoundLine)
			assert.Equal(t, tc.wantSource, r.Session.Metadata().BindingSource)
			assert.Equal(t, tc.wantGroup, r.Group)
			assert.Equal(t, tc.wantChannel, ch.Id)
			assert.Equal(t, tc.wantGroup, common.GetContextKeyString(c, constant.ContextKeyUsingGroup))
		})
	}
}

func TestAutoGroupExplicitBrokenBindingDoesNotFallBackToGlobal(t *testing.T) {
	m := runtimeSnapshotManager(t)
	cfg := m.Snapshot().Config
	cfg.Routing.Lines[1].Pools[0].Alias = "different"
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "explicit missing alias")
	require.NoError(t, err)
	_, channel, err := beginSnapshotRequest(t, "auto", 7, []string{"vip", "standard"})
	assert.ErrorIs(t, err, routekit.ErrModelMissing)
	assert.Nil(t, channel)
}

func TestRequestFreezesReachableNativeTransportSettings(t *testing.T) {
	m := runtimeSnapshotManager(t)
	cfg := m.Snapshot().Config
	cfg.Routing.Bindings.Tokens = map[string]string{"7": "global"}
	cfg.Routing.Lines[0].Fallbacks = []string{"vip"}
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "snapshot test")
	require.NoError(t, err)
	c, _, err := beginSnapshotRequest(t, "vip", 7, []string{"vip"})
	require.NoError(t, err)
	r := RequestOf(c)
	require.NotNil(t, r)
	assert.Contains(t, r.Channels, 1)
	assert.Contains(t, r.Channels, 2)
	assert.NotContains(t, r.Channels, 3)
	assert.NotContains(t, r.Channels, 4)
	first, err := r.Next(c)
	require.NoError(t, err)
	require.NotNil(t, first.BaseURL)
	assert.Equal(t, "https://before-1.invalid", *first.BaseURL)
	require.NoError(t, r.Session.Record(routekit.Result{Retryable: true}))
	require.NoError(t, m.db.Model(&model.Channel{}).Where("id = ?", 1).Updates(map[string]any{"base_url": "https://after.invalid", "header_override": `{"X-Setting":"after"}`}).Error)
	retry, err := r.Next(c)
	require.NoError(t, err)
	require.NotNil(t, retry.HeaderOverride)
	assert.Equal(t, "https://before-1.invalid", *retry.BaseURL)
	assert.JSONEq(t, `{"X-Setting":"before"}`, *retry.HeaderOverride)
	assert.Equal(t, "actual-1", r.Target.Model)
	_, fresh, err := beginSnapshotRequest(t, "vip", 7, []string{"vip"})
	require.NoError(t, err)
	assert.Equal(t, "https://after.invalid", *fresh.BaseURL)
}

func TestPendingPermitRechecksCredentialGroupAndManualStatus(t *testing.T) {
	for _, tc := range []struct {
		name    string
		changes map[string]any
	}{
		{"credential changed", map[string]any{"key": "rotated-key"}},
		{"group access revoked", map[string]any{"group": "forbidden"}},
		{"manual disable", map[string]any{"status": common.ChannelStatusManuallyDisabled}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := runtimeSnapshotManager(t)
			cfg := m.Snapshot().Config
			cfg.Routing.Bindings.Tokens = map[string]string{"7": "global"}
			_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "live restrictions")
			require.NoError(t, err)
			c, _, err := beginSnapshotRequest(t, "vip", 7, []string{"vip"})
			require.NoError(t, err)
			r := RequestOf(c)
			require.NotNil(t, r)
			require.True(t, r.Pending)
			require.NoError(t, m.db.Model(&model.Channel{}).Where("id = ?", 1).Updates(tc.changes).Error)
			channel, err := r.Next(c)
			assert.Error(t, err)
			assert.Nil(t, channel)
		})
	}
}

func TestConfiguredModelNameRemainsExactAndRejectsPadding(t *testing.T) {
	m := runtimeSnapshotManager(t)
	cfg := m.Snapshot().Config
	cfg.Routing.Bindings.Tokens = map[string]string{"7": "global"}
	cfg.Routing.Lines[0].Pools[0].Channels[0].Models = []routekit.Model{{Name: "Vendor/Actual.v1", Enabled: true}, {Name: "vendor/actual.v1", Enabled: true}}
	_, err := m.Publish(m.Snapshot().Revision, cfg, 1, "case-sensitive explicit names")
	require.NoError(t, err)
	c, _, err := beginSnapshotRequest(t, "vip", 7, []string{"vip"})
	require.NoError(t, err)
	assert.Equal(t, "Vendor/Actual.v1", RequestOf(c).Target.Model)
	assert.Equal(t, "vendor/actual.v1", m.Snapshot().Config.Routing.Lines[0].Pools[0].Channels[0].Models[1].Name)
	for _, name := range []string{" actual", "actual ", "actual\t"} {
		invalid := m.Snapshot().Config
		invalid.Routing.Lines[0].Pools[0].Channels[0].Models[0].Name = name
		assert.Error(t, invalid.Validate(), "reject padded names instead of silently trimming %q", name)
	}
	for _, key := range []string{"model:1: actual", "model:1:actual ", "model:01:actual", "model:+1:actual", "model:1:" + strings.Repeat("x", 201)} {
		_, _, err := parseHealthKey(key)
		assert.Error(t, err, key)
	}
}
