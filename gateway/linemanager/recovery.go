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
	LineID    string
	Alias     string
	ChannelID int
	Model     string
	Policy    EffectivePolicy
}

func (t recoveryTarget) key() string {
	return HealthEntity{Scope: "route_candidate", LineID: t.LineID, Alias: t.Alias, ChannelID: t.ChannelID, Model: t.Model}.Key()
}
func (t recoveryTarget) route() routekit.Target {
	return routekit.Target{LineID: t.LineID, Alias: t.Alias, ChannelID: t.ChannelID, Model: t.Model}
}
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
			matched := false
			for _, ch := range pool.Channels {
				if !ch.Enabled || (e.ChannelID > 0 && ch.ID != e.ChannelID) {
					continue
				}
				for _, model := range ch.Models {
					if !model.Enabled || (e.Model != "" && model.Name != e.Model) {
						continue
					}
					t := recoveryTarget{LineID: line.ID, Alias: pool.Alias, ChannelID: ch.ID, Model: model.Name}
					t.Policy = cfg.PolicyFor(t.route())
					if e.Scope == "channel" || e.Scope == "model" {
						t.Policy = cfg.policyForEntity(e)
					}
					unique[t.key()] = t
					matched = true
				}
			}
			if !matched && (e.Scope == "route_line" || e.Scope == "route_alias") {
				// Keep empty entries in coverage; another healthy alias cannot hide
				// an entry with no enabled candidate.
				t := recoveryTarget{LineID: line.ID, Alias: pool.Alias}
				t.Policy = cfg.PolicyFor(t.route())
				unique[t.key()] = t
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

func recoveryPlan(targets []recoveryTarget) int {
	count := 0
	for _, target := range targets {
		count += target.Policy.Recovery.Attempts
	}
	return count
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
	m.runProbeBatches(ctx, probe)
	snapshot := m.Snapshot()
	// A force/enable/config edit can make an automatic yielded round obsolete
	// while its entity is no longer visited by the disabled-state loop below.
	if err := m.expireQueuedRecoveryTasks(snapshot.Revision); err != nil {
		return
	}
	now := time.Now()
	for _, record := range m.States() {
		if ctx.Err() != nil {
			return
		}
		if record.Status != "disabled" && record.Status != "deprioritized" {
			continue
		}
		// A paused explicit batch must not be bypassed by the automatic worker.
		var explicit int64
		dbCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := m.db.WithContext(dbCtx).Model(&ProbeTask{}).Where(clause.Eq{Column: "key", Value: record.Key}).Where("batch_id <> ? AND status IN ?", "", []string{"queued", "running", "paused"}).Count(&explicit).Error
		cancel()
		if err != nil || (explicit > 0 && record.NextProbe != -1) {
			continue
		}
		// A yielded round keeps its task ID, persisted target coverage and used
		// ordinals. Starting a new round here would discard earlier successes.
		var task ProbeTask
		if err = m.healthTransaction(func(tx *gorm.DB) error {
			base := tx.Model(&ProbeTask{}).Where(clause.Eq{Column: "key", Value: record.Key}).Where("batch_id = ? AND status = ?", "", "queued")
			return base.Where("epoch <> ? OR revision <> ?", record.Epoch, snapshot.Revision).Updates(map[string]any{"status": "stale", "reason": "state epoch or configuration changed between probe slices", "finished_at": time.Now().Unix()}).Error
		}); err != nil {
			continue
		}
		dbCtx, cancel = context.WithTimeout(ctx, 10*time.Second)
		err = m.db.WithContext(dbCtx).Where(clause.Eq{Column: "key", Value: record.Key}).Where("batch_id = ? AND status = ? AND epoch = ? AND revision = ?", "", "queued", record.Epoch, snapshot.Revision).Order("created_at, id").First(&task).Error
		cancel()
		resuming := err == nil
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if resuming && task.NextRunAt > time.Now().UnixMilli() {
			continue
		}
		if !resuming && record.NextProbe > now.Unix() {
			continue
		}
		endHealth, healthErr := m.beginHealthChange()
		if healthErr != nil {
			continue
		}
		m.mu.Lock()
		entity, err := m.entityLocked(record.Key)
		if err != nil {
			m.mu.Unlock()
			endHealth()
			continue
		}
		policy := snapshot.Config.policyForEntity(entity)
		manual := record.NextProbe == -1 || task.Manual
		if !manual && (!policy.Recovery.Enabled || !recoveryWindow(policy.Recovery, now)) {
			m.mu.Unlock()
			endHealth()
			continue
		}
		if err := m.ensureHealthLocked([]string{record.Key}, now); err != nil {
			m.mu.Unlock()
			endHealth()
			continue
		}
		state := m.engine.Snapshot(record.Key)
		if state.Manual || state.Epoch != record.Epoch || m.snapshot.Revision != snapshot.Revision {
			m.mu.Unlock()
			endHealth()
			continue
		}
		next := time.Now().Add(time.Duration(policy.Recovery.IntervalSeconds) * time.Second).Unix()
		err = m.healthTransaction(func(tx *gorm.DB) error {
			if resuming {
				result := tx.Model(&ProbeTask{}).Where("id = ? AND status = ?", task.ID, "queued").Updates(map[string]any{"status": "running", "manual": manual, "controller_epoch": m.currentControllerEpoch()})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return ErrConflict
				}
				return nil
			}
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
			endHealth()
			continue
		}
		if !resuming {
			current := m.states[record.Key]
			current.NextProbe = next
			m.states[record.Key] = current
		}
		m.mu.Unlock()
		endHealth()
		targets := recoveryTargets(snapshot.Config, entity)
		if !resuming {
			task = ProbeTask{ControllerEpoch: m.currentControllerEpoch(), ID: fmt.Sprintf("probe-%d-%x", time.Now().UnixNano(), state.Epoch), Key: record.Key, Epoch: state.Epoch, Revision: snapshot.Revision, CreatedAt: now.Unix(), Status: "running", Mode: "recovery", Manual: manual, Planned: recoveryPlan(targets)}
			if err := m.healthTransaction(func(tx *gorm.DB) error { return tx.Create(&task).Error }); err != nil {
				common.SysError("line manager probe task: " + err.Error())
				continue
			}
		}
		status, reason := m.recoverTask(ctx, probe, snapshot, entity, state, policy, targets, &task, manual)
		if err := m.finishProbeSlice(task, status, reason); err != nil {
			common.SysError("line manager probe finish: " + err.Error())
		}
	}
}

func (m *Manager) expireQueuedRecoveryTasks(revision int64) error {
	return m.healthTransaction(func(tx *gorm.DB) error {
		valid := tx.Model(&StateRecord{}).Select("1").Where(clause.Eq{Column: clause.Column{Table: (StateRecord{}).TableName(), Name: "key"}, Value: clause.Column{Table: (ProbeTask{}).TableName(), Name: "key"}}).Where(clause.Eq{Column: clause.Column{Table: (StateRecord{}).TableName(), Name: "epoch"}, Value: clause.Column{Table: (ProbeTask{}).TableName(), Name: "epoch"}}).Where("status IN ?", []string{"disabled", "deprioritized"})
		var ids []string
		if err := tx.Model(&ProbeTask{}).Where("batch_id = ? AND status = ?", "", "queued").Where("revision <> ? OR NOT EXISTS (?)", revision, valid).Order("id").Limit(500).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		return tx.Model(&ProbeTask{}).Where("id IN ? AND status = ?", ids, "queued").Updates(map[string]any{"status": "stale", "reason": "state or configuration changed between probe slices", "finished_at": time.Now().Unix()}).Error
	})
}

// probeTargetBlockReason checks current native/manual restrictions before every
// call. Automatic ancestors are ignored while repairing a descendant; automatic
// descendants remain isolated while evaluating an ancestor's usable coverage.
func (m *Manager) probeTargetBlockReason(parent HealthEntity, target recoveryTarget, inspection ...bool) string {
	if target.ChannelID == 0 {
		return "entry has no enabled candidate"
	}
	if !probeNativeAllowed(target.ChannelID) {
		return "native channel unavailable or manually disabled"
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.probeHealthBlockReasonLocked(parent, target, inspection...)
}
func (m *Manager) probeHealthBlockReasonLocked(parent HealthEntity, target recoveryTarget, inspection ...bool) string {
	for _, key := range m.targetHealthKeysLocked(target.route()) {
		if key == parent.Key() {
			continue
		}
		if _, ok := m.states[key]; !ok {
			continue
		}
		state := m.engine.Snapshot(key)
		if state.Manual {
			return "target is manually disabled in another health scope"
		}
		if len(inspection) > 0 && inspection[0] {
			continue
		}
		if state.Phase != healthkit.Disabled && state.Phase != healthkit.Deprioritized {
			continue
		}
		e, err := m.entityLocked(key)
		if err != nil {
			return "target health scope unavailable"
		}
		if parent.Scope == "channel" || parent.Scope == "model" {
			if parent.Scope == "channel" && e.Scope == "model" {
				return "target model has an independent automatic penalty"
			}
			continue
		}
		if e.Scope == "channel" || e.Scope == "model" || e.Scope == "route_candidate" || (parent.Scope == "route_line" && e.Scope == "route_alias") {
			return "target has an independent automatic penalty; recover that scope first"
		}
	}
	return ""
}

func targetPassed(progress *healthkit.RecoveryState, rule RecoveryConfig) bool {
	if progress == nil {
		return false
	}
	count := progress.Successes
	if rule.Consecutive {
		count = progress.Streak
	}
	return count >= rule.Successes
}
func (m *Manager) taskControl(ctx context.Context, task ProbeTask) (string, error) {
	if task.BatchID == "" {
		return "running", nil
	}
	dbCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var current ProbeTask
	err := m.db.WithContext(dbCtx).Select("status").First(&current, "id = ?", task.ID).Error
	if err == nil && current.Status == "running" {
		var batch ProbeBatch
		err = m.db.WithContext(dbCtx).Select("actor", "status").First(&batch, "id = ?", task.BatchID).Error
		if err == nil && batch.Status != "active" {
			return batch.Status, nil
		}
		if err == nil {
			var actor model.User
			err = model.DB.WithContext(dbCtx).Select("id", "role", "status").First(&actor, "id = ?", batch.Actor).Error
			if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (actor.Role < common.RoleAdminUser || actor.Status != common.UserStatusEnabled)) {
				return "permission_blocked", nil
			}
		}
	}
	return current.Status, err
}
func (m *Manager) recoverTask(ctx context.Context, probe func(context.Context, int, string) healthkit.Evidence, snapshot Snapshot, entity HealthEntity, state healthkit.State, policy EffectivePolicy, targets []recoveryTarget, task *ProbeTask, manual bool) (string, string) {
	if len(targets) == 0 {
		return "blocked", "no configured recovery targets"
	}
	if recoveryPlan(targets) > 100000 {
		return "blocked", "recovery plan exceeds 100000 calls"
	}
	// Read the already-reserved ordinals once. Repeating one SQL lookup per
	// historical ordinal on every slice would make large inspections quadratic.
	var recorded []string
	historyCtx, historyCancel := context.WithTimeout(ctx, 10*time.Second)
	historyErr := m.db.WithContext(historyCtx).Model(&ProbeAttempt{}).Where("task_id = ?", task.ID).Limit(100001).Pluck("id", &recorded).Error
	historyCancel()
	if historyErr != nil || len(recorded) > 100000 {
		return "persistence_failed", "probe history unavailable or exceeds bounded task capacity"
	}
	seen := make(map[string]bool, len(recorded))
	for _, id := range recorded {
		seen[id] = true
	}
	inspection := task.Mode == "inspection"
	coverage := make([]string, 0, len(targets))
	requirements := map[string]healthkit.RecoveryRequirement{}
	mode := "all"
	if (entity.Scope == "route_line" || entity.Scope == "route_alias") && policy.Recovery.CoverageMode != "all" {
		mode = "per_alias"
	}
	maxAttempts := 0
	for _, t := range targets {
		coverage = append(coverage, t.key())
		r := t.Policy.Recovery
		requirements[t.key()] = healthkit.RecoveryRequirement{Group: HealthEntity{Scope: "route_alias", LineID: t.LineID, Alias: t.Alias}.Key(), Attempts: r.Attempts, Successes: r.Successes, Consecutive: r.Consecutive}
		maxAttempts = max(maxAttempts, r.Attempts)
	}
	blockedReason := ""
	actual := 0
	for number := range maxAttempts {
		for index, target := range targets {
			if number >= target.Policy.Recovery.Attempts {
				continue
			}
			ordinal := number*len(targets) + index
			if seen[probeAttemptID(task.ID, ordinal, target.ChannelID, target.Model)] {
				continue
			}
			if ctx.Err() != nil {
				return "interrupted", "probe worker cancelled; reservations retained"
			}
			status, err := m.taskControl(ctx, *task)
			if err != nil {
				return "persistence_failed", "probe control state unavailable"
			}
			if status != "running" {
				if status == "permission_blocked" {
					return status, "batch creator no longer has an enabled administrator account"
				}
				return status, "probe batch control applied; in-flight usage retained"
			}
			m.mu.RLock()
			active := m.engine.Snapshot(entity.Key())
			revision := m.snapshot.Revision
			m.mu.RUnlock()
			if active.Epoch != state.Epoch || active.Manual || revision != snapshot.Revision {
				return "stale", "state epoch or configuration changed"
			}
			if !inspection && active.Phase != healthkit.Disabled && active.Phase != healthkit.Deprioritized {
				return "completed", "entity already available"
			}
			if !inspection && !manual && time.Now().Before(active.Since.Add(time.Duration(active.Rule.CooldownSeconds)*time.Second)) {
				return "cooldown", "recovery cooldown has not elapsed"
			}
			if !inspection && active.Recovery.RoundID == task.ID {
				if targetPassed(active.Recovery.Targets[target.key()], target.Policy.Recovery) {
					continue
				}
				if mode == "per_alias" {
					groupPassed := false
					for _, other := range targets {
						if other.LineID == target.LineID && other.Alias == target.Alias && targetPassed(active.Recovery.Targets[other.key()], other.Policy.Recovery) {
							groupPassed = true
						}
					}
					if groupPassed {
						continue
					}
				}
			}
			if reason := m.probeTargetBlockReason(entity, target, inspection); reason != "" {
				blockedReason = reason
				continue
			}
			if !manual && !inspection && (!target.Policy.Recovery.Enabled || !recoveryWindow(target.Policy.Recovery, time.Now())) {
				blockedReason = "candidate automatic recovery is disabled or outside its effective schedule"
				continue
			}
			if int64(target.Policy.Quality.MinOutputTokens) > snapshot.Config.Probes.normalized().MaxOutputTokens {
				blockedReason = "probe output cap is below a candidate minimum quality threshold"
				continue
			}
			// An ordinal includes the full semantic target identity. The same
			// physical provider used by two aliases is not a duplicate operation.
			if actual >= 1 {
				return "queued", "probe slice complete; remaining ordinals resume on a later worker tick"
			}
			reserved, err := m.reserveProbe(*task, entity, target.Model, target.ChannelID, ordinal, snapshot.Config.Probes, time.Now(), target)
			if err != nil {
				return "budget_blocked", err.Error()
			}
			actual++
			p := snapshot.Config.Probes.normalized()
			probeCtx, cancel := context.WithTimeout(ContextWithProbeLimits(ctx, ProbeLimits{MaxOutputTokens: p.MaxOutputTokens, InputTokenReserve: p.InputTokenReserve, ChannelFingerprint: reserved.CostChannelFingerprint}), time.Duration(target.Policy.Recovery.TimeoutSeconds)*time.Second)
			evidence := probe(probeCtx, target.ChannelID, target.Model)
			cancel()
			assessment := healthkit.Assess(qualityRule(target.Policy.Quality), evidence)
			if err := m.completeProbe(reserved, evidence, assessment.Outcome, assessment.Primary); err != nil {
				return "persistence_failed", "probe result unavailable; reservation retained"
			}
			task.NextRunAt = time.Now().Add(time.Duration(target.Policy.Recovery.ProbeIntervalMS) * time.Millisecond).UnixMilli()
			if !inspection {
				// Recheck every previously passing target: a concurrent independent
				// penalty must not leave stale evidence that revives this ancestor.
				for _, other := range targets {
					if targetPassed(active.Recovery.Targets[other.key()], other.Policy.Recovery) && m.probeTargetBlockReason(entity, other) != "" {
						return "stale", "previously passing candidate is no longer usable"
					}
				}
				if reason := m.probeTargetBlockReason(entity, target); reason != "" {
					return "stale", reason
				}
				endHealth, healthErr := m.beginHealthChange()
				if healthErr != nil {
					return "persistence_failed", "shared health coordination unavailable"
				}
				m.mu.Lock()
				if m.snapshot.Revision != snapshot.Revision {
					m.mu.Unlock()
					endHealth()
					return "stale", "configuration changed during probe"
				}
				for _, other := range targets {
					if other.key() == target.key() || targetPassed(active.Recovery.Targets[other.key()], other.Policy.Recovery) {
						if reason := m.probeHealthBlockReasonLocked(entity, other); reason != "" {
							m.mu.Unlock()
							endHealth()
							return "stale", reason
						}
					}
				}
				checkpoint := m.engine.SnapshotAll()
				result, event, err := m.engine.Recover(entity.Key(), healthkit.Probe{RoundID: task.ID, RequestID: reserved.ID, Epoch: state.Epoch, At: time.Now(), Outcome: assessment.Outcome, CoverageTarget: target.key(), CoverageTargets: coverage, Requirements: requirements, CoverageMode: mode, BypassCooldown: manual})
				if err != nil {
					m.mu.Unlock()
					endHealth()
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
				endHealth()
				if err != nil {
					return "persistence_failed", "health result could not be committed"
				}
				if event != nil {
					m.syncNativeHealth(result, false)
				}
				if result.Phase == healthkit.Available {
					return "recovered", "configured recovery coverage met: " + mode
				}
			}
			// The configured spacing is persisted, never slept on in this shared
			// worker. Other batches and automatic entities get a scheduling turn.
			return "queued", "probe slice complete; remaining ordinals resume on a later worker tick"
		}
	}
	if blockedReason != "" && actual == 0 {
		return "blocked", blockedReason
	}
	if inspection {
		return "completed", "inspection finished; health state unchanged"
	}
	return "failed", "configured recovery coverage not met: " + mode
}
