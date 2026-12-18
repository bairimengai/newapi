package linemanager

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

const requestKey = "line_manager_request"
const TargetModelKey = service.LineTargetModelKey

type Request struct {
	Manager          *Manager
	Session          *routekit.Session
	Config           Config
	Revision         int64
	Alias            string
	Group            string
	Target           routekit.Target
	Pending          bool
	Started          time.Time
	Attempts         []Attempt
	Epochs           map[string]uint64
	Cancel           context.CancelFunc
	finished         bool
	Termination      string
	Channels         map[int]*model.Channel
	context          context.Context
	execution        *attemptExecution
	releaseAdmission func()
	modelLimits      map[admissionModel]int
	retryDelay       time.Duration
	pendingAttempt   *Attempt
	streamDelivered  bool
}

func RequestOf(c *gin.Context) *Request {
	value, ok := c.Get(requestKey)
	if !ok {
		return nil
	}
	request, _ := value.(*Request)
	return request
}
func SupportedPath(path string) bool {
	return ProtocolForPath(path).Kind != ""
}

// Begin is called AFTER native token/model and group checks, and only for the
// four text protocols. Explicitly pinned requests retain native routing.
func Begin(c *gin.Context, alias string, groups []string) (selected *model.Channel, failure error) {
	if Default == nil || ProtocolForRequest(c).Kind == "" {
		return nil, nil
	}
	m := Default
	if err := m.refreshClusterConfig(c.Request.Context()); err != nil {
		snapshot := m.Snapshot()
		line, _ := resolveAlias(snapshot.Config.Routing, alias, strconv.Itoa(common.GetContextKeyInt(c, constant.ContextKeyTokenId)), common.GetContextKeyString(c, constant.ContextKeyUsingGroup))
		if line != "" || len(snapshot.Config.ModelOrder[alias]) > 0 {
			return nil, ErrCoordination
		}
	}
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	autoGroup := group == "auto"
	tokenID := strconv.Itoa(common.GetContextKeyInt(c, constant.ContextKeyTokenId))
	m.mu.RLock()
	limits := m.modelLimits
	line, source := resolveAlias(m.snapshot.Config.Routing, alias, tokenID, group)
	if line == "" {
		if order := m.snapshot.Config.ModelOrder[alias]; len(order) > 0 {
			c.Set(service.ModelChannelOrderKey, order)
		}
		m.mu.RUnlock()
		return nil, nil
	}
	snapshot := Snapshot{Revision: m.snapshot.Revision, Config: cloneConfig(m.snapshot.Config)}
	session, err := m.router.BeginAlias(routekit.Request{TokenID: tokenID, Group: group, Alias: alias, Authorized: true}, line, source)
	m.mu.RUnlock()
	registered := false
	started := time.Now()
	defer func() {
		if failure == nil || registered || errors.Is(failure, routekit.ErrUnmanaged) {
			return
		}
		id := c.GetString(common.RequestIdKey)
		if id == "" {
			id = common.NewRequestId()
			c.Set(common.RequestIdKey, id)
		}
		trace := Trace{ID: id, CreatedAt: started.Unix(), UserID: common.GetContextKeyInt(c, constant.ContextKeyUserId), TokenID: common.GetContextKeyInt(c, constant.ContextKeyTokenId), Alias: alias, LineID: line, GroupName: group, BindingSource: source, Revision: snapshot.Revision, Status: "failed", Quality: "unknown", UsageSource: "unknown", Error: SanitizeError(failure.Error(), c), CompleteMS: time.Since(started).Milliseconds()}
		if e := m.PersistFinalTrace(trace); e != nil {
			common.SysError("line admission diagnostic unavailable: " + e.Error())
		}
	}()
	if errors.Is(err, routekit.ErrUnmanaged) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	requestCtx, requestCancel := context.WithDeadline(c.Request.Context(), session.Metadata().Deadline)
	bound := false
	defer func() {
		if !bound {
			requestCancel()
		}
	}()
	c.Request = c.Request.WithContext(requestCtx)
	// Fail before reserving quota if durable state is unavailable.
	sqlDB, err := m.db.DB()
	if err != nil {
		return nil, err
	}
	pingCtx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	err = sqlDB.PingContext(pingCtx)
	cancel()
	if err != nil {
		return nil, errors.New("line state database unavailable")
	}
	r := &Request{Manager: m, modelLimits: limits, Session: session, Config: snapshot.Config, Revision: snapshot.Revision, Alias: alias, Group: group, Started: session.Metadata().StartedAt, Epochs: map[string]uint64{}, Cancel: requestCancel, context: requestCtx}
	if c.GetString(common.RequestIdKey) == "" {
		c.Set(common.RequestIdKey, common.NewRequestId())
	}
	if err := m.ReserveTraceSpool(c.GetString(common.RequestIdKey)); err != nil {
		return nil, err
	}
	if err := m.StartTraceContext(requestCtx, r.traceBase(c)); err != nil {
		m.ReleaseTraceSpool(c.GetString(common.RequestIdKey))
		return nil, errors.New("line request registration unavailable")
	}
	registered = true
	defer func() {
		if !bound {
			if r.Termination == "" {
				r.Termination = "unable to select a configured channel"
			}
			r.Finish(c)
		}
	}()
	r.Channels = map[int]*model.Channel{}
	lines := make(map[string]routekit.Line, len(snapshot.Config.Routing.Lines))
	for _, line := range snapshot.Config.Routing.Lines {
		lines[line.ID] = line
	}
	queue := []string{session.Metadata().BoundLine}
	visited := map[string]bool{}
	candidateIDs := map[int]bool{}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if visited[id] {
			continue
		}
		visited[id] = true
		line := lines[id]
		queue = append(queue, line.Fallbacks...)
		for _, pool := range line.Pools {
			if pool.Alias != alias {
				continue
			}
			for _, candidate := range pool.Channels {
				candidateIDs[candidate.ID] = true
			}
		}
	}
	ids := make([]int, 0, len(candidateIDs))
	for id := range candidateIDs {
		ids = append(ids, id)
	}
	// One database snapshot of only reachable candidates avoids stale cache
	// settings and avoids scanning unrelated lines on every request.
	if len(ids) > 0 {
		var channels []*model.Channel
		if err := model.DB.WithContext(requestCtx).Where("id IN ?", ids).Find(&channels).Error; err != nil {
			r.Termination = "channel snapshot unavailable"
			return nil, err
		}
		for _, ch := range channels {
			r.Channels[ch.Id] = ch
		}
	}
	if len(groups) == 0 {
		groups = []string{group}
	}
	session.SetEligibility(func(t routekit.Target) bool {
		ch := &model.Channel{}
		err := model.DB.WithContext(requestCtx).First(ch, "id = ?", t.ChannelID).Error
		frozen := r.Channels[t.ChannelID]
		if err != nil || ch == nil || frozen == nil || ch.Status != common.ChannelStatusEnabled || ch.Key == "" || ch.Key != frozen.Key || !m.EligibleState(t) {
			return false
		}
		if allowed, _ := model.ChannelSatisfiesFilters(ch, t.Model, service.GetChannelConstraints(c).Filters); !allowed {
			return false
		}
		if r.Group != "auto" {
			return groupContains(ch.Group, r.Group)
		}
		for _, candidate := range groups {
			if groupContains(ch.Group, candidate) {
				return true
			}
		}
		return false
	})
	session.SetDeprioritized(m.Deprioritized)
	target, err := session.Next(c.Request.Context())
	if err != nil {
		r.Termination = err.Error()
		if errors.Is(err, routekit.ErrExhausted) {
			entity := HealthEntity{Scope: "route_line", LineID: session.Metadata().BoundLine}
			m.RecordNoBackupWithContext(c.GetString(common.RequestIdKey), entity.Key(), err.Error(), 0, snapshot.Config.entityPolicyVersion(entity))
		}
		return nil, err
	}
	ch, err := r.selectedChannel(target.ChannelID)
	if err != nil {
		r.Termination = SanitizeError(err.Error(), c)
		return nil, err
	}
	if autoGroup && r.Group != "auto" {
		common.SetContextKey(c, constant.ContextKeyAutoGroup, r.Group)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, r.Group)
	}
	if autoGroup && r.Group == "auto" {
		for _, candidate := range groups {
			if groupContains(ch.Group, candidate) {
				r.Group = candidate
				common.SetContextKey(c, constant.ContextKeyAutoGroup, candidate)
				common.SetContextKey(c, constant.ContextKeyUsingGroup, candidate)
				break
			}
		}
	}
	upstream, err := model.ResolveChannelModel(target.Model, ch.GetModelMapping())
	if err != nil {
		return nil, err
	}
	r.Target = target
	r.Pending = true
	c.Set(requestKey, r)
	c.Set(TargetModelKey, upstream)
	bound = true
	return ch, nil
}
func groupContains(groups, group string) bool {
	for candidate := range strings.SplitSeq(groups, ",") {
		if strings.TrimSpace(candidate) == group {
			return true
		}
	}
	return false
}

