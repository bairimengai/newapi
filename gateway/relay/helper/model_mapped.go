package helper

import (
	"github.com/QuantumNous/new-api/linemanager"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

func ModelMappedHelper(c *gin.Context, info *relaycommon.RelayInfo, request dto.Request) error {
	if info.ChannelMeta == nil {
		info.ChannelMeta = &relaycommon.ChannelMeta{}
	}

	target := c.GetString(linemanager.TargetModelKey)
	if target == "" {
		var err error
		target, err = model.ResolveChannelModel(info.OriginModelName, c.GetString("model_mapping"))
		if err != nil {
			return err
		}
	}
	if target != "" && (target != info.OriginModelName || c.GetString(linemanager.TargetModelKey) != "") {
		info.UpstreamModelName = target
		info.IsModelMapped = target != info.OriginModelName
	}
	if request != nil {
		request.SetModelName(info.UpstreamModelName)
	}
	return nil
}
