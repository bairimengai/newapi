package linemanager

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"local/newapi/routekit"
)

func TestModelFailureMessage(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name  string
		cause error
		last  *Attempt
		want  string
	}{
		{"missing binding", routekit.ErrLineMissing, nil, "绑定线路不存在或已停用"},
		{"missing model", routekit.ErrModelMissing, nil, "绑定线路未配置该模型"},
		{"internal admission error", errors.New("private backend detail"), nil, "请将请求 ID 提供给管理员"},
		{"exhausted after HTTP rejection", routekit.ErrExhausted, &Attempt{UpstreamStatus: 451, Status: 503}, "本次请求已无可用候选线路。 已尝试 1 次。 最后一次上游返回 HTTP 451"},
		{"short reply", routekit.ErrTotalBudget, &Attempt{UpstreamStatus: 200, QualityReason: "output_tokens_below_minimum", OutputTokens: 7}, "输出 7 个 token"},
		{"empty reply", routekit.ErrExhausted, &Attempt{UpstreamStatus: 200, QualityReason: "empty_response"}, "最后一次模型回复为空"},
		{"transport failure", routekit.ErrExhausted, &Attempt{ErrorCode: "do_request_failed"}, "未记录到 HTTP 状态"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			c.Request.Header.Set("Accept-Language", "zh-CN")
			if tc.last != nil {
				tc.last.Model = "private upstream mapping"
				c.Set(requestKey, &Request{Attempts: []Attempt{*tc.last}})
			}
			msg := ModelFailureMessage(c, "Gxilie", tc.cause, "")
			assert.Contains(t, msg, "模型 Gxilie")
			assert.Contains(t, msg, tc.want)
			assert.NotContains(t, msg, "private")
		})
	}
}
