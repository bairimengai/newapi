package linemanager

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"local/newapi/healthkit"
)

// StartWorker runs bounded workers for state deadlines, mail, diagnostics,
// exports and probes. Long exports have their own worker and transaction limit.
// Slow network probes cannot block force expiry or email. Production requires
// one authoritative process until shared state/lease coordination is provided.
func (m *Manager) StartWorker(probe func(context.Context, int, string) healthkit.Evidence) {
	m.mu.Lock()
	if m.workerRunning {
		m.mu.Unlock()
		return
	}
	m.workerRunning = true
	m.mu.Unlock()
	go func() {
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
		launch := func(run func()) {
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
						run()
					}
				}
			}()
		}
		lastNativeSync := time.Now()
		launch(func() {
			_ = m.tickHealth(time.Now())
			if time.Since(lastNativeSync) >= 30*time.Second {
				m.reconcileNativeHealth()
				lastNativeSync = time.Now()
			}
		})
		launch(m.deliverOneIncident)
		launch(func() {
			if err := m.RunOneExport(); err != nil {
				common.SysError("line manager export worker: " + err.Error())
			}
		})
		lastMaintenance := time.Now()
		launch(func() {
			if err := m.ReplayTraceSpool(10); err != nil {
				common.SysError("line manager diagnostic replay: " + err.Error())
			}
			if time.Since(lastMaintenance) >= time.Minute {
				m.RunDiagnosticMaintenance()
				lastMaintenance = time.Now()
			}
		})
		if probe != nil {
			launch(func() { m.runRecovery(ctx, probe) })
		}
		// Reconcile owned native status after restoring persistent overlays.
		m.reconcileNativeHealth()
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
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
}

func (m *Manager) tickHealth(now time.Time) error {
	m.mu.Lock()
	before := m.engine.SnapshotAll()
	events := m.engine.Tick(now)
	changed := []healthkit.State{}
	for _, state := range m.engine.SnapshotAll() {
		payload, _ := common.Marshal(state)
		if m.states[state.Key].Payload != LargeText(payload) {
			changed = append(changed, state)
		}
	}
	if len(changed) == 0 && len(events) == 0 {
		m.mu.Unlock()
		return nil
	}
	err := m.persistHealthLocked(changed, events, "", "")
	if err != nil {
		_ = m.engine.Restore(before)
	}
	m.mu.Unlock()
	if err != nil {
		common.SysError("line manager health timer: " + err.Error())
		return err
	}
	for _, state := range changed {
		m.syncNativeHealth(state, false)
	}
	return nil
}

// The selection path does not rely on a timer having run. Expired force state
// must be persisted before another dispatch observes the newly available epoch.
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
