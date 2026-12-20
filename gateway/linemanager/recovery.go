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
	LineID      string
	Alias       string
	ChannelID   int
	Model       string
	Policy      EffectivePolicy
	manualOwner string
	recovering  bool
}

func (t recoveryTarget) key() string {
	return HealthEntity{Scope: "route_candidate", LineID: t.LineID, Alias: t.Alias, ChannelID: t.ChannelID, Model: t.Model}.Key()
}
func (t recoveryTarget) route() routekit.Target {
	return routekit.Target{LineID: t.LineID, Alias: t.Alias, ChannelID: t.ChannelID, Model: t.Model}
}
func recoveryTargets(cfg Config, e HealthEntity, inspectDisabled ...bool) []recoveryTarget {
	allowDisabled := len(inspectDisabled) > 0 && inspectDisabled[0] && e.Scope == "route_candidate"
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
					if (!model.Enabled && !allowDisabled) || (e.Model != "" && model.Name != e.Model) {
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
			// Preserve ordinal positions in tasks that started before an upgrade.
			// An empty entry cannot dispatch a probe or prevent another entry's recovery.
			if !matched && (e.Scope == "route_line" || e.Scope == "route_alias") {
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
func probeNativeAllowed(id int, manualOwner string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	channel := &model.Channel{}
	err := model.DB.WithContext(ctx).First(channel, "id = ?", id).Error
	if err != nil || channel.Key == "" {
		return false
	}
	if channel.Status == common.ChannelStatusManuallyDisabled {
		return manualOwner != "" && channel.GetOtherInfo()["status_reason"] == manualOwner
	}
	if channel.Status == common.ChannelStatusAutoDisabled {
		reason, _ := channel.GetOtherInfo()["status_reason"].(string)
		return strings.HasPrefix(reason, nativeHealthOwner)
	}
	return channel.Status == common.ChannelStatusEnabled
}

// Seed explicitly scheduled candidates even before their first user request.
func (m *Manager) seedConfiguredProbes(snapshot Snapshot) error {
	m.mu.RLock()
	done := m.probeSeedRevision == snapshot.Revision
	m.mu.RUnlock()
	if done {
		return nil
	}
	end, err := m.beginHealthChange()
	if err != nil {
		return err
	}
	defer end()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.snapshot.Revision != snapshot.Revision {
		return ErrConflict
	}
	var keys []string
	for _, line := range snapshot.Config.Routing.Lines {
		if !line.Enabled {
			continue
		}
		for _, pool := range line.Pools {
			for _, ch := range pool.Channels {
				if !ch.Enabled {
					continue
				}
				for _, mdl := range ch.Models {
					e := HealthEntity{Scope: "route_candidate", LineID: line.ID, Alias: pool.Alias, ChannelID: ch.ID, Model: mdl.Name}
					policy := snapshot.Config.PolicyFor(e.Target()).Recovery
					if !mdl.Enabled || !policy.Enabled || policy.Mode == "" {
						continue
					}
					m.healthEntities[e.Key()] = e
					keys = append(keys, e.Key())
				}
			}
		}
	}
	if len(keys) > 0 {
		if err := m.ensureHealthLocked(keys, time.Now()); err != nil {
			return err
		}
	}
	m.probeSeedRevision = snapshot.Revision
	return nil
}
func (m *Manager) runRecovery(ctx context.Context, probe func(context.Context, int, string) healthkit.Evidence) {
	m.runProbeBatches(ctx, probe)
	snapshot := m.Snapshot()
	if !snapshot.Config.AutomaticProbesPaused && m.seedConfiguredProbes(snapshot) != nil {
		return
	}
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
		availableCheck := record.Status == "available" && record.Scope == "route_candidate"
		if availableCheck {
			policy := snapshot.Config.policyForEntity(HealthEntity{Scope: record.Scope, LineID: record.LineID, Alias: record.Alias, ChannelID: record.ChannelID, Model: record.Model})
			if snapshot.Config.AutomaticProbesPaused || policy.Recovery.Mode == "" || !policy.Recovery.Enabled {
				continue
			}
		} else if record.Status != "disabled" && record.Status != "deprioritized" {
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
		// A yielded task keeps its reserved ordinals, so a restart cannot
		// repeat an already attempted provider call.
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
		if !manual && (snapshot.Config.AutomaticProbesPaused || !policy.Recovery.Enabled || !recoveryWindow(policy.Recovery, now)) {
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
		if state.Epoch != record.Epoch || m.snapshot.Revision != snapshot.Revision {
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
			m.publishRecordsLocked([]StateRecord{current})
		}
		m.mu.Unlock()
		endHealth()
		targets := recoveryTargets(snapshot.Config, entity)
		if !resuming {
			task = ProbeTask{ControllerEpoch: m.currentControllerEpoch(), ID: fmt.Sprintf("probe-%d-%x", time.Now().UnixNano(), state.Epoch), Key: record.Key, Epoch: state.Epoch, Revision: snapshot.Revision, CreatedAt: now.Unix(), Status: "running", Mode: "recovery", Manual: manual, Planned: recoveryPlan(targets)}
			if availableCheck {
				task.Mode = "check"
			}
			if err := m.healthTransaction(func(tx *gorm.DB) error { return tx.Create(&task).Error }); err != nil {
				common.SysError("line manager probe task: " + err.Error())
				continue
			}
		}
		status, reason := m.recoverTask(ctx, probe, snapshot, entity, state, targets, &task, manual)
		if err := m.finishProbeSlice(task, status, reason); err != nil {
			common.SysError("line manager probe finish: " + err.Error())
		}
	}
}

func (m *Manager) expireQueuedRecoveryTasks(revision int64) error {
	return m.healthTransaction(func(tx *gorm.DB) error {
		valid := tx.Model(&StateRecord{}).Select("1").Where(clause.Eq{Column: clause.Column{Table: (StateRecord{}).TableName(), Name: "key"}, Value: clause.Column{Table: (ProbeTask{}).TableName(), Name: "key"}}).Where(clause.Eq{Column: clause.Column{Table: (StateRecord{}).TableName(), Name: "epoch"}, Value: clause.Column{Table: (ProbeTask{}).TableName(), Name: "epoch"}}).Where("status IN ? OR (status = ? AND line_manager_probe_tasks.mode = ?)", []string{"disabled", "deprioritized"}, "available", "check")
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
	if !probeNativeAllowed(target.ChannelID, target.manualOwner) {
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
			if target.recovering {
				continue // Each overlapping manual disable still needs its own successful probe.
			}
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

// A probe establishes availability, independently of a real reply's quality limits.
// A complete visible reply also proves nonzero output when usage was omitted.
func assessProbe(e healthkit.Evidence, requireText bool) healthkit.Assessment {
	rule := healthkit.QualityRule{RequireText: requireText, EmptyIsFailure: true, MinOutputTokens: 1}
	if e.OutputTokens == nil && (e.UsageSource == "" || e.UsageSource == "unknown") && e.TextPresent {
		rule.MinOutputTokens = 0
	}
	return healthkit.Assess(rule, e)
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
func (m *Manager) recoverTask(ctx context.Context, probe func(context.Context, int, string) healthkit.Evidence, snapshot Snapshot, entity HealthEntity, state healthkit.State, targets []recoveryTarget, task *ProbeTask, manual bool) (string, string) {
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
	inspection := task.Mode == "inspection" || task.Mode == "check"
	recovering := state.Phase == healthkit.Disabled || state.Phase == healthkit.Deprioritized
	maxAttempts := 0
	for _, target := range targets {
		maxAttempts = max(maxAttempts, target.Policy.Recovery.Attempts)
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
			if active.Epoch != state.Epoch || revision != snapshot.Revision {
				return "stale", "state epoch or configuration changed"
			}
			if !inspection && !recovering {
				return "completed", "entity already available"
			}
			if !inspection && !manual && time.Now().Before(active.Since.Add(time.Duration(active.Rule.CooldownSeconds)*time.Second)) {
				return "cooldown", "recovery cooldown has not elapsed"
			}
			if recovering {
				target.recovering = true
				m.mu.RLock()
				channelKey := HealthEntity{Scope: "channel", ChannelID: target.ChannelID}.Key()
				if _, exists := m.states[channelKey]; exists {
					channelState := m.engine.Snapshot(channelKey)
					if channelState.Manual {
						target.manualOwner = fmt.Sprintf("%s%s:%d", nativeHealthOwner, channelKey, channelState.Epoch)
					}
				}
				m.mu.RUnlock()
			}
			if reason := m.probeTargetBlockReason(entity, target, inspection && !recovering); reason != "" {
				blockedReason = reason
				continue
			}
			if !manual && !inspection && (!target.Policy.Recovery.Enabled || !recoveryWindow(target.Policy.Recovery, time.Now())) {
				blockedReason = "candidate automatic recovery is disabled or outside its effective schedule"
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
			probeCtx, cancel := context.WithTimeout(ContextWithProbeLimits(ctx, ProbeLimits{ManualChannelOwner: target.manualOwner, MaxOutputTokens: p.MaxOutputTokens, InputTokenReserve: p.InputTokenReserve, ChannelFingerprint: reserved.CostChannelFingerprint}), time.Duration(target.Policy.Recovery.TimeoutSeconds)*time.Second)
			evidence := probe(probeCtx, target.ChannelID, target.Model)
			cancel()
			assessment := assessProbe(evidence, target.Policy.Quality.RequireText)
			if err := m.completeProbe(reserved, evidence, assessment.Outcome, assessment.Primary); err != nil {
				return "persistence_failed", "probe result unavailable; reservation retained"
			}
			task.NextRunAt = time.Now().Add(time.Duration(target.Policy.Recovery.ProbeIntervalMS) * time.Millisecond).UnixMilli()
			if recovering && task.Mode != "check" && !snapshot.Config.Maintenance && target.Policy.Recovery.Mode != "inspect" && !(inspection && target.Policy.Recovery.Mode != "") && (assessment.Outcome == healthkit.Success || target.Policy.Recovery.Mode == "restore") {
				status, err := m.taskControl(ctx, *task)
				if err != nil {
					return "persistence_failed", "probe control state unavailable"
				}
				if status != "running" {
					return status, "probe batch control applied; in-flight usage retained"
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
				if reason := m.probeHealthBlockReasonLocked(entity, target); reason != "" {
					m.mu.Unlock()
					endHealth()
					return "stale", reason
				}
				checkpoint := m.engine.SnapshotAll()
				// Unconfigured legacy targets retain their single-confirmation behavior.
				roundID := reserved.ID
				requirement := healthkit.RecoveryRequirement{Attempts: 1, Successes: 1}
				if target.Policy.Recovery.Mode == "restore" {
					roundID = task.ID + "/" + target.key()
					requirement = healthkit.RecoveryRequirement{Attempts: target.Policy.Recovery.Attempts, Successes: target.Policy.Recovery.Successes, Consecutive: target.Policy.Recovery.Consecutive}
				}
				targetKey := target.key()
				result, event, err := m.engine.Recover(entity.Key(), healthkit.Probe{
					AllowManualRecovery: state.Manual, RoundID: roundID, RequestID: reserved.ID, Epoch: state.Epoch,
					At: time.Now(), Outcome: assessment.Outcome, BypassCooldown: manual,
					CoverageTarget: targetKey, CoverageTargets: []string{targetKey},
					Requirements: map[string]healthkit.RecoveryRequirement{targetKey: requirement},
				})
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
					m.syncNativeHealth(result, state.Manual)
				}
				if result.Phase == healthkit.Available {
					return "recovered", "probe confirmed an available candidate"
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
	if inspection || snapshot.Config.Maintenance || snapshot.Config.policyForEntity(entity).Recovery.Mode == "inspect" {
		return "completed", "inspection finished"
	}
	return "failed", "no eligible candidate returned a valid probe reply"
}
