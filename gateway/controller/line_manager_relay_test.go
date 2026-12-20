package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"local/newapi/routekit"
)

// terminalRecorder controls the disconnect at the actual write/flush boundary.
type terminalRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
	mode   string
	atDone bool
}

func (w *terminalRecorder) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *terminalRecorder) Write(b []byte) (int, error) {
	if strings.Contains(string(b), "[DONE]") {
		w.atDone = true
		if w.mode == "write-fails" {
			return 0, io.ErrClosedPipe
		}
	}
	n, err := w.ResponseRecorder.Write(b)
	if w.mode == "early-close" && strings.Contains(string(b), "hello") {
		w.cancel()
	}
	return n, err
}

func (w *terminalRecorder) Flush() {
	w.ResponseRecorder.Flush()
	if w.atDone && w.mode == "late-close" {
		w.cancel()
	}
}

func (w *terminalRecorder) FlushError() error {
	if w.atDone && w.mode == "flush-fails" {
		return io.ErrClosedPipe
	}
	return nil
}

// This exercises native token auth, distribution, all retry attempts, adapters,
// the real wallet/token settlement and both native and extension SQL logs.
func TestLineManagerNativeRelayRetryAndBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	service.InitHttpClient()
	db := modelManagementDB(t, "sqlite", "")
	t.Cleanup(func() {
		require.Eventually(t, func() bool { return gopool.WorkerCount() == 0 }, 5*time.Second, time.Millisecond)
	})
	connection, err := db.DB()
	require.NoError(t, err)
	// Native asynchronous refunds and trace writes share SQLite in this
	// request-behavior fixture. Cross-connection database contention is covered
	// by the dedicated persistence/spool contracts.
	connection.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.Log{}, &model.UserSubscription{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}, &model.SystemInstance{}, &model.SystemTaskLock{}, &model.UserAccessToken{}))
	previousErrorLog := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLog })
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
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, manager.FlushObservations(ctx))
	})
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
	var upstreamCancelled atomic.Bool
	var holdStarted, holdRelease chan struct{}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		badCalls.Add(1)
		var held model.User
		if assert.NoError(t, db.First(&held, user.Id).Error) {
			firstHeldBalance.Store(int64(held.Quota))
		}
		w.Header().Set("Content-Type", "application/json")
		switch badMode.Load() {
		case 11:
			w.WriteHeader(http.StatusUnavailableForLegalReasons)
			_, _ = io.WriteString(w, `{"error":{"code":400,"type":"upstream_error","message":"response was blocked"}}`)
			return
		case 12:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"content_policy_violation","type":"invalid_request_error","message":"filtered by policy"}}`)
			return
		case 13:
			_, _ = io.WriteString(w, `{"model":"lm-real","choices":[{"message":{"role":"assistant","content":""},"finish_reason":"content_filter"}],"usage":{"prompt_tokens":4,"completion_tokens":0}}`)
			return
		}
		if badMode.Load() == 10 {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, `data: {"id":"complete","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"hello"}}]}`)
			fmt.Fprintln(w)
			fmt.Fprintln(w, `data: {"id":"complete","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
			fmt.Fprint(w, "\ndata: [DONE]\n\n")
			return
		}
		if badMode.Load() == 9 {
			_, _ = io.WriteString(w, `{"id":"short-ok","object":"chat.completion","model":"lm-real","choices":[{"index":0,"message":{"role":"assistant","content":"Short answer."},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
			return
		}
		if badMode.Load() == 8 {
			assert.NoError(t, db.Model(&model.Token{}).Where("id = ?", token.Id).Update("status", common.TokenStatusDisabled).Error)
		}
		if badMode.Load() == 7 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"generation not accepted","type":"rate_limit_error"}}`)
			return
		}
		if badMode.Load() == 3 {
			select {
			case <-r.Context().Done():
				upstreamCancelled.Store(true)
			case <-time.After(3 * time.Second):
			}
			return
		}
		if badMode.Load() == 6 {
			holdStarted <- struct{}{}
			<-holdRelease
		}
		if badMode.Load() == 5 {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"retry later"}}`)
			return
		}
		if badMode.Load() == 1 {
			_, _ = io.WriteString(w, `{"id":"empty","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":" "},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":0,"total_tokens":3}}`)
			return
		}
		if badMode.Load() == 2 || badMode.Load() == 4 {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"id\":\"partial\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n")
			if badMode.Load() == 4 {
				_, _ = io.WriteString(w, "data: {\"id\":\"partial\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\" output\"}}]}\n\n")
			}
			w.(http.Flusher).Flush()
			if badMode.Load() == 4 {
				select {
				case <-r.Context().Done():
					upstreamCancelled.Store(true)
				case <-time.After(3 * time.Second):
				}
			}
			return
		}
		w.WriteHeader(502)
		_, _ = io.WriteString(w, `{"error":{"message":"temporary failure","type":"upstream_error"}}`)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodCalls.Add(1)
		if goodMode.Load() == 3 || goodMode.Load() == 4 || goodMode.Load() == 5 {
			assert.Equal(t, "lm-real", r.URL.Query().Get("model"))
			upgrader := websocket.Upgrader{}
			conn, upgradeErr := upgrader.Upgrade(w, r, nil)
			if !assert.NoError(t, upgradeErr) {
				return
			}
			defer conn.Close()
			if goodMode.Load() == 4 {
				assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done"}`)))
				_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
				_, _, _ = conn.ReadMessage()
				return
			}
			if goodMode.Load() == 5 {
				return // Deliberately omit the websocket close handshake.
			}
			assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"usage":{"total_tokens":5,"input_tokens":3,"output_tokens":2,"input_token_details":{"text_tokens":3},"output_token_details":{"text_tokens":2}}}}`)))
			_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			_, _, _ = conn.ReadMessage()
			return
		}
		var held model.User
		if assert.NoError(t, db.First(&held, user.Id).Error) {
			secondHeldBalance.Store(int64(held.Quota))
		}
		body, readErr := io.ReadAll(r.Body)
		if assert.NoError(t, readErr) {
			assert.Contains(t, string(body), `"model":"lm-real"`)
		}
		w.Header().Set("Content-Type", "application/json")
		if goodMode.Load() == 2 {
			_, _ = io.WriteString(w, `{"created":1,"data":[{"url":"https://example.invalid/generated.png"}]}`)
			return
		}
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
	cfg.Routing = routekit.Config{Lines: []routekit.Line{{ID: "daily", Enabled: true, Budget: routekit.Budget{Candidate: 1, Channel: 1, Line: 2, Total: 2}, Pools: []routekit.Pool{{Alias: "lm-alias", Mode: routekit.Sequential, Channels: []routekit.Channel{{ID: 7201, Enabled: true, Weight: 1, ModelMode: routekit.Rotate, Models: []routekit.Model{{Name: "lm-real", Enabled: true}}}, {ID: 7202, Enabled: true, Weight: 1, ModelMode: routekit.Rotate, Models: []routekit.Model{{Name: "lm-real", Enabled: true}}}}}}}}}
	// Each independent request must start with the same failing upstream;
	// equal-priority sequential channels would intentionally rotate first choice.
	cfg.Routing.Lines[0].Pools[0].Channels[0].Priority = 1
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
	require.NoError(t, manager.FlushObservations(t.Context()))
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
	var failed model.Log
	require.NoError(t, db.Where("request_id = ? AND type = ? AND channel_id = ?", "line-relay-e2e", model.LogTypeError, 7201).First(&failed).Error)
	other, err := common.StrToMap(failed.Other)
	require.NoError(t, err)
	assert.Equal(t, "lm-alias", failed.ModelName)
	assert.Equal(t, "lm-real", other["upstream_model_name"])
	assert.Equal(t, true, other["is_model_mapped"])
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

	t.Run("short-nonstream-reply-is-delivered-once-and-counts-as-quality-failure", func(t *testing.T) {
		shortConfig := cfg
		quality := shortConfig.Quality
		quality.MinOutputTokens = 500
		shortConfig.Policies = linemanager.HealthPolicies{Enabled: true, Overrides: []linemanager.PolicyOverride{{
			Scope: "alias", LineID: "daily", Alias: "lm-alias", Quality: &quality,
		}}}
		_, err := manager.Publish(manager.Snapshot().Revision, shortConfig, user.Id, "short reply quality fixture")
		require.NoError(t, err)
		t.Cleanup(func() {
			badMode.Store(0)
			_, err := manager.Publish(manager.Snapshot().Revision, cfg, user.Id, "restore fixture policy")
			require.NoError(t, err)
		})
		badMode.Store(9)
		primaryBefore, backupBefore := badCalls.Load(), goodCalls.Load()
		const id = "short-reply-delivered"
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"lm-alias","messages":[{"role":"user","content":"hello"}]}`))
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Request-Id", id)
		result := httptest.NewRecorder()
		engine.ServeHTTP(result, req)
		require.Equal(t, http.StatusOK, result.Code, result.Body.String())
		assert.Contains(t, result.Body.String(), "Short answer.")
		assert.Equal(t, primaryBefore+1, badCalls.Load())
		assert.Equal(t, backupBefore, goodCalls.Load())
		require.NoError(t, manager.FlushObservations(t.Context()))
		var recorded linemanager.Trace
		require.NoError(t, db.First(&recorded, "id = ?", id).Error)
		assert.Equal(t, "success", recorded.Status)
		assert.True(t, recorded.Success)
		assert.Equal(t, "failure", recorded.Quality)
		assert.Equal(t, 1, recorded.AttemptsCount)
		assert.Zero(t, recorded.FailuresCount)
		var attempts []linemanager.Attempt
		require.NoError(t, common.UnmarshalJsonStr(string(recorded.Payload), &attempts))
		require.Len(t, attempts, 1)
		assert.True(t, attempts[0].Success)
		assert.Equal(t, "output_tokens_below_minimum", attempts[0].QualityReason)
		var health linemanager.StateRecord
		require.NoError(t, db.Where("scope = ? AND alias = ? AND channel_id = ? AND model = ?", "route_candidate", "lm-alias", 7201, "lm-real").First(&health).Error)
		assert.Equal(t, 1, health.Samples)
		assert.Equal(t, 1, health.Failures)
		var bills []model.Log
		require.Eventually(t, func() bool {
			return db.Where("request_id = ? AND type = ?", id, model.LogTypeConsume).Find(&bills).Error == nil && len(bills) == 1
		}, 3*time.Second, 10*time.Millisecond)
		assert.Equal(t, 7201, bills[0].ChannelId)
		assert.Equal(t, 2, bills[0].CompletionTokens)
		assert.Equal(t, 5, bills[0].Quota)
	})
	t.Run("image-alias-retries-rejection-and-keeps-one-native-bill", func(t *testing.T) {
		prices := ratio_setting.ModelPrice2JSONString()
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"lm-alias":0.001}`))
		t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices)) })
		engine.POST("/v1/images/generations", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIImage) })
		badMode.Store(7)
		goodMode.Store(2)
		beforeGood, beforeBad := goodCalls.Load(), badCalls.Load()
		request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"lm-alias","prompt":"a blue square","n":1,"size":"1024x1024"}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer sk-"+token.Key)
		request.Header.Set("X-Test-Request-Id", "line-image-retry")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), "generated.png")
		assert.Equal(t, beforeBad+1, badCalls.Load())
		assert.Equal(t, beforeGood+1, goodCalls.Load())
		require.NoError(t, manager.FlushObservations(t.Context()))
		var imageTrace linemanager.Trace
		require.NoError(t, db.First(&imageTrace, "id = ?", "line-image-retry").Error)
		assert.True(t, imageTrace.Success)
		assert.Equal(t, 2, imageTrace.AttemptsCount)
		assert.Nil(t, imageTrace.FirstTextMS)
		assert.Equal(t, "unknown", imageTrace.UsageSource, "native per-image billing placeholders must not become observed tokens")
		var imageLogs []model.Log
		require.Eventually(t, func() bool {
			_ = db.Where("request_id = ? AND type = ?", "line-image-retry", model.LogTypeConsume).Find(&imageLogs).Error
			return len(imageLogs) == 1
		}, 3*time.Second, 10*time.Millisecond)
		assert.Equal(t, "lm-alias", imageLogs[0].ModelName)
		assert.Equal(t, channels[1].Id, imageLogs[0].ChannelId)

		// A generic 502 may follow accepted generation. It must not spend on
		// another channel merely because no downstream bytes were written.
		badMode.Store(0)
		beforeGood = goodCalls.Load()
		request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"lm-alias","prompt":"a blue square","n":1}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer sk-"+token.Key)
		request.Header.Set("X-Test-Request-Id", "line-image-uncertain")
		response = httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		assert.GreaterOrEqual(t, response.Code, 400)
		assert.Equal(t, beforeGood, goodCalls.Load())
		require.NoError(t, manager.FlushObservations(t.Context()))
		var uncertain linemanager.Trace
		require.NoError(t, db.First(&uncertain, "id = ?", "line-image-uncertain").Error)
		assert.Equal(t, 1, uncertain.AttemptsCount)
		badMode.Store(0)
		goodMode.Store(0)
	})

	t.Run("realtime-rejected-handshake-switches-once-and-keeps-alias-price", func(t *testing.T) {
		ratios := ratio_setting.CompletionRatio2JSONString()
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"lm-alias":1,"lm-real":100}`))
		t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(ratios)) })
		engine.GET("/v1/realtime", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIRealtime) })
		server := httptest.NewServer(engine)
		defer server.Close()
		badMode.Store(7)
		goodMode.Store(3)
		beforeBad, beforeGood := badCalls.Load(), goodCalls.Load()
		header := http.Header{"Authorization": []string{"Bearer sk-" + token.Key}, "X-Test-Request-Id": []string{"line-realtime"}}
		conn, _, dialErr := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/realtime?model=lm-alias", header)
		require.NoError(t, dialErr)
		defer conn.Close()
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
		_, response, readErr := conn.ReadMessage()
		require.NoError(t, readErr)
		assert.Contains(t, string(response), `"type":"response.done"`)
		require.NoError(t, conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "finished"), time.Now().Add(time.Second)))
		_ = conn.Close()
		var realtimeTrace linemanager.Trace
		require.Eventually(t, func() bool {
			return db.First(&realtimeTrace, "id = ?", "line-realtime").Error == nil && realtimeTrace.Status != "running"
		}, 5*time.Second, 10*time.Millisecond)
		assert.True(t, realtimeTrace.Success, realtimeTrace.Error)
		assert.Equal(t, 2, realtimeTrace.AttemptsCount)
		assert.Equal(t, int64(2), realtimeTrace.OutputTokens)
		assert.Equal(t, "estimated", realtimeTrace.UsageSource)
		assert.Nil(t, realtimeTrace.FirstTextMS)
		assert.Equal(t, beforeBad+1, badCalls.Load())
		assert.Equal(t, beforeGood+1, goodCalls.Load())
		var realtimeLogs []model.Log
		require.Eventually(t, func() bool {
			_ = db.Where("request_id = ? AND type = ?", "line-realtime", model.LogTypeConsume).Find(&realtimeLogs).Error
			return len(realtimeLogs) == 1
		}, 3*time.Second, 10*time.Millisecond)
		assert.Equal(t, "lm-alias", realtimeLogs[0].ModelName)
		assert.Equal(t, 5, realtimeLogs[0].Quota, "actual model's 100x completion price must not replace alias pricing")
		badMode.Store(0)
		goodMode.Store(0)
	})

	for _, mode := range []int32{4, 5} {
		t.Run(fmt.Sprintf("realtime-upstream-failure-%d-is-not-success", mode), func(t *testing.T) {
			badMode.Store(7)
			goodMode.Store(mode)
			id := fmt.Sprintf("line-realtime-broken-%d", mode)
			server := httptest.NewServer(engine)
			defer server.Close()
			header := http.Header{"Authorization": []string{"Bearer sk-" + token.Key}, "X-Test-Request-Id": []string{id}}
			beforeGood := goodCalls.Load()
			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/realtime?model=lm-alias", header)
			require.NoError(t, err)
			defer conn.Close()
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
			_, _, err = conn.ReadMessage()
			require.Error(t, err)
			var trace linemanager.Trace
			require.Eventually(t, func() bool {
				return db.First(&trace, "id = ?", id).Error == nil && trace.Status != "running"
			}, 5*time.Second, 10*time.Millisecond)
			assert.False(t, trace.Success)
			assert.Equal(t, "failure", trace.Quality)
			assert.Equal(t, "interrupted", trace.Status)
			assert.Equal(t, beforeGood+1, goodCalls.Load(), "an established session must not reconnect")
			assert.Equal(t, "unknown", trace.UsageSource)
			badMode.Store(0)
			goodMode.Store(0)
		})
	}

	for _, scenario := range []struct {
		name            string
		bad, good       int32
		stream, success bool
		attempts        int
		execution       linemanager.ExecutionConfig
	}{
		{"empty-retries", 1, 0, false, true, 2, linemanager.ExecutionConfig{}},
		{"written-stream-stops", 2, 0, true, false, 1, linemanager.ExecutionConfig{}},
		{"exhausted-refunds", 0, 1, false, false, 2, linemanager.ExecutionConfig{}},
		{"first-response-timeout-retries", 3, 0, false, true, 2, linemanager.ExecutionConfig{FirstResponseTimeoutMS: 200, DisableBackoff: true}},
		{"written-stream-idle-stops", 4, 0, true, false, 1, linemanager.ExecutionConfig{StreamIdleTimeoutMS: 200, DisableBackoff: true}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			badMode.Store(scenario.bad)
			upstreamCancelled.Store(false)
			goodMode.Store(scenario.good)
			badBefore, goodBefore := badCalls.Load(), goodCalls.Load()
			cfg.Execution = scenario.execution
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
			require.NoError(t, manager.FlushObservations(t.Context()))
			var stored linemanager.Trace
			require.NoError(t, db.First(&stored, "id = ?", scenario.name).Error)
			if scenario.name == "exhausted-refunds" {
				var result struct{ Error types.OpenAIError }
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				assert.Contains(t, result.Error.Message, "lm-alias")
				assert.Contains(t, result.Error.Message, "503")
				assert.Contains(t, result.Error.Message, "request id: "+scenario.name)
				assert.NotContains(t, result.Error.Message, good.URL)
			}
			assert.Equal(t, scenario.success, stored.Success, response.Body.String())
			assert.Equal(t, scenario.attempts, stored.AttemptsCount)
			if scenario.success {
				assert.Equal(t, "success", stored.Status)
			} else if scenario.stream {
				assert.Equal(t, "interrupted", stored.Status)
			} else {
				assert.Equal(t, "failed", stored.Status)
			}
			if scenario.bad == 3 || scenario.bad == 4 {
				assert.True(t, upstreamCancelled.Load(), "attempt deadline must cancel the real upstream HTTP request")
			}
			if scenario.name == "first-response-timeout-retries" {
				var attempts []linemanager.Attempt
				require.NoError(t, common.UnmarshalJsonStr(string(stored.Payload), &attempts))
				require.Len(t, attempts, 2)
				assert.Equal(t, "failure", attempts[0].Quality)
				assert.Equal(t, "success", attempts[1].Quality)
				var consumption []model.Log
				require.Eventually(t, func() bool {
					_ = db.Where("request_id = ? AND type = ?", scenario.name, model.LogTypeConsume).Find(&consumption).Error
					return len(consumption) == 1
				}, 3*time.Second, 10*time.Millisecond)
				var u model.User
				var k model.Token
				require.NoError(t, db.First(&u, user.Id).Error)
				require.NoError(t, db.First(&k, token.Id).Error)
				assert.Equal(t, userBefore.Quota-consumption[0].Quota, u.Quota)
				assert.Equal(t, tokenBefore.RemainQuota-consumption[0].Quota, k.RemainQuota)
			}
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
	t.Run("retry-after-wait-cancel-refunds", func(t *testing.T) {
		cfg.Execution = linemanager.ExecutionConfig{DisableBackoff: true}
		_, err := manager.Publish(manager.Snapshot().Revision, cfg, user.Id, "retry-after cancellation")
		require.NoError(t, err)
		badMode.Store(5)
		goodMode.Store(0)
		badBefore, goodBefore := badCalls.Load(), goodCalls.Load()
		var before model.User
		var beforeToken model.Token
		require.NoError(t, db.First(&before, user.Id).Error)
		require.NoError(t, db.First(&beforeToken, token.Id).Error)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"lm-alias","messages":[{"role":"user","content":"hello"}],"max_tokens":8}`)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		req.Header.Set("X-Test-Request-Id", "retry-after-cancel")
		response := httptest.NewRecorder()
		done := make(chan struct{})
		go func() { engine.ServeHTTP(response, req); close(done) }()
		require.Eventually(t, func() bool {
			var trace linemanager.Trace
			if db.First(&trace, "id = ?", "retry-after-cancel").Error != nil || trace.Status != "running" || trace.AttemptsCount != 1 {
				return false
			}
			var attempts []linemanager.Attempt
			return common.UnmarshalJsonStr(string(trace.Payload), &attempts) == nil && len(attempts) == 1 && attempts[0].Phase == "completed" && attempts[0].Status == http.StatusTooManyRequests
		}, 3*time.Second, 10*time.Millisecond, "first attempt must be recorded while Retry-After prevents the next dispatch")
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("retry wait did not stop on caller cancellation")
		}
		assert.Equal(t, int32(1), badCalls.Load()-badBefore)
		assert.Equal(t, goodBefore, goodCalls.Load())
		require.NoError(t, manager.FlushObservations(t.Context()))
		var trace linemanager.Trace
		require.NoError(t, db.First(&trace, "id = ?", "retry-after-cancel").Error)
		assert.Equal(t, "cancelled", trace.Status)
		require.Eventually(t, func() bool {
			var after model.User
			var afterToken model.Token
			_ = db.First(&after, user.Id).Error
			_ = db.First(&afterToken, token.Id).Error
			return after.Quota == before.Quota && afterToken.RemainQuota == beforeToken.RemainQuota
		}, 3*time.Second, 10*time.Millisecond)
		var consumed int64
		require.NoError(t, db.Model(&model.Log{}).Where("request_id = ? AND type = ?", "retry-after-cancel", model.LogTypeConsume).Count(&consumed).Error)
		assert.Zero(t, consumed)
	})
	t.Run("token-revoked-during-first-attempt-stops-retry-with-403", func(t *testing.T) {
		cfg.Execution = linemanager.ExecutionConfig{DisableBackoff: true}
		_, err := manager.Publish(manager.Snapshot().Revision, cfg, user.Id, "token revocation fixture")
		require.NoError(t, err)
		badMode.Store(8)
		goodMode.Store(0)
		t.Cleanup(func() {
			require.NoError(t, db.Model(&model.Token{}).Where("id = ?", token.Id).Update("status", common.TokenStatusEnabled).Error)
		})
		var before model.User
		var beforeToken model.Token
		require.NoError(t, db.First(&before, user.Id).Error)
		require.NoError(t, db.First(&beforeToken, token.Id).Error)
		badBefore, goodBefore := badCalls.Load(), goodCalls.Load()
		request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"lm-alias","messages":[{"role":"user","content":"hello"}],"max_tokens":8}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer sk-"+token.Key)
		request.Header.Set("X-Test-Request-Id", "line-token-revoked")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), `"code":"access_denied"`)
		assert.NotContains(t, response.Body.String(), token.Key)
		assert.Equal(t, badBefore+1, badCalls.Load())
		assert.Equal(t, goodBefore, goodCalls.Load(), "a revoked key must not reach the backup channel")
		require.Eventually(t, func() bool {
			var after model.User
			var afterToken model.Token
			_ = db.First(&after, user.Id).Error
			_ = db.First(&afterToken, token.Id).Error
			return after.Quota == before.Quota && afterToken.RemainQuota == beforeToken.RemainQuota
		}, 3*time.Second, 10*time.Millisecond)
		var consumed int64
		require.NoError(t, db.Model(&model.Log{}).Where("request_id = ? AND type = ?", "line-token-revoked", model.LogTypeConsume).Count(&consumed).Error)
		assert.Zero(t, consumed)
	})
	makeRequest := func(id string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"lm-alias","messages":[{"role":"user","content":"hello"}],"max_tokens":8}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		req.Header.Set("X-Test-Request-Id", id)
		return req
	}
	t.Run("retry-and-return-while-both-observation-writers-are-stalled", func(t *testing.T) {
		require.NoError(t, manager.FlushObservations(t.Context()))
		require.Eventually(t, func() bool { return gopool.WorkerCount() == 0 }, 5*time.Second, time.Millisecond)
		_, err := manager.Publish(manager.Snapshot().Revision, cfg, user.Id, "stalled observation writers")
		require.NoError(t, err)
		badMode.Store(0)
		goodMode.Store(0)
		// Leave one connection available for native auth, quota and logs.
		// Pause before the two transactions take any SQLite table locks.
		connection.SetMaxOpenConns(3)
		defer connection.SetMaxOpenConns(1)
		diagnostic, health, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		pauseTrace := sync.OnceFunc(func() { close(diagnostic); <-release })
		pauseHealth := sync.OnceFunc(func() { close(health); <-release })
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:hold_trace", func(tx *gorm.DB) {
			if tx.Statement.Table == (linemanager.Trace{}).TableName() {
				pauseTrace()
			}
		}))
		require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:hold_health", func(tx *gorm.DB) {
			if tx.Statement.Table == (linemanager.StateRecord{}).TableName() {
				pauseHealth()
			}
		}))
		before, backup := badCalls.Load(), goodCalls.Load()
		for _, id := range []string{"stalled-first", "stalled-second"} {
			resp, done := httptest.NewRecorder(), make(chan struct{})
			go func() {
				defer close(done)
				engine.ServeHTTP(resp, makeRequest(id))
			}()
			for _, ready := range []chan struct{}{diagnostic, health, done} {
				select {
				case <-ready:
				case <-time.After(3 * time.Second):
					unblock()
					<-done
					t.Fatal("relay or independent writer stalled on observation SQL")
				}
			}
			require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
			assert.Contains(t, resp.Body.String(), "hello")
		}
		assert.Equal(t, before+2, badCalls.Load())
		assert.Equal(t, backup+2, goodCalls.Load())
		unblock()
		require.NoError(t, manager.FlushObservations(t.Context()))
		for _, id := range []string{"stalled-first", "stalled-second"} {
			detail, err := manager.TraceDetail(id)
			require.NoError(t, err)
			assert.Equal(t, "success", detail.Status)
			assert.Len(t, detail.Attempts, 2)
			var count int64
			require.NoError(t, db.Model(&model.Log{}).Where("request_id = ? AND type = ?", id, model.LogTypeConsume).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		}
	})
	t.Run("mixed-group-weights-queue-and-designated-backup", func(t *testing.T) {
		verifyMixedGroupRelay(t, manager, cfg, channels[0], engine, makeRequest)
	})
	t.Run("channel-admission-rejection-refunds", func(t *testing.T) {
		cfg.Execution = linemanager.ExecutionConfig{MaxInflightPerChannel: 1, DisableBackoff: true}
		_, err := manager.Publish(manager.Snapshot().Revision, cfg, user.Id, "admission fixture")
		require.NoError(t, err)
		badMode.Store(6)
		goodMode.Store(0)
		holdStarted = make(chan struct{}, 2)
		holdRelease = make(chan struct{})
		released := false
		defer func() {
			if !released {
				close(holdRelease)
			}
		}()
		badBefore, goodBefore := badCalls.Load(), goodCalls.Load()
		first := httptest.NewRecorder()
		done := make(chan struct{})
		go func() { engine.ServeHTTP(first, makeRequest("admission-first")); close(done) }()
		select {
		case <-holdStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("first upstream dispatch did not start")
		}
		var beforeUser model.User
		var beforeToken model.Token
		require.NoError(t, db.First(&beforeUser, user.Id).Error)
		require.NoError(t, db.First(&beforeToken, token.Id).Error)
		second := httptest.NewRecorder()
		engine.ServeHTTP(second, makeRequest("admission-rejected"))
		assert.Equal(t, http.StatusServiceUnavailable, second.Code, second.Body.String())
		assert.Equal(t, int32(1), badCalls.Load()-badBefore)
		assert.Equal(t, goodBefore, goodCalls.Load())
		require.Eventually(t, func() bool {
			var u model.User
			var k model.Token
			_ = db.First(&u, user.Id).Error
			_ = db.First(&k, token.Id).Error
			return u.Quota == beforeUser.Quota && k.RemainQuota == beforeToken.RemainQuota
		}, 3*time.Second, 10*time.Millisecond, "admission rejection must refund only its own reservation")
		var consumption int64
		require.NoError(t, db.Model(&model.Log{}).Where("request_id = ? AND type = ?", "admission-rejected", model.LogTypeConsume).Count(&consumption).Error)
		assert.Zero(t, consumption)
		require.NoError(t, manager.FlushObservations(t.Context()))
		var rejected linemanager.Trace
		require.NoError(t, db.First(&rejected, "id = ?", "admission-rejected").Error)
		assert.Zero(t, rejected.AttemptsCount)
		assert.Equal(t, "failed", rejected.Status)
		close(holdRelease)
		released = true
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("admitted request did not finish")
		}
		assert.Equal(t, http.StatusOK, first.Code, first.Body.String())
		assert.Equal(t, int32(1), goodCalls.Load()-goodBefore)
	})
	t.Run("redistribute-waiter-without-replaying-or-billing-primary", func(t *testing.T) {
		cfg.Execution = linemanager.ExecutionConfig{MaxInflightPerChannel: 1, MaxQueuedPerChannel: 1, QueueTimeoutMS: 10000}
		_, err := manager.Publish(manager.Snapshot().Revision, cfg, user.Id, "redistribute queued text fixture")
		require.NoError(t, err)
		badMode.Store(6)
		goodMode.Store(0)
		holdStarted = make(chan struct{}, 1)
		holdRelease = make(chan struct{})
		firstDone := make(chan struct{})
		first := httptest.NewRecorder()
		go func() {
			defer close(firstDone)
			engine.ServeHTTP(first, makeRequest("redistribute-inflight"))
		}()
		defer func() {
			close(holdRelease)
			select {
			case <-firstDone:
			case <-time.After(5 * time.Second):
				t.Error("inflight request did not finish")
			}
		}()
		select {
		case <-holdStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("primary upstream did not receive the first request")
		}
		primaryBefore, backupBefore := badCalls.Load(), goodCalls.Load()
		secondDone := make(chan struct{})
		second := httptest.NewRecorder()
		go func() {
			defer close(secondDone)
			engine.ServeHTTP(second, makeRequest("redistribute-queued"))
		}()
		require.Eventually(t, func() bool { return manager.ExecutionStatus()["channel_queued"] == 1 }, 3*time.Second, 10*time.Millisecond)
		admin := gin.New()
		linemanager.Register(admin.Group("/api/line-manager"))
		response := httptest.NewRecorder()
		admin.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/line-manager/channels/7201/redistribute", nil))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Contains(t, response.Body.String(), `"signaled":1`)
		select {
		case <-secondDone:
		case <-time.After(5 * time.Second):
			t.Fatal("waiting request did not leave the busy channel")
		}
		assert.Equal(t, http.StatusOK, second.Code, second.Body.String())
		assert.Equal(t, primaryBefore, badCalls.Load())
		assert.Equal(t, backupBefore+1, goodCalls.Load())
		require.NoError(t, manager.FlushObservations(t.Context()))
		var trace linemanager.Trace
		require.NoError(t, db.First(&trace, "id = ?", "redistribute-queued").Error)
		assert.True(t, trace.Success)
		assert.Equal(t, 1, trace.AttemptsCount)
		assert.Zero(t, trace.FailuresCount)
		var logs []model.Log
		require.Eventually(t, func() bool {
			return db.Where("request_id = ? AND type = ?", "redistribute-queued", model.LogTypeConsume).Find(&logs).Error == nil && len(logs) == 1
		}, 3*time.Second, 10*time.Millisecond)
		assert.Equal(t, 7202, logs[0].ChannelId)
	})
	t.Run("queued-channel-manual-stop-prevents-dispatch", func(t *testing.T) {
		cfg.Execution = linemanager.ExecutionConfig{MaxInflightPerChannel: 1, MaxQueuedPerChannel: 1, QueueTimeoutMS: 3000, DisableBackoff: true}
		_, err := manager.Publish(manager.Snapshot().Revision, cfg, user.Id, "queue revalidation fixture")
		require.NoError(t, err)
		badMode.Store(6)
		goodMode.Store(0)
		holdStarted = make(chan struct{}, 2)
		holdRelease = make(chan struct{})
		released := false
		defer func() {
			if !released {
				close(holdRelease)
			}
		}()
		var before model.User
		var beforeToken model.Token
		require.NoError(t, db.First(&before, user.Id).Error)
		require.NoError(t, db.First(&beforeToken, token.Id).Error)
		badBefore, goodBefore := badCalls.Load(), goodCalls.Load()
		first, second := httptest.NewRecorder(), httptest.NewRecorder()
		firstDone, secondDone := make(chan struct{}), make(chan struct{})
		go func() { engine.ServeHTTP(first, makeRequest("queue-first")); close(firstDone) }()
		select {
		case <-holdStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("first upstream did not start")
		}
		go func() { engine.ServeHTTP(second, makeRequest("queue-stopped")); close(secondDone) }()
		require.Eventually(t, func() bool { return manager.ExecutionStatus()["channel_queued"].(int) == 1 }, 3*time.Second, 10*time.Millisecond)
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 7201).Update("status", common.ChannelStatusManuallyDisabled).Error)
		close(holdRelease)
		released = true
		select {
		case <-secondDone:
		case <-time.After(3 * time.Second):
			t.Fatal("queued request did not finish after manual stop")
		}
		select {
		case <-firstDone:
		case <-time.After(3 * time.Second):
			t.Fatal("first request did not finish")
		}
		assert.Equal(t, http.StatusServiceUnavailable, second.Code, second.Body.String())
		assert.Equal(t, http.StatusOK, first.Code, first.Body.String())
		assert.Equal(t, int32(1), badCalls.Load()-badBefore, "queued request must not call the manually stopped upstream")
		assert.Equal(t, int32(1), goodCalls.Load()-goodBefore)
		require.NoError(t, manager.FlushObservations(t.Context()))
		var stopped linemanager.Trace
		require.NoError(t, db.First(&stopped, "id = ?", "queue-stopped").Error)
		assert.Zero(t, stopped.AttemptsCount)
		assert.Equal(t, "failed", stopped.Status)
		var consumed []model.Log
		require.Eventually(t, func() bool {
			_ = db.Where("request_id IN ? AND type = ?", []string{"queue-first", "queue-stopped"}, model.LogTypeConsume).Find(&consumed).Error
			return len(consumed) == 1
		}, 3*time.Second, 10*time.Millisecond)
		assert.Equal(t, "queue-first", consumed[0].RequestId)
		var after model.User
		var afterToken model.Token
		require.NoError(t, db.First(&after, user.Id).Error)
		require.NoError(t, db.First(&afterToken, token.Id).Error)
		assert.Equal(t, before.Quota-consumed[0].Quota, after.Quota)
		assert.Equal(t, beforeToken.RemainQuota-consumed[0].Quota, afterToken.RemainQuota)
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 7201).Update("status", common.ChannelStatusEnabled).Error)
	})
	for _, tc := range []struct {
		name, mode, status string
		minTokens          int
	}{
		{"close-after-final-flush", "late-close", "success", 0},
		{"close-before-final-frame", "early-close", "cancelled", 0},
		{"final-write-failure", "write-fails", "interrupted", 0},
		{"final-flush-failure", "flush-fails", "interrupted", 0},
		{"short-response-then-close", "late-close", "interrupted", 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testConfig := cfg
			testConfig.Quality.MinOutputTokens = tc.minTokens
			_, err := manager.Publish(manager.Snapshot().Revision, testConfig, user.Id, "terminal delivery fixture")
			require.NoError(t, err)
			badMode.Store(10)
			t.Cleanup(func() { badMode.Store(0) })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"lm-alias","messages":[{"role":"user","content":"hello"}],"stream":true}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer sk-"+token.Key)
			request.Header.Set("X-Test-Request-Id", tc.name)
			w := &terminalRecorder{ResponseRecorder: httptest.NewRecorder(), cancel: cancel, mode: tc.mode}
			engine.ServeHTTP(w, request)
			require.NoError(t, manager.FlushObservations(t.Context()))
			saved, err := manager.TraceDetail(tc.name)
			require.NoError(t, err)
			require.Len(t, saved.Attempts, 1)
			assert.Equal(t, tc.status, saved.Status)
			var bill model.Log
			require.NoError(t, db.Where("request_id = ? AND type = ?", tc.name, model.LogTypeConsume).First(&bill).Error)
			var metadata struct {
				Stream struct {
					Terminal string `json:"downstream_terminal"`
				} `json:"stream_status"`
			}
			require.NoError(t, common.UnmarshalJsonStr(bill.Other, &metadata))
			if tc.mode == "late-close" {
				assert.Equal(t, "flushed", metadata.Stream.Terminal)
			} else {
				assert.Equal(t, "write_failed", metadata.Stream.Terminal)
			}
			if tc.minTokens > 0 {
				assert.Equal(t, "output_tokens_below_minimum", saved.Attempts[0].QualityReason)
			}
		})
	}
	for _, tc := range []struct {
		name          string
		mode          int32
		status, calls int
		message       string
	}{
		{"blocked-451", 11, 451, 1, "response was blocked"},
		{"policy-error-400", 12, 400, 1, "filtered by policy"},
		{"filtered-completion", 13, 200, 1, "content_filter"},
		{"retries-exhausted-preserve-last-error", 0, 502, 3, "temporary failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testConfig := cfg
			line := testConfig.Routing.Lines[0]
			line.Budget = routekit.Budget{Candidate: 3, Channel: 11, Line: 21, Total: 21}
			pool := line.Pools[0]
			if tc.calls > 1 {
				pool.Channels = pool.Channels[:1]
			}
			line.Pools = []routekit.Pool{pool}
			testConfig.Routing.Lines = []routekit.Line{line}
			_, err := manager.Publish(manager.Snapshot().Revision, testConfig, user.Id, "test terminal response")
			require.NoError(t, err)
			badMode.Store(tc.mode)
			before, backup := badCalls.Load(), goodCalls.Load()
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"lm-alias","messages":[{"role":"user","content":"hello"}]}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer sk-"+token.Key)
			req.Header.Set("X-Test-Request-Id", tc.name)
			result := httptest.NewRecorder()
			engine.ServeHTTP(result, req)
			assert.Equal(t, tc.status, result.Code)
			assert.Contains(t, result.Body.String(), tc.message)
			assert.EqualValues(t, tc.calls, badCalls.Load()-before)
			assert.Equal(t, backup, goodCalls.Load())
		})
	}
}
