package healthkit

import "time"

// ObservationEpoch previews the generation after Tick, Configure and (for
// incomplete windows) RestartEpoch. A relay can tag an observation without
// mutating a cold window or waiting for another writer's transaction.
func (e *Engine) ObservationEpoch(key string, committed uint64, rule Rule, now time.Time) uint64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	epoch, current := uint64(1), e.defaultRule
	if s := e.states[key]; s != nil {
		// A manual transition can still roll back. Dispatch under the last
		// published phase must not contribute to the proposed generation.
		if committed != 0 && s.Epoch != committed {
			return committed
		}
		epoch, current = s.Epoch, s.Rule
		if !s.Complete {
			epoch++
		}
		if s.Phase == Forced && !s.ForcedUntil.IsZero() && !now.Before(s.ForcedUntil) {
			epoch++
		}
	}
	if current != rule {
		epoch++
	}
	return epoch
}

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
