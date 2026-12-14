package linemanager

import (
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"local/newapi/healthkit"
)

// ProtocolCapability describes execution boundaries, not upstream availability.
// A submitted task and a connected session stay on their original channel.
type ProtocolCapability struct {
	Kind           string `json:"kind"`
	RetryBoundary  string `json:"retry_boundary"`
	Completion     string `json:"completion"`
	FirstText      bool   `json:"first_text"`
	TokenThreshold bool   `json:"token_threshold"`
}

func ProtocolCapabilities() []ProtocolCapability {
	return []ProtocolCapability{
		{Kind: "text", RetryBoundary: "before_downstream_response", Completion: "response_completed", FirstText: true, TokenThreshold: true},
		{Kind: "image", RetryBoundary: "explicit_upstream_rejection_only", Completion: "image_payload_completed"},
		{Kind: "audio", RetryBoundary: "explicit_upstream_rejection_only", Completion: "audio_or_transcription_completed"},
		{Kind: "task", RetryBoundary: "before_acceptance_explicit_rejection_only", Completion: "submission_accepted; final_result_uses_native_task_query"},
		{Kind: "realtime", RetryBoundary: "rejected_handshake_before_upstream_session", Completion: "session_closed", FirstText: false},
	}
}

func ProtocolForPath(path string) ProtocolCapability {
	kind := ""
	switch {
	case path == "/v1/chat/completions", path == "/pg/chat/completions", path == "/v1/responses", path == "/v1/messages", strings.HasSuffix(path, ":generateContent"), strings.HasSuffix(path, ":streamGenerateContent"):
		kind = "text"
	case path == "/v1/images/generations", path == "/v1/images/edits":
		kind = "image"
	case path == "/v1/audio/speech", path == "/v1/audio/transcriptions", path == "/v1/audio/translations":
		kind = "audio"
	case path == "/v1/videos", path == "/v1/video/generations":
		kind = "task"
	case path == "/v1/realtime":
		kind = "realtime"
	}
	for _, capability := range ProtocolCapabilities() {
		if capability.Kind == kind {
			return capability
		}
	}
	return ProtocolCapability{}
}

const taskProtocolKey = "line_manager_task_submit"

// MarkTaskProtocol is called only after native plugin routing selected a submit
// operation. Read, poll, remix and continuation operations retain task affinity.
func MarkTaskProtocol(c *gin.Context) { c.Set(taskProtocolKey, true) }

func ProtocolForRequest(c *gin.Context) ProtocolCapability {
	if c.GetBool(taskProtocolKey) {
		return ProtocolCapabilities()[3]
	}
	if c.Request == nil {
		return ProtocolCapability{}
	}
	capability := ProtocolForPath(c.Request.URL.Path)
	if capability.Kind != "realtime" && c.Request.Method != http.MethodPost {
		return ProtocolCapability{}
	}
	return capability
}

type protocolObservation struct {
	kind               string
	contentType        string
	bytes              int64
	ended              bool
	payload            bool
	accepted           bool
	taskID             string
	upstreamTaskID     string
	sessionEstablished bool
	sessionFailure     string
	sessionFinalized   bool
}

// observeProtocolBody runs under Observer.mu, on bounded transient bytes only.
// It does not derive billable quantities or replace native usage settlement.
func (o *Observer) observeProtocolBody(data []byte) {
	if o.protocol.kind == "text" || o.protocol.kind == "" {
		return
	}
	if o.protocol.kind == "audio" && strings.HasPrefix(o.protocol.contentType, "text/") && strings.TrimSpace(string(data)) != "" {
		o.protocol.payload = true
	}
	if !gjson.ValidBytes(data) {
		return
	}
	root := gjson.ParseBytes(data)
	if root.Get("error").Exists() || root.Get("type").String() == "error" {
		o.upstreamError = true
		return
	}
	if o.protocol.kind == "image" {
		payload := root.Get("data")
		items := payload.Array()
		if payload.IsObject() {
			items = []gjson.Result{payload}
		}
		for _, item := range items {
			if strings.TrimSpace(item.Get("url").String()) != "" || strings.TrimSpace(item.Get("b64_json").String()) != "" {
				o.protocol.payload = true
			}
		}
		typeName := root.Get("type").String()
		if typeName == "image_generation.completed" || typeName == "image_edit.completed" {
			o.protocol.payload = o.protocol.payload || root.Get("b64_json").String() != "" || root.Get("url").String() != ""
			o.completed = true
		}
	}
	if o.protocol.kind == "audio" {
		o.protocol.payload = o.protocol.payload || strings.TrimSpace(root.Get("text").String()) != ""
		typeName := root.Get("type").String()
		if strings.Contains(typeName, "audio") && (strings.HasSuffix(typeName, ".delta") || strings.HasSuffix(typeName, ".done")) {
			o.protocol.payload = o.protocol.payload || root.Get("delta").String() != "" || root.Get("audio").String() != ""
		}
		if strings.HasSuffix(typeName, ".done") {
			o.completed = true
		}
	}
}