// MapPassthrough changes only the explicitly configured model member. The
// original storage stays owned by the request and is retained for native billing
// and retries; the caller closes a newly returned storage after its attempt.
func MapPassthrough(c *gin.Context, storage common.BodyStorage) (common.BodyStorage, error) {
	target := c.GetString(TargetModelKey)
	if target == "" || strings.Contains(c.Request.URL.Path, "/models/") {
		return storage, nil
	}
	data, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	mapped, err := sjson.SetBytes(data, "model", target)
	if err != nil {
		return nil, err
	}
	return common.CreateBodyStorage(mapped)
}
func (r *Request) Next(c *gin.Context) (*model.Channel, error) {
	defer r.Manager.recordSelection(time.Now())
	if err := r.nextPermit(c); err != nil {
		return nil, err
	}
	return r.channelForTarget(c)
}

func (r *Request) nextPermit(c *gin.Context) error {
	if !r.Pending {
		target, err := r.Session.Next(c.Request.Context())
		if err != nil {
			if (errors.Is(err, routekit.ErrExhausted) || errors.Is(err, routekit.ErrTotalBudget)) && len(r.Attempts) > 0 {
				last := r.Attempts[len(r.Attempts)-1]
				key, epoch, version := r.incidentContext(last)
				r.Manager.RecordNoBackupWithContext(c.GetString(common.RequestIdKey), key, err.Error(), epoch, version)
			}
			return err
		}
		r.Target = target
	}
	r.Pending = false
	return nil
}

