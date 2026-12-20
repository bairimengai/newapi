package linemanager

import (
	"errors"
	"sort"
	"time"

	"local/newapi/healthkit"
	"local/newapi/routekit"
)

// Reduce evidence to immutable, per-entity outcomes before returning. Never
// enqueue channels, credentials, provider payloads or an entire config.
type entityObservation struct {
	entity  HealthEntity
	version int64
	epoch   uint64
	outcome healthkit.Outcome
}

type healthObservation struct {
	id      string
	at      time.Time
	layered bool
	items   map[string]entityObservation
}

func (item entityObservation) matches(cfg Config, layered bool) bool {
	if cfg.Policies.Enabled != layered || !cfg.observesEntity(item.entity) {
		return false
	}
	if layered && item.entity.Scope == "model" && cfg.Policies.Shared == nil {
		return false
	}
	return item.version == cfg.entityPolicyVersion(item.entity)
}

// Only read the engine's committed generation. Initialization, expiry and
// rule changes are staged by the consumer, including on the first request.
func (m *Manager) observationEpochs(target routekit.Target, cfg Config) map[string]uint64 {
	epochs := make(map[string]uint64)
	now := time.Now()
	for _, e := range cfg.HealthEntities(target) {
		if cfg.observesEntity(e) {
			key := e.Key()
			rule := policyRule(cfg.policyForEntity(e))
			m.writers.relayMu.RLock()
			epochs[key] = m.engine.ObservationEpoch(key, m.states[key].Epoch, rule, now)
			m.writers.relayMu.RUnlock()
		}
	}
	return epochs
}

func (m *Manager) queueHealth(trace Trace, epochs map[string]uint64, cfg Config) {
	items := observationOutcomes(trace.Attempts, epochs, cfg)
	if len(items) == 0 {
		return
	}
	job := healthObservation{id: trace.ID, at: time.Unix(0, trace.ClosedNS), layered: cfg.Policies.Enabled, items: items}
	size := 256 + len(job.id)
	for key, item := range items {
		size += 256 + len(key) + len(item.entity.LineID) + len(item.entity.Alias) + len(item.entity.Model)
	}
	m.writers.health.put(nil, job, size, 0, true)
}

// Called under the queue mutex. A missing outcome must never bias the next
// ratio decision. Bound the set even if a configuration churns during an
// outage. In the worst case restart sampling on every observed window.
func (w *requestWriters) lostHealth(job healthObservation) {
	if w.gaps == nil {
		w.gaps = make(map[string]entityObservation)
	}
	for key, item := range job.items {
		if len(w.gaps) >= w.health.limit {
			w.resetAll = true
			return
		}
		w.gaps[key] = item
	}
}

func (m *Manager) writeObservations(jobs []healthObservation) {
	// Serialize with manual changes, probes and timer expiry. Relay readers
	// never acquire this gate or hold a queue mutex across a transaction.
	m.healthChanges.Lock()
	defer m.healthChanges.Unlock()
	w := m.writers
	w.health.mu.Lock()
	gaps, resetAll := w.gaps, w.resetAll
	w.gaps, w.resetAll = nil, false
	w.health.mu.Unlock()
	m.mu.RLock()
	cfg := m.snapshot.Config
	if resetAll {
		for key, e := range m.healthEntities {
			if cfg.observesEntity(e) {
				gaps[key] = entityObservation{entity: e, epoch: m.states[key].Epoch, version: cfg.entityPolicyVersion(e)}
			}
		}
	}
	m.mu.RUnlock()

	now := time.Now()
	entities := make(map[string]HealthEntity)
	samples := make(map[string][]healthkit.Sample)
	for key, gap := range gaps {
		rule := policyRule(cfg.policyForEntity(gap.entity))
		if gap.version == rule.Version && gap.epoch == m.engine.ObservationEpoch(key, 0, rule, now) {
			entities[key] = gap.entity
		} else {
			delete(gaps, key)
		}
	}
	for _, job := range jobs {
		for key, item := range job.items {
			if _, missing := gaps[key]; missing || !item.matches(cfg, job.layered) {
				continue
			}
			rule := policyRule(cfg.policyForEntity(item.entity))
			if job.at.Before(now.Add(-time.Duration(rule.WindowSeconds)*time.Second)) ||
				item.epoch != m.engine.ObservationEpoch(key, 0, rule, now) {
				continue
			}
			entities[key] = item.entity
			samples[key] = append(samples[key], healthkit.Sample{RequestID: job.id, Epoch: item.epoch, At: job.at, Outcome: item.outcome})
		}
	}
	if len(entities) == 0 {
		return
	}
	keys := make([]string, 0, len(entities))
	m.mu.Lock()
	for key, e := range entities {
		m.healthEntities[key] = e
		keys = append(keys, key)
	}
	m.mu.Unlock()
	sort.Strings(keys)
	staged, publish := m.engine.Stage(keys)
	events := staged.Tick(now)
	sources := map[string]string{}
	states := make([]healthkit.State, 0, len(keys))
	for _, key := range keys {
		rule := policyRule(cfg.policyForEntity(entities[key]))
		if err := staged.Configure(key, rule, now); err != nil {
			w.health.failedWrite(len(jobs), "invalid observation rule")
			return
		}
		_, complete := staged.CurrentEpoch(key, rule)
		if _, missing := gaps[key]; missing || !complete {
			_, event := staged.RestartEpoch(key, now)
			events = append(events, *event)
		}
		for _, sample := range samples[key] {
			event, err := staged.ApplySample(key, sample)
			if err != nil && !errors.Is(err, healthkit.ErrStaleEpoch) {
				w.health.failedWrite(1, "invalid sample")
				continue
			}
			if event != nil {
				events = append(events, *event)
				sources[key] = sample.RequestID
			}
		}
		states = append(states, staged.Snapshot(key))
	}
	if err := m.persistStagedHealth(states, events, sources, publish); err != nil {
		// An uncommitted penalty, or a missing success, must not become
		// visible to routing. Warm up a new window before penalizing again.
		for _, key := range keys {
			m.engine.SetComplete(key, false)
		}
		w.health.failedWrite(len(jobs), "state transaction failed, restarting affected windows")
	}
}
