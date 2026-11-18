package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/linemanager"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"local/newapi/routekit"
)

// This exercises native token auth, distribution, all retry attempts, adapters,
// the real wallet/token settlement and both native and extension SQL logs.
func TestLineManagerNativeRelayRetryAndBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	service.InitHttpClient()
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.Log{}, &model.UserSubscription{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}, &model.SystemInstance{}, &model.SystemTaskLock{}, &model.UserAccessToken{}))
	previousManager := linemanager.Default
	previousCount := constant.CountToken
	previousStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	constant.CountToken = true
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	previousGroupRatio := ratio_setting.GroupRatio2JSONString()
	settings := operation_setting.GetGeneralSetting()
	previousPing := settings.PingIntervalEnabled
	settings.PingIntervalEnabled = false
	common.BatchUpdateEnabled = false
	common.LogConsumeEnabled = true
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatio))
		constant.StreamingTimeout = previousStreamingTimeout
		constant.CountToken = previousCount
		linemanager.Default = previousManager
		common.BatchUpdateEnabled = previousBatch
		common.LogConsumeEnabled = previousLog
		settings.PingIntervalEnabled = previousPing
	})
	manager, err := linemanager.Open(db)
	require.NoError(t, err)
	linemanager.Default = manager
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"lm-alias":1}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"lm-alias":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	user := model.User{Id: 7201, Username: "line-relay-user", Group: "default", Quota: 1_000_000, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{Id: 7201, UserId: user.Id, Key: "lineManagerTestKeyOnly123456789012345678901234567890", Name: "line-relay-token", Status: common.TokenStatusEnabled, RemainQuota: 1_000_000, ExpiredTime: -1, Group: "default", ModelLimitsEnabled: true, ModelLimits: "lm-alias"}
	require.NoError(t, db.Create(&token).Error)
	var badCalls, goodCalls atomic.Int32
	var badMode, goodMode atomic.Int32
	var firstHeldBalance, secondHeldBalance atomic.Int64
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badCalls.Add(1)
		var held model.User
		if assert.NoError(t, db.First(&held, user.Id).Error) {
			firstHeldBalance.Store(int64(held.Quota))
		}
		w.Header().Set("Content-Type", "application/json")
		if badMode.Load() == 1 {
			_, _ = io.WriteString(w, `{"id":"empty","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":" "},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":0,"total_tokens":3}}`)
			return
		}
		if badMode.Load() == 2 {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"id\":\"partial\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n")
			w.(http.Flusher).Flush()
			return
		}
		w.WriteHeader(502)
		_, _ = io.WriteString(w, `{"error":{"message":"temporary failure","type":"upstream_error"}}`)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodCalls.Add(1)
		var held model.User
		if assert.NoError(t, db.First(&held, user.Id).Error) {
			secondHeldBalance.Store(int64(held.Quota))
		}
		body, readErr := io.ReadAll(r.Body)
		if assert.NoError(t, readErr) {
			assert.Contains(t, string(body), `"model":"lm-real"`)
		}
		w.Header().Set("Content-Type", "application/json")
		if goodMode.Load() == 1 {
			w.WriteHeader(503)
			_, _ = io.WriteString(w, `{"error":{"message":"second unavailable"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"chatcmpl-test","object":"chat.completion","created":1,"model":"lm-real","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
	}))
	defer good.Close()
	channels := []model.Channel{{Id: 7201, Type: constant.ChannelTypeOpenAI, Name: "bad", Key: "upstream-test-key", BaseURL: &bad.URL, Models: "lm-real", Group: "default", Status: common.ChannelStatusEnabled}, {Id: 7202, Type: constant.ChannelTypeOpenAI, Name: "good", Key: "upstream-test-key", BaseURL: &good.URL, Models: "lm-real", Group: "default", Status: common.ChannelStatusEnabled}}
	require.NoError(t, db.Create(&channels).Error)
	cfg := linemanager.DefaultConfig()
	cfg.Routing = routekit.Config{Bindings: routekit.Bindings{Global: "daily"}, Lines: []routekit.Line{{ID: "daily", Enabled: true, Budget: routekit.Budget{Candidate: 1, Channel: 1, Line: 2, Total: 2}, Pools: []routekit.Pool{{Alias: "lm-alias", Mode: routekit.Sequential, Channels: []routekit.Channel{{ID: 7201, Enabled: true, Weight: 1, ModelMode: routekit.Rotate, Models: []routekit.Model{{Name: "lm-real", Enabled: true}}}, {ID: 7202, Enabled: true, Weight: 1, ModelMode: routekit.Rotate, Models: []routekit.Model{{Name: "lm-real", Enabled: true}}}}}}}}}
	_, err = manager.Publish(0, cfg, user.Id, "test")
	require.NoError(t, err)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		id := c.GetHeader("X-Test-Request-Id")
		if id == "" {
			id = "line-relay-e2e"
		}
		c.Set(common.RequestIdKey, id)
		c.Next()
	})
	engine.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAI) })
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"lm-alias","messages":[{"role":"user","content":"hello"}],"max_tokens":8}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer sk-"+token.Key)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, request)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "hello")
	assert.Equal(t, int32(1), badCalls.Load())
	assert.Equal(t, int32(1), goodCalls.Load())
	assert.Greater(t, firstHeldBalance.Load(), int64(0))
	assert.Less(t, firstHeldBalance.Load(), int64(1_000_000), "native reservation must occur before the first attempt")
	assert.Equal(t, firstHeldBalance.Load(), secondHeldBalance.Load(), "the second channel must reuse the same reservation")
	var trace linemanager.Trace
	require.NoError(t, db.First(&trace, "id = ?", "line-relay-e2e").Error)
	assert.True(t, trace.Success)
	assert.Equal(t, 2, trace.AttemptsCount)
	assert.Equal(t, 1, trace.FailuresCount)
	assert.Equal(t, int64(2), trace.OutputTokens)
	assert.Nil(t, trace.FirstTextMS)
	assert.NotNil(t, trace.FirstPacketMS)
	var logs []model.Log
	require.Eventually(t, func() bool {
		_ = db.Where("type = ? AND user_id = ?", model.LogTypeConsume, user.Id).Find(&logs).Error
		return len(logs) == 1
	}, 3*time.Second, 10*time.Millisecond)
	assert.Equal(t, "lm-alias", logs[0].ModelName)
	assert.Equal(t, 3, logs[0].PromptTokens)
	assert.Equal(t, 2, logs[0].CompletionTokens)
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, 1_000_000-logs[0].Quota, user.Quota)
	assert.Equal(t, 1_000_000-logs[0].Quota, token.RemainQuota)
	for _, state := range manager.States() {
		assert.LessOrEqual(t, state.Samples, 1, "retries must not inflate independent-request health samples")
	}
	denied := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"not-authorized","messages":[{"role":"user","content":"hello"}]}`))
	denied.Header.Set("Content-Type", "application/json")
	denied.Header.Set("Authorization", "Bearer sk-"+token.Key)
	blocked := httptest.NewRecorder()
	engine.ServeHTTP(blocked, denied)
	assert.Equal(t, http.StatusForbidden, blocked.Code)
	assert.Equal(t, int32(1), goodCalls.Load())

	for _, scenario := range []struct {
		name            string
		bad, good       int32
		stream, success bool
		attempts        int
	}{
		{"empty-retries", 1, 0, false, true, 2},
		{"written-stream-stops", 2, 0, true, false, 1},
		{"exhausted-refunds", 0, 1, false, false, 2},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			badMode.Store(scenario.bad)
			goodMode.Store(scenario.good)
			badBefore, goodBefore := badCalls.Load(), goodCalls.Load()
			_, err := manager.Publish(manager.Snapshot().Revision, cfg, user.Id, scenario.name)
			require.NoError(t, err)
			var userBefore model.User
			var tokenBefore model.Token
			require.NoError(t, db.First(&userBefore, user.Id).Error)
			require.NoError(t, db.First(&tokenBefore, token.Id).Error)
			body := `{"model":"lm-alias","messages":[{"role":"user","content":"hello"}],"max_tokens":8}`
			if scenario.stream {
				body = `{"model":"lm-alias","stream":true,"messages":[{"role":"user","content":"hello"}],"max_tokens":8}`
			}
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer sk-"+token.Key)
			req.Header.Set("X-Test-Request-Id", scenario.name)
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, req)
			var stored linemanager.Trace
			require.NoError(t, db.First(&stored, "id = ?", scenario.name).Error)
			assert.Equal(t, scenario.success, stored.Success, response.Body.String())
			assert.Equal(t, scenario.attempts, stored.AttemptsCount)
			if scenario.name == "empty-retries" {
				var attempts []linemanager.Attempt
				require.NoError(t, common.UnmarshalJsonStr(string(stored.Payload), &attempts))
				require.Len(t, attempts, 2)
				assert.Equal(t, "failure", attempts[0].Quality)
				assert.Equal(t, "empty_response", attempts[0].QualityReason, "local quality rejection must retain its actual cause")
				assert.False(t, attempts[0].ResponseWritten, "native non-streaming Flush must not commit the rejected empty result")
				assert.Equal(t, "success", attempts[1].Quality)
				var consumption []model.Log
				require.Eventually(t, func() bool {
					_ = db.Where("request_id = ? AND type = ?", scenario.name, model.LogTypeConsume).Find(&consumption).Error
					return len(consumption) == 1
				}, 3*time.Second, 10*time.Millisecond)
			}
			assert.Equal(t, int32(1), badCalls.Load()-badBefore)
			if scenario.stream {
				assert.Contains(t, response.Body.String(), "partial")
				assert.Equal(t, goodBefore, goodCalls.Load(), "written output forbids retry")
				require.NotNil(t, stored.FirstTextMS)
			} else {
				assert.Equal(t, int32(1), goodCalls.Load()-goodBefore)
			}
			if scenario.name == "exhausted-refunds" {
				assert.GreaterOrEqual(t, response.Code, 400)
				require.Eventually(t, func() bool {
					var u model.User
					var k model.Token
					_ = db.First(&u, user.Id).Error
					_ = db.First(&k, token.Id).Error
					return u.Quota == userBefore.Quota && k.RemainQuota == tokenBefore.RemainQuota
				}, 3*time.Second, 10*time.Millisecond, "failed attempts must refund the original reservation once")
				var count int64
				require.NoError(t, db.Model(&model.Log{}).Where("request_id = ? AND type = ?", scenario.name, model.LogTypeConsume).Count(&count).Error)
				assert.Zero(t, count)
			}
		})
	}
}