func (r *Request) channelForTarget(c *gin.Context) (*model.Channel, error) {
	ch, err := r.selectedChannel(r.Target.ChannelID)
	if err != nil {
		return nil, err
	}
	if ch.Status != common.ChannelStatusEnabled || !r.Manager.EligibleState(r.Target) {
		return nil, errors.New("selected channel became unavailable")
	}
	epochs := r.Manager.Epochs(r.Target)
	if r.Manager.clustered() {
		for _, key := range r.Manager.targetHealthKeys(r.Target) {
			if _, ok := epochs[key]; !ok {
				return nil, ErrCoordination
			}
		}
	}
	for key, epoch := range epochs {
		if _, exists := r.Epochs[key]; !exists {
			r.Epochs[key] = epoch
		}
	}
	upstream, err := model.ResolveChannelModel(r.Target.Model, ch.GetModelMapping())
	if err != nil {
		return nil, err
	}
	c.Set(TargetModelKey, upstream)
	return ch, nil
}

func (r *Request) selectedChannel(id int) (*model.Channel, error) {
	live := &model.Channel{}
	err := model.DB.WithContext(r.context).First(live, "id = ?", id).Error
	if err != nil {
		return nil, err
	}
	frozen := r.Channels[id]
	if frozen == nil || live.Key != frozen.Key {
		return nil, errors.New("channel credentials changed during the request")
	}
	if r.Group != "auto" && !groupContains(live.Group, r.Group) {
		return nil, errors.New("channel is no longer available to the authorized group")
	}
	selected := *frozen
	// Native credentials and manual availability are always live. Routing and
	// transport settings stay frozen so an edit cannot redirect an in-flight retry.
	selected.Status = live.Status
	selected.Group = live.Group
	selected.ChannelInfo = live.ChannelInfo
	selected.Keys = live.Keys
	return &selected, nil
}

