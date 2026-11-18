package linemanager

import (
	"context"
	"errors"
	"fmt"
	"html"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm/clause"
	"local/newapi/healthkit"
)

// StartWorker runs three bounded workers: state deadlines, mail, and probes.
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

func (m *Manager) runRecovery(ctx context.Context, probe func(context.Context, int, string) healthkit.Evidence) {
	snapshot := m.Snapshot()
	cfg := snapshot.Config
	now := time.Now()
	automaticAllowed := cfg.Recovery.Enabled && recoveryWindow(cfg.Recovery, now)
	for _, record := range m.States() {
		if ctx.Err() != nil {
			return
		}
		manualProbe := record.NextProbe == -1
		if !manualProbe && !automaticAllowed {
			continue
		}
		if (record.Status != "disabled" && record.Status != "deprioritized") || record.NextProbe > now.Unix() {
			continue
		}
		m.mu.Lock()
		if err := m.ensureHealthLocked([]string{record.Key}, now); err != nil {
			m.mu.Unlock()
			continue
		}
		state := m.engine.Snapshot(record.Key)
		if state.Manual || state.Epoch != record.Epoch {
			m.mu.Unlock()
			continue
		}
		m.mu.Unlock()
		channel, err := model.GetChannelById(record.ChannelID, true)
		if err != nil || channel.Status == common.ChannelStatusManuallyDisabled {
			continue
		}
		// An independently disabled native channel has a separate recovery owner.
		if channel.Status == common.ChannelStatusAutoDisabled {
			reason, _ := channel.GetOtherInfo()["status_reason"].(string)
			if !strings.HasPrefix(reason, nativeHealthOwner) {
				continue
			}
		}
		targets := recoveryModels(cfg, record.ChannelID, record.Model)
		if len(targets) == 0 {
			continue
		}
		// Reserve the next round before network I/O. A crash cannot continuously
		// restart the same failed target or bypass its configured interval.
		nextProbe := time.Now().Add(time.Duration(cfg.Recovery.IntervalSeconds) * time.Second).Unix()
		m.mu.Lock()
		current := m.states[record.Key]
		if current.Epoch != state.Epoch {
			m.mu.Unlock()
			continue
		}
		if err := m.db.Model(&StateRecord{}).Where(clause.Eq{Column: "key", Value: record.Key}).Where("epoch = ?", state.Epoch).Update("next_probe", nextProbe).Error; err != nil {
			m.mu.Unlock()
			continue
		}
		current.NextProbe = nextProbe
		m.states[record.Key] = current
		m.mu.Unlock()
		round := fmt.Sprintf("%s:%d:%d", record.Key, state.Epoch, time.Now().UnixNano())
		finished := false
		for attempt := 0; attempt < cfg.Recovery.Attempts && !finished; attempt++ {
			for _, name := range targets {
				if ctx.Err() != nil {
					return
				}
				m.mu.RLock()
				active := m.engine.Snapshot(record.Key)
				m.mu.RUnlock()
				if active.Epoch != state.Epoch || active.Manual || (active.Phase != healthkit.Disabled && active.Phase != healthkit.Deprioritized) {
					finished = true
					break
				}
				if active.Recovery.RoundID == round {
					progress := active.Recovery.Targets[name]
					if progress != nil {
						count := progress.Successes
						if cfg.Recovery.Consecutive {
							count = progress.Streak
						}
						if count >= cfg.Recovery.Successes {
							continue
						}
					}
				}
				// Native manual state is rechecked before every real probe.
				live, err := model.GetChannelById(record.ChannelID, false)
				if err != nil || live.Status == common.ChannelStatusManuallyDisabled {
					finished = true
					break
				}
				probeCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.Recovery.TimeoutSeconds)*time.Second)
				evidence := probe(probeCtx, record.ChannelID, name)
				cancel()
				assessment := healthkit.Assess(qualityRule(cfg.Quality), evidence)
				m.mu.Lock()
				checkpoint := m.engine.SnapshotAll()
				// Publishing any new revision invalidates this entire probe round.
				if m.snapshot.Revision != snapshot.Revision {
					m.mu.Unlock()
					finished = true
					break
				}
				result, event, err := m.engine.Recover(record.Key, healthkit.Probe{RoundID: round, RequestID: fmt.Sprintf("%s:%d:%s", round, attempt, name), Epoch: state.Epoch, At: time.Now(), Outcome: assessment.Outcome, CoverageTarget: name, CoverageTargets: targets, BypassCooldown: manualProbe})
				if err != nil {
					m.mu.Unlock()
					if !errors.Is(err, healthkit.ErrStaleEpoch) && !errors.Is(err, healthkit.ErrCooldown) {
						common.SysError("line manager recovery: " + err.Error())
					}
					finished = true
					break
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
					common.SysError("line manager recovery persistence: " + err.Error())
					finished = true
					break
				}
				if event != nil {
					m.syncNativeHealth(result, false)
				}
				if result.Phase == healthkit.Available {
					finished = true
					break
				}
			}
		}
	}
}

