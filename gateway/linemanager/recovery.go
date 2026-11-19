package linemanager

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

type recoveryTarget struct {
	ChannelID int
	Model     string
}

func (t recoveryTarget) key() string { return fmt.Sprintf("%d:%s", t.ChannelID, t.Model) }
func recoveryTargets(cfg Config, e HealthEntity) []recoveryTarget {
	unique := map[string]recoveryTarget{}
	for _, line := range cfg.Routing.Lines {
		if !line.Enabled || (e.LineID != "" && line.ID != e.LineID) {
			continue
		}
		for _, pool := range line.Pools {
			if e.Alias != "" && pool.Alias != e.Alias {
				continue
			}
			for _, ch := range pool.Channels {
				if !ch.Enabled || (e.ChannelID > 0 && ch.ID != e.ChannelID) {
					continue
				}
				for _, model := range ch.Models {
					if !model.Enabled || (e.Model != "" && model.Name != e.Model) {
						continue
					}
					t := recoveryTarget{ChannelID: ch.ID, Model: model.Name}
					unique[t.key()] = t
				}
			}
		}
	}
	targets := make([]recoveryTarget, 0, len(unique))
	for _, t := range unique {
		targets = append(targets, t)
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].key() < targets[j].key() })
	return targets
}
func probeNativeAllowed(id int) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	channel := &model.Channel{}
	err := model.DB.WithContext(ctx).First(channel, "id = ?", id).Error
	if err != nil || channel.Status == common.ChannelStatusManuallyDisabled || channel.Key == "" {
		return false
	}
	if channel.Status == common.ChannelStatusAutoDisabled {
		reason, _ := channel.GetOtherInfo()["status_reason"].(string)
		return strings.HasPrefix(reason, nativeHealthOwner)
	}
	return channel.Status == common.ChannelStatusEnabled
}
func (m *Manager) runRecovery(ctx context.Context, probe func(context.Context, int, string) healthkit.Evidence) {
	snapshot := m.Snapshot()
	now := time.Now()
	for _, record := range m.States() {
		if ctx.Err() != nil {
			return
		}
		if (record.Status != "disabled" && record.Status != "deprioritized") || record.NextProbe > now.Unix() {
			continue
		}
		m.mu.Lock()
		entity, err := m.entityLocked(record.Key)
		if err != nil {
			m.mu.Unlock()
			continue
		}
		policy := snapshot.Config.policyForEntity(entity)
		manual := record.NextProbe == -1
		if !manual && (!policy.Recovery.Enabled || !recoveryWindow(policy.Recovery, now)) {
			m.mu.Unlock()
			continue
		}
		if err := m.ensureHealthLocked([]string{record.Key}, now); err != nil {
			m.mu.Unlock()
			continue
		}
		state := m.engine.Snapshot(record.Key)
		if state.Manual || state.Epoch != record.Epoch {
			m.mu.Unlock()
			continue
		}
		next := time.Now().Add(time.Duration(policy.Recovery.IntervalSeconds) * time.Second).Unix()
		err = m.healthTransaction(func(tx *gorm.DB) error {
			result := tx.Model(&StateRecord{}).Where(clause.Eq{Column: "key", Value: record.Key}).Where("epoch = ? AND next_probe = ?", state.Epoch, record.NextProbe).Update("next_probe", next)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrConflict
			}
			return nil
		})
		if err != nil {
			m.mu.Unlock()
			continue
		}
		current := m.states[record.Key]
		current.NextProbe = next
		m.states[record.Key] = current
		m.mu.Unlock()
		targets := recoveryTargets(snapshot.Config, entity)
		task := ProbeTask{ID: fmt.Sprintf("probe-%d-%x", time.Now().UnixNano(), state.Epoch), Key: record.Key, Epoch: state.Epoch, Revision: snapshot.Revision, CreatedAt: now.Unix(), Status: "running", Planned: len(targets) * policy.Recovery.Attempts}
		if err := m.healthTransaction(func(tx *gorm.DB) error { return tx.Create(&task).Error }); err != nil {
			common.SysError("line manager probe task: " + err.Error())
			continue
		}
		status, reason := m.recoverTask(ctx, probe, snapshot, entity, state, policy, targets, task, manual)
		if err := m.healthTransaction(func(tx *gorm.DB) error {
			return tx.Model(&ProbeTask{}).Where("id = ? AND status = ?", task.ID, "running").Updates(map[string]any{"status": status, "reason": reason, "finished_at": time.Now().Unix()}).Error
		}); err != nil {
			common.SysError("line manager probe finish: " + err.Error())
		}
	}
}
func (m *Manager) recoverTask(ctx context.Context, probe func(context.Context, int, string) healthkit.Evidence, snapshot Snapshot, entity HealthEntity, state healthkit.State, policy EffectivePolicy, targets []recoveryTarget, task ProbeTask, manual bool) (string, string) {
	if len(targets) == 0 {
		return "blocked", "no configured recovery targets"
	}
	if int64(policy.Quality.MinOutputTokens) > snapshot.Config.Probes.normalized().MaxOutputTokens {
		return "blocked", "probe output cap is below the effective minimum quality threshold"
	}
	coverage := make([]string, 0, len(targets))
	for _, t := range targets {
		coverage = append(coverage, t.key())
	}
	for attempt := range policy.Recovery.Attempts {
		for _, target := range targets {
			if ctx.Err() != nil {
				return "interrupted", "probe worker cancelled; reservations retained"
			}
			m.mu.RLock()
			active := m.engine.Snapshot(entity.Key())
			revision := m.snapshot.Revision
			m.mu.RUnlock()
			if active.Epoch != state.Epoch || active.Manual || revision != snapshot.Revision {
				return "stale", "state epoch or configuration changed"
			}
			if active.Phase != healthkit.Disabled && active.Phase != healthkit.Deprioritized {
				return "completed", "entity already available"
			}
			if !manual && time.Now().Before(active.Since.Add(time.Duration(active.Rule.CooldownSeconds)*time.Second)) {
				return "cooldown", "recovery cooldown has not elapsed"
			}
			if active.Recovery.RoundID == task.ID {
				if progress := active.Recovery.Targets[target.key()]; progress != nil {
					count := progress.Successes
					if policy.Recovery.Consecutive {
						count = progress.Streak
					}
					if count >= policy.Recovery.Successes {
						continue
					}
				}
			}
			if !probeNativeAllowed(target.ChannelID) {
				return "blocked", "native channel unavailable or manually disabled"
			}
			keys := m.targetHealthKeys(routekit.Target{LineID: entity.LineID, Alias: entity.Alias, ChannelID: target.ChannelID, Model: target.Model})
			m.mu.RLock()
			manualBlocked := false
			for _, key := range keys {
				if _, ok := m.states[key]; ok && m.engine.Snapshot(key).Manual {
					manualBlocked = true
					break
				}
			}
			m.mu.RUnlock()
			if manualBlocked {
				return "blocked", "a selected target is manually disabled in another health scope"
			}
			reserved, err := m.reserveProbe(task, entity, target.Model, target.ChannelID, attempt, snapshot.Config.Probes, time.Now())
			if err != nil {
				return "budget_blocked", err.Error()
			}
			p := snapshot.Config.Probes.normalized()
			probeCtx, cancel := context.WithTimeout(context.WithValue(ctx, probeLimitsKey{}, ProbeLimits{MaxOutputTokens: p.MaxOutputTokens, InputTokenReserve: p.InputTokenReserve}), time.Duration(policy.Recovery.TimeoutSeconds)*time.Second)
			evidence := probe(probeCtx, target.ChannelID, target.Model)
			cancel()
			assessment := healthkit.Assess(qualityRule(policy.Quality), evidence)
			if err := m.completeProbe(reserved, evidence, assessment.Outcome); err != nil {
				return "persistence_failed", "probe result unavailable; reservation retained"
			}
			m.mu.Lock()
			if m.snapshot.Revision != snapshot.Revision {
				m.mu.Unlock()
				return "stale", "configuration changed during probe"
			}
			checkpoint := m.engine.SnapshotAll()
			result, event, err := m.engine.Recover(entity.Key(), healthkit.Probe{RoundID: task.ID, RequestID: reserved.ID, Epoch: state.Epoch, At: time.Now(), Outcome: assessment.Outcome, CoverageTarget: target.key(), CoverageTargets: coverage, BypassCooldown: manual})
			if err != nil {
				m.mu.Unlock()
				if errors.Is(err, healthkit.ErrStaleEpoch) {
					return "stale", err.Error()
				}
				return "failed", err.Error()
			}
			events := []healthkit.Event{}
			if event != nil {
				events = append(events, *event)
			}
			err = m.persistHealthLocked([]healthkit.State{result}, events, "", "")
			if err != nil {
				_ = m.engine.Restore(checkpoint)
			}
			m.mu.Unlock()
			if err != nil {
				return "persistence_failed", "health result could not be committed"
			}
			if event != nil {
				m.syncNativeHealth(result, false)
			}
			if result.Phase == healthkit.Available {
				return "recovered", "all configured recovery targets met the success threshold"
			}
		}
	}
	return "failed", "recovery success threshold not met for every configured target"
}
