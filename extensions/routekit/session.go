package routekit

import (
	"context"
	"sync"
	"time"
)

type lineState struct {
	mix          *mixSelection
	line         Line
	pool         Pool
	visited      map[int]bool
	selected     bool
	start        int
	channel      *Channel
	models       []Model
	modelIndex   int
	visitedRanks map[int]bool
}

// Session is one user request. It permits at most one outstanding dispatch.
// Its configuration snapshot is immutable; live eligibility is rechecked for
// every attempt. Only a selection redirected before dispatch may be released.
type Session struct {
	mu              sync.Mutex
	router          *Router
	snapshot        *snapshot
	metadata        Metadata
	eligible        Eligibility
	deprioritized   Eligibility
	lineIDs         []string
	lineIndex       int
	current         *lineState
	counts          Counts
	failedModels    map[string]bool
	skippedChannels map[int]bool
	last            Target
	inFlight        bool
	written         bool
	done            error
}

func (s *Session) Metadata() Metadata { return s.metadata }
func (s *Session) Snapshot() Config   { return cloneConfig(s.snapshot.config) }
func (s *Session) LastTarget() Target { s.mu.Lock(); defer s.mu.Unlock(); return s.last }

func (s *Session) Counts() Counts {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := Counts{Total: s.counts.Total, Failures: s.counts.Failures, Candidates: map[string]int{}, Channels: map[int]int{}, Lines: map[string]int{}}
	for k, v := range s.counts.Candidates {
		c.Candidates[k] = v
	}
	for k, v := range s.counts.Channels {
		c.Channels[k] = v
	}
	for k, v := range s.counts.Lines {
		c.Lines[k] = v
	}
	return c
}

// SetEligibility replaces the callback for future permits. The callback must not
// call a method on this Session; it runs while the Session lock is held.
func (s *Session) SetEligibility(fn Eligibility) { s.mu.Lock(); defer s.mu.Unlock(); s.eligible = fn }

// SetDeprioritized moves affected channels behind healthy channels of the same
// priority, without disabling them. For channel checks Model is empty; model
// checks use the actual name and order affected models after healthy siblings.
func (s *Session) SetDeprioritized(fn Eligibility) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deprioritized = fn
}

// MarkResponseWritten irreversibly prevents further dispatches, including when
// a streaming transport has sent headers or bytes but has not returned yet.
func (s *Session) MarkResponseWritten() { s.mu.Lock(); defer s.mu.Unlock(); s.written = true }

// Next reserves one real upstream request. A caller must use the earlier of its
// own context deadline and Metadata().Deadline for the transport, and must Record
// the outcome before calling Next again. Cancellation never authorizes fallback.
func (s *Session) Next(ctx context.Context) (Target, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		s.done = err
		return Target{}, err
	}
	if s.written {
		return Target{}, ErrResponseWritten
	}
	if s.done != nil {
		return Target{}, s.done
	}
	if s.inFlight {
		return Target{}, ErrInFlight
	}
	if !time.Now().Before(s.metadata.Deadline) {
		s.done = context.DeadlineExceeded
		return Target{}, s.done
	}
	if s.counts.Total >= s.metadata.Budget.Total {
		s.done = ErrTotalBudget
		return Target{}, s.done
	}
	for s.lineIndex < len(s.lineIDs) {
		if s.current == nil {
			l := s.snapshot.lines[s.lineIDs[s.lineIndex]]
			p, ok := poolFor(l, s.metadata.Alias)
			if !l.Enabled || !ok {
				s.lineIndex++
				continue
			}
			s.current = &lineState{line: l, pool: p, visited: map[int]bool{}}
		}
		ls := s.current
		limit := ls.line.Budget.Line
		if limit == 0 {
			limit = s.metadata.Budget.Line
		}
		if s.counts.Lines[ls.line.ID] >= limit {
			s.advanceLine()
			continue
		}
		if ls.channel == nil {
			selected, err := s.selectChannel(ctx, ls)
			if err != nil {
				s.done = err
				return Target{}, err
			}
			if !selected {
				s.advanceLine()
				continue
			}
		}
		ch := ls.channel
		if s.counts.Channels[ch.ID] >= s.metadata.Budget.Channel {
			ls.channel = nil
			continue
		}
		for ls.modelIndex < len(ls.models) {
			m := ls.models[ls.modelIndex]
			t := s.target(ls, *ch, m)
			if s.modelExhausted(ch.ID, m.Name) || (s.eligible != nil && !s.eligible(t)) {
				ls.modelIndex++
				continue
			}
			// The callback can take time; do not grant a stale permit after cancel.
			if err := ctx.Err(); err != nil {
				s.done = err
				return Target{}, err
			}
			if !time.Now().Before(s.metadata.Deadline) {
				s.done = context.DeadlineExceeded
				return Target{}, s.done
			}
			s.counts.Total++
			s.counts.Candidates[CandidateKey(ch.ID, m.Name)]++
			s.counts.Channels[ch.ID]++
			s.counts.Lines[ls.line.ID]++
			t.Attempt = s.counts.Total
			t.CandidateAttempt = s.counts.Candidates[CandidateKey(ch.ID, m.Name)]
			t.ChannelAttempt = s.counts.Channels[ch.ID]
			t.LineAttempt = s.counts.Lines[ls.line.ID]
			t.FirstAssignment = s.counts.Total == 1
			s.last = t
			s.inFlight = true
			return t, nil
		}
		ls.channel = nil
	}
	s.done = ErrExhausted
	return Target{}, s.done
}