var incidentSecrets = regexp.MustCompile(`(?i)(bearer\s+|api[_-]?key[=: ]+|authorization[=: ]+)[^\s,;]+|sk-[a-z0-9_-]{8,}`)

type healthIncidentDetail struct {
	healthkit.Event
	Affected         []string       `json:"affected"`
	Recovery         RecoveryConfig `json:"recovery"`
	ResponseBoundary string         `json:"response_boundary"`
}

func affectedRoutes(cfg Config, key string) []string {
	id, name, err := parseHealthKey(key)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, line := range cfg.Routing.Lines {
		for _, pool := range line.Pools {
			for _, channel := range pool.Channels {
				if channel.ID != id {
					continue
				}
				matches := name == ""
				for _, candidate := range channel.Models {
					matches = matches || candidate.Name == name
				}
				if matches {
					seen[line.ID+"/"+pool.Alias] = true
				}
			}
		}
	}
	result := []string{}
	for route := range seen {
		result = append(result, route)
	}
	sort.Strings(result)
	return result
}

func safeIncidentText(text string) string {
	text = incidentSecrets.ReplaceAllString(text, "[REDACTED]")
	runes := []rune(text)
	if len(runes) > 500 {
		text = string(runes[:500]) + "…"
	}
	return text
}

func (m *Manager) RecordSwitch(requestID string, previous, current Attempt) {
	if previous.Success || (previous.ChannelID == current.ChannelID && previous.Model == current.Model) {
		return
	}
	previous.Error = safeIncidentText(previous.Error)
	current.Error = safeIncidentText(current.Error)
	detail, _ := common.Marshal(struct {
		Previous  Attempt `json:"previous"`
		Current   Attempt `json:"current"`
		Statement string  `json:"statement"`
	}{previous, current, "同一请求发生实际候选切换；本次尝试结果单独列出，不代表之后的最终请求结果。"})
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg := m.snapshot.Config.Notifications
	incident := Incident{CreatedAt: time.Now().Unix(), Kind: "request_switch", Key: fmt.Sprintf("channel:%d", previous.ChannelID), RequestID: requestID, Detail: LargeText(detail), Delivery: "disabled", NextAttempt: time.Now().Unix()}
	if cfg.Enabled && len(cfg.Recipients) > 0 {
		recipients, _ := common.Marshal(cfg.Recipients)
		incident.Recipients = string(recipients)
		incident.Delivery = "pending"
	}
	if err := m.db.Create(&incident).Error; err != nil {
		common.SysError("line manager switch incident: " + err.Error())
	}
}

