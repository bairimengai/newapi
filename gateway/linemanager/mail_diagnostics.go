package linemanager

import (
	"fmt"
	"html"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/routekit"
)

// Use the configured console address. Secure installations can also supply
// their public origin through the same-site session configuration.
func mailConsoleLinks(event Incident, impact mailImpact) string {
	base := strings.TrimSpace(system_setting.ServerAddress)
	if (base == "" || base == "http://localhost:3000") && len(common.SessionCookieTrustedURLs) > 0 {
		base = common.SessionCookieTrustedURLs[0]
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.RawQuery != "" || u.Fragment != "" {
		return "<p>后台地址尚未正确配置，请检查站点地址设置。</p>"
	}
	var links strings.Builder
	link := func(label, path string, query url.Values) {
		dest := u.JoinPath(path)
		dest.RawQuery = query.Encode()
		address := html.EscapeString(dest.String())
		fmt.Fprintf(&links, "<p>%s：<a href=\"%s\">%s</a></p>", label, address, address)
	}
	if impact.Line != "" && impact.Alias != "" {
		line := impact.FaultLine
		if line == "" {
			line = impact.Line
		}
		link("查看入口候选", "model-operations/detail", url.Values{"line": {line}, "alias": {impact.Alias}})
	}
	if event.RequestID != "" {
		link("查看代表性请求日志", "usage-logs/common", url.Values{"requestId": {event.RequestID}})
	}
	link("查看线路健康状态", "line-monitor", url.Values{"tab": {"health"}})
	return links.String()
}

func (i mailImpact) probeSummary(db *gorm.DB, cfg Config) string {
	if i.Level == 3 {
		return "本次请求未选出上游，没有可关联的故障候选和探测开始时间。"
	}
	if i.FaultLine == "" || i.ChannelID == 0 || i.FaultModel == "" || i.FirstFaultAt == 0 {
		return "故障记录缺少候选或时间，无法核实对应探测。"
	}
	target := routekit.Target{LineID: i.FaultLine, Alias: i.Alias, ChannelID: i.ChannelID, Model: i.FaultModel}
	var keys []string
	for _, e := range cfg.HealthEntities(target) {
		keys = append(keys, e.Key())
	}
	var started int64
	err := db.Table("line_manager_probe_attempts AS a").Joins("JOIN line_manager_probe_tasks AS t ON t.id = a.task_id").
		Where("t.manual = ? AND t.batch_id = ? AND a.line_id = ? AND a.alias = ? AND a.channel_id = ? AND a.model = ? AND a.created_at >= ?", false, "", i.FaultLine, i.Alias, i.ChannelID, i.FaultModel, i.FirstFaultAt).
		Select("COALESCE(MIN(a.created_at),0)").Scan(&started).Error
	if err != nil {
		return "暂时无法读取探测记录。"
	}
	history := "本次异常以来尚无该模型和渠道的自动探测尝试记录。"
	if started > 0 {
		history = "本次异常后首次自动探测尝试开始于 " + mailTime(started) + "（北京时间）。"
	}
	if cfg.AutomaticProbesPaused {
		return history + "当前全局已暂停自动探测。"
	}
	var states []StateRecord
	if err := db.Where(clause.IN{Column: clause.Column{Name: "key"}, Values: stringValues(keys)}).Find(&states).Error; err != nil {
		return history + "暂时无法读取调度时间。"
	}
	earliest := int64(0)
	for _, state := range states {
		entity := HealthEntity{Scope: state.Scope, LineID: state.LineID, Alias: state.Alias, ChannelID: state.ChannelID, Model: state.Model}
		policy := cfg.policyForEntity(entity).Recovery
		eligible := state.Status == "disabled" || state.Status == "deprioritized" || (state.Status == "available" && state.Scope == "route_candidate" && policy.Mode != "")
		if eligible && policy.Enabled && state.NextProbe > 0 && (earliest == 0 || state.NextProbe < earliest) {
			earliest = state.NextProbe
		}
	}
	if earliest > 0 {
		return history + "相关健康对象最早可调度时间为 " + mailTime(earliest) + "（北京时间），实际开始取决于探测时段和预算。"
	}
	if cfg.PolicyFor(target).Recovery.Enabled {
		return history + "候选自动探测已启用，下一次开始时间尚未确定。"
	}
	return history + "候选自动探测策略已关闭。"
}