func (r *Request) Record(c *gin.Context, o *Observer, apiErr *types.NewAPIError, stream *relaycommon.StreamStatus) bool {
	attemptCause := context.Cause(c.Request.Context())
	// The attempt context keeps the first cancellation cause even if the
	// parent deadline also expires before Record runs.
	lineDeadline := errors.Is(r.context.Err(), context.DeadlineExceeded)
	attemptTimedOut := r.execution != nil && (r.context.Err() == nil || lineDeadline) &&
		attemptCause != nil && !errors.Is(attemptCause, context.Canceled) && !errors.Is(attemptCause, context.DeadlineExceeded)
	var qualityError *QualityError
	qualityRejected := apiErr != nil && errors.As(apiErr, &qualityError)
	evidence := o.Evidence(apiErr == nil || qualityRejected)
	evidence = r.ProtocolEvidence(c, o, evidence, apiErr)
	// The caller can close its connection between the final flush and settlement.
	// Keep transport completion separate from the existing quality assessment.
	r.streamDelivered = stream != nil && stream.DownstreamTerminal == relaycommon.TerminalFlushed &&
		stream.IsNormalEnd() && !stream.HasErrors() && stream.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted) &&
		apiErr == nil && evidence.Error == "" && r.Termination == ""
	if stream != nil && stream.DownstreamTerminal == relaycommon.TerminalWriteFailed && evidence.Error == "" {
		evidence.Error = "failed to write stream terminator"
		evidence.Attribution = "caller"
	}
	if !r.streamDelivered && errors.Is(r.context.Err(), context.Canceled) {
		evidence.Cancelled = true
	}
	// The line clock starts before registration, routing and admission. Its
	// expiry alone cannot establish that the selected provider failed.
	lineExpired := lineDeadline && o.upstreamStatus < 400 && evidence.Error == "" && !qualityRejected
	if ProtocolForRequest(c).Kind == "text" && o.stream && !evidence.Completed && !evidence.Cancelled && evidence.Error == "" && !evidence.ObservationIncomplete {
		evidence.Error = "upstream stream ended without a completion event"
		evidence.Attribution = "upstream"
	}
	if apiErr != nil && !qualityRejected {
		evidence.Error = "upstream request failed"
		if errors.Is(r.context.Err(), context.Canceled) {
			evidence.Cancelled = true
		}
		if apiErr.StatusCode == 400 && apiErr.GetErrorCode() == types.ErrorCodeInvalidRequest {
			evidence.Attribution = "caller"
		}
	}
	if attemptTimedOut {
		evidence.Cancelled = false
		evidence.Error = attemptCause.Error()
		evidence.Attribution = "upstream"
	} else if lineExpired && evidence.Attribution != "caller" {
		evidence.Error = "request exceeded the line deadline"
		evidence.Attribution = "line_deadline"
	}
	assessment := healthkit.Assess(ProtocolQualityRule(o, qualityRule(r.Config.PolicyFor(r.Target).Quality)), evidence)
	if o.assessment.Outcome != "" && (apiErr == nil || qualityRejected) && evidence.Error == "" && !evidence.Cancelled {
		assessment = o.assessment
	}
	success := apiErr == nil && (assessment.Outcome != healthkit.Failure || (o.deliverShortReply && o.ResponseWriter.Written()))
	entry := Attempt{Number: r.Target.Attempt, ChannelID: r.Target.ChannelID, Model: r.Target.Model, LineID: r.Target.LineID, Success: success, Status: o.Status(), ElapsedMS: time.Since(o.started).Milliseconds(), FirstPacketMS: o.firstPacket, FirstTextMS: o.firstText, InputTokens: o.inputTokens, UsageSource: evidence.UsageSource, ResponseWritten: o.ResponseWriter.Written(), Quality: string(assessment.Outcome), QualityReason: assessment.Primary}
	entry.StartedMS = o.started.Sub(r.Started).Milliseconds()
	entry.Alias = r.Alias
	entry.Evidence = &evidence
	entry.ReturnedModel = boundedIdentifier(SanitizeError(o.returnedModel, c))
	entry.UpstreamRequestID = boundedIdentifier(SanitizeError(o.upstreamRequestID, c))
	entry.UpstreamStatus = o.upstreamStatus
	if ch := r.Channels[r.Target.ChannelID]; ch != nil {
		entry.ChannelName = ch.Name
	}
	entry.SelectionReason = "first_assignment"
	if len(r.Attempts) > 0 {
		previous := r.Attempts[len(r.Attempts)-1]
		switch {
		case previous.LineID != entry.LineID:
			entry.SelectionReason = "fallback_line"
		case previous.ChannelID != entry.ChannelID:
			entry.SelectionReason = "next_channel"
		case previous.Model != entry.Model:
			entry.SelectionReason = "next_model"
		default:
			entry.SelectionReason = "retry_same_model"
		}
	}
	if evidence.Cancelled || evidence.Error != "" {
		entry.Success = false
		entry.Error = evidence.Error
		if evidence.Cancelled {
			entry.Error = "request cancelled"
		}
	}
	if evidence.OutputTokens != nil {
		entry.OutputTokens = *evidence.OutputTokens
	}
	if apiErr != nil {
		entry.Status = apiErr.StatusCode
		entry.Error = SanitizeError(apiErr.Error(), c)
		entry.ErrorCode = string(apiErr.GetErrorCode())
	}
	entry.Phase = "completed"
	ApplyProtocolAttempt(c, o, &entry)
	r.Attempts = append(r.Attempts, entry)
	r.pendingAttempt = nil
	// Each completed attempt survives a crash during a later retry. If progress
	// cannot be committed, stop retrying; Finish still spools the final evidence.
	progressErr := r.Manager.SaveTrace(r.progressTrace(c))
	if progressErr != nil {
		common.SysError("line attempt progress persistence failed: " + progressErr.Error())
	}
	// Retrying is allowed only before any downstream bytes/headers/flush. A
	// caller cancellation and explicit non-retryable errors terminate the session.
	if r.execution != nil {
		r.execution.close()
		r.execution = nil
		c.Request = c.Request.WithContext(r.context)
	}
	r.retryDelay = retryDelay(r.Config.Execution, len(r.Attempts), o.retryAfter)
	retryable := progressErr == nil && apiErr != nil && (!types.IsSkipRetryError(apiErr) || attemptTimedOut) && r.context.Err() == nil && !entry.ResponseWritten && evidence.Attribution != "caller" && r.ProtocolRetryAllowed(c, o, apiErr)
	_ = r.Session.Record(routekit.Result{Attempt: r.Target.Attempt, Success: apiErr == nil, Retryable: retryable, ResponseWritten: entry.ResponseWritten})
	if len(r.Attempts) > 1 {
		previous := r.Attempts[len(r.Attempts)-2]
		if previous.ChannelID != entry.ChannelID || previous.Model != entry.Model || previous.LineID != entry.LineID {
			key, epoch, version := r.incidentContext(previous)
			r.Manager.RecordSwitchWithContext(c.GetString(common.RequestIdKey), previous, entry, key, epoch, version)
		}
	}
	return retryable
}

