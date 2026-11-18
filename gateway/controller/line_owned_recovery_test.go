package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
)

func TestAutomaticNativeRecoveryPreservesLineManagerOwnership(t *testing.T) {
	owned := &model.Channel{Id: 1, Status: common.ChannelStatusAutoDisabled}
	owned.SetOtherInfo(map[string]any{"status_reason": "line_manager:channel:1:7"})
	other := &model.Channel{Id: 2, Status: common.ChannelStatusAutoDisabled}
	other.SetOtherInfo(map[string]any{"status_reason": "native upstream failure"})
	enabled := &model.Channel{Id: 3, Status: common.ChannelStatusEnabled}
	enabled.SetOtherInfo(map[string]any{"status_reason": "line_manager:channel:3:4"})
	manual := &model.Channel{Id: 4, Status: common.ChannelStatusManuallyDisabled}
	all := []*model.Channel{owned, other, enabled, manual}
	assert.Equal(t, []*model.Channel{other}, selectChannelsForAutomaticTest(all, operation_setting.ChannelTestModePassiveRecovery))
	assert.Equal(t, []*model.Channel{other, enabled}, selectChannelsForAutomaticTest(all, operation_setting.ChannelTestModeScheduledAll))
}
