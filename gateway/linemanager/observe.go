package linemanager

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"local/newapi/healthkit"
)

const observerKey = "line_manager_observer"
const observationLimit = 4 << 20

// Observer retains at most 4 MiB in memory per non-streaming attempt. The body
// is never persisted. Streaming bytes are forwarded immediately; even a flush
// or heartbeat commits the response and prevents another upstream attempt.
type Observer struct {
	gin.ResponseWriter
	mu                 sync.Mutex
	started            time.Time
	stream             bool
	status             int
	buffer             bytes.Buffer
	upstream           bytes.Buffer
	frame              []byte
	firstPacket        *int64
	firstText          *int64
	textPresent        bool
	toolPresent        bool
	inputTokens        int64
	inputObserved      bool
	returnedModel      string
	upstreamRequestID  string
	upstreamStatus     int
	retryAfter         time.Duration
	execution          *attemptExecution
	outputTokens       *int64
	estimated          bool
	truncated          bool
	completed          bool
	upstreamError      bool
	assessment         healthkit.Assessment
	deliverShortReply  bool
	protocolRecognized bool
	incompleteTool     bool
	tools              map[string]*observedTool
	toolBytes          int
	initialHeaders     http.Header
	protocol           protocolObservation
}

type observedTool struct {
	name         string
	arguments    bytes.Buffer
	completed    bool
	blocked      bool
	initialInput bool
}

func validToolArguments(arguments []byte) bool {
	return gjson.ValidBytes(arguments) && gjson.ParseBytes(arguments).IsObject()
}

// Tool arguments are transient protocol evidence, never persisted. Both the
// aggregate byte budget and member count are bounded independently of frames.
func (o *Observer) recordTool(key, name, arguments string, complete, appendArguments bool) *observedTool {
	if len(key) > 512 || len(name) > 4096 {
		o.truncated = true
		return nil
	}
	if o.tools == nil {
		o.tools = map[string]*observedTool{}
	}
	tool := o.tools[key]
	if tool == nil {
		if len(o.tools) >= 128 {
			o.truncated = true
			return nil
		}
		tool = &observedTool{}
		o.tools[key] = tool
	}
	if name != "" {
		tool.name = name
	}
	if !appendArguments {
		o.toolBytes -= tool.arguments.Len()
		tool.arguments.Reset()
	}
	if o.toolBytes+len(arguments) > observationLimit {
		o.truncated = true
		return tool
	}
	tool.arguments.WriteString(arguments)
	o.toolBytes += len(arguments)
	tool.completed = tool.completed || complete
	return tool
}

func (o *Observer) finalizeTools(prefix string, allowed bool) {
	for key, tool := range o.tools {
		if strings.HasPrefix(key, prefix) {
			tool.completed = true
			tool.blocked = tool.blocked || !allowed
		}
	}
}

func toolArguments(value gjson.Result) string {
	if value.Type == gjson.String {
		return value.String()
	}
	if value.IsObject() {
		return value.Raw
	}
	return ""
}

func StartObservation(c *gin.Context, stream bool) *Observer {
	o := &Observer{ResponseWriter: c.Writer, started: time.Now(), stream: stream, status: http.StatusOK, initialHeaders: c.Writer.Header().Clone()}
	o.protocol.kind = ProtocolForRequest(c).Kind
	if r := RequestOf(c); r != nil {
		o.execution = r.execution
	}
	c.Set(observerKey, o)
	c.Writer = o
	return o
}
func observation(c *gin.Context) *Observer {
	value, ok := c.Get(observerKey)
	if !ok {
		return nil
	}
	o, _ := value.(*Observer)
	return o
}
func (o *Observer) WriteHeader(status int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.status = status
	if o.stream {
		o.ResponseWriter.WriteHeader(status)
	}
}
func (o *Observer) WriteHeaderNow() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stream {
		o.ResponseWriter.WriteHeaderNow()
	}
}
func (o *Observer) Write(data []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.stream && !o.ResponseWriter.Written() && o.buffer.Len()+len(data) <= observationLimit {
		return o.buffer.Write(data)
	}
	if o.buffer.Len() > 0 {
		o.ResponseWriter.WriteHeader(o.status)
		if _, err := o.ResponseWriter.Write(o.buffer.Bytes()); err != nil {
			return 0, err
		}
		o.buffer.Reset()
	}
	if !o.stream {
		o.truncated = true
	}
	if !o.ResponseWriter.Written() {
		o.ResponseWriter.WriteHeader(o.status)
	}
	return o.ResponseWriter.Write(data)
}
func (o *Observer) WriteString(data string) (int, error) { return o.Write([]byte(data)) }
func (o *Observer) Flush() {
	o.mu.Lock()
	defer o.mu.Unlock()
	// Native non-streaming copy helpers finish with Flush. Keep their bounded
	// reply private until CheckResponse accepts it and Commit settles delivery.
	if !o.stream && !o.ResponseWriter.Written() && !o.truncated {
		return
	}
	o.ResponseWriter.WriteHeader(o.status)
	if o.buffer.Len() > 0 {
		_, _ = o.ResponseWriter.Write(o.buffer.Bytes())
		o.buffer.Reset()
	}
	o.ResponseWriter.Flush()
}
func (o *Observer) Commit() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.buffer.Len() == 0 {
		return nil
	}
	o.observeProtocolBody(o.buffer.Bytes())
	o.ResponseWriter.WriteHeader(o.status)
	_, err := o.ResponseWriter.Write(o.buffer.Bytes())
	o.buffer.Reset()
	return err
}
func (o *Observer) Restore(c *gin.Context) {
	o.mu.Lock()
	if !o.ResponseWriter.Written() {
		header := o.ResponseWriter.Header()
		for key := range header {
			delete(header, key)
		}
		for key, values := range o.initialHeaders {
			header[key] = append([]string(nil), values...)
		}
	}
	o.mu.Unlock()
	c.Writer = o.ResponseWriter
	c.Set(observerKey, nil)
}
func (o *Observer) Unwrap() http.ResponseWriter { return o.ResponseWriter }

