package linemanager

import (
	"context"
	"fmt"
	"html"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"local/newapi/routekit"
)

// One open episode per bound line, entry model and routing group. It survives
// restarts. Only a greater impact within that episode generates another alert.
type MailImpactState struct {
	ID    string `gorm:"primaryKey;size:64"`
	Level int
}

func (MailImpactState) TableName() string { return "line_manager_mail_impact_states" }

type mailImpact struct {
	Line, Alias, Group                        string
	Level, Total, Failed, Interrupted, Window int
	ChannelID                                 int
	ChannelName, Reason                       string
	ObservedAt                                int64
	FaultLine, FaultModel                     string
	FirstFaultAt, LastSuccessAt               int64
	LastSuccess                               string
}

func mailTime(seconds int64) string {
	return time.Unix(seconds, 0).In(time.FixedZone("UTC+8", 8*3600)).Format("2006-01-02 15:04:05")
}

func (i mailImpact) mail(request string) (string, string) {
	issue, action := "用户请求持续失败或中断", "查看该入口最近的失败请求，对照失败渠道和备用渠道的尝试结果，修复异常渠道或补充可用备选。"
	if i.Level == 2 {
		issue = "上游账户或凭据异常"
		action = "检查下列失败渠道的上游账户和凭据；修复期间可为这个入口指定其他可用渠道。"
	}
	if i.Level == 3 {
		issue = "入口没有可用渠道"
		action = "检查线路绑定和入口模型的候选列表，启用一个可用渠道或添加备选，再验证入口。"
	}
	name := i.Line + " / " + i.Alias
	title := "【需要处理】" + name + " · " + issue
	body := fmt.Sprintf("<p><b>需要你处理：</b>%s</p><p>影响范围：线路 %s，入口模型 %s，用户组 %s。</p><p>最近 %d 秒共 %d 个有效结束请求，其中失败 %d 个、响应中断 %d 个。</p>", action, html.EscapeString(i.Line), html.EscapeString(i.Alias), html.EscapeString(i.Group), i.Window, i.Total, i.Failed, i.Interrupted)
	if i.ChannelID > 0 {
		candidate := mailCandidate(Attempt{LineID: i.FaultLine, ChannelID: i.ChannelID, ChannelName: i.ChannelName, Model: i.FaultModel})
		body += "<p>代表性请求的故障上游：" + html.EscapeString(candidate) + "</p>"
	} else if i.Level == 3 {
		body += "<p>故障位置：入口选路失败，请求未发往任何上游模型或渠道。</p>"
	}
	if i.LastSuccess != "" {
		body += "<p>窗口内最近成功承接请求的上游：" + html.EscapeString(i.LastSuccess) + "（北京时间 " + mailTime(i.LastSuccessAt) + "）。</p>"
	} else if i.FirstFaultAt > 0 {
		body += "<p>本次统计窗口内没有可确认的成功上游。</p>"
	}
	if i.FirstFaultAt > 0 {
		body += "<p>窗口内首次记录异常（北京时间）：" + mailTime(i.FirstFaultAt) + "</p>"
	}
	if i.ObservedAt > 0 {
		body += "<p>告警检测时间（北京时间）：" + mailTime(i.ObservedAt) + "</p>"
	}
	body += "<p>判定依据：" + html.EscapeString(i.Reason) + "</p><p>代表性请求：" + html.EscapeString(request) + "</p>"
	return strings.Join(strings.Fields(title), " "), body
}

type mailOutcome struct {
	ID, Alias, LineID, GroupName, Status, Termination, Quality, ChannelName, ErrorCode string
	AttemptsCount, ChannelID, UpstreamStatus, PriorChannel, PriorStatus                int
	PriorCode, PriorName                                                               string
	Revision                                                                           int64
	ClosedNS, CreatedAt                                                                int64
	Model, AttemptLine, PriorModel, PriorLine                                          string
}