func (r *Request) Finish(c *gin.Context) {
	if r.finished {
		return
	}
	r.finished = true
	if r.releaseAdmission != nil {
		r.releaseAdmission()
		r.releaseAdmission = nil
	}
	unfinished := r.pendingAttempt != nil
	if unfinished {
		pending := *r.pendingAttempt
		if pending.Phase == "running" {
			pending.Phase = "unknown"
			pending.Error = "attempt ended before its outcome was recorded"
		}
		pending.Quality = "unknown"
		pending.ElapsedMS = max(0, time.Since(r.Started).Milliseconds()-pending.StartedMS)
		r.Attempts = append(r.Attempts, pending)
		r.pendingAttempt = nil
	}
	if r.execution != nil {
		r.execution.close()
		r.execution = nil
		c.Request = c.Request.WithContext(r.context)
	}
	contextError := c.Request.Context().Err()
	if r.Cancel != nil {
		r.Cancel()
	}
	trace := r.traceBase(c)
	trace.AttemptsCount = len(r.Attempts)
	trace.CompleteMS = time.Since(r.Started).Milliseconds()
	trace.Attempts = r.Attempts
	trace.ResponseWritten = c.Writer.Written()
	trace.UsageSource = "unknown"
	for _, attempt := range r.Attempts {
		if !attempt.Success && attempt.Phase != "unknown" && attempt.Phase != "running" && attempt.Phase != "not_dispatched" {
			trace.FailuresCount++
		}
	}
	if trace.ID == "" {
		trace.ID = common.NewRequestId()
	}
	for _, attempt := range r.Attempts {
		if trace.FirstPacketMS == nil && attempt.FirstPacketMS != nil {
			value := attempt.StartedMS + *attempt.FirstPacketMS
			trace.FirstPacketMS = &value
		}
		if trace.FirstTextMS == nil && attempt.FirstTextMS != nil {
			value := attempt.StartedMS + *attempt.FirstTextMS
			trace.FirstTextMS = &value
		}
	}
	if len(r.Attempts) > 0 {
		last := r.Attempts[len(r.Attempts)-1]
		trace.Success = last.Success
		trace.Error = last.Error
		trace.InputTokens = last.InputTokens
		trace.OutputTokens = last.OutputTokens
		trace.UsageSource = last.UsageSource
		trace.Quality = last.Quality
		trace.ActualLineID = last.LineID
	}
	if r.Termination != "" {
		trace.Success = false
		trace.Error = r.Termination
	}
	trace.Status = "failed"
	if trace.Success {
		trace.Status = "success"
	} else if errors.Is(contextError, context.Canceled) && (unfinished || !r.streamDelivered || r.Termination != "") {
		trace.Status = "cancelled"
	} else if unfinished && trace.Attempts[len(trace.Attempts)-1].Phase == "unknown" {
		trace.Status = "unknown"
	} else if len(trace.Attempts) > 0 && trace.Attempts[len(trace.Attempts)-1].ResponseWritten {
		// A final gateway JSON error also writes a response. Only a committed
		// upstream attempt proves that a failed answer was interrupted.
		trace.Status = "interrupted"
	}
	if err := r.Manager.PersistFinalTrace(trace); err != nil {
		common.SysError(fmt.Sprintf("line trace persistence failed request=%s: %v", trace.ID, err))
	}
	observed := make([]Attempt, 0, len(r.Attempts))
	for _, a := range r.Attempts {
		if a.Phase == "completed" || a.Phase == "" {
			observed = append(observed, a)
		}
	}
	r.Manager.ObserveRequest(trace.ID, observed, r.Epochs, r.Config)
}

