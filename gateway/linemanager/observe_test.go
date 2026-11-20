package linemanager

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"local/newapi/healthkit"
)

func TestProtocolObservationAndUnwrittenQualityBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, body   string
		stream, tool bool
	}{
		{"chat", `{"choices":[{"message":{"content":"hello"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`, false, false},
		{"responses", `{"output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":3,"output_tokens":2}}`, false, false},
		{"claude", `{"content":[{"type":"text","text":"hello"}],"usage":{"input_tokens":3,"output_tokens":2}}`, false, false},
		{"gemini", `{"candidates":[{"content":{"parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}`, false, false},
		{"chat_stream", "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n", true, false},
		{"responses_stream", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":3,\"output_tokens\":2}}}\n\n", true, false},
		{"claude_stream", "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\ndata: {\"type\":\"message_delta\",\"usage\":{\"input_tokens\":3,\"output_tokens\":2}}\n\ndata: {\"type\":\"message_stop\"}\n\n", true, false},
		{"gemini_stream", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":2}}\n\n", true, false},
		{"tool", `{"choices":[{"message":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"weather","arguments":"{}"}}]}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set(requestKey, &Request{Config: DefaultConfig()})
			o := StartObservation(c, tc.stream)
			o.started = time.Now().Add(-time.Second)
			response := &http.Response{Body: io.NopCloser(strings.NewReader(tc.body))}
			ObserveUpstream(c, response)
			data, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			_, err = c.Writer.Write(data)
			require.NoError(t, err)
			require.NoError(t, CheckQuality(c))
			e := o.Evidence(true)
			assert.Equal(t, healthkit.Success, healthkit.Assess(qualityRule(DefaultConfig().Quality), e).Outcome)
			assert.Equal(t, int64(3), o.inputTokens)
			require.NotNil(t, e.OutputTokens)
			assert.Equal(t, int64(2), *e.OutputTokens)
			assert.Equal(t, "upstream", e.UsageSource)
			assert.Equal(t, tc.tool, e.ProtocolValid)
			require.NotNil(t, o.firstPacket)
			RequestOf(c).Config.Quality.MaxFirstTextMS = 500
			require.NoError(t, CheckQuality(c))
			if tc.stream {
				assert.Equal(t, "first_text_too_slow", o.assessment.Primary)
				require.NotNil(t, o.firstText)
				assert.True(t, o.ResponseWriter.Written())
			} else {
				assert.Nil(t, o.firstText)
				assert.Equal(t, healthkit.Success, o.assessment.Outcome)
				assert.False(t, o.ResponseWriter.Written())
				assert.Empty(t, w.Body.String())
				require.NoError(t, o.Commit())
				assert.JSONEq(t, tc.body, w.Body.String())
			}
		})
	}
	t.Run("empty response remains unwritten and retryable", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set(requestKey, &Request{Config: DefaultConfig()})
		o := StartObservation(c, false)
		body := `{"choices":[{"message":{"role":"assistant","content":"  "}}],"usage":{"completion_tokens":0}}`
		o.readUpstream([]byte(body))
		_, err := c.Writer.WriteString(body)
		require.NoError(t, err)
		require.ErrorContains(t, CheckQuality(c), "empty_response")
		assert.False(t, o.ResponseWriter.Written())
		assert.Empty(t, w.Body.String())
		o.Restore(c)
	})
	t.Run("heartbeat commits the stream before any text", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		o := StartObservation(c, true)
		_, err := c.Writer.WriteString(": PING\n\n")
		require.NoError(t, err)
		c.Writer.Flush()
		assert.True(t, o.ResponseWriter.Written())
		assert.Nil(t, o.firstText)
		assert.Nil(t, o.firstPacket)
	})
}

func TestStreamHealthUsesCanonicalBillingUsage(t *testing.T) {
	const stream = "data: " + `{"choices":[{"delta":{"content":"hello"}}],"usage":{"prompt_tokens":0,"completion_tokens":0}}` + "\n\ndata: [DONE]\n\n"
	for _, tc := range []struct {
		name      string
		tokens    int
		estimated bool
		source    string
		outcome   healthkit.Outcome
	}{
		{"upstream final count", 10116, false, "upstream", healthkit.Success},
		{"genuine zero output", 0, false, "upstream", healthkit.Failure},
		{"estimated usage excluded by policy", 10116, true, "estimated", healthkit.Unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			cfg := DefaultConfig()
			cfg.Quality.MinOutputTokens = 500
			c.Set(requestKey, &Request{Config: cfg})
			o := StartObservation(c, true)
			o.readUpstream([]byte(stream))
			_, err := c.Writer.WriteString(stream)
			require.NoError(t, err)
			usage := &dto.Usage{BillingUsage: dto.NewGeminiChatBillingUsage(&dto.GeminiUsageMetadata{
				PromptTokenCount: 111009, CandidatesTokenCount: tc.tokens,
			})}
			usage.BillingUsage.Estimated = tc.estimated
			require.Nil(t, CheckResponse(c, usage))
			e := o.Evidence(true)
			require.NotNil(t, e.OutputTokens)
			require.NotNil(t, e.InputTokens)
			assert.EqualValues(t, tc.tokens, *e.OutputTokens)
			assert.EqualValues(t, 111009, *e.InputTokens)
			assert.Equal(t, tc.source, e.UsageSource)
			assert.Equal(t, tc.outcome, o.assessment.Outcome)
		})
	}
}

func TestShortReplyDeliveryRequiresValidBufferedReplyAndOnlyLengthFailure(t *testing.T) {
	const text = `{"choices":[{"message":{"content":"十五"}}],"usage":{"completion_tokens":2}}`
	const empty = `{"choices":[{"message":{"content":" "}}],"usage":{"completion_tokens":2}}`
	const tools = `{"choices":[{"message":{"tool_calls":[{"function":{"name":"lookup","arguments":"{}"}}]}}],"usage":{"completion_tokens":2}}`
	const partialTool = `{"choices":[{"message":{"tool_calls":[{"function":{"name":"lookup","arguments":"{"}}]}}],"usage":{"completion_tokens":2}}`
	const invalid = `{"error":{"message":"upstream failure"},"choices":[{"message":{"content":"十五"}}],"usage":{"completion_tokens":2}}`
	const converted = `{"content":[{"type":"text","text":"十五"}],"usage":{"output_tokens":2}}`
	for _, tc := range []struct {
		name, upstream, outgoing string
		requireText              bool
		pass                     bool
	}{
		{"chat", text, text, true, true},
		{"converted-client-format", text, converted, false, true},
		{"conversion-removed-text", text, empty, false, false},
		{"tool-only", tools, tools, false, true},
		{"tool-but-text-required", tools, tools, true, false},
		{"incoming-tool-but-text-required", tools, text, true, false},
		{"outgoing-tool-but-text-required", text, tools, true, false},
		{"invalid-upstream-tool", partialTool, tools, false, false},
		{"invalid-outgoing-tool", tools, partialTool, false, false},
		{"empty-and-below-minimum", empty, empty, false, false},
		{"upstream-error-and-short", invalid, text, false, false},
		{"no-outgoing-body", text, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			cfg := DefaultConfig()
			cfg.Quality.MinOutputTokens = 8
			cfg.Quality.RequireText = tc.requireText
			c.Set(requestKey, &Request{Config: cfg})
			o := StartObservation(c, false)
			o.readUpstream([]byte(tc.upstream))
			_, err := o.WriteString(tc.outgoing)
			require.NoError(t, err)
			err = CheckQuality(c)
			require.Equal(t, healthkit.Failure, o.assessment.Outcome)
			require.False(t, o.ResponseWriter.Written())
			if !tc.pass {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "output_tokens_below_minimum", o.assessment.Primary)
			require.NoError(t, o.Commit())
			require.Equal(t, tc.outgoing, rec.Body.String())
		})
	}
}

func TestNativeNonStreamingFlushKeepsQualityRetryBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Writer.Header().Set("X-Initial", "retained")
	c.Set(requestKey, &Request{Config: DefaultConfig()})
	o := StartObservation(c, false)
	body := `{"choices":[{"message":{"content":" "}}],"usage":{"completion_tokens":0}}`
	o.readUpstream([]byte(body))
	c.Writer.Header().Set("Content-Length", "999")
	c.Writer.Header().Set("X-Upstream", "temporary")
	c.Writer.WriteHeader(http.StatusOK)
	_, err := c.Writer.WriteString(body)
	require.NoError(t, err)
	c.Writer.Flush()
	assert.False(t, o.ResponseWriter.Written())
	require.ErrorContains(t, CheckQuality(c), "empty_response")
	assert.Empty(t, w.Body.String())
	assert.Same(t, o.ResponseWriter, o.Unwrap())
	o.Restore(c)
	assert.Empty(t, c.Writer.Header().Get("Content-Length"))
	assert.Empty(t, c.Writer.Header().Get("X-Upstream"))
	assert.Equal(t, "retained", c.Writer.Header().Get("X-Initial"))
}

func TestIncompleteObservationDoesNotBecomeEmptyFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"oversized valid JSON", `{"choices":[{"message":{"content":"` + strings.Repeat("x", observationLimit) + `"}}]}`},
		{"unrecognized JSON", `{"custom_response":"valid for an unsupported adapter"}`},
		{"non JSON", `plain text from an unsupported wire format`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set(requestKey, &Request{Config: DefaultConfig()})
			o := StartObservation(c, false)
			o.readUpstream([]byte(tc.body))
			_, err := o.WriteString(tc.body)
			require.NoError(t, err)
			require.NoError(t, CheckQuality(c))
			evidence := o.Evidence(true)
			assert.True(t, evidence.ObservationIncomplete)
			assert.Equal(t, healthkit.Unknown, healthkit.Assess(qualityRule(DefaultConfig().Quality), evidence).Outcome)
		})
	}
}

func TestToolEvidenceRequiresCompleteArguments(t *testing.T) {
	for _, tc := range []struct {
		name   string
		frames []string
		want   healthkit.Outcome
	}{
		{"chat complete", []string{
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"weather","arguments":"{\"city\":"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]},"finish_reason":"tool_calls"}]}`,
			`[DONE]`,
		}, healthkit.Success},
		{"chat partial length", []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"weather","arguments":"{\"city\":"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"length"}]}`,
			`[DONE]`,
		}, healthkit.Unknown},
		{"claude complete", []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"weather","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"Paris\"}"}}`,
			`{"type":"content_block_stop","index":0}`, `{"type":"message_stop"}`,
		}, healthkit.Success},
		{"claude partial", []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"weather","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":"}}`,
			`{"type":"content_block_stop","index":0}`, `{"type":"message_stop"}`,
		}, healthkit.Unknown},
		{"responses complete", []string{
			`{"type":"response.output_item.added","item":{"id":"fc1","type":"function_call","name":"weather","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc1","delta":"{\"city\":\"Paris\"}"}`,
			`{"type":"response.function_call_arguments.done","item_id":"fc1","arguments":"{\"city\":\"Paris\"}"}`,
			`{"type":"response.completed"}`,
		}, healthkit.Success},
		{"responses added is not complete", []string{
			`{"type":"response.output_item.added","item":{"id":"fc1","type":"function_call","name":"weather","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc1","delta":"{\"city\":"}`,
			`{"type":"response.completed"}`,
		}, healthkit.Unknown},
		{"gemini complete", []string{`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"weather","args":{"city":"Paris"}}}]},"finishReason":"STOP"}]}`}, healthkit.Success},
		{"gemini partial", []string{`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"weather","args":{},"willContinue":true}}]},"finishReason":"STOP"}]}`}, healthkit.Unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &Observer{started: time.Now(), stream: true}
			for _, frame := range tc.frames {
				o.readUpstream([]byte("data: " + frame + "\n\n"))
			}
			evidence := o.Evidence(true)
			assert.Equal(t, tc.want, healthkit.Assess(qualityRule(DefaultConfig().Quality), evidence).Outcome)
			assert.Equal(t, tc.want == healthkit.Success, evidence.ProtocolValid)
		})
	}
}

func TestUpstreamSSEContentTypeForcesImmediateStreaming(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	o := StartObservation(c, false)
	resp := &http.Response{Header: http.Header{"Content-Type": []string{"text/event-stream; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader("data: [DONE]\n\n"))}
	ObserveUpstream(c, resp)
	assert.True(t, o.stream)
	_, err := o.WriteString(": ping\n\n")
	require.NoError(t, err)
	o.Flush()
	assert.True(t, o.ResponseWriter.Written())
}