func (s *Session) advanceLine() { s.current = nil; s.lineIndex++ }

func (s *Session) target(ls *lineState, ch Channel, m Model) Target {
	group := ""
	if ls.mix != nil {
		group = ls.mix.group.ID
	}
	return Target{MixGroup: group, MaxInflight: m.MaxInflight, LineID: ls.line.ID, LineVersion: ls.line.Version, Alias: s.metadata.Alias, ChannelID: ch.ID, Model: m.Name, Priority: ch.Priority, Mode: ls.pool.Mode}
}

func (s *Session) modelExhausted(channelID int, model string) bool {
	return s.failedModels[model] || s.counts.Candidates[CandidateKey(channelID, model)] >= s.metadata.Budget.Candidate
}

func (s *Session) availableModels(ls *lineState, ch Channel) []Model {
	if !ch.Enabled || s.counts.Channels[ch.ID] >= s.metadata.Budget.Channel || (ls.pool.Mode == Weighted && ch.Weight == 0) {
		return nil
	}
	models := []Model{}
	for _, m := range ch.Models {
		if !m.Enabled || s.modelExhausted(ch.ID, m.Name) {
			continue
		}
		if s.eligible == nil || s.eligible(s.target(ls, ch, m)) {
			models = append(models, m)
		}
	}
	return models
}

func (s *Session) selectChannel(ctx context.Context, ls *lineState) (bool, error) {
	if ls.pool.mixed() {
		return s.nextMixed(ctx, ls)
	}
	if ls.pool.Mode == ModelPriority {
		return s.selectRankedModel(ls), nil
	}
	candidates := []Channel{}
	models := map[int][]Model{}
	for _, ch := range ls.pool.Channels {
		if ls.visited[ch.ID] || s.skippedChannels[ch.ID] {
			continue
		}
		ms := s.availableModels(ls, ch)
		if len(ms) == 0 {
			continue
		}
		if len(candidates) == 0 || ch.Priority > candidates[0].Priority {
			candidates = nil
		}
		if len(candidates) == 0 || ch.Priority == candidates[0].Priority {
			candidates = append(candidates, ch)
			models[ch.ID] = ms
		}
	}
	if len(candidates) == 0 {
		return false, nil
	}
	if s.deprioritized != nil {
		healthy := []Channel{}
		for _, ch := range candidates {
			if !s.deprioritized(s.target(ls, ch, Model{})) {
				healthy = append(healthy, ch)
			}
		}
		if len(healthy) > 0 {
			candidates = healthy
		}
	}
	var chosen Channel
	if !ls.selected {
		var err error
		chosen, err = s.router.pickChannel(ctx, ls.line, ls.pool, candidates)
		if err != nil {
			return false, err
		}
		ls.selected = true
		for i, ch := range ls.pool.Channels {
			if ch.ID == chosen.ID {
				ls.start = (i + 1) % len(ls.pool.Channels)
				break
			}
		}
	} else {
		allowed := map[int]Channel{}
		for _, ch := range candidates {
			allowed[ch.ID] = ch
		}
		for offset := 0; offset < len(ls.pool.Channels); offset++ {
			idx := (ls.start + offset) % len(ls.pool.Channels)
			if ch, ok := allowed[ls.pool.Channels[idx].ID]; ok {
				chosen = ch
				ls.start = (idx + 1) % len(ls.pool.Channels)
				break
			}
		}
	}
	ls.visited[chosen.ID] = true
	ls.channel = &chosen
	var err error
	ls.models, err = s.router.modelOrder(ctx, ls.line, ls.pool, chosen, models[chosen.ID])
	if err != nil {
		return false, err
	}
	if s.deprioritized != nil {
		healthy, penalized := []Model{}, []Model{}
		for _, m := range ls.models {
			if s.deprioritized(s.target(ls, chosen, m)) {
				penalized = append(penalized, m)
			} else {
				healthy = append(healthy, m)
			}
		}
		ls.models = append(healthy, penalized...)
	}
	ls.modelIndex = 0
	return true, nil
}