func providerAccountIssue(status int, code string) bool {
	return status == 401 || (status >= 400 && status < 500 && (code == "invalid_api_key" || code == "insufficient_quota"))
}

// Count distinct configured channels reachable for this exact entry, including
// fallback lines. A disabled model cannot supply a backup.
func onlyBackup(lines map[string]routekit.Line, lineID, alias string, failed, rescued int) bool {
	if failed <= 0 || rescued <= 0 || failed == rescued {
		return false
	}
	seen := map[string]bool{}
	channels := map[int]bool{}
	pending := []string{lineID}
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		line := lines[id]
		if seen[id] || !line.Enabled {
			continue
		}
		seen[id] = true
		pending = append(pending, line.Fallbacks...)
		for _, pool := range line.Pools {
			if pool.Alias != alias {
				continue
			}
			for _, ch := range pool.Channels {
				if !ch.Enabled {
					continue
				}
				for _, model := range ch.Models {
					if model.Enabled {
						channels[ch.ID] = true
						break
					}
				}
				if len(channels) > 2 {
					return false
				}
			}
		}
	}
	return channels[failed] && channels[rescued]
}

type impactSample struct {
	mailImpact
	request string
}

// Gateway accounting observes final results only. The last attempt supplies
// attribution; a failed first attempt rescued by fallback counts as success.
func (m *Manager) checkMailImpact(ctx context.Context, now time.Time) error {
	snapshot := m.Snapshot()
	cfg := snapshot.Config.Notifications
	if len(notificationGroups(cfg, "service_impact")) == 0 {
		return nil
	}
	window, minimum, percent := cfg.FailureWindowSeconds, cfg.FailureMinRequests, cfg.FailurePercent
	if window == 0 {
		window = 300
	}
	if minimum == 0 {
		minimum = 3
	}
	if percent == 0 {
		percent = 50
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	db := m.db.WithContext(ctx)
	var rows []mailOutcome
	cutoff := now.Add(-time.Duration(window) * time.Second)
	closed := db.Model(&Trace{}).Select("id").Where("closed_ns > ? AND closed_ns <= ?", cutoff.UnixNano(), now.UnixNano())
	legacy := db.Model(&Trace{}).Select("id").Where("created_at > ? AND created_at <= ? AND (closed_ns IS NULL OR closed_ns = 0)", cutoff.Unix(), now.Unix())
	// Separate the two indexed time ranges so MySQL does not scan the entire trace table on every tick.
	err := db.Table("(? UNION ALL ?) AS recent", closed, legacy).Joins("JOIN line_manager_traces AS t ON t.id=recent.id").Select("t.closed_ns,t.created_at,a.model,a.line_id AS attempt_line,p.model AS prior_model,p.line_id AS prior_line,t.revision,p.channel_id AS prior_channel,p.channel_name AS prior_name,p.upstream_status AS prior_status,p.error_code AS prior_code,t.id,t.alias,t.line_id,t.group_name,t.status,t.attempts_count,CASE WHEN t.attempts_count = 0 THEN t.error ELSE '' END AS termination,a.quality,a.channel_id,a.channel_name,a.error_code,a.upstream_status").
		Joins("LEFT JOIN line_manager_attempts AS p ON p.trace_id=t.id AND t.attempts_count>1 AND p.number=t.attempts_count-1").
		Joins("LEFT JOIN line_manager_attempts AS a ON a.trace_id=t.id AND a.number=t.attempts_count").
		Where("t.status IN ?", []string{"success", "failed", "interrupted"}).
		Order("t.closed_ns ASC, t.created_at ASC, t.id ASC").Scan(&rows).Error
	if err != nil {
		return err
	}
	lines := map[string]routekit.Line{}
	for _, l := range snapshot.Config.Routing.Lines {
		lines[l.ID] = l
	}
	samples := map[string]*impactSample{}
	for _, r := range rows {
		if r.Alias == "" || r.LineID == "" || r.Quality == "caller_error" || r.Quality == "cancelled" {
			continue
		}
		unavailable := r.Status == "failed" && r.AttemptsCount == 0 && (r.Termination == routekit.ErrExhausted.Error() || r.Termination == routekit.ErrLineMissing.Error())
		if r.AttemptsCount == 0 && !unavailable {
			continue
		}
		id := notificationHash(r.LineID + "\x00" + r.Alias + "\x00" + r.GroupName)
		v := samples[id]
		if v == nil {
			v = &impactSample{mailImpact: mailImpact{Line: r.LineID, Alias: r.Alias, Group: r.GroupName, Window: window, ObservedAt: now.Unix()}}
			samples[id] = v
		}
		v.Total++
		ended := r.CreatedAt
		if r.ClosedNS > 0 {
			ended = time.Unix(0, r.ClosedNS).Unix()
		}
		if r.Status == "success" {
			if ended >= v.LastSuccessAt && r.ChannelID > 0 {
				v.LastSuccessAt = ended
				v.LastSuccess = mailCandidate(Attempt{LineID: r.AttemptLine, ChannelID: r.ChannelID, ChannelName: r.ChannelName, Model: r.Model})
			}
			if v.Level <= 2 && snapshot.Revision == r.Revision && providerAccountIssue(r.PriorStatus, r.PriorCode) && onlyBackup(lines, r.LineID, r.Alias, r.PriorChannel, r.ChannelID) {
				v.Level, v.Reason, v.ChannelID, v.ChannelName, v.request = 2, "上游账户或凭据异常，本次请求已由该入口配置中仅剩的另一条渠道接管。", r.PriorChannel, r.PriorName, r.ID
				v.FaultLine, v.FaultModel = r.PriorLine, r.PriorModel
				if v.FirstFaultAt == 0 || ended < v.FirstFaultAt {
					v.FirstFaultAt = ended
				}
			}
			continue
		}
		if v.FirstFaultAt == 0 || ended < v.FirstFaultAt {
			v.FirstFaultAt = ended
		}
		if r.Status == "interrupted" {
			v.Interrupted++
		} else {
			v.Failed++
		}
		level, reason := 1, "该入口的失败和响应中断请求同时达到数量、占比阈值。"
		if providerAccountIssue(r.UpstreamStatus, r.ErrorCode) {
			level, reason = 2, "最终尝试的上游明确拒绝认证或报告额度不足，本次请求未获成功。"
		}
		if unavailable {
			level, reason = 3, "网关未能选出可用渠道，真实请求在发出上游尝试前已经失败。"
		}
		if level >= v.Level {
			v.Level, v.Reason, v.ChannelID, v.ChannelName, v.request = level, reason, r.ChannelID, r.ChannelName, r.ID
			v.FaultLine, v.FaultModel = r.AttemptLine, r.Model
		}
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := m.controllerFence(tx); err != nil {
			return err
		}
		var stored []MailImpactState
		if err := tx.Find(&stored).Error; err != nil {
			return err
		}
		open := map[string]int{}
		for _, state := range stored {
			open[state.ID] = state.Level
		}
		for id, v := range samples {
			bad := v.Failed + v.Interrupted
			if v.Level < 2 {
				if bad < minimum || bad*100 < v.Total*percent {
					continue
				}
				if v.request == "" {
					continue
				}
				v.Level = 1
				v.Reason = "该入口的失败和响应中断请求同时达到数量、占比阈值。"
			}
			prior := open[id]
			delete(open, id)
			if prior >= v.Level {
				continue
			}
			data, err := common.Marshal(v.mailImpact)
			if err != nil {
				return err
			}
			incident := Incident{Kind: "service_impact", Key: v.Line + " / " + v.Alias, RequestID: v.request, CreatedAt: now.Unix(), Detail: LargeText(data), NextAttempt: now.Unix()}
			if err = prepareIncident(&incident, cfg); err != nil {
				return err
			}
			if err = tx.Create(&incident).Error; err != nil {
				return err
			}
			if err = tx.Save(&MailImpactState{ID: id, Level: v.Level}).Error; err != nil {
				return err
			}
		}
		for id := range open {
			if err := tx.Delete(&MailImpactState{}, "id = ?", id).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// Report the last observed state for each entity; a later recovery supersedes
// earlier penalties. Probe activity is placed after unresolved items.
func digestOverview(events []Incident) string {
	type entry struct {
		label, phase string
		at           int64
		count        int
	}
	states := map[string]entry{}

	for _, e := range events {
		if e.Kind == "probe_requested" || e.Kind == "probe_completed" {

			continue
		}
		var h healthIncidentDetail
		if common.UnmarshalJsonStr(string(e.Detail), &h) != nil || h.After == "" {
			continue
		}
		v := states[e.Key]
		v.count++
		if e.CreatedAt >= v.at {
			v.at = e.CreatedAt
			v.phase = string(h.After)
			v.label = "线路对象（历史记录缺少名称）"
			if len(h.Affected) > 0 {
				v.label = strings.Join(h.Affected, "、")
			}
			if h.Entity.Scope != "" {
				v.label = mailCandidate(Attempt{LineID: h.Entity.LineID, ChannelID: h.Entity.ChannelID, Model: h.Entity.Model})
				if h.Entity.Alias != "" {
					v.label += " / 入口 " + h.Entity.Alias
				}
			}
		}
		states[e.Key] = v
	}
	var open []string
	recovered := 0
	for _, v := range states {
		switch v.phase {
		case "disabled", "deprioritized":
			open = append(open, fmt.Sprintf("%s：%s（%d 条状态记录）", v.label, mailDescription(v.phase), v.count))
		case "available":
			recovered++
		}
	}
	slices.Sort(open)
	var b strings.Builder
	if len(open) > 0 {
		fmt.Fprintf(&b, "<p><b>本期最后一次记录仍处于停用或降级状态：%d 个对象</b></p><ul>", len(open))
		for _, line := range open[:min(20, len(open))] {
			fmt.Fprintf(&b, "<li>%s</li>", html.EscapeString(line))
		}
		b.WriteString("</ul>")
	}
	if recovered > 0 {
		fmt.Fprintf(&b, "<p>本期最后一次记录为可用：%d 个对象。</p>", recovered)
	}

	return b.String()
}

// A request may switch several times before it finishes. Count its final result
// once and distinguish missing or unfinished records from gateway failures.
func digestRequestResults(db *gorm.DB, events []Incident) string {
	seen := map[string]bool{}
	var ids []string
	for _, e := range events {
		if (e.Kind == "request_switch" || e.Kind == "no_backup") && e.RequestID != "" && !seen[e.RequestID] {
			seen[e.RequestID] = true
			ids = append(ids, e.RequestID)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	totals := map[string]int{}
	for part := range slices.Chunk(ids, 300) {
		var rows []struct {
			Status string
			N      int
		}
		if err := db.Model(&Trace{}).Select("status, COUNT(*) AS n").Where("id IN ?", part).Group("status").Scan(&rows).Error; err != nil {
			return "<p>本期请求的最终结果暂时无法读取。</p>"
		}
		for _, row := range rows {
			totals[row.Status] += row.N
		}
	}
	unknown := len(ids) - totals["success"] - totals["failed"] - totals["interrupted"] - totals["cancelled"]
	return fmt.Sprintf("<p><b>换线或停止重试涉及 %d 个请求</b>：最终成功 %d 个，失败 %d 个，中断 %d 个，取消 %d 个，尚无最终结果 %d 个。</p>", len(ids), totals["success"], totals["failed"], totals["interrupted"], totals["cancelled"], unknown)
}
