package healthkit

import "time"

// RestartEpoch discards an unreliable statistics window while preserving the
// confirmed phase. The caller must persist this new epoch and event atomically
// before declaring statistics complete again.
func (e *Engine) RestartEpoch(key string, now time.Time) (State, *Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now = nowOr(now)
	s := e.get(key, now)
	before := s.Phase
	fresh(s, now)
	s.Complete = true
	return clone(*s), event(s, "statistics_restarted", before, "incomplete_window_discarded", now)
}