// A channel can occur at several non-adjacent ranks. Exhausting a candidate
// only skips that rank; a channel-level failure skips its other ranks as well.
func (s *Session) selectRankedModel(ls *lineState) bool {
	order := s.snapshot.modelOrders[[2]string{ls.line.ID, ls.pool.Alias}]
	chosen := -1
	for rank, candidate := range order {
		ch, m := candidate.channel, candidate.model
		if ls.visitedRanks[rank] || ls.visited[ch.ID] || s.skippedChannels[ch.ID] ||
			s.counts.Channels[ch.ID] >= s.metadata.Budget.Channel || s.modelExhausted(ch.ID, m.Name) {
			continue
		}
		if s.eligible != nil && !s.eligible(s.target(ls, *ch, m)) {
			continue
		}
		if chosen < 0 {
			chosen = rank
		}
		if s.deprioritized == nil || (!s.deprioritized(s.target(ls, *ch, Model{})) && !s.deprioritized(s.target(ls, *ch, m))) {
			chosen = rank
			break
		}
	}
	if chosen < 0 {
		return false
	}
	if ls.visitedRanks == nil {
		ls.visitedRanks = make(map[int]bool)
	}
	ls.visitedRanks[chosen] = true
	ls.channel = order[chosen].channel
	ls.models = []Model{order[chosen].model}
	ls.modelIndex = 0
	return true
}

// RedirectBeforeDispatch releases a selection that was still waiting for local
// admission. No upstream attempt took place. Exclude this channel throughout
// the request, even if a fallback line includes it.
func (s *Session) RedirectBeforeDispatch(target Target) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.written {
		return ErrResponseWritten
	}
	if !s.inFlight || s.last != target {
		return ErrStaleAttempt
	}
	if s.skippedChannels == nil {
		s.skippedChannels = make(map[int]bool)
	}
	s.skippedChannels[target.ChannelID] = true
	s.counts.Total--
	s.counts.Candidates[CandidateKey(target.ChannelID, target.Model)]--
	s.counts.Channels[target.ChannelID]--
	s.counts.Lines[target.LineID]--
	s.current.channel = nil
	s.inFlight = false
	return nil
}

// Record closes the outstanding dispatch. Retryable is an explicit decision by
// the adapter, which must classify cancellation, permissions, quota, and protocol
// errors before requesting another permit. Success never triggers another call.
func (s *Session) Record(result Result) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.inFlight || (result.Attempt != 0 && result.Attempt != s.last.Attempt) {
		return ErrStaleAttempt
	}
	s.inFlight = false
	if !result.Success {
		s.counts.Failures++
	}
	if result.ResponseWritten {
		s.written = true
	}
	if s.written {
		s.done = ErrResponseWritten
		return nil
	}
	if result.Success || !result.Retryable {
		s.done = ErrFinished
		return nil
	}
	if s.failedModels != nil {
		s.failedModels[s.last.Model] = true
	}
	if ls := s.current; ls.mix != nil {
		ls.mix.failedInBranch = true
		if result.NextChannel {
			ls.visited[s.last.ChannelID] = true
		}
		if ls.pool.orderedMix() || ls.mix.active.Backup != nil || result.NextModel || result.NextChannel || s.modelExhausted(s.last.ChannelID, s.last.Model) {
			ls.channel = nil
		}
		return nil
	}
	if result.NextChannel {
		s.current.visited[s.last.ChannelID] = true
		s.current.channel = nil
	} else if result.NextModel {
		s.current.modelIndex++
	}
	return nil
}
