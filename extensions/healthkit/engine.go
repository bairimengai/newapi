package healthkit

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"sync"
	"time"
)

type Engine struct {
	mu          sync.RWMutex
	defaultRule Rule
	states      map[string]*State
}

func ValidateRule(r Rule) error {
	if r.Version < 1 || r.WindowSeconds < 1 || r.WindowSeconds > 604800 || r.MinSamples < 1 || r.MaxSamples < r.MinSamples || r.MaxSamples > 100000 {
		return fmt.Errorf("invalid health rule version/window/sample limits")
	}
	if r.Comparison != SuccessBelow && r.Comparison != FailureAtLeast {
		return fmt.Errorf("comparison must be success_below or failure_at_least")
	}
	if math.IsNaN(r.Threshold) || math.IsInf(r.Threshold, 0) || r.Threshold < 0 || r.Threshold > 1 {
		return fmt.Errorf("threshold must be in [0,1]")
	}
	if r.Action != "disable" && r.Action != "deprioritize" && r.Action != "observe" {
		return fmt.Errorf("action must be disable or deprioritize")
	}
	if r.CooldownSeconds < 0 || r.RecoveryAttempts < 1 || r.RecoveryAttempts > 10000 || r.RecoverySuccesses < 1 || r.RecoverySuccesses > r.RecoveryAttempts {
		return fmt.Errorf("invalid recovery limits")
	}
	return nil
}
func New(rule Rule) (*Engine, error) {
	if err := ValidateRule(rule); err != nil {
		return nil, err
	}
	return &Engine{defaultRule: rule, states: map[string]*State{}}, nil
}
func clone(s State) State {
	s.Samples = slices.Clone(s.Samples)
	s.Seen = maps.Clone(s.Seen)
	s.ExcludedByOutcome = maps.Clone(s.ExcludedByOutcome)
	s.Recovery = cloneRecovery(s.Recovery)
	return s
}

func cloneRecovery(r RecoveryState) RecoveryState {
	r.Seen = maps.Clone(r.Seen)
	r.Requirements = maps.Clone(r.Requirements)
	r.Targets = maps.Clone(r.Targets)
	for key, target := range r.Targets {
		if target != nil {
			copy := cloneRecovery(*target)
			r.Targets[key] = &copy
		}
	}
	return r
}

// CurrentEpoch is a read-only check. Missing, incomplete and reconfigured
// windows must be initialized durably before their epoch can be used.
func (e *Engine) CurrentEpoch(key string, rule Rule) (uint64, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	s := e.states[key]
	if s == nil || !s.Complete || s.Rule != rule {
		return 0, false
	}
	return s.Epoch, true
}

// Stage isolates only the affected windows until the host commits their
// transaction. The host serializes changes to these keys until publish or
// discard. Unrelated keys are never replaced, even on rollback.
func (e *Engine) Stage(keys []string) (*Engine, func()) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	keys = slices.Clone(keys)
	staged := &Engine{defaultRule: e.defaultRule, states: make(map[string]*State, len(keys))}
	for _, key := range keys {
		if state := e.states[key]; state != nil {
			copy := clone(*state)
			staged.states[key] = &copy
		}
	}
	return staged, sync.OnceFunc(func() {
		staged.mu.Lock()
		defer staged.mu.Unlock()
		e.mu.Lock()
		defer e.mu.Unlock()
		// Transfer ownership only for requested windows, even if a read on
		// the staged engine initialized an unrelated default state.
		for _, key := range keys {
			if state := staged.states[key]; state != nil {
				e.states[key] = state
				delete(staged.states, key)
			}
		}
	})
}