func ObserveProtocolHandshake(c *gin.Context, status int, established bool) {
	o := observation(c)
	if o == nil {
		return
	}
	o.mu.Lock()
	o.upstreamStatus = status
	o.status = status
	o.protocol.sessionEstablished = established
	if established {
		ms := time.Since(o.started).Milliseconds()
		o.firstPacket = &ms
	}
	o.mu.Unlock()
	if established && o.execution != nil {
		o.execution.receivedHeader(false)
	}
}

// ObserveRealtimeUsage only copies the native session aggregate for diagnosis;
// it cannot cause any debit, refund, or replay of a connected session.
func ObserveRealtimeUsage(c *gin.Context, usage *dto.RealtimeUsage) {
	o := observation(c)
	if o == nil || usage == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if usage.TotalTokens > 0 && usage.InputTokens >= 0 && usage.OutputTokens >= 0 {
		o.inputTokens = int64(usage.InputTokens)
		o.inputObserved = true
		n := int64(usage.OutputTokens)
		o.outputTokens = &n
		// Native Realtime totals can include locally counted turns when the
		// provider omitted usage. Without per-turn provenance the aggregate
		// must not be labelled as entirely upstream-reported.
		o.estimated = true
	}
	o.protocol.ended = true
}

// ObserveRealtimeFailure records only attribution established by the native
// session reader/writer. It does not change native settlement or reconnect.
func ObserveRealtimeFailure(c *gin.Context, source string) {
	if source != "upstream" && source != "caller" && source != "unknown" {
		source = "unknown"
	}
	if o := observation(c); o != nil {
		o.mu.Lock()
		defer o.mu.Unlock()
		if !o.protocol.sessionFinalized && o.protocol.sessionFailure == "" {
			o.protocol.sessionFailure = source
		}
	}
}

// EndRealtimeObservation prevents socket cleanup after a normal session close
// from being misreported as a new upstream failure by another reader goroutine.
func EndRealtimeObservation(c *gin.Context) {
	if o := observation(c); o != nil {
		o.mu.Lock()
		o.protocol.sessionFinalized = true
		o.mu.Unlock()
	}
}

// ObserveImagePayload consumes the count already validated by the native image
// response handler. It never substitutes the requested/reserved image quantity.
func ObserveImagePayload(c *gin.Context, count *int) {
	if o := observation(c); o != nil && count != nil && *count > 0 {
		o.mu.Lock()
		o.protocol.payload = true
		o.protocol.ended = true
		o.mu.Unlock()
	}
}

func ObserveTaskAcceptance(c *gin.Context, taskID, upstreamTaskID string) {
	o := observation(c)
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	// Callers supply IDs from the native submit result, never an arbitrary body.
	o.protocol.accepted = true
	o.protocol.taskID = boundedIdentifier(taskID)
	o.protocol.upstreamTaskID = boundedIdentifier(upstreamTaskID)
	o.protocol.ended = true
}

