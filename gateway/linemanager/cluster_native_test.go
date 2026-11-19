package linemanager

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"local/newapi/healthkit"
)

func TestClusterNativeSyncRejectsStaleStateAndCommitsAvailabilityTogether(t *testing.T) {
	verifyClusterNativeDatabase(t, testHealthManager(t))
}

func verifyClusterNativeDatabase(t *testing.T, m *Manager) {
	t.Helper()
	require.NoError(t, m.db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.SystemTask{}))
	previousCluster := m.cluster
	m.cluster = &clusterRuntime{role: "gateway", namespace: "native-health-" + common.NewRequestId(), node: "g1", boot: "g1-boot"}
	defer func() { m.cluster = previousCluster }()
	var previousTask model.SystemTask
	require.NoError(t, m.db.Order("id DESC").Limit(1).Find(&previousTask).Error)
	channel := model.Channel{Type: 1, Key: "native-sync-fixture", Status: common.ChannelStatusEnabled}
	require.NoError(t, m.db.Create(&channel).Error)
	key := fmt.Sprintf("channel:%d", channel.Id)
	channel.SetOtherInfo(map[string]any{"status_reason": fmt.Sprintf("line_manager:%s:2", key)})
	require.NoError(t, m.db.Model(&channel).Update("other_info", channel.OtherInfo).Error)
	require.NoError(t, m.db.Create(&model.Ability{ChannelId: channel.Id, Group: "default", Model: "m", Enabled: true}).Error)
	state := healthkit.State{Key: key, Epoch: 2, Phase: healthkit.Available}
	payload, err := common.Marshal(state)
	require.NoError(t, err)
	record := StateRecord{Key: state.Key, Scope: "channel", ChannelID: channel.Id, Epoch: state.Epoch, Status: string(state.Phase), Payload: LargeText(payload)}
	require.NoError(t, m.db.Create(&record).Error)
	defer func() {
		require.NoError(t, m.db.Where("channel_id = ?", channel.Id).Delete(&StateRecord{}).Error)
		require.NoError(t, m.db.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error)
		require.NoError(t, m.db.Delete(&model.Channel{}, channel.Id).Error)
		require.NoError(t, m.db.Where("id > ? AND type = ?", previousTask.ID, model.SyncTaskType(model.SyncTopicChannels)).Delete(&model.SystemTask{}).Error)
		require.NoError(t, m.db.Where("id = ?", clusterKey(m.cluster.namespace, fmt.Sprintf("native-health/%d", channel.Id))).Delete(&ClusterLease{}).Error)
	}()
	require.NoError(t, m.syncClusterNativeHealth(healthkit.State{Key: state.Key, Epoch: 1, Phase: healthkit.Disabled}, false))
	require.NoError(t, m.db.First(&channel, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusEnabled, channel.Status)
	state.Epoch = 3
	state.Phase = healthkit.Disabled
	payload, err = common.Marshal(state)
	require.NoError(t, err)
	record.Epoch = state.Epoch
	record.Status = string(state.Phase)
	record.Payload = LargeText(payload)
	require.NoError(t, m.db.Save(&record).Error)
	require.NoError(t, m.syncClusterNativeHealth(state, false))
	require.NoError(t, m.db.First(&channel, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusAutoDisabled, channel.Status)
	var ability model.Ability
	require.NoError(t, m.db.First(&ability, "channel_id = ?", channel.Id).Error)
	assert.False(t, ability.Enabled)
	var syncs int64
	require.NoError(t, m.db.Model(&model.SystemTask{}).Where("id > ?", previousTask.ID).Count(&syncs).Error)
	assert.Equal(t, int64(1), syncs)
	// A later native manual stop retains ownership even when the shared overlay
	// reaches available; only an explicit administrator enable may override it.
	require.NoError(t, m.db.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
	state.Epoch = 4
	state.Phase = healthkit.Available
	payload, err = common.Marshal(state)
	require.NoError(t, err)
	record.Epoch = state.Epoch
	record.Status = string(state.Phase)
	record.Payload = LargeText(payload)
	require.NoError(t, m.db.Save(&record).Error)
	require.NoError(t, m.syncClusterNativeHealth(state, false))
	require.NoError(t, m.db.First(&channel, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, channel.Status)
}