func nowOr(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now()
	}
	return t
}
func validOutcome(o Outcome) bool {
	return o == Success || o == Failure || o == Unknown || o == Cancelled || o == CallerError
}
func (e *Engine) get(key string, now time.Time) *State {
	if s := e.states[key]; s != nil {
		return s
	}
	s := &State{Key: key, Rule: e.defaultRule, Epoch: 1, Phase: Available, Since: now, UpdatedAt: now, Complete: true, Seen: map[string]time.Time{}, ExcludedByOutcome: map[Outcome]int{}}
	e.states[key] = s
	return s
}
func (e *Engine) Snapshot(key string) State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return clone(*e.get(key, time.Now()))
}
func (e *Engine) SnapshotAll() []State {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]State, 0, len(e.states))
	for _, s := range e.states {
		out = append(out, clone(*s))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Restore atomically replaces all states with deep copies after validation. It
// does not silently expire forced states: call Tick and persist resulting events
// before admitting traffic, so expiry remains auditable after a restart.
func (e *Engine) Restore(states []State) error {
	restored := map[string]*State{}
	for _, state := range states {
		if state.Key == "" || state.Epoch == 0 || restored[state.Key] != nil {
			return fmt.Errorf("invalid or duplicate restored entity")
		}
		if err := ValidateRule(state.Rule); err != nil {
			return err
		}
		if state.Phase != Available && state.Phase != Deprioritized && state.Phase != Disabled && state.Phase != Forced {
			return fmt.Errorf("invalid restored phase")
		}
		if state.Recovery.CoverageMode != "" && state.Recovery.CoverageMode != "all" && state.Recovery.CoverageMode != "per_alias" {
			return fmt.Errorf("invalid restored recovery coverage")
		}
		for name, progress := range state.Recovery.Targets {
			if progress == nil {
				return fmt.Errorf("invalid restored recovery target")
			}
			if requirement, ok := state.Recovery.Requirements[name]; ok {
				if requirement.Attempts < 1 || requirement.Attempts > 10000 || requirement.Successes < 1 || requirement.Successes > requirement.Attempts || (state.Recovery.CoverageMode == "per_alias" && requirement.Group == "") {
					return fmt.Errorf("invalid restored recovery requirement")
				}
			} else if state.Recovery.CoverageMode == "per_alias" {
				return fmt.Errorf("missing restored recovery requirement")
			}
		}
		for _, sample := range state.Samples {
			if sample.RequestID == "" || !validOutcome(sample.Outcome) {
				return fmt.Errorf("invalid restored sample")
			}
		}
		copy := clone(state)
		if copy.Seen == nil {
			copy.Seen = map[string]time.Time{}
		}
		if copy.Recovery.Seen == nil {
			copy.Recovery.Seen = map[string]bool{}
		}
		recount(&copy)
		restored[copy.Key] = &copy
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.states = restored
	return nil
}

// Configure starts a new statistics epoch when a rule changes, retaining the
// last confirmed automatic/forced phase. It never revives native manual disables.
func (e *Engine) Configure(key string, rule Rule, now time.Time) error {
	if key == "" {
		return fmt.Errorf("entity key required")
	}
	if err := ValidateRule(rule); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now = nowOr(now)
	s := e.get(key, now)
	if s.Rule != rule {
		s.Rule = rule
		fresh(s, now)
	}
	return nil
}

// SetComplete suppresses automatic ratio AND instant penalties while shared
// state/statistics are known incomplete. Last confirmed availability is retained.
func (e *Engine) SetComplete(key string, complete bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.get(key, time.Now()).Complete = complete
}

func fresh(s *State, now time.Time) {
	s.Epoch++
	s.Samples = nil
	s.Seen = map[string]time.Time{}
	s.Recovery = RecoveryState{}
	s.Successes = 0
	s.Failures = 0
	s.Excluded = 0
	s.ExcludedByOutcome = map[Outcome]int{}
	s.UpdatedAt = now
}
func recount(s *State) {
	s.Successes = 0
	s.Failures = 0
	s.Excluded = 0
	s.ExcludedByOutcome = map[Outcome]int{}
	for _, v := range s.Samples {
		switch v.Outcome {
		case Success:
			s.Successes++
		case Failure:
			s.Failures++
		default:
			s.Excluded++
			s.ExcludedByOutcome[v.Outcome]++
		}
	}
}
func prune(s *State, now time.Time) {
	cutoff := now.Add(-time.Duration(s.Rule.WindowSeconds) * time.Second)
	for id, at := range s.Seen {
		if at.Before(cutoff) {
			delete(s.Seen, id)
		}
	}
	pruneSamples(s, cutoff)
}

func pruneSamples(s *State, cutoff time.Time) {
	kept := s.Samples[:0]
	for _, v := range s.Samples {
		if !v.At.Before(cutoff) {
			kept = append(kept, v)
		}
	}
	s.Samples = kept
	// Keep the last MaxSamples valid observations; excluded results never use up
	// the valid-sample allowance or enter the failure-ratio denominator.
	valid := 0
	for _, v := range s.Samples {
		if v.Outcome == Success || v.Outcome == Failure {
			valid++
		}
	}
	excess := valid - s.Rule.MaxSamples
	if excess > 0 {
		kept = s.Samples[:0]
		for _, v := range s.Samples {
			if excess > 0 && (v.Outcome == Success || v.Outcome == Failure) {
				excess--
				continue
			}
			kept = append(kept, v)
		}
		s.Samples = kept
	}
	recount(s)
}
func event(s *State, kind string, before Phase, reason string, now time.Time) *Event {
	return &Event{Key: s.Key, Kind: kind, Before: before, After: s.Phase, Epoch: s.Epoch, At: now, Reason: reason, Successes: s.Successes, Failures: s.Failures, ValidSamples: s.ValidSamples(), Rule: s.Rule}
}
func expire(s *State, now time.Time) *Event {
	if s.Phase != Forced || s.ForcedUntil.IsZero() || now.Before(s.ForcedUntil) {
		return nil
	}
	s.Phase = Available
	s.ForcedUntil = time.Time{}
	s.Since = now
	fresh(s, now)
	return event(s, "force_expired", Forced, "fresh_sample_epoch", now)
}

// Tick expires forced periods and prunes windows. It must be called regularly
// (and once after Restore). Returned transitions should share the persistence
// transaction with SnapshotAll, including a durable notification outbox.
func (e *Engine) Tick(now time.Time) []Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	now = nowOr(now)
	events := []Event{}
	for _, s := range e.states {
		if ev := expire(s, now); ev != nil {
			events = append(events, *ev)
		}
		prune(s, now)
	}
	sort.Slice(events, func(i, j int) bool { return events[i].Key < events[j].Key })
	return events
}

func (e *Engine) Observe(key string, sample Sample) (State, *Event, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	state, event, err := e.observeLocked(key, sample)
	if state == nil {
		return State{}, event, err
	}
	return clone(*state), event, err
}

// ApplySample makes the same decision as Observe without cloning the entire
// window and deduplication map. Batch writers take one Snapshot at the end.
func (e *Engine) ApplySample(key string, sample Sample) (*Event, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, event, err := e.observeLocked(key, sample)
	return event, err
}

func (e *Engine) observeLocked(key string, sample Sample) (*State, *Event, error) {
	if key == "" || sample.RequestID == "" || !validOutcome(sample.Outcome) {
		return nil, nil, fmt.Errorf("entity, request ID and valid outcome required")
	}
	sample.At = nowOr(sample.At)
	s := e.get(key, sample.At)
	now := sample.At
	if now.Before(s.UpdatedAt) {
		now = s.UpdatedAt
	}
	ev := expire(s, now)
	if sample.Epoch != s.Epoch {
		return s, ev, ErrStaleEpoch
	}
	prune(s, now)
	if _, exists := s.Seen[sample.RequestID]; exists {
		return s, ev, nil
	}
	cutoff := now.Add(-time.Duration(s.Rule.WindowSeconds) * time.Second)
	if sample.At.Before(cutoff) {
		return s, ev, nil
	}
	s.Seen[sample.RequestID] = sample.At
	s.Samples = append(s.Samples, sample)
	s.UpdatedAt = now
	// Late results within the window must be ordered by observation time before
	// applying a maximum sample count. Stable ordering preserves equal timestamps.
	sort.SliceStable(s.Samples, func(i, j int) bool { return s.Samples[i].At.Before(s.Samples[j].At) })
	// Seen was already pruned at this cutoff before the duplicate check.
	pruneSamples(s, cutoff)
	if s.Phase == Forced || !s.Complete || s.Rule.Action == "observe" {
		return s, ev, nil
	}
	reason := ""
	if s.Rule.InstantFailure && sample.Outcome == Failure {
		reason = "instant_failure"
	}
	if reason == "" && s.ValidSamples() >= s.Rule.MinSamples {
		if s.Rule.Comparison == SuccessBelow && float64(s.Successes)/float64(s.ValidSamples()) < s.Rule.Threshold {
			reason = "success_below_threshold"
		}
		if s.Rule.Comparison == FailureAtLeast && float64(s.Failures)/float64(s.ValidSamples()) >= s.Rule.Threshold {
			reason = "failure_at_least_threshold"
		}
	}
	wanted := Disabled
	if s.Rule.Action == "deprioritize" {
		wanted = Deprioritized
	}
	if reason != "" && s.Phase != Disabled && s.Phase != wanted {
		before := s.Phase
		s.Phase = wanted
		s.Epoch++
		s.Since = now
		s.Recovery = RecoveryState{}
		ev = event(s, "automatic_penalty", before, reason, now)
	}
	return s, ev, nil
}

func (e *Engine) Force(key string, until, now time.Time) (State, *Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now = nowOr(now)
	s := e.get(key, now)
	if s.Manual {
		return clone(*s), nil
	}
	before := s.Phase
	s.Phase = Forced
	s.ForcedUntil = until
	s.Since = now
	fresh(s, now)
	return clone(*s), event(s, "force_enabled", before, "administrator_override", now)
}
func (e *Engine) CancelForce(key string, now time.Time) (State, *Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now = nowOr(now)
	s := e.get(key, now)
	if s.Phase != Forced {
		return clone(*s), nil
	}
	s.Phase = Available
	s.ForcedUntil = time.Time{}
	s.Since = now
	fresh(s, now)
	return clone(*s), event(s, "force_cancelled", Forced, "fresh_sample_epoch", now)
}

func (e *Engine) Recover(key string, probe Probe) (State, *Event, error) {
	if key == "" || probe.RoundID == "" || probe.RequestID == "" || !validOutcome(probe.Outcome) {
		return State{}, nil, fmt.Errorf("entity, round, request ID and valid outcome required")
	}
	if probe.CoverageMode != "" && probe.CoverageMode != "all" && probe.CoverageMode != "per_alias" {
		return State{}, nil, fmt.Errorf("invalid recovery coverage mode")
	}
	for _, target := range probe.CoverageTargets {
		if requirement, ok := probe.Requirements[target]; ok {
			if requirement.Attempts < 1 || requirement.Attempts > 10000 || requirement.Successes < 1 || requirement.Successes > requirement.Attempts || (probe.CoverageMode == "per_alias" && requirement.Group == "") {
				return State{}, nil, fmt.Errorf("invalid recovery coverage requirement")
			}
		} else if probe.CoverageMode == "per_alias" {
			return State{}, nil, fmt.Errorf("grouped recovery requires every target requirement")
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	probe.At = nowOr(probe.At)
	s := e.get(key, probe.At)
	ev := expire(s, probe.At)
	if probe.Epoch != s.Epoch {
		return clone(*s), ev, ErrStaleEpoch
	}
	if s.Phase != Disabled && s.Phase != Deprioritized {
		return clone(*s), ev, nil
	}
	if s.Manual && !probe.AllowManualRecovery {
		return clone(*s), ev, nil
	}
	if !probe.BypassCooldown && probe.At.Before(s.Since.Add(time.Duration(s.Rule.CooldownSeconds)*time.Second)) {
		return clone(*s), nil, ErrCooldown
	}
	if s.Recovery.RoundID != probe.RoundID {
		s.Recovery = RecoveryState{RoundID: probe.RoundID, Seen: map[string]bool{}, Targets: map[string]*RecoveryState{}}
		s.Recovery.CoverageMode = probe.CoverageMode
		s.Recovery.Requirements = make(map[string]RecoveryRequirement, len(probe.Requirements))
		for target, requirement := range probe.Requirements {
			s.Recovery.Requirements[target] = requirement
		}
		for _, target := range probe.CoverageTargets {
			if target != "" {
				s.Recovery.Targets[target] = &RecoveryState{RoundID: probe.RoundID, Seen: map[string]bool{}}
			}
		}
	}
	if s.Recovery.Seen[probe.RequestID] {
		return clone(*s), nil, nil
	}
	progress := &s.Recovery
	if len(s.Recovery.Targets) > 0 {
		var ok bool
		progress, ok = s.Recovery.Targets[probe.CoverageTarget]
		if !ok {
			return clone(*s), nil, fmt.Errorf("probe does not match declared recovery coverage")
		}
	} else if probe.CoverageTarget != "" {
		return clone(*s), nil, fmt.Errorf("coverage targets required")
	}
	attemptLimit := s.Rule.RecoveryAttempts
	if requirement, ok := s.Recovery.Requirements[probe.CoverageTarget]; ok {
		attemptLimit = requirement.Attempts
	}
	if progress.Attempts >= attemptLimit {
		return clone(*s), nil, ErrProbeBudget
	}
	s.Recovery.Seen[probe.RequestID] = true
	progress.Attempts++
	if progress != &s.Recovery {
		s.Recovery.Attempts++
	}
	s.UpdatedAt = probe.At
	if probe.Outcome == Success {
		progress.Successes++
		progress.Streak++
	} else {
		progress.Streak = 0
	}
	passed := func(target string, p *RecoveryState) bool {
		successes, consecutive := s.Rule.RecoverySuccesses, s.Rule.Consecutive
		if requirement, ok := s.Recovery.Requirements[target]; ok {
			successes, consecutive = requirement.Successes, requirement.Consecutive
		}
		count := p.Successes
		if consecutive {
			count = p.Streak
		}
		return count >= successes
	}
	ready := passed(probe.CoverageTarget, progress)
	if s.Recovery.CoverageMode == "per_alias" {
		groups := map[string]bool{}
		for name, target := range s.Recovery.Targets {
			group := s.Recovery.Requirements[name].Group
			groups[group] = groups[group] || passed(name, target)
		}
		ready = len(groups) > 0
		for _, groupPassed := range groups {
			ready = ready && groupPassed
		}
	} else {
		for name, target := range s.Recovery.Targets {
			ready = ready && passed(name, target)
		}
	}
	if ready && s.Complete {
		before := s.Phase
		ev = event(s, "recovered", before, "probe_success_threshold", probe.At)
		s.Manual = false
		s.Phase = Available
		s.Since = probe.At
		fresh(s, probe.At)
		ev.After = s.Phase
		ev.Epoch = s.Epoch
	}
	return clone(*s), ev, nil
}
