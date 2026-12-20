package linemanager

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/mail"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

type NotificationGroup struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Enabled    bool     `json:"enabled"`
	Recipients []string `json:"recipients"`
	Events     []string `json:"events"`
}

// Incident remains the immutable state/switch evidence. Cases, logical messages,
// and SMTP attempts are separate so mail aggregation never removes evidence.
type NotificationCase struct {
	ID             string `gorm:"primaryKey;size:64" json:"id"`
	Identity       string `gorm:"index;size:64" json:"-"`
	EntityKey      string `gorm:"type:text" json:"entity_key"`
	RuleVersion    int64  `json:"rule_version"`
	ActiveEpoch    uint64 `json:"active_epoch"`
	Status         string `gorm:"size:30" json:"status"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
	LastEventID    uint64 `json:"last_event_id"`
	EventCount     int64  `json:"event_count"`
	DetailsExpired bool   `json:"details_expired"`
}
type NotificationCaseEvent struct {
	IncidentID uint64 `gorm:"primaryKey;autoIncrement:false" json:"incident_id"`
	CaseID     string `gorm:"index;size:64" json:"case_id"`
}
type Notification struct {
	MailClass    string    `gorm:"size:16;index" json:"mail_class,omitempty"`
	SwitchDigest bool      `json:"switch_digest,omitempty"`
	ID           uint64    `gorm:"primaryKey" json:"id"`
	CaseID       string    `gorm:"index;size:64" json:"case_id"`
	GroupID      string    `gorm:"size:64" json:"group_id"`
	CreatedAt    int64     `json:"created_at"`
	DueAt        int64     `gorm:"index" json:"due_at"`
	Status       string    `gorm:"index;size:30" json:"status"`
	EventCount   int64     `json:"event_count"`
	Tries        int       `json:"tries"`
	LastError    string    `gorm:"type:text" json:"last_error"`
	Recipients   LargeText `json:"-"`
	ResendOf     uint64    `json:"resend_of"`
	ActorID      int       `json:"actor_id"`
	Note         string    `gorm:"type:text" json:"note"`
}
type NotificationEvent struct {
	ID             string `gorm:"primaryKey;size:64" json:"-"`
	NotificationID uint64 `gorm:"index" json:"notification_id"`
	IncidentID     uint64 `gorm:"index" json:"incident_id"`
}
type NotificationDelivery struct {
	ID             uint64    `gorm:"primaryKey" json:"id"`
	NotificationID uint64    `gorm:"index" json:"notification_id"`
	TryNumber      int       `json:"try_number"`
	StartedAt      int64     `gorm:"index" json:"started_at"`
	FinishedAt     int64     `json:"finished_at"`
	Status         string    `gorm:"index;size:30" json:"status"`
	Error          string    `gorm:"type:text" json:"error"`
	Recipients     LargeText `json:"-"`
}
type NotificationCursor struct {
	ID     int `gorm:"primaryKey;autoIncrement:false"`
	LastID uint64
}
type NotificationResend struct {
	ID             string `gorm:"primaryKey;size:64"`
	SourceID       uint64
	NotificationID uint64
}

// A durable event ID makes an uncertain DB commit and subsequent disk replay
// idempotent without conflating separate attempts within the same request.
type IncidentReceipt struct {
	ID          string `gorm:"primaryKey;size:64"`
	IncidentID  uint64
	Fingerprint string `gorm:"size:64"`
}
type NotificationCaseEpoch struct {
	ID     string `gorm:"primaryKey;size:64"`
	CaseID string `gorm:"index;size:64"`
}

func (IncidentReceipt) TableName() string       { return "line_manager_incident_receipts" }
func (NotificationCaseEpoch) TableName() string { return "line_manager_notification_case_epochs" }

func (NotificationCase) TableName() string      { return "line_manager_notification_cases" }
func (NotificationCaseEvent) TableName() string { return "line_manager_notification_case_events" }
func (Notification) TableName() string          { return "line_manager_notifications" }
func (NotificationEvent) TableName() string     { return "line_manager_notification_events" }
func (NotificationDelivery) TableName() string  { return "line_manager_notification_deliveries" }
func (NotificationCursor) TableName() string    { return "line_manager_notification_cursors" }
func (NotificationResend) TableName() string    { return "line_manager_notification_resends" }
func notificationModels() []any {
	return []any{&MailImpactState{}, &NotificationCase{}, &NotificationCaseEvent{}, &Notification{}, &NotificationEvent{}, &NotificationDelivery{}, &NotificationCursor{}, &NotificationResend{}, &IncidentReceipt{}, &NotificationCaseEpoch{}}
}

var notificationEventKinds = []string{"service_impact", "automatic_penalty", "request_switch", "no_backup", "recovered", "force_enabled", "force_cancelled", "force_expired", "manual_disable", "manual_enable", "statistics_restarted", "probe_requested"}

func canonicalNotificationEvent(kind string) string {
	switch kind {
	case "disabled":
		return "automatic_penalty"
	case "fault_switch":
		return "request_switch"
	default:
		return kind
	}
}

// NormalizeNotificationSubscriptions migrates the two historical UI aliases.
// Unknown names are kept so validation can report them, never silently removed.
func NormalizeNotificationSubscriptions(cfg *Config) {
	normalize := func(events []string) []string {
		result := make([]string, 0, len(events))
		for _, event := range events {
			event = canonicalNotificationEvent(event)
			if !slices.Contains(result, event) {
				result = append(result, event)
			}
		}
		return result
	}
	cfg.Notifications.Events = normalize(cfg.Notifications.Events)
	for i := range cfg.Notifications.Groups {
		cfg.Notifications.Groups[i].Events = normalize(cfg.Notifications.Groups[i].Events)
	}
}
func notificationSubscribed(events []string, kind string) bool {
	if kind == "probe_completed" {
		kind = "probe_requested"
	}
	if len(events) == 0 {
		return true
	}
	for _, event := range events {
		if canonicalNotificationEvent(event) == kind {
			return true
		}
	}
	return false
}

func validateNotifications(cfg NotificationsConfig) error {
	if cfg.DigestSeconds < 0 || cfg.DigestSeconds > 604800 || cfg.FailureWindowSeconds < 0 || cfg.FailureWindowSeconds > 3600 || cfg.FailureMinRequests < 0 || cfg.FailureMinRequests > 10000 || cfg.FailurePercent < 0 || cfg.FailurePercent > 100 {
		return errors.New("invalid notification impact thresholds or digest interval")
	}
	if cfg.MaxRetries < 1 || cfg.MaxRetries > 20 || len(cfg.Groups) > 20 || cfg.MergeWindowSeconds < 0 || cfg.MergeWindowSeconds > 86400 || cfg.MaxPerMinute < 0 || cfg.MaxPerMinute > 120 {
		return errors.New("invalid notification retries, groups, merge window or rate limit")
	}
	groups := append([]NotificationGroup{{ID: "default", Enabled: true, Recipients: cfg.Recipients, Events: cfg.Events}}, cfg.Groups...)
	seen := map[string]bool{}
	active := false
	for _, group := range groups {
		if !regexp.MustCompile(`^[a-z0-9_-]{1,64}$`).MatchString(group.ID) || seen[group.ID] || len(group.Name) > 120 || len(group.Recipients) > 20 || len(group.Events) > 50 {
			return errors.New("invalid notification group")
		}
		seen[group.ID] = true
		for _, event := range group.Events {
			if !slices.Contains(notificationEventKinds, canonicalNotificationEvent(event)) {
				return fmt.Errorf("unknown notification event subscription: %s", safeIncidentText(event))
			}
		}
		for _, address := range group.Recipients {
			parsed, err := mail.ParseAddress(address)
			if err != nil || parsed.Address != address || strings.ContainsAny(address, "\r\n;") {
				return errors.New("invalid notification email address")
			}
		}
		active = active || group.Enabled && len(group.Recipients) > 0
	}
	if cfg.Enabled && !active {
		return errors.New("notifications require recipients")
	}
	return nil
}
func notificationGroups(cfg NotificationsConfig, kind string) []NotificationGroup {
	groups := []NotificationGroup{}
	if !cfg.Enabled {
		return groups
	}
	all := append([]NotificationGroup{{ID: "default", Name: "default", Enabled: true, Recipients: cfg.Recipients, Events: cfg.Events}}, cfg.Groups...)
	for _, g := range all {
		if g.Enabled && len(g.Recipients) > 0 && notificationSubscribed(g.Events, kind) {
			groups = append(groups, g)
		}
	}
	return groups
}
func prepareIncident(incident *Incident, cfg NotificationsConfig) error {
	groups := notificationGroups(cfg, incident.Kind)
	if len(groups) == 0 {
		incident.Delivery = "disabled"
		return nil
	}
	payload, err := common.Marshal(groups)
	if err != nil {
		return err
	}
	incident.Recipients = string(payload)
	incident.Delivery = "pending"
	return nil
}
func decodeIncidentGroups(payload string) ([]NotificationGroup, error) {
	var groups []NotificationGroup
	if err := common.UnmarshalJsonStr(payload, &groups); err == nil {
		return groups, nil
	}
	var recipients []string
	if err := common.UnmarshalJsonStr(payload, &recipients); err != nil {
		return nil, err
	}
	return []NotificationGroup{{ID: "default", Enabled: true, Recipients: recipients}}, nil
}

var incidentSecrets = regexp.MustCompile(`(?i)(bearer\s+|(?:api[_-]?key|authorization|access[_-]?token|token|key|secret|password)["']?\s*[=:]\s*["']?)[^\s,;"'&]+|sk-[a-z0-9_-]{8,}`)

type healthIncidentDetail struct {
	Entity HealthEntity `json:"entity"`
	healthkit.Event
	Affected         []string       `json:"affected"`
	Recovery         RecoveryConfig `json:"recovery"`
	ResponseBoundary string         `json:"response_boundary"`
}

func affectedRoutes(cfg Config, key string) []string {
	id, name, err := parseHealthKey(key)
	seen := map[string]bool{}
	for _, line := range cfg.Routing.Lines {
		for _, pool := range line.Pools {
			for _, channel := range pool.Channels {
				if err != nil {
					for _, candidate := range channel.Models {
						for _, entity := range cfg.HealthEntities(routekit.Target{LineID: line.ID, Alias: pool.Alias, ChannelID: channel.ID, Model: candidate.Name}) {
							if entity.Key() == key {
								seen[line.ID+"/"+pool.Alias] = true
							}
						}
					}
					continue
				}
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

// SanitizeDiagnosticMessage is shared by managed probes before persisted errors
// leave the native adapter boundary. It never returns a full upstream payload.
func SanitizeDiagnosticMessage(message string) string { return safeIncidentText(message) }

func (m *Manager) RecordSwitch(requestID string, previous, current Attempt) {
	key := fmt.Sprintf("model:%d:%s", previous.ChannelID, previous.Model)
	m.mu.RLock()
	state := m.engine.Snapshot(key)
	revision := m.snapshot.Revision
	m.mu.RUnlock()
	m.RecordSwitchWithContext(requestID, previous, current, key, state.Epoch, revision)
}

func (m *Manager) RecordSwitchWithContext(requestID string, previous, current Attempt, entityKey string, epoch uint64, revision int64) {
	if previous.Success || (previous.ChannelID == current.ChannelID && previous.Model == current.Model && previous.LineID == current.LineID) {
		return
	}
	previous.Error = safeIncidentText(previous.Error)
	current.Error = safeIncidentText(current.Error)
	detail, _ := common.Marshal(struct {
		Previous    Attempt `json:"previous"`
		Current     Attempt `json:"current"`
		Statement   string  `json:"statement"`
		EntityKey   string  `json:"entity_key"`
		Epoch       uint64  `json:"epoch"`
		RuleVersion int64   `json:"rule_version"`
	}{previous, current, "同一请求发生实际候选切换；本次尝试结果单独列出，不代表之后的最终请求结果。", entityKey, epoch, revision})
	lock := m.relayLock()
	lock.RLock()
	cfg := m.snapshot.Config.Notifications
	lock.RUnlock()
	incident := Incident{CreatedAt: time.Now().Unix(), Kind: "request_switch", Key: entityKey, RequestID: requestID, Detail: LargeText(detail), Delivery: "disabled", NextAttempt: time.Now().Unix()}
	if err := prepareIncident(&incident, cfg); err != nil {
		common.SysError("line manager switch notification: " + err.Error())
		return
	}
	eventID := notificationHash(fmt.Sprintf("switch:%s:%d:%d:%s:%s:%d:%d:%s:%s", requestID, previous.Number, previous.ChannelID, previous.LineID, previous.Model, current.Number, current.ChannelID, current.LineID, current.Model))
	if err := m.submitIncident(eventID, incident); err != nil {
		common.SysError("line manager switch incident: " + err.Error())
	}
}

// RecordNoBackup is an escalation, not an ordinary round-robin selection.
func (m *Manager) RecordNoBackup(requestID, key, reason string) {
	m.mu.RLock()
	state := m.engine.Snapshot(key)
	revision := m.snapshot.Revision
	m.mu.RUnlock()
	m.RecordNoBackupWithContext(requestID, key, reason, state.Epoch, revision)
}
func (m *Manager) RecordNoBackupWithContext(requestID, key, reason string, epoch uint64, revision int64) {
	lock := m.relayLock()
	lock.RLock()
	cfg := m.snapshot.Config.Notifications
	lock.RUnlock()
	detail, _ := common.Marshal(struct {
		EntityKey   string `json:"entity_key"`
		Epoch       uint64 `json:"epoch"`
		RuleVersion int64  `json:"rule_version"`
		Reason      string `json:"reason"`
	}{key, epoch, revision, safeIncidentText(reason)})
	incident := Incident{CreatedAt: time.Now().Unix(), Kind: "no_backup", Key: key, RequestID: requestID, Detail: LargeText(detail), NextAttempt: time.Now().Unix()}
	if err := prepareIncident(&incident, cfg); err != nil {
		common.SysError("line manager no-backup notification: " + err.Error())
		return
	}
	eventID := notificationHash("no_backup:" + requestID)
	if err := m.submitIncident(eventID, incident); err != nil {
		common.SysError("line manager no-backup event: " + err.Error())
	}
}

func (m *Manager) restoreIncident(eventID string, incident Incident) error {
	if len(eventID) != 64 || !slices.Contains(notificationEventKinds, incident.Kind) || incident.RequestID == "" {
		return fmt.Errorf("%w: invalid durable incident identity", ErrDiagnosticConflict)
	}
	fingerprint := notificationHash(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s", incident.Kind, incident.Key, incident.RequestID, incident.Detail, incident.Recipients))
	return m.diagnosticTransaction(func(tx *gorm.DB) error {
		if err := m.controllerFence(tx); err != nil {
			return err
		}
		receipt := IncidentReceipt{ID: eventID, Fingerprint: fingerprint}
		claim := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&receipt)
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			if err := tx.First(&receipt, "id = ?", eventID).Error; err != nil {
				return err
			}
			if receipt.Fingerprint != fingerprint {
				return fmt.Errorf("%w: durable incident identity already has different evidence", ErrDiagnosticConflict)
			}
			return nil
		}
		incident.ID = 0
		if err := tx.Create(&incident).Error; err != nil {
			return err
		}
		return tx.Model(&IncidentReceipt{}).Where("id = ?", eventID).Update("incident_id", incident.ID).Error
	})
}
func (m *Manager) persistIncident(eventID string, incident Incident) error {
	if err := m.restoreIncident(eventID, incident); err == nil {
		return nil
	}
	return m.enqueueSpool(traceSpoolEnvelope{Version: 2, Kind: "incident", EventID: eventID, CreatedAt: time.Now().Unix(), Incident: &incident, Recipients: incident.Recipients}, "")
}

type switchAttempts struct {
	Previous *Attempt `json:"previous"`
	Current  *Attempt `json:"current"`
}

var mailDescriptions = map[string]string{
	"probe_completed": "探测结果", "service_impact": "需要人工处理",
	"automatic_penalty": "触发自动处置", "no_backup": "请求无法继续重试", "recovered": "恢复探测通过",
	"force_enabled": "已强制启用", "force_cancelled": "已取消强制启用", "force_expired": "强制启用已到期",
	"manual_deprioritize": "管理员降权", "manual_disable": "管理员停用", "manual_enable": "管理员启用", "statistics_restarted": "已重建统计窗口",
	"probe_requested": "已发起探测", "request_switch": "请求换线",
	"available": "可用", "deprioritized": "已降低优先级", "disabled": "已停用", "forced": "强制启用",
	"instant_failure": "命中即时失败规则", "success_below_threshold": "成功率低于阈值", "failure_at_least_threshold": "失败率达到阈值",
	"administrator_override": "管理员强制启用", "fresh_sample_epoch": "重新开始采样", "probe_success_threshold": "恢复探测达到成功条件",
	"incomplete_window_discarded": "统计窗口不完整，已重新采样", "explicit_disable": "管理员停用", "administrator_enable": "管理员启用",
	"output_tokens_below_minimum": "输出 token 数低于下限", "output_tokens_above_maximum": "输出 token 数超过上限",
	"usage_unknown": "无法确认用量", "first_text_too_slow": "首段正文返回过慢", "empty_response": "回复为空",
	"upstream_error": "上游返回错误", "caller_error": "调用方错误", "cancelled": "请求已取消", "insufficient_evidence": "缺少质量判定数据",
	"line_deadline":                       "线路总时限已耗尽",
	"all configured routes are exhausted": "可用候选已耗尽", "total attempt budget exhausted": "已用完本次请求的尝试次数",
}

func mailDescription(value string) string {
	if label := mailDescriptions[value]; label != "" {
		return label
	}
	return safeIncidentText(value)
}

func attemptMailFacts(a Attempt) string {
	var facts []string
	if a.UpstreamStatus > 0 {
		facts = append(facts, fmt.Sprintf("上游 HTTP %d", a.UpstreamStatus))
	}
	if a.Status > 0 && a.Status != a.UpstreamStatus {
		facts = append(facts, fmt.Sprintf("网关记录 HTTP %d", a.Status))
	}
	if a.ElapsedMS > 0 {
		facts = append(facts, fmt.Sprintf("耗时 %d ms", a.ElapsedMS))
	}
	if a.QualityReason != "" {
		facts = append(facts, mailDescription(a.QualityReason))
	}
	if a.ErrorCode != "" {
		facts = append(facts, safeIncidentText(a.ErrorCode))
	}
	if a.Error != "" {
		facts = append(facts, safeIncidentText(a.Error))
	}
	return strings.Join(facts, "，")
}

func mailCandidate(a Attempt) string {
	var parts []string
	if a.LineID != "" {
		parts = append(parts, "线路 "+a.LineID)
	}
	if a.ChannelID > 0 {
		channel := fmt.Sprintf("渠道 %d", a.ChannelID)
		if a.ChannelName != "" {
			channel += "（" + a.ChannelName + "）"
		}
		parts = append(parts, channel)
	}
	if a.Model != "" {
		parts = append(parts, a.Model)
	}
	if len(parts) == 0 {
		return "候选资料缺失"
	}
	return strings.Join(parts, " / ")
}

func incidentMail(incident Incident) (string, string) {
	title := "【New API 线路管理】" + mailDescription(incident.Kind) + " · " + incident.Key
	var event healthkit.Event
	body := "<p>事件：" + html.EscapeString(mailDescription(incident.Kind)) + "</p><p>对象：" + html.EscapeString(incident.Key) + "</p>"
	if common.UnmarshalJsonStr(string(incident.Detail), &event) == nil && event.Kind != "" {
		comparison := "成功率 <"
		numerator := event.Successes
		if event.Rule.Comparison == healthkit.FailureAtLeast {
			comparison = "失败率 ≥"
			numerator = event.Failures
		}
		body += fmt.Sprintf("<p>状态：%s → %s。原因：%s。</p><p>统计：成功 %d，失败 %d，有效样本 %d；判定 %s %.2f%%，本次分子 %d；最小样本 %d，窗口 %d 秒，规则版本 %d，状态代次 %d。</p>", html.EscapeString(mailDescription(string(event.Before))), html.EscapeString(mailDescription(string(event.After))), html.EscapeString(mailDescription(event.Reason)), event.Successes, event.Failures, event.ValidSamples, comparison, event.Rule.Threshold*100, numerator, event.Rule.MinSamples, event.Rule.WindowSeconds, event.Rule.Version, event.Epoch)
		var detail healthIncidentDetail
		if common.UnmarshalJsonStr(string(incident.Detail), &detail) == nil {
			if len(detail.Affected) > 0 {
				title = "【New API 线路管理】" + mailDescription(incident.Kind) + " · " + strings.Join(detail.Affected, "、")
			}
			body += "<p>当前配置引用范围：" + html.EscapeString(strings.Join(detail.Affected, "、")) + "。</p><p>" + html.EscapeString(detail.ResponseBoundary) + "</p>"
			if detail.Recovery.Enabled {
				body += fmt.Sprintf("<p>%s %02d:00–%02d:00，每 %d 秒安排一轮恢复检测，每个候选最多探测 %d 次。任一可用候选返回一次有效回复即可恢复本次探测的目标。冷却时间为 %d 秒。人工停用须由管理员解除。</p>", html.EscapeString(detail.Recovery.Timezone), detail.Recovery.StartHour, detail.Recovery.EndHour, detail.Recovery.IntervalSeconds, detail.Recovery.Attempts, event.Rule.CooldownSeconds)
			} else {
				body += "<p>自动恢复检测当前关闭；可在后台明确发起手动探测或强制启用。强制不会绕过人工停用、原生权限或失效凭据。</p>"
			}
		}
	} else if incident.Kind == "no_backup" {
		var detail struct {
			Reason string `json:"reason"`
		}
		_ = common.UnmarshalJsonStr(string(incident.Detail), &detail)
		if detail.Reason != "" {
			title = "【New API 线路管理】请求无法继续重试 · " + mailDescription(detail.Reason)
			body += "<p>停止原因：" + html.EscapeString(mailDescription(detail.Reason)) + "</p>"
		}
	} else if incident.Kind == "request_switch" {
		var detail switchAttempts
		if common.UnmarshalJsonStr(string(incident.Detail), &detail) == nil && detail.Previous != nil && detail.Current != nil {
			from, to := mailCandidate(*detail.Previous), mailCandidate(*detail.Current)
			outcome := "切换后本次尝试失败"
			if detail.Current.Success {
				outcome = "切换后本次尝试成功"
			}
			title = "【New API 线路管理】" + outcome + " · " + from + " → " + to
			body = "<p>" + outcome + "</p>"
			if detail.Previous.Alias != "" {
				body += "<p>请求模型：" + html.EscapeString(detail.Previous.Alias) + "</p>"
			}
			for _, row := range []struct {
				label string
				step  *Attempt
			}{{"原候选", detail.Previous}, {"切换至", detail.Current}} {
				body += "<p>" + row.label + "：" + html.EscapeString(mailCandidate(*row.step))
				if row.step.Number > 0 {
					body += fmt.Sprintf("（第 %d 次尝试）", row.step.Number)
				}
				if facts := attemptMailFacts(*row.step); facts != "" {
					body += "<br>" + html.EscapeString(facts)
				}
				body += "</p>"
			}
		} else {
			title = "【New API 线路管理】请求换线 · 尝试详情缺失"
			body = "<p>已记录换线，缺少完整的候选或结果信息。</p>"
		}
	}
	if incident.RequestID != "" {
		body += "<p>请求标识：" + html.EscapeString(incident.RequestID) + "</p>"
	}
	title = strings.Join(strings.Fields(title), " ")

	return title, body
}

func notificationHash(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) }

// Cases follow a concrete entity/rule epoch. Explicit epoch transitions link
// penalty, recovery and override; unknown historical context stays separate.
func associateNotificationCase(tx *gorm.DB, event Incident) (NotificationCase, error) {
	var detail struct {
		EntityKey   string          `json:"entity_key"`
		Epoch       uint64          `json:"epoch"`
		RuleVersion int64           `json:"rule_version"`
		Rule        healthkit.Rule  `json:"rule"`
		Before      healthkit.Phase `json:"before"`
		After       healthkit.Phase `json:"after"`
	}
	// Legacy malformed details remain inspectable evidence. Without trustworthy
	// scope/epoch metadata they form their own case and cannot stall the cursor.
	_ = common.UnmarshalJsonStr(string(event.Detail), &detail)
	entity := detail.EntityKey
	if entity == "" {
		entity = event.Key
	}
	version := detail.RuleVersion
	if version == 0 {
		version = detail.Rule.Version
	}
	identity := notificationHash(fmt.Sprintf("%s\x00%d", entity, version))
	epochs := []uint64{detail.Epoch}
	switch event.Kind {
	case "automatic_penalty", "recovered", "force_enabled", "force_cancelled", "force_expired", "manual_enable", "manual_disable":
		if detail.Epoch > 0 {
			epochs = append(epochs, detail.Epoch-1)
		}
	}
	var item NotificationCase
	err := gorm.ErrRecordNotFound
	if detail.Epoch > 0 && version > 0 {
		err = tx.Where("identity = ? AND active_epoch IN ? AND status <> ? AND (details_expired = ? OR details_expired IS NULL)", identity, epochs, "resolved", false).Order("last_event_id DESC").First(&item).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			var link NotificationCaseEpoch
			err = tx.First(&link, "id = ?", notificationHash(fmt.Sprintf("%s:%d", identity, detail.Epoch))).Error
			if err == nil {
				err = tx.First(&item, "id = ? AND (details_expired = ? OR details_expired IS NULL)", link.CaseID, false).Error
			}
			// A switch after recovery belongs to a new incident even when the
			// health epoch has not advanced again. Earlier-epoch delayed evidence
			// can still join its original resolved incident.
			if err == nil && item.Status == "resolved" && detail.Epoch >= item.ActiveEpoch && (event.Kind == "request_switch" || event.Kind == "no_backup") {
				err = gorm.ErrRecordNotFound
			}
		}
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return item, err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		item = NotificationCase{ID: notificationHash(fmt.Sprintf("%s:%d:%d", identity, detail.Epoch, event.ID)), Identity: identity, EntityKey: entity, RuleVersion: version, CreatedAt: event.CreatedAt, Status: "open"}
	}
	late := detail.Epoch < item.ActiveEpoch
	item.ActiveEpoch = max(item.ActiveEpoch, detail.Epoch)
	item.UpdatedAt = max(item.UpdatedAt, event.CreatedAt)
	item.LastEventID = event.ID
	item.EventCount++
	if !late {
		switch detail.After {
		case healthkit.Available:
			if detail.Before != healthkit.Available && detail.Before != "" {
				item.Status = "resolved"
			}
		case healthkit.Forced:
			item.Status = "forced"
		}
	}
	if err := tx.Save(&item).Error; err != nil {
		return item, err
	}
	if detail.Epoch > 0 && version > 0 {
		link := NotificationCaseEpoch{ID: notificationHash(fmt.Sprintf("%s:%d", identity, detail.Epoch)), CaseID: item.ID}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&link).Error; err != nil {
			return item, err
		}
	}
	return item, tx.Create(&NotificationCaseEvent{IncidentID: event.ID, CaseID: item.ID}).Error
}

// Bounded ingestion decouples state transactions from message rendering/SMTP.
// Cursor and all derived records commit together, so restart cannot skip events.
func (m *Manager) queueNotifications(now time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return m.queueNotificationsContext(ctx, now)
}

// Each event and cursor advance commits independently. A slow batch cannot
// repeatedly roll back earlier events when the per-tick budget expires.
func (m *Manager) queueNotificationsContext(ctx context.Context, now time.Time) error {
	m.maintenanceMu.Lock()
	defer m.maintenanceMu.Unlock()
	db := m.db.WithContext(ctx)
	cfg := m.Snapshot().Config.Notifications
	window := cfg.DigestSeconds
	if window == 0 {
		window = 21600
	}
	for processed := 0; processed < 100; processed++ {
		empty := false
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := m.controllerFence(tx); err != nil {
				return err
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&NotificationCursor{ID: 1}).Error; err != nil {
				return err
			}
			var cursor NotificationCursor
			if err := tx.First(&cursor, 1).Error; err != nil {
				return err
			}
			var events []Incident
			if err := tx.Where("id > ?", cursor.LastID).Order("id ASC").Limit(1).Find(&events).Error; err != nil {
				return err
			}
			if len(events) == 0 {
				empty = true
				return nil
			}
			for _, event := range events {
				item, err := associateNotificationCase(tx, event)
				if err != nil {
					return err
				}
				// Already sent v1.4 records are evidence, never silently replayed.
				if event.Delivery != "pending" && event.Delivery != "sending" {
					continue
				}
				groups, err := decodeIncidentGroups(event.Recipients)
				if err != nil {
					if err = tx.Model(&Incident{}).Where("id = ?", event.ID).Updates(map[string]any{"delivery": "failed", "last_error": "invalid recipient snapshot"}).Error; err != nil {
						return err
					}
					continue
				}
				for _, group := range groups {
					recipients := slices.Clone(group.Recipients)
					slices.Sort(recipients)
					recipients = slices.Compact(recipients)
					encoded, err := common.Marshal(recipients)
					if err != nil {
						return err
					}
					var notification Notification
					err = gorm.ErrRecordNotFound
					class := "digest"
					if event.Kind == "service_impact" {
						class = "urgent"
					}
					scope := tx.Where("mail_class = ? AND group_id = ? AND recipients = ? AND status = ? AND tries = 0 AND resend_of = 0", class, group.ID, string(encoded), "pending")
					if class == "digest" && event.Tries == 0 && event.Delivery != "sending" {
						err = scope.Where("due_at > ?", now.Unix()).Order("id DESC").First(&notification).Error
					}
					if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
						return err
					}
					if errors.Is(err, gorm.ErrRecordNotFound) {
						due := now.Unix()
						if class == "digest" {
							due += int64(window)
						}
						// Preserve the old outbox's retry budget and cooldown on upgrade.
						// Its pre-upgrade attempts have no invented per-attempt history.
						if event.Tries > 0 || event.Delivery == "sending" {
							due = max(due, event.NextAttempt)
						}
						notification = Notification{MailClass: class, CaseID: item.ID, GroupID: group.ID, CreatedAt: now.Unix(), DueAt: due, Status: "pending", Recipients: LargeText(encoded), Tries: event.Tries, LastError: event.LastError}
					}
					notification.EventCount++
					if err = tx.Save(&notification).Error; err != nil {
						return err
					}
					link := NotificationEvent{ID: notificationHash(fmt.Sprintf("%d:%s", event.ID, group.ID)), IncidentID: event.ID, NotificationID: notification.ID}
					if err = tx.Create(&link).Error; err != nil {
						return err
					}
				}
				if err = tx.Model(&Incident{}).Where("id = ?", event.ID).Update("delivery", "queued").Error; err != nil {
					return err
				}
			}
			result := tx.Model(&NotificationCursor{}).Where("id = ? AND last_id = ?", 1, cursor.LastID).Update("last_id", events[len(events)-1].ID)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrConflict
			}
			return nil
		})
		if err != nil {
			if ctx.Err() != nil && processed > 0 {
				return nil
			}
			return err
		}
		if empty {
			return nil
		}
	}
	return nil
}

func (m *Manager) notificationEvents(id uint64) ([]Incident, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := m.db.WithContext(ctx)
	var events []Incident
	ids := db.Model(&NotificationEvent{}).Select("incident_id").Where("notification_id = ?", id)
	err := db.Where("id IN (?)", ids).Order("id ASC").Find(&events).Error
	return events, err
}

func activeNotificationRecipients(cfg NotificationsConfig, notification Notification, events []Incident) ([]string, []Incident, error) {
	var saved []string
	if err := common.UnmarshalJsonStr(string(notification.Recipients), &saved); err != nil {
		return nil, nil, err
	}
	var group *NotificationGroup
	all := append([]NotificationGroup{{ID: "default", Enabled: true, Recipients: cfg.Recipients, Events: cfg.Events}}, cfg.Groups...)
	for i := range all {
		if all[i].ID == notification.GroupID && all[i].Enabled && cfg.Enabled {
			group = &all[i]
			break
		}
	}
	if group == nil {
		return nil, nil, nil
	}
	active := []string{}
	for _, recipient := range saved {
		if slices.Contains(group.Recipients, recipient) {
			active = append(active, recipient)
		}
	}
	selected := []Incident{}
	for _, event := range events {
		if notificationSubscribed(group.Events, event.Kind) {
			selected = append(selected, event)
		}
	}
	return active, selected, nil
}

func notificationMail(notification Notification, events []Incident) (string, string) {
	latest := events[len(events)-1]
	if notification.MailClass == "digest" {
		for j := len(events) - 1; j >= 0; j-- {
			if events[j].Kind != "probe_completed" && events[j].Kind != "probe_requested" {
				latest = events[j]
				break
			}
		}
	}
	title, body := incidentMail(latest)
	probeRequests, probeSuccess, probeFailure, probeUnknown := 0, 0, 0, 0
	counts := map[string]int{}
	routes := map[string]int{}
	succeeded, failed, unknown := 0, 0, 0
	start, end := latest.CreatedAt, latest.CreatedAt
	for _, event := range events {
		start, end = min(start, event.CreatedAt), max(end, event.CreatedAt)
		if notification.MailClass == "digest" {
			switch event.Kind {
			case "probe_requested":
				probeRequests++
				continue
			case "probe_completed":
				switch string(event.Detail) {
				case "success":
					probeSuccess++
				case "failure":
					probeFailure++
				default:
					probeUnknown++
				}
				continue
			}
		}
		counts[mailDescription(event.Kind)]++

		if event.Kind != "request_switch" {
			continue
		}
		var d switchAttempts
		if common.UnmarshalJsonStr(string(event.Detail), &d) != nil || d.Current == nil || d.Previous == nil {
			unknown++
			continue
		}
		result := "尝试失败"
		if d.Current.Success {
			succeeded++
			result = "尝试成功"
		} else {
			failed++
		}
		routes[mailCandidate(*d.Previous)+" → "+mailCandidate(*d.Current)+"（"+result+"）"]++
	}
	const layout = "2006-01-02 15:04:05"
	zone := time.FixedZone("UTC+8", 8*3600)
	period := time.Unix(start, 0).In(zone).Format(layout)
	if end != start {
		period += " 至 " + time.Unix(end, 0).In(zone).Format(layout)
	}
	var summary strings.Builder
	fmt.Fprintf(&summary, "<p>事件时间（UTC+8）：%s</p>", period)
	if len(events) > 1 || notification.MailClass == "digest" {
		keys := make([]string, 0, len(counts))
		for k := range counts {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var labels []string
		for _, k := range keys {
			labels = append(labels, fmt.Sprintf("%s %d 次", k, counts[k]))
		}
		title = "【New API 线路管理】" + strings.Join(labels, "，")
		if len(routes) == 1 && len(counts) == 1 {
			for route := range routes {
				title += " · " + strings.Join(strings.Fields(route), " ")
			}
		}
		fmt.Fprintf(&summary, "<p>%s</p>", html.EscapeString(strings.Join(labels, "，")))
		if switches := succeeded + failed + unknown; switches > 0 {
			fmt.Fprintf(&summary, "<p>换线后的尝试：成功 %d 次，失败 %d 次", succeeded, failed)
			if unknown > 0 {
				fmt.Fprintf(&summary, "，结果缺失 %d 次", unknown)
			}
			summary.WriteString("。</p>")
			keys = keys[:0]
			for route := range routes {
				keys = append(keys, route)
			}
			slices.SortFunc(keys, func(a, b string) int {
				if routes[a] != routes[b] {
					return routes[b] - routes[a]
				}
				return strings.Compare(a, b)
			})
			if len(keys) > 0 {
				summary.WriteString("<p>按发生次数排序的换线路径：</p><ul>")
				for _, k := range keys[:min(5, len(keys))] {
					fmt.Fprintf(&summary, "<li>%d 次：%s</li>", routes[k], html.EscapeString(k))
				}
				summary.WriteString("</ul>")
				if len(keys) > 5 {
					fmt.Fprintf(&summary, "<p>另有 %d 种路径，可在后台查看。</p>", len(keys)-5)
				}
			}
		}
		if notification.MailClass != "digest" {
			summary.WriteString("<p><b>最近记录的事件</b></p>")
		}
	}
	if r := []rune(title); len(r) > 140 {
		title = string(r[:139]) + "…"
	}
	body = summary.String() + body + fmt.Sprintf("<p>后台通知编号：%d</p>", notification.ID)

	switch notification.MailClass {
	case "urgent":
		var impact mailImpact
		if common.UnmarshalJsonStr(string(latest.Detail), &impact) == nil {
			return impact.mail(latest.RequestID)
		}
	case "digest":
		var highlights []string
		for _, kind := range []string{"no_backup", "automatic_penalty", "request_switch", "recovered"} {
			label := mailDescription(kind)
			if n := counts[label]; n > 0 {
				highlights = append(highlights, fmt.Sprintf("%s %d 次", label, n))
			}
		}
		if len(highlights) == 0 && probeSuccess+probeFailure+probeUnknown > 0 {
			highlights = append(highlights, fmt.Sprintf("探测成功 %d 次、失败 %d 次", probeSuccess, probeFailure))
		}
		if len(highlights) == 0 {
			highlights = append(highlights, fmt.Sprintf("%d 条线路记录", len(events)))
		}
		title = "【运行汇总】" + strings.Join(highlights, "，")
		if latest.Kind == "probe_requested" || latest.Kind == "probe_completed" {
			body = fmt.Sprintf("<p>事件时间（UTC+8）：%s</p>", period)
		} else {
			body = digestOverview(events) + summary.String()
		}
		if probeRequests+probeSuccess+probeFailure+probeUnknown > 0 {
			body += fmt.Sprintf("<p><b>探测</b>：发起人工探测 %d 次。已结束的探测尝试中，成功 %d 次，失败 %d 次，结果待确认 %d 次。</p>", probeRequests, probeSuccess, probeFailure, probeUnknown)
		}
	}
	return title, body
}

// SMTP is deliberately called after releasing all manager/database locks. A
// lease expiring after an acknowledgement loss is recorded as unknown and may
// duplicate a previously accepted message: delivery is at least once.
func (m *Manager) deliverOneIncident() {
	if err := m.queueNotifications(time.Now()); err != nil {
		common.SysError("line manager notification ingestion: " + err.Error())
		return
	}
	if err := m.deliverNotification(time.Now(), common.SendEmail); err != nil {
		common.SysError("line manager notification outbox: " + err.Error())
	}
}

func (m *Manager) deliverNotification(now time.Time, send func(string, string, string) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := m.db.WithContext(ctx)
	config := m.Snapshot().Config
	cfg := config.Notifications
	if !cfg.Enabled {
		return nil
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := m.controllerFence(tx); err != nil {
			return err
		}
		var expired []Notification
		if err := tx.Where("status = ? AND due_at <= ?", "sending", now.Unix()).Limit(100).Find(&expired).Error; err != nil {
			return err
		}
		for _, item := range expired {
			if err := tx.Model(&NotificationDelivery{}).Where("notification_id = ? AND status = ?", item.ID, "sending").Updates(map[string]any{"status": "unknown", "finished_at": now.Unix(), "error": "delivery acknowledgement unknown; retry may duplicate an accepted message"}).Error; err != nil {
				return err
			}
			status := "pending"
			if item.Tries >= cfg.MaxRetries {
				status = "failed"
			}
			if err := tx.Model(&Notification{}).Where("id = ? AND status = ?", item.ID, "sending").Updates(map[string]any{"status": status, "last_error": "delivery acknowledgement unknown; retry may duplicate an accepted message"}).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	var recent int64
	if err := db.Model(&NotificationDelivery{}).Where("started_at > ?", now.Add(-time.Minute).Unix()).Count(&recent).Error; err != nil {
		return err
	}
	limit := cfg.MaxPerMinute
	if limit == 0 {
		limit = 10
	}
	if recent >= int64(limit) {
		return nil
	}
	var item Notification
	if err := db.Where("status = ? AND due_at <= ?", "pending", now.Unix()).Order("CASE WHEN mail_class = 'urgent' THEN 0 ELSE 1 END, due_at ASC, id ASC").First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if item.Tries >= cfg.MaxRetries {
		return db.Model(&Notification{}).Where("id = ? AND status = ?", item.ID, "pending").Updates(map[string]any{"status": "failed", "last_error": "maximum delivery attempts exhausted"}).Error
	}
	events, err := m.notificationEvents(item.ID)
	if err != nil {
		return err
	}
	recipients, events, err := activeNotificationRecipients(cfg, item, events)
	if err != nil {
		return err
	}
	if len(recipients) == 0 || len(events) == 0 {
		return db.Model(&Notification{}).Where("id = ? AND status = ?", item.ID, "pending").Updates(map[string]any{"status": "cancelled", "last_error": "recipient group or event subscription revoked"}).Error
	}
	encoded, err := common.Marshal(recipients)
	if err != nil {
		return err
	}
	delivery := NotificationDelivery{NotificationID: item.ID, TryNumber: item.Tries + 1, StartedAt: now.Unix(), Status: "sending", Recipients: LargeText(encoded)}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := m.controllerFence(tx); err != nil {
			return err
		}
		claimed := tx.Model(&Notification{}).Where("id = ? AND status = ? AND tries = ?", item.ID, "pending", item.Tries).Updates(map[string]any{"status": "sending", "due_at": now.Add(5 * time.Minute).Unix(), "tries": item.Tries + 1})
		if claimed.Error != nil {
			return claimed.Error
		}
		if claimed.RowsAffected != 1 {
			return ErrConflict
		}
		return tx.Create(&delivery).Error
	})
	if err != nil {
		return err
	}
	subject, body := notificationMail(item, events)
	latest := events[len(events)-1]
	if item.MailClass == "digest" {
		results := digestRequestResults(db, events)
		if at := strings.LastIndex(body, "<p><b>探测"); at >= 0 {
			body = body[:at] + results + body[at:]
		} else {
			body += results
		}
	} else if latest.RequestID != "" && (latest.Kind == "request_switch" || latest.Kind == "no_backup") {
		var trace Trace
		result := db.Select("status", "attempts_count", "complete_ms").Where("id = ?", latest.RequestID).Limit(1).Find(&trace)
		final := "尚无可确认的最终结果"
		if result.Error == nil && result.RowsAffected == 1 {
			switch trace.Status {
			case "success":
				final = "请求成功"
			case "failed":
				final = "请求失败"
			case "cancelled":
				final = "请求已取消"
			case "interrupted":
				final = "响应已中断"
			case "running":
				final = "请求仍在处理中"
			}
			if trace.Status != "running" && trace.AttemptsCount > 0 {
				final += fmt.Sprintf("，共尝试 %d 次", trace.AttemptsCount)
			}
			if trace.CompleteMS > 0 {
				final += fmt.Sprintf("，总耗时 %d ms", trace.CompleteMS)
			}
		}
		body += "<p>上述请求在网关的最终记录：" + final + "。</p>"
	}
	var impact mailImpact
	if latest.Kind == "service_impact" && item.MailClass == "urgent" && common.UnmarshalJsonStr(string(latest.Detail), &impact) == nil {
		body += "<p>自动探测（发信时核对）：" + html.EscapeString(impact.probeSummary(db, config)) + "</p>"
	}
	body += mailConsoleLinks(latest, impact)
	cancel()
	sendErr := send(subject, strings.Join(recipients, ";"), body)
	status, lastError, deliveryStatus := "smtp_accepted", "", "smtp_accepted"
	due := now.Unix()
	if sendErr != nil {
		lastError = safeIncidentText(sendErr.Error())
		status = "pending"
		deliveryStatus = "failed"
		if delivery.TryNumber >= cfg.MaxRetries {
			status = "failed"
		}
		due = now.Add(time.Duration(1<<uint(min(item.Tries, 8))) * 30 * time.Second).Unix()
	}
	completionCtx, completionCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer completionCancel()
	return m.db.WithContext(completionCtx).Transaction(func(tx *gorm.DB) error {
		if err := m.controllerFence(tx); err != nil {
			return err
		}
		if err := tx.Model(&NotificationDelivery{}).Where("id = ? AND status = ?", delivery.ID, "sending").Updates(map[string]any{"status": deliveryStatus, "finished_at": time.Now().Unix(), "error": lastError}).Error; err != nil {
			return err
		}
		return tx.Model(&Notification{}).Where("id = ? AND status = ? AND tries = ?", item.ID, "sending", delivery.TryNumber).Updates(map[string]any{"status": status, "due_at": due, "last_error": lastError}).Error
	})
}

func (m *Manager) ResendNotification(id uint64, actorID int, requestID, note string) (Notification, error) {
	m.maintenanceMu.Lock()
	defer m.maintenanceMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := m.db.WithContext(ctx)
	var result Notification
	if requestID == "" || len(requestID) > 100 || len(note) > 500 {
		return result, errors.New("invalid resend request ID or note")
	}
	idempotency := notificationHash(fmt.Sprintf("%d:%s", actorID, requestID))
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := m.controllerFence(tx); err != nil {
			return err
		}
		var existing NotificationResend
		err := tx.First(&existing, "id = ?", idempotency).Error
		if err == nil {
			if existing.SourceID != id {
				return ErrConflict
			}
			return tx.First(&result, existing.NotificationID).Error
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var source Notification
		if err = tx.First(&source, id).Error; err != nil {
			return err
		}
		var parent NotificationCase
		if err = tx.First(&parent, "id = ?", source.CaseID).Error; err != nil {
			return errors.New("notification evidence expired or is unavailable")
		}
		if parent.DetailsExpired {
			return errors.New("notification evidence expired; cannot resend")
		}
		if source.Status == "pending" || source.Status == "sending" {
			return errors.New("notification is already queued or sending")
		}
		now := time.Now().Unix()
		result = Notification{MailClass: source.MailClass, SwitchDigest: source.SwitchDigest, CaseID: source.CaseID, GroupID: source.GroupID, CreatedAt: now, DueAt: now, Status: "pending", EventCount: source.EventCount, Recipients: source.Recipients, ResendOf: id, ActorID: actorID, Note: safeIncidentText(note)}
		if err = tx.Create(&result).Error; err != nil {
			return err
		}
		var links []NotificationEvent
		if err = tx.Where("notification_id = ?", id).Find(&links).Error; err != nil {
			return err
		}
		var evidenceCount int64
		incidentIDs := tx.Model(&NotificationEvent{}).Select("incident_id").Where("notification_id = ?", id)
		if err = tx.Model(&Incident{}).Where("id IN (?)", incidentIDs).Count(&evidenceCount).Error; err != nil {
			return err
		}
		if evidenceCount != source.EventCount {
			return errors.New("notification evidence expired; cannot resend")
		}
		for _, link := range links {
			copy := NotificationEvent{ID: notificationHash(fmt.Sprintf("resend:%d:%d", result.ID, link.IncidentID)), NotificationID: result.ID, IncidentID: link.IncidentID}
			if err = tx.Create(&copy).Error; err != nil {
				return err
			}
		}
		return tx.Create(&NotificationResend{ID: idempotency, SourceID: id, NotificationID: result.ID}).Error
	})
	return result, err
}

type NotificationStatus struct {
	Enabled              bool   `json:"enabled"`
	Pending              int64  `json:"pending"`
	Sending              int64  `json:"sending"`
	Failed               int64  `json:"failed"`
	OldestPendingSeconds int64  `json:"oldest_pending_seconds"`
	UnbatchedEvents      int64  `json:"unbatched_events"`
	AttemptsLastHour     int64  `json:"attempts_last_hour"`
	AcceptedLastHour     int64  `json:"accepted_last_hour"`
	FailedLastHour       int64  `json:"failed_last_hour"`
	UnknownLastHour      int64  `json:"unknown_last_hour"`
	WorkerRunning        bool   `json:"worker_running"`
	WorkerScope          string `json:"worker_scope"`
	WorkerState          string `json:"worker_state"`
	WorkerLeaseExpiresAt int64  `json:"worker_lease_expires_at,omitempty"`
	CounterScope         string `json:"counter_scope"`
	SingleInstance       bool   `json:"single_instance"`
	DeliverySemantics    string `json:"delivery_semantics"`
}

func (m *Manager) NotificationStatus(now time.Time) (NotificationStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := m.db.WithContext(ctx)
	m.mu.RLock()
	status := NotificationStatus{Enabled: m.snapshot.Config.Notifications.Enabled, WorkerRunning: m.workerRunning, SingleInstance: !m.clustered(), WorkerScope: "process", CounterScope: "database", DeliverySemantics: "at_least_once_smtp_accepted"}
	m.mu.RUnlock()
	status.WorkerState = "stopped"
	if status.WorkerRunning {
		status.WorkerState = "running"
	}
	if m.clustered() {
		status.WorkerRunning = false
		status.WorkerState, status.WorkerScope, status.CounterScope = "unavailable", "cluster_controller_lease", "cluster_database"
		databaseNow, err := databaseMillis(db)
		if err != nil {
			return status, err
		}
		var lease ClusterLease
		err = db.Where("id = ? AND expires_at > ? AND owner <> ?", clusterKey(m.cluster.namespace, "controller"), databaseNow, "").First(&lease).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return status, err
		}
		status.WorkerState = "stopped"
		if err == nil {
			status.WorkerRunning, status.WorkerState, status.WorkerLeaseExpiresAt = true, "running", lease.ExpiresAt
		}
	}
	for _, item := range []struct {
		value string
		count *int64
	}{{"pending", &status.Pending}, {"sending", &status.Sending}, {"failed", &status.Failed}} {
		if err := db.Model(&Notification{}).Where("status = ?", item.value).Count(item.count).Error; err != nil {
			return status, err
		}
	}
	var oldest Notification
	if err := db.Where("status IN ?", []string{"pending", "sending"}).Order("created_at ASC").First(&oldest).Error; err == nil {
		status.OldestPendingSeconds = max(0, now.Unix()-oldest.CreatedAt)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return status, err
	}
	var cursor NotificationCursor
	if err := db.First(&cursor, 1).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return status, err
	}
	if err := db.Model(&Incident{}).Where("id > ?", cursor.LastID).Count(&status.UnbatchedEvents).Error; err != nil {
		return status, err
	}
	for _, item := range []struct {
		value string
		count *int64
	}{{"", &status.AttemptsLastHour}, {"smtp_accepted", &status.AcceptedLastHour}, {"failed", &status.FailedLastHour}, {"unknown", &status.UnknownLastHour}} {
		query := db.Model(&NotificationDelivery{}).Where("started_at >= ?", now.Add(-time.Hour).Unix())
		if item.value != "" {
			query = query.Where("status = ?", item.value)
		}
		if err := query.Count(item.count).Error; err != nil {
			return status, err
		}
	}
	return status, nil
}

// RegisterNotifications inherits the same AdminAuth and origin guard as config.
// No handler accepts new recipients, credentials, or channel state changes.
func RegisterNotifications(group *gin.RouterGroup) {
	group.GET("/notifications/status", func(c *gin.Context) {
		status, err := Default.NotificationStatus(time.Now())
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, status)
	})
	group.GET("/notifications/cases", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		db := Default.db.WithContext(ctx)
		page, size := pagination(c)
		var items []NotificationCase
		var total int64
		query := db.Model(&NotificationCase{})
		if err := query.Count(&total).Error; err != nil {
			fail(c, err)
			return
		}
		if err := query.Order("updated_at DESC, id DESC").Offset((page - 1) * size).Limit(size).Find(&items).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"items": items, "total": total})
	})
	group.GET("/notifications", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		db := Default.db.WithContext(ctx)
		page, size := pagination(c)
		var items []Notification
		var total int64
		query := db.Model(&Notification{})
		for _, field := range []string{"status", "case_id"} {
			if value := c.Query(field); value != "" {
				if field == "case_id" {
					cases := db.Model(&NotificationCaseEvent{}).Select("incident_id").Where("case_id = ?", value)
					messages := db.Model(&NotificationEvent{}).Select("notification_id").Where("incident_id IN (?)", cases)
					query = query.Where("(case_id = ? OR id IN (?))", value, messages)
				} else {
					query = query.Where("status = ?", value)
				}
			}
		}
		if err := query.Count(&total).Error; err != nil {
			fail(c, err)
			return
		}
		if err := query.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&items).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"items": items, "total": total})
	})
	group.GET("/notifications/:id", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		db := Default.db.WithContext(ctx)
		id, err := strconv.ParseUint(c.Param("id"), 10, 64)
		if err != nil || id == 0 {
			fail(c, errors.New("invalid notification ID"))
			return
		}
		var item Notification
		if err = db.First(&item, id).Error; err != nil {
			fail(c, err)
			return
		}
		events, err := Default.notificationEvents(id)
		if err != nil {
			fail(c, err)
			return
		}
		var deliveries []NotificationDelivery
		if err = db.Where("notification_id = ?", id).Order("id ASC").Find(&deliveries).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"notification": item, "events": events, "deliveries": deliveries})
	})
	group.POST("/notifications/:id/resend", func(c *gin.Context) {
		id, err := strconv.ParseUint(c.Param("id"), 10, 64)
		if err != nil || id == 0 {
			fail(c, errors.New("invalid notification ID"))
			return
		}
		var input struct {
			RequestID string `json:"request_id"`
			Note      string `json:"note"`
		}
		if err = common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &input); err != nil {
			fail(c, err)
			return
		}
		item, err := Default.ResendNotification(id, c.GetInt("id"), input.RequestID, input.Note)
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, item)
	})
}