type observedBody struct {
	io.ReadCloser
	o *Observer
}

func (b *observedBody) Read(data []byte) (int, error) {
	n, err := b.ReadCloser.Read(data)
	if n > 0 {
		b.o.readUpstream(data[:n])
	}
	if err == io.EOF {
		if b.o.execution != nil {
			b.o.execution.upstreamDone()
		}
		b.o.mu.Lock()
		b.o.protocol.ended = true
		if !b.o.stream {
			b.o.inspect(b.o.upstream.Bytes())
			b.o.observeProtocolBody(b.o.upstream.Bytes())
		}
		b.o.mu.Unlock()
	}
	return n, err
}
func (b *observedBody) Close() error {
	if b.o.execution != nil {
		b.o.execution.upstreamDone()
	}
	return b.ReadCloser.Close()
}
func ObserveUpstream(c *gin.Context, response *http.Response) {
	if o := observation(c); o != nil && response != nil && response.Body != nil {
		o.mu.Lock()
		o.upstreamStatus = response.StatusCode
		o.protocol.contentType = strings.ToLower(response.Header.Get("Content-Type"))
		o.retryAfter = parseRetryAfter(response.Header.Get("Retry-After"), time.Now())
		for _, key := range []string{"X-Request-Id", "Request-Id", "X-Amzn-Requestid"} {
			if value := response.Header.Get(key); value != "" {
				o.upstreamRequestID = boundedIdentifier(value)
				break
			}
		}
		o.mu.Unlock()
		if strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream") {
			o.mu.Lock()
			o.stream = true
			o.mu.Unlock()
		}
		if request := RequestOf(c); request != nil && request.execution != nil {
			o.execution = request.execution
			o.execution.receivedHeader(o.stream)
		}
		response.Body = &observedBody{ReadCloser: response.Body, o: o}
	}
}
func (o *Observer) readUpstream(data []byte) {
	if o.execution != nil {
		o.execution.read()
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.protocol.bytes += int64(len(data))
	if o.firstPacket == nil {
		ms := time.Since(o.started).Milliseconds()
		o.firstPacket = &ms
	}
	if !o.stream {
		if o.upstream.Len()+len(data) <= observationLimit {
			o.upstream.Write(data)
		} else {
			o.truncated = true
		}
		return
	}
	if len(o.frame)+len(data) > observationLimit {
		o.truncated = true
		o.frame = nil
		return
	}
	o.frame = append(o.frame, data...)
	for {
		index := bytes.IndexByte(o.frame, '\n')
		if index < 0 {
			break
		}
		line := bytes.TrimSpace(o.frame[:index])
		o.frame = o.frame[index+1:]
		if bytes.HasPrefix(line, []byte("data:")) {
			line = bytes.TrimSpace(line[5:])
		}
		if bytes.Equal(line, []byte("[DONE]")) {
			o.completed = true
			o.protocolRecognized = true
			o.finalizeTools("chat:", true)
			continue
		}
		if gjson.ValidBytes(line) {
			o.inspect(line)
		}
	}
}
func (o *Observer) inspect(data []byte) {
	o.observeProtocolBody(data)
	if !gjson.ValidBytes(data) {
		return
	}
	root := gjson.ParseBytes(data)
	if root.IsArray() {
		for _, item := range root.Array() {
			o.inspect([]byte(item.Raw))
		}
		return
	}
	if root.Get("error").Exists() {
		o.upstreamError = true
	}
	for _, path := range []string{"model", "message.model", "response.model", "modelVersion"} {
		if value := root.Get(path); value.Type == gjson.String {
			o.returnedModel = boundedIdentifier(value.String())
			break
		}
	}
	if root.Get("choices").IsArray() || root.Get("content").IsArray() || root.Get("output").IsArray() || root.Get("candidates").IsArray() {
		o.protocolRecognized = true
	}
	for _, path := range []string{"usage.prompt_tokens", "usage.input_tokens", "message.usage.input_tokens", "response.usage.input_tokens", "usageMetadata.promptTokenCount"} {
		v := root.Get(path)
		if v.Type == gjson.Number && v.Int() >= 0 {
			o.inputTokens = v.Int()
			o.inputObserved = true
		}
	}
	for _, path := range []string{"usage.completion_tokens", "usage.output_tokens", "message.usage.output_tokens", "response.usage.output_tokens", "usageMetadata.candidatesTokenCount"} {
		v := root.Get(path)
		if v.Type == gjson.Number && v.Int() >= 0 {
			n := v.Int()
			o.outputTokens = &n
		}
	}
	textPresent := false
	for choiceIndex, choice := range root.Get("choices").Array() {
		if choice.Get("index").Type == gjson.Number {
			choiceIndex = int(choice.Get("index").Int())
		}
		toolPrefix := fmt.Sprintf("chat:%d:", choiceIndex)
		for _, p := range []string{"message.content", "delta.content", "text"} {
			v := choice.Get(p)
			if v.Type == gjson.String && strings.TrimSpace(v.String()) != "" {
				textPresent = true
			}
			if v.IsArray() {
				for _, item := range v.Array() {
					if strings.TrimSpace(item.Get("text").String()) != "" {
						textPresent = true
					}
				}
			}
		}
		for index, call := range choice.Get("message.tool_calls").Array() {
			o.recordTool(fmt.Sprintf("%s%d", toolPrefix, index), call.Get("function.name").String(), toolArguments(call.Get("function.arguments")), true, false)
		}
		if call := choice.Get("message.function_call"); call.Exists() {
			o.recordTool(toolPrefix+"legacy", call.Get("name").String(), toolArguments(call.Get("arguments")), true, false)
		}
		for index, call := range choice.Get("delta.tool_calls").Array() {
			if call.Get("index").Type == gjson.Number {
				index = int(call.Get("index").Int())
			}
			o.recordTool(fmt.Sprintf("%s%d", toolPrefix, index), call.Get("function.name").String(), call.Get("function.arguments").String(), false, true)
		}
		if call := choice.Get("delta.function_call"); call.Exists() {
			o.recordTool(toolPrefix+"legacy", call.Get("name").String(), call.Get("arguments").String(), false, true)
		}
		if choice.Get("finish_reason").Type == gjson.String {
			o.completed = true
			reason := choice.Get("finish_reason").String()
			o.finalizeTools(toolPrefix, reason != "length" && reason != "content_filter")
		}
	}
	for index, item := range root.Get("content").Array() {
		if item.Get("type").String() == "text" && strings.TrimSpace(item.Get("text").String()) != "" {
			textPresent = true
		}
		if item.Get("type").String() == "tool_use" {
			o.recordTool(fmt.Sprintf("claude-full:%d", index), item.Get("name").String(), toolArguments(item.Get("input")), true, false)
		}
	}
	for index, item := range root.Get("output").Array() {
		if item.Get("type").String() == "function_call" {
			id := item.Get("id").String()
			if id == "" {
				id = fmt.Sprint(index)
			}
			o.recordTool("response:"+id, item.Get("name").String(), toolArguments(item.Get("arguments")), true, false)
		}
		if item.Get("type").String() != "message" {
			continue
		}
		for _, part := range item.Get("content").Array() {
			if strings.TrimSpace(part.Get("text").String()) != "" {
				textPresent = true
			}
		}
	}
	for candidateIndex, candidate := range root.Get("candidates").Array() {
		if candidate.Get("finishReason").String() != "" {
			o.completed = true
		}
		for partIndex, part := range candidate.Get("content.parts").Array() {
			if !part.Get("thought").Bool() && strings.TrimSpace(part.Get("text").String()) != "" {
				textPresent = true
			}
			if call := part.Get("functionCall"); call.Exists() {
				id := call.Get("id").String()
				if id == "" {
					id = fmt.Sprintf("%d:%d", candidateIndex, partIndex)
				}
				partial := call.Get("willContinue").Bool() || len(call.Get("partialArgs").Array()) > 0
				arguments := toolArguments(call.Get("args"))
				if partial {
					arguments = ""
				}
				o.recordTool("gemini:"+id, call.Get("name").String(), arguments, !partial, false)
			}
		}
	}
	typ := root.Get("type").String()
	switch typ {
	case "response.output_text.delta", "response.output_text.done", "response.output_item.added", "response.output_item.done", "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.completed", "response.failed", "message_start", "message_delta", "message_stop", "content_block_start", "content_block_delta", "content_block_stop", "error":
		o.protocolRecognized = true
	}
	if typ == "response.output_text.delta" && strings.TrimSpace(root.Get("delta").String()) != "" {
		textPresent = true
	}
	if typ == "content_block_delta" && root.Get("delta.type").String() == "text_delta" && strings.TrimSpace(root.Get("delta.text").String()) != "" {
		textPresent = true
	}
	if typ == "content_block_start" && root.Get("content_block.type").String() == "tool_use" {
		tool := o.recordTool(fmt.Sprintf("claude:%d", root.Get("index").Int()), root.Get("content_block.name").String(), toolArguments(root.Get("content_block.input")), false, false)
		if tool != nil {
			tool.initialInput = true
		}
	}
	if typ == "content_block_start" && root.Get("content_block.type").String() == "text" && strings.TrimSpace(root.Get("content_block.text").String()) != "" {
		textPresent = true
	}
	if typ == "content_block_delta" && root.Get("delta.type").String() == "input_json_delta" {
		key := fmt.Sprintf("claude:%d", root.Get("index").Int())
		appendArguments := true
		if tool := o.tools[key]; tool != nil && tool.initialInput {
			appendArguments = false
			tool.initialInput = false
		}
		o.recordTool(key, "", root.Get("delta.partial_json").String(), false, appendArguments)
	}
	if typ == "content_block_stop" {
		key := fmt.Sprintf("claude:%d", root.Get("index").Int())
		if tool := o.tools[key]; tool != nil {
			tool.completed = true
		}
	}
	if (typ == "response.output_item.added" || typ == "response.output_item.done") && root.Get("item.type").String() == "function_call" {
		o.recordTool("response:"+root.Get("item.id").String(), root.Get("item.name").String(), toolArguments(root.Get("item.arguments")), typ == "response.output_item.done", false)
	}
	if typ == "response.function_call_arguments.delta" {
		o.recordTool("response:"+root.Get("item_id").String(), "", root.Get("delta").String(), false, true)
	}
	if typ == "response.function_call_arguments.done" {
		o.recordTool("response:"+root.Get("item_id").String(), root.Get("name").String(), toolArguments(root.Get("arguments")), true, false)
	}
	if typ == "response.output_text.done" && strings.TrimSpace(root.Get("text").String()) != "" {
		textPresent = true
	}
	if typ == "response.completed" || typ == "message_stop" {
		o.completed = true
	}
	if typ == "response.completed" {
		if response := root.Get("response"); response.IsObject() {
			o.inspect([]byte(response.Raw))
		}
		o.finalizeTools("response:", true)
	}
	if typ == "response.failed" || typ == "error" {
		o.upstreamError = true
	}
	if textPresent {
		o.textPresent = true
		if o.stream && o.firstText == nil {
			ms := time.Since(o.started).Milliseconds()
			o.firstText = &ms
		}
	}
}
func qualityRule(q QualityConfig) healthkit.QualityRule {
	return healthkit.QualityRule{MaxFirstTextMS: int64(q.MaxFirstTextMS), MinOutputTokens: int64(q.MinOutputTokens), MaxOutputTokens: int64(q.MaxOutputTokens), AllowEstimatedTokens: q.AllowEstimatedTokens, UnknownUsage: q.UnknownUsage, RequireText: q.RequireText, EmptyIsFailure: q.EmptyIsFailure}
}
func (o *Observer) Evidence(completed bool) healthkit.Evidence {
	o.mu.Lock()
	defer o.mu.Unlock()
	validTool, incompleteTool := o.toolPresent, o.incompleteTool
	for _, tool := range o.tools {
		valid := tool.completed && !tool.blocked && tool.name != "" && validToolArguments(tool.arguments.Bytes())
		validTool = validTool || valid
		incompleteTool = incompleteTool || !valid
	}
	fullyObserved := o.protocolRecognized && !o.truncated && !incompleteTool
	e := healthkit.Evidence{Completed: completed && (!o.stream || o.completed), ObservationIncomplete: !fullyObserved, TextPresent: o.textPresent, ProtocolValid: validTool && !incompleteTool, OutputTokens: o.outputTokens, UsageSource: "unknown", Attribution: "upstream"}
	if o.stream {
		e.FirstTextMS = o.firstText
	}
	if o.inputObserved {
		n := o.inputTokens
		e.InputTokens = &n
	}
	if o.outputTokens != nil {
		e.UsageSource = "upstream"
		if o.estimated {
			e.UsageSource = "estimated"
		}
	}
	if o.upstreamError {
		e.Error = "upstream error event"
	}
	return e
}

func CheckResponse(c *gin.Context, usage *dto.Usage) *types.NewAPIError {
	if err := checkQuality(c, usage); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	return nil
}

// CheckQuality runs after protocol decoding and BEFORE the native settlement.
// Only a fully buffered, unwritten response can be rejected for retry. For an
// already written stream native settlement runs and quality still marks health.
func CheckQuality(c *gin.Context) error {
	return checkQuality(c, nil)
}

func checkQuality(c *gin.Context, usage *dto.Usage) error {
	r := RequestOf(c)
	o := observation(c)
	if r == nil || o == nil {
		return nil
	}
	// A successful protocol-level refusal is already a complete answer.
	reason := common.GetContextKeyString(c, constant.ContextKeyAdminRejectReason)
	if reason == "openai_finish_reason=content_filter" || reason == "claude_stop_reason=refusal" || strings.HasPrefix(reason, "gemini_block_reason=") {
		return nil
	}
	o.mu.Lock()
	if !o.stream {
		if o.upstream.Len() > 0 {
			o.inspect(o.upstream.Bytes())
		} else {
			o.inspect(o.buffer.Bytes())
			o.estimated = true
		}
	}
	if usage != nil {
		// Compatible relays may leave the outer usage fields at zero while
		// carrying the provider's final counters inside the billing snapshot.
		final, canonical := usage.BillingUsage.CanonicalUsage()
		if canonical || o.outputTokens == nil {
			if !canonical {
				final = usage
			}
			n := int64(final.CompletionTokens)
			o.outputTokens = &n
			o.inputTokens = int64(final.PromptTokens)
			o.inputObserved = true
			o.estimated = !canonical || usage.BillingUsage.Estimated
		}
	}
	o.mu.Unlock()
	evidence := o.Evidence(true)
	rule := ProtocolQualityRule(o, qualityRule(r.Config.PolicyFor(r.Target).Quality))
	assessment := healthkit.Assess(rule, evidence)
	o.assessment = assessment
	o.deliverShortReply = false
	if assessment.Outcome == healthkit.Failure && !o.ResponseWriter.Written() {
		if o.protocol.kind == "text" && !o.stream && o.status >= 200 && o.status < 300 &&
			len(assessment.Reasons) == 1 && assessment.Primary == "output_tokens_below_minimum" && deliverableReply(evidence, rule.RequireText) {
			// A conversion or reply plugin may have removed text or tool calls.
			// Keep the original assessment for diagnostics and health sampling.
			reply := EvidenceFromBody(o.buffer.Bytes(), nil)
			if deliverableReply(reply, rule.RequireText) {
				o.deliverShortReply = true
				return nil
			}
		}
		return &QualityError{Reason: assessment.Primary}
	}
	return nil
}

func deliverableReply(e healthkit.Evidence, requireText bool) bool {
	return e.Completed && !e.Cancelled && !e.ObservationIncomplete && e.Error == "" &&
		(e.TextPresent || (!requireText && e.ProtocolValid))
}

type QualityError struct{ Reason string }

func (e *QualityError) Error() string { return "line quality check failed: " + e.Reason }

func EvidenceFromBody(body []byte, usage *dto.Usage) healthkit.Evidence {
	o := &Observer{started: time.Now()}
	o.inspect(body)
	if o.outputTokens == nil && usage != nil {
		n := int64(usage.CompletionTokens)
		o.outputTokens = &n
		o.inputTokens = int64(usage.PromptTokens)
		o.inputObserved = true
		o.estimated = true
	}
	return o.Evidence(true)
}

func boundedIdentifier(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, value)
	for len(value) > 200 {
		_, size := utf8.DecodeLastRuneInString(value)
		value = value[:len(value)-size]
	}
	return value
}
