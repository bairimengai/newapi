package healthkit

import "time"

// Disable records an explicit overlay disable. Manual disables are never
// recovered by probes or Force; Enable is the deliberate administrative release.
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
