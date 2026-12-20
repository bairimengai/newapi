package linemanager

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"local/newapi/healthkit"
)

// StartWorker runs bounded workers for state deadlines, mail, diagnostics,
// exports and probes. Long exports have their own worker and transaction limit.
// Slow network probes cannot block force expiry or email. In cluster mode only
// the fenced control leader runs shared jobs; each node replays its own spool.
func (m *Manager) StartWorker(probe func(context.Context, int, string) healthkit.Evidence) {
	m.mu.Lock()
	if m.workerRunning {
		m.mu.Unlock()
		return
	}
	m.workerMu.Lock()
	select {
	case <-m.stop:
		m.workerMu.Unlock()
		m.mu.Unlock()
		return
	default:
	}
	done := make(chan struct{})
	m.workerDone = done
	m.workerMu.Unlock()
	m.workerRunning = true
	m.mu.Unlock()
	go func() {
		defer close(done)
		defer func() { m.mu.Lock(); m.workerRunning = false; m.mu.Unlock() }()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-m.stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		var workers sync.WaitGroup
		m.startClusterCoordinator(ctx)
		launch := func(run func(context.Context), local bool) {
			workers.Add(1)
			go func() {
				defer workers.Done()
				ticker := time.NewTicker(time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						if local {
							run(ctx)
							continue
						}
						workCtx, release, allowed := m.clusterWork(ctx)
						if allowed {
							run(workCtx)
							release()
						}
					}
				}
			}()
		}
		lastNativeSync := time.Now()
		launch(func(context.Context) {
			_ = m.tickHealth(time.Now())
			if time.Since(lastNativeSync) >= 30*time.Second {
				m.reconcileNativeHealth()
				lastNativeSync = time.Now()
			}
		}, false)
		var lastImpactCheck time.Time
		launch(func(ctx context.Context) {
			now := time.Now()
			if now.Sub(lastImpactCheck) >= 5*time.Second {
				lastImpactCheck = now
				if err := m.checkMailImpact(ctx, now); err != nil {
					common.SysError("line manager impact notifications: " + err.Error())
				}
			}
			m.deliverOneIncident()
		}, false)
		launch(func(context.Context) {
			if err := m.RunOneExport(); err != nil {
				common.SysError("line manager export worker: " + err.Error())
			}
		}, false)
		lastMaintenance := time.Now()
		launch(func(ctx context.Context) {
			// Failed cleanups stay pending for the next tick.
			_ = m.closeLostTraces(ctx)
			if err := m.ReplayTraceSpool(10); err != nil {
				common.SysError("line manager diagnostic replay: " + err.Error())
			}
		}, true)
		launch(func(workCtx context.Context) {
			if time.Since(lastMaintenance) >= time.Minute {
				m.RunDiagnosticMaintenance()
				if err := m.CaptureCapacity(workCtx, time.Now()); err != nil {
					common.SysError("line capacity sample: " + err.Error())
				}
				if err := m.recoverExpiredNodes(workCtx); err != nil {
					common.SysError("line stale node recovery: " + err.Error())
				}
				lastMaintenance = time.Now()
			}
		}, false)
		if probe != nil {
			launch(func(workCtx context.Context) { m.runRecovery(workCtx, probe) }, false)
		}
		// Reconcile owned native status after restoring persistent overlays.
		if !m.clustered() {
			m.reconcileNativeHealth()
		}
		workers.Wait()
	}()
}

// State/outbox commits and the native channel cache are separate systems. Retry
// owned native updates after transient failures; never claim an atomic cross-
// system commit or take ownership of another actor's manual disable.
func (m *Manager) reconcileNativeHealth() {
	m.mu.RLock()
	states := m.engine.SnapshotAll()
	records := map[string]StateRecord{}
	for key, record := range m.states {
		records[key] = record
	}
	m.mu.RUnlock()
	for _, state := range states {
		record := records[state.Key]
		if state.Phase == healthkit.Available && record.Reason == "" {
			continue
		}
		m.syncNativeHealth(state, strings.HasPrefix(record.Reason, "manual_enable:"))
	}
}
func (m *Manager) StopWorker() {
	m.workerMu.Lock()
	defer m.workerMu.Unlock()
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
}

// Shutdown runs after HTTP shutdown. Queued writes and the maintenance
// worker share the remaining deadline before the gateway closes its DB.
func (m *Manager) Shutdown(ctx context.Context) error {
	m.StopWorker()
	if err := m.flushObservations(ctx, true); err != nil {
		return err
	}
	m.workerMu.Lock()
	done := m.workerDone
	m.workerMu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for m.writers != nil && m.writers.unclosedCount() > 0 {
		if err := m.closeLostTraces(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) tickHealth(now time.Time) error {
	end, err := m.beginHealthChange()
	if err != nil {
		return err
	}
	defer end()
	m.mu.RLock()
	keys := slices.Collect(maps.Keys(m.states))
	m.mu.RUnlock()
	staged, publish := m.engine.Stage(keys)
	events := staged.Tick(now)
	changed := []healthkit.State{}
	m.mu.RLock()
	for _, state := range staged.SnapshotAll() {
		payload, _ := common.Marshal(state)
		if m.states[state.Key].Payload != LargeText(payload) {
			changed = append(changed, state)
		}
	}
	m.mu.RUnlock()
	if len(changed) == 0 && len(events) == 0 {
		return nil
	}
	if err := m.persistStagedHealth(changed, events, nil, publish); err != nil {
		common.SysError("line manager health timer: " + err.Error())
		return err
	}
	for _, state := range changed {
		m.syncNativeHealth(state, false)
	}
	return nil
}

// Synchronous management and cluster paths persist expiry before returning.
// Standalone relay uses the committed phase and previews the new epoch.
func (m *Manager) expireForcedKeys(keys []string) error {
	now := time.Now()
	due := false
	m.mu.RLock()
	for _, key := range keys {
		state := m.states[key]
		if state.Status == "forced" && state.ForceUntil > 0 && state.ForceUntil <= now.Unix() {
			due = true
			break
		}
	}
	m.mu.RUnlock()
	if due {
		return m.tickHealth(now)
	}
	return nil
}

func recoveryWindow(cfg RecoveryConfig, now time.Time) bool {
	location, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return false
	}
	hour := now.In(location).Hour()
	if cfg.StartHour == cfg.EndHour {
		return true
	}
	if cfg.StartHour < cfg.EndHour {
		return hour >= cfg.StartHour && hour < cfg.EndHour
	}
	return hour >= cfg.StartHour || hour < cfg.EndHour
}
func recoveryModels(cfg Config, id int, modelName string) []string {
	seen := map[string]bool{}
	for _, line := range cfg.Routing.Lines {
		if !line.Enabled {
			continue
		}
		for _, pool := range line.Pools {
			for _, channel := range pool.Channels {
				if channel.ID != id || !channel.Enabled {
					continue
				}
				for _, entry := range channel.Models {
					if entry.Enabled && (modelName == "" || entry.Name == modelName) {
						seen[entry.Name] = true
					}
				}
			}
		}
	}
	result := make([]string, 0, len(seen))
	for name := range seen {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}