func (r *Request) traceBase(c *gin.Context) Trace {
	metadata := r.Session.Metadata()
	node := ""
	if r.Manager.clustered() {
		node = r.Manager.cluster.boot
	}
	return Trace{NodeID: node, ID: c.GetString(common.RequestIdKey), CreatedAt: r.Started.Unix(), UserID: common.GetContextKeyInt(c, constant.ContextKeyUserId), TokenID: common.GetContextKeyInt(c, constant.ContextKeyTokenId), Alias: r.Alias, LineID: metadata.BoundLine, Revision: r.Revision, GroupName: r.Group, BindingSource: metadata.BindingSource}
}

func (r *Request) incidentContext(a Attempt) (string, uint64, int64) {
	t := routekit.Target{LineID: a.LineID, Alias: a.Alias, ChannelID: a.ChannelID, Model: a.Model}
	entities := r.Config.HealthEntities(t)
	if len(entities) == 0 {
		return "", 0, r.Revision
	}
	e := entities[len(entities)-1]
	// A scope disabled by the policy cannot be the incident owner. In legacy
	// channel/both mode the channel is the shared fault boundary; layered local
	// policies retain their candidate-specific incident rather than guessing an
	// ancestor that may be rescued by another candidate in this same request.
	for i := len(entities) - 1; i >= 0; i-- {
		candidate := entities[i]
		policy := r.Config.policyForEntity(candidate)
		if !r.Config.observesEntity(candidate) || (candidate.Scope == "channel" && policy.Health.Scope == "model") || (candidate.Scope == "model" && policy.Health.Scope == "channel") {
			continue
		}
		e = candidate
		break
	}
	if !r.Config.Policies.Enabled && r.Config.Health.Scope != "model" {
		e = HealthEntity{Scope: "channel", ChannelID: a.ChannelID}
	}
	key := e.Key()
	return key, r.Epochs[key], r.Config.entityPolicyVersion(e)
}

func SanitizeError(message string, c *gin.Context) string {
	for _, key := range []constant.ContextKey{constant.ContextKeyChannelKey, constant.ContextKeyTokenKey} {
		secret := common.GetContextKeyString(c, key)
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[redacted]")
		}
	}
	// Avoid unbounded upstream error bodies in SQL, logs and mail.
	if len(message) > 2048 {
		message = message[:2048] + " [truncated]"
	}
	return message
}