func (r *Request) ProtocolEvidence(c *gin.Context, o *Observer, evidence healthkit.Evidence, apiErr *types.NewAPIError) healthkit.Evidence {
	if o.protocol.kind == "" || o.protocol.kind == "text" {
		return evidence
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	evidence.FirstTextMS = nil
	o.firstText = nil // Binary payloads, task acceptance and session handshakes are not text.
	valid, complete := false, false
	switch o.protocol.kind {
	case "image":
		o.observeProtocolBody(o.upstream.Bytes())
		o.observeProtocolBody(o.buffer.Bytes())
		valid, complete = o.protocol.payload, o.protocol.ended
	case "audio":
		o.observeProtocolBody(o.upstream.Bytes())
		binary := strings.HasPrefix(o.protocol.contentType, "audio/") || strings.HasPrefix(o.protocol.contentType, "application/octet-stream")
		valid, complete = o.protocol.payload || (binary && o.protocol.bytes > 0), o.protocol.ended
	case "task":
		valid, complete = o.protocol.accepted, o.protocol.accepted
	case "realtime":
		valid, complete = o.protocol.sessionEstablished, o.protocol.ended
		if o.protocol.sessionFailure != "" {
			complete = false
			if o.protocol.sessionFailure == "caller" {
				evidence.Cancelled = true
			} else {
				evidence.Error = "realtime session ended without confirmed completion"
				evidence.Attribution = o.protocol.sessionFailure
			}
		}
	}
	evidence.TextPresent = false
	evidence.ProtocolValid = valid
	evidence.Completed = complete && apiErr == nil
	evidence.ObservationIncomplete = !complete || (!valid && o.truncated)
	// A timeout with no upstream acceptance/rejection is an unknown outcome;
	// an HTTP error status or completed empty payload remains failure evidence.
	if apiErr != nil && o.upstreamStatus == 0 && !o.protocol.sessionEstablished {
		evidence.Attribution = "unknown"
	}
	rule := ProtocolQualityRule(o, qualityRule(r.Config.PolicyFor(r.Target).Quality))
	o.assessment = healthkit.Assess(rule, evidence)
	return evidence
}

func ProtocolQualityRule(o *Observer, rule healthkit.QualityRule) healthkit.QualityRule {
	return ProtocolQualityForKind(o.protocol.kind, rule)
}

func ProtocolQualityForKind(kind string, rule healthkit.QualityRule) healthkit.QualityRule {
	if kind != "" && kind != "text" {
		rule.RequireText = false
		// Tokens measure text length, not image count, audio duration, task
		// acceptance or a multi-turn session. Actual usage remains visible.
		rule.MinOutputTokens, rule.MaxOutputTokens, rule.MaxFirstTextMS = 0, 0, 0
	}
	return rule
}

func (r *Request) ProtocolRetryAllowed(c *gin.Context, o *Observer, apiErr *types.NewAPIError) bool {
	if o.upstreamStatus == http.StatusUnavailableForLegalReasons || service.IsContentRejection(apiErr) {
		return false
	}
	if o.protocol.kind == "" || o.protocol.kind == "text" {
		return true
	}
	if apiErr == nil || o.protocol.accepted || o.protocol.sessionEstablished || o.ResponseWriter.Written() && o.protocol.kind != "realtime" {
		return false
	}
	// A generic 5xx, transport timeout, or connection reset cannot prove the
	// provider did not create a task / spend on generation. Never replay it.
	switch o.upstreamStatus {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests:
		return true
	}
	return false
}

func ApplyProtocolAttempt(c *gin.Context, o *Observer, entry *Attempt) {
	entry.Protocol = o.protocol.kind
	entry.TaskID = o.protocol.taskID
	entry.UpstreamTaskID = o.protocol.upstreamTaskID
	entry.SessionEstablished = o.protocol.sessionEstablished
	if o.protocol.kind == "realtime" {
		// The downstream upgrade precedes upstream dialing in the native relay.
		// No upstream session events have reached it before a successful dial.
		entry.ResponseWritten = o.protocol.sessionEstablished
	}
	switch {
	case o.protocol.accepted && o.protocol.taskID == "":
		entry.ResultState = "accepted_unpersisted"
	case o.protocol.accepted:
		entry.ResultState = "accepted"
	case o.protocol.sessionEstablished:
		entry.ResultState = "session_closed"
	case entry.Success:
		entry.ResultState = "completed"
	case o.protocol.kind != "text" && o.protocol.kind != "" && o.upstreamStatus == 0:
		entry.ResultState = "unknown"
	case o.protocol.kind != "text" && o.protocol.kind != "" && o.upstreamStatus >= 500:
		// The gateway received a definite error, but a remote generation/task
		// may already exist. Keep the failed sample without claiming rejection.
		entry.ResultState = "execution_unknown"
	default:
		entry.ResultState = "rejected"
	}
}
