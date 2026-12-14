package healthkit

import "time"

// Disable records an explicit overlay disable. Manual recovery requires an opted-in probe.
func (e *Engine) Disable(key string, manual bool, now time.Time) (State, *Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now = nowOr(now)
	s := e.get(key, now)
	before := s.Phase
	s.Phase = Disabled
	s.Manual = manual
	s.ForcedUntil = time.Time{}
	s.Since = now
	fresh(s, now)
	kind := "automatic_penalty"
	if manual {
		kind = "manual_disable"
	}
	return clone(*s), event(s, kind, before, "explicit_disable", now)
}
func (e *Engine) Enable(key string, now time.Time) (State, *Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now = nowOr(now)
	s := e.get(key, now)
	before := s.Phase
	s.Phase = Available
	s.Manual = false
	s.ForcedUntil = time.Time{}
	s.Since = now
	fresh(s, now)
	return clone(*s), event(s, "manual_enable", before, "administrator_enable", now)
}

// Deprioritize places the target behind healthy peers. Recovery and subsequent
// failures still follow its configured health policy.
func (e *Engine) Deprioritize(key string, now time.Time) (State, *Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now = nowOr(now)
	s := e.get(key, now)
	before := s.Phase
	s.Phase = Deprioritized
	s.Manual = false
	s.ForcedUntil = time.Time{}
	s.Since = now
	fresh(s, now)
	return clone(*s), event(s, "manual_deprioritize", before, "administrator_deprioritize", now)
}