func incidentMail(incident Incident) (string, string) {
	title := "【New API 线路管理】" + incident.Kind + " · " + incident.Key
	var event healthkit.Event
	body := "<p>事件：" + html.EscapeString(incident.Kind) + "</p><p>对象：" + html.EscapeString(incident.Key) + "</p>"
	if common.UnmarshalJsonStr(string(incident.Detail), &event) == nil && event.Kind != "" {
		comparison := "成功率 <"
		numerator := event.Successes
		if event.Rule.Comparison == healthkit.FailureAtLeast {
			comparison = "失败率 ≥"
			numerator = event.Failures
		}
		body += fmt.Sprintf("<p>状态：%s → %s。原因：%s。</p><p>统计：成功 %d，失败 %d，有效样本 %d；判定 %s %.2f%%，本次分子 %d；最小样本 %d，窗口 %d 秒，规则版本 %d，状态代次 %d。</p>", html.EscapeString(string(event.Before)), html.EscapeString(string(event.After)), html.EscapeString(event.Reason), event.Successes, event.Failures, event.ValidSamples, comparison, event.Rule.Threshold*100, numerator, event.Rule.MinSamples, event.Rule.WindowSeconds, event.Rule.Version, event.Epoch)
		var detail healthIncidentDetail
		if common.UnmarshalJsonStr(string(incident.Detail), &detail) == nil {
			body += "<p>当前配置引用范围：" + html.EscapeString(strings.Join(detail.Affected, "、")) + "。</p><p>" + html.EscapeString(detail.ResponseBoundary) + "</p>"
			mode := "本轮累计"
			if detail.Recovery.Consecutive {
				mode = "连续"
			}
			if detail.Recovery.Enabled {
				body += fmt.Sprintf("<p>恢复检测：%s %02d:00–%02d:00，每 %d 秒安排一轮；每目标最多 %d 次，%s成功 %d 次达标，覆盖当前配置全部目标模型。冷却 %d 秒。人工停用不参与自动恢复。</p>", html.EscapeString(detail.Recovery.Timezone), detail.Recovery.StartHour, detail.Recovery.EndHour, detail.Recovery.IntervalSeconds, detail.Recovery.Attempts, mode, detail.Recovery.Successes, event.Rule.CooldownSeconds)
			} else {
				body += "<p>自动恢复检测当前关闭；可在后台明确发起手动探测或强制启用。强制不会绕过人工停用、原生权限或失效凭据。</p>"
			}
		}
	} else {
		var detail struct {
			Previous Attempt `json:"previous"`
			Current  Attempt `json:"current"`
		}
		if common.UnmarshalJsonStr(string(incident.Detail), &detail) == nil {
			body += fmt.Sprintf("<p>原候选：渠道 %d / %s；第 %d 次尝试，HTTP %d，质量 %s，错误：%s。</p><p>实际切换至：渠道 %d / %s；第 %d 次尝试，成功=%t，已写响应=%t，质量=%s。</p>", detail.Previous.ChannelID, html.EscapeString(detail.Previous.Model), detail.Previous.Number, detail.Previous.Status, html.EscapeString(detail.Previous.Quality), html.EscapeString(safeIncidentText(detail.Previous.Error)), detail.Current.ChannelID, html.EscapeString(detail.Current.Model), detail.Current.Number, detail.Current.Success, detail.Current.ResponseWritten, html.EscapeString(detail.Current.Quality))
		}
	}
	body += "<p>请求标识：" + html.EscapeString(incident.RequestID) + "。请登录管理后台查看完整尝试日志、影响模型及恢复状态。该通知不包含直接启用链接。</p>"
	return title, body
}

// Delivery is at-least-once: an SMTP acknowledgement lost after sending can
// produce a duplicate. It is never described as exactly-once delivery.
func (m *Manager) deliverOneIncident() {
	cfg := m.Snapshot().Config.Notifications
	if !cfg.Enabled {
		return
	}
	var incident Incident
	now := time.Now()
	// A process may die after claiming an item but before recording delivery.
	// Expired claims are retried; a previously accepted message can duplicate.
	if err := m.db.Model(&Incident{}).Where("delivery = ? AND next_attempt <= ?", "sending", now.Unix()).Update("delivery", "pending").Error; err != nil {
		return
	}
	err := m.db.Where("delivery = ? AND next_attempt <= ?", "pending", now.Unix()).Order("id ASC").First(&incident).Error
	if err != nil {
		return
	}
	claim := m.db.Model(&Incident{}).Where("id = ? AND delivery = ?", incident.ID, "pending").Updates(map[string]any{"delivery": "sending", "next_attempt": now.Add(5 * time.Minute).Unix()})
	if claim.Error != nil || claim.RowsAffected != 1 {
		return
	}
	var recipients []string
	if err = common.UnmarshalJsonStr(incident.Recipients, &recipients); err != nil {
		_ = m.db.Model(&Incident{}).Where("id = ?", incident.ID).Updates(map[string]any{"delivery": "failed", "last_error": "invalid recipient snapshot"}).Error
		return
	}
	allowed := map[string]bool{}
	for _, recipient := range cfg.Recipients {
		allowed[recipient] = true
	}
	active := []string{}
	for _, recipient := range recipients {
		if allowed[recipient] {
			active = append(active, recipient)
		}
	}
	if len(active) == 0 {
		_ = m.db.Model(&Incident{}).Where("id = ?", incident.ID).Update("delivery", "cancelled").Error
		return
	}
	subject, body := incidentMail(incident)
	err = common.SendEmail(subject, strings.Join(active, ";"), body)
	updates := map[string]any{"tries": incident.Tries + 1, "delivery": "sent", "last_error": ""}
	if err != nil {
		updates["last_error"] = safeIncidentText(err.Error())
		updates["delivery"] = "pending"
		if incident.Tries+1 >= cfg.MaxRetries {
			updates["delivery"] = "failed"
		}
		shift := incident.Tries
		if shift > 8 {
			shift = 8
		}
		updates["next_attempt"] = time.Now().Add(time.Duration(1<<uint(shift)) * 30 * time.Second).Unix()
	}
	if err = m.db.Model(&Incident{}).Where("id = ?", incident.ID).Updates(updates).Error; err != nil {
		common.SysError("line manager mail outbox: " + err.Error())
	}
}
