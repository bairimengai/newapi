package linemanager

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/mail"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shirou/gopsutil/disk"
	"github.com/shirou/gopsutil/mem"
)

// Monitoring is an opt-in service on an unpublished, trusted container network.
// Its token grants only metrics and fixed-recipient alert delivery, never admin
// APIs. Rotate the file and restart; no cookies or administrator credentials.
func (m *Manager) StartMonitoring(ctx context.Context) error {
	address := os.Getenv("LINE_MANAGER_MONITOR_ADDR")
	if address == "" {
		return nil
	}
	secret, err := os.ReadFile(os.Getenv("LINE_MANAGER_MONITOR_TOKEN_FILE"))
	if err != nil {
		return errors.New("monitor token file is unavailable")
	}
	token := strings.TrimSpace(string(secret))
	if len(token) < 32 || len(token) > 512 {
		return errors.New("monitor token must contain 32 to 512 bytes")
	}
	recipients, err := monitorRecipients(os.Getenv("LINE_MANAGER_MONITOR_RECIPIENTS"))
	if err != nil {
		return err
	}
	handler := &monitorHandler{manager: m, tokenHash: sha256.Sum256([]byte(token)), recipients: recipients, send: common.SendEmail}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			common.SysError("line manager monitoring listener stopped")
		}
	}()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	return nil
}

func monitorRecipients(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	items := strings.Split(raw, ",")
	if len(items) > 10 {
		return "", errors.New("monitor recipients exceed limit")
	}
	addresses := make([]string, 0, len(items))
	for _, item := range items {
		address, err := mail.ParseAddress(strings.TrimSpace(item))
		if err != nil || strings.ContainsAny(item, "\r\n") {
			return "", errors.New("invalid monitor recipient")
		}
		addresses = append(addresses, address.Address)
	}
	return strings.Join(addresses, ";"), nil
}

type monitorHandler struct {
	manager    *Manager
	tokenHash  [32]byte
	recipients string
	send       func(string, string, string) error
	mu         sync.Mutex
	lastMail   time.Time
	sending    bool
}

type monitorAlertEnvelope struct {
	Status string `json:"status"`
	Alerts []struct {
		Status string            `json:"status"`
		Labels map[string]string `json:"labels"`
	} `json:"alerts"`
}

var monitorAlertNames = map[string]string{
	"NewAPIGatewayUnavailable":       "网关监控入口无法连接",
	"NewAPIDatabaseUnavailable":      "数据库连接异常",
	"NewAPIHostDiskLow":              "服务器磁盘剩余空间不足",
	"NewAPIHostMemoryLow":            "服务器可用内存不足",
	"NewAPIContainerMemoryHigh":      "网关容器内存接近限制",
	"NewAPIQueueBacklog":             "渠道请求排队持续积压",
	"NewAPIDiagnosticBacklog":        "诊断日志补偿持续积压",
	"NewAPIDiagnosticLoss":           "诊断日志出现丢失记录",
	"NewAPIMailBacklog":              "渠道通知邮件积压或失败",
	"NewAPIProbeBudgetBlocked":       "恢复探测因预算限制暂停",
	"NewAPIStorageGrowth":            "诊断日志预计增长超过当前占用",
	"NewAPISelectionSlow":            "线路选择耗时持续偏高",
	"NewAPIMonitorTargetUnavailable": "运行监控采集目标不可用",
}

func (h *monitorHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	hash := sha256.Sum256([]byte(token))
	if !ok || subtle.ConstantTimeCompare(hash[:], h.tokenHash[:]) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/metrics" {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(h.manager.MonitorMetrics(r.Context())))
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/alerts" {
		http.NotFound(w, r)
		return
	}
	if h.recipients == "" {
		http.Error(w, "monitor recipients are not configured", http.StatusServiceUnavailable)
		return
	}
	var envelope monitorAlertEnvelope
	if err := common.DecodeJson(http.MaxBytesReader(w, r.Body, 32<<10), &envelope); err != nil || len(envelope.Alerts) == 0 || len(envelope.Alerts) > 50 || (envelope.Status != "firing" && envelope.Status != "resolved") {
		http.Error(w, "invalid alert envelope", http.StatusBadRequest)
		return
	}
	var body strings.Builder
	body.WriteString("<p>New API 运行监控通知。此通知不修改线路或渠道状态。</p><ul>")
	for _, alert := range envelope.Alerts {
		description, known := monitorAlertNames[alert.Labels["alertname"]]
		if !known || (alert.Status != "firing" && alert.Status != "resolved") {
			http.Error(w, "unsupported alert", http.StatusBadRequest)
			return
		}
		status := "异常"
		if alert.Status == "resolved" {
			status = "已恢复"
		}
		fmt.Fprintf(&body, "<li>%s：%s</li>", html.EscapeString(description), status)
	}
	body.WriteString("</ul><p>请在运行监控面板查看持续时间和指标。邮件采用至少一次投递，可能重复。</p>")
	h.mu.Lock()
	if h.sending || time.Since(h.lastMail) < time.Minute {
		h.mu.Unlock()
		w.Header().Set("Retry-After", "60")
		http.Error(w, "delivery rate limited", http.StatusTooManyRequests)
		return
	}
	h.sending = true
	h.mu.Unlock()
	err := h.send("New API 运行监控："+envelope.Status, h.recipients, body.String())
	h.mu.Lock()
	h.sending = false
	if err == nil {
		h.lastMail = time.Now()
	}
	h.mu.Unlock()
	if err != nil {
		http.Error(w, "SMTP delivery failed", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Labels are intentionally limited to fixed buckets; user, token, channel,
// model, request identifiers and error messages are never metric labels.
func (m *Manager) MonitorMetrics(parent context.Context) string {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	var out strings.Builder
	x := &m.execution
	x.mu.Lock()
	active, queued := 0, 0
	for _, item := range x.channels {
		active += item.active
		queued += item.queued
	}
	fmt.Fprintf(&out, "# TYPE newapi_line_selection_seconds histogram\nnewapi_line_selection_seconds_count %d\nnewapi_line_selection_seconds_sum %g\n", x.selections, float64(x.selectionNS)/1e9)
	for i, limit := range []string{"0.001", "0.005", "0.01", "0.02", "0.05", "0.1", "1"} {
		fmt.Fprintf(&out, "newapi_line_selection_seconds_bucket{le=%q} %d\n", limit, x.selectionBuckets[i])
	}
	fmt.Fprintf(&out, "newapi_line_selection_seconds_bucket{le=\"+Inf\"} %d\nnewapi_line_admission_rejections_total %d\n", x.selections, x.rejected)
	x.mu.Unlock()
	if m.clustered() {
		now, err := databaseMillis(m.db.WithContext(ctx))
		var sharedActive, sharedQueued int64
		if err == nil {
			err = m.db.WithContext(ctx).Model(&ClusterAdmission{}).Where("cluster = ? AND state = ? AND expires_at > ?", m.cluster.namespace, "active", now).Count(&sharedActive).Error
		}
		if err == nil {
			err = m.db.WithContext(ctx).Model(&ClusterAdmission{}).Where("cluster = ? AND state = ? AND expires_at > ?", m.cluster.namespace, "queued", now).Count(&sharedQueued).Error
		}
		out.WriteString("newapi_line_admission_global 1\n")
		if err == nil {
			fmt.Fprintf(&out, "newapi_line_channel_inflight %d\nnewapi_line_channel_queued %d\n", sharedActive, sharedQueued)
		}
	} else {
		fmt.Fprintf(&out, "newapi_line_admission_global 0\nnewapi_line_channel_inflight %d\nnewapi_line_channel_queued %d\n", active, queued)
	}
	if w := m.writers; w != nil {
		fmt.Fprintf(&out, "newapi_line_active_requests %d\n", w.active.Load())
		fmt.Fprintf(&out, "newapi_line_unclosed_diagnostics %d\n", w.unclosedCount())
		for _, name := range []string{"diagnostic", "health"} {
			var stats writeStats
			if name == "diagnostic" {
				stats = w.diagnostics.stats()
			} else {
				stats = w.health.stats()
			}
			fmt.Fprintf(&out, "newapi_line_queue_pending{queue=%q} %d\n", name, stats.Pending)
			fmt.Fprintf(&out, "newapi_line_queue_reserved{queue=%q} %d\n", name, stats.Reserved)
			fmt.Fprintf(&out, "newapi_line_queue_capacity{queue=%q} %d\n", name, stats.Capacity)
			fmt.Fprintf(&out, "newapi_line_queue_bytes{queue=%q} %d\n", name, stats.Bytes)
			fmt.Fprintf(&out, "newapi_line_queue_byte_limit{queue=%q} %d\n", name, stats.ByteLimit)
			fmt.Fprintf(&out, "newapi_line_queue_dropped_total{queue=%q} %d\n", name, stats.Dropped)
			fmt.Fprintf(&out, "newapi_line_queue_failed_total{queue=%q} %d\n", name, stats.Failed)
			fmt.Fprintf(&out, "newapi_line_queue_coalesced_total{queue=%q} %d\n", name, stats.Coalesced)
		}
	}
	spool := m.SpoolStatus()
	fmt.Fprintf(&out, "newapi_line_spool_pending %d\nnewapi_line_spool_bytes %d\nnewapi_line_spool_oldest_seconds %d\nnewapi_line_spool_lost_total %d\n", spool.Pending, spool.Bytes, spool.OldestSeconds, spool.Lost)
	var heap runtime.MemStats
	runtime.ReadMemStats(&heap)
	fmt.Fprintf(&out, "newapi_process_heap_bytes %d\nnewapi_process_goroutines %d\n", heap.HeapAlloc, runtime.NumGoroutine())
	// Linux cgroup v2 containers expose their own usage/limit. Missing or
	// unlimited values are omitted rather than replaced with host memory.
	for _, item := range []struct{ path, metric string }{
		{"/sys/fs/cgroup/memory.current", "newapi_container_memory_current_bytes"},
		{"/sys/fs/cgroup/memory.max", "newapi_container_memory_limit_bytes"},
	} {
		if data, err := os.ReadFile(item.path); err == nil {
			if value, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64); err == nil {
				fmt.Fprintf(&out, "%s %d\n", item.metric, value)
			}
		}
	}
	if memory, err := mem.VirtualMemoryWithContext(ctx); err == nil {
		fmt.Fprintf(&out, "newapi_system_memory_available_bytes %d\nnewapi_system_memory_total_bytes %d\n", memory.Available, memory.Total)
	}
	path := os.Getenv("LINE_MANAGER_MONITOR_DISK_PATH")
	if path == "" {
		path = "/data"
	}
	if usage, err := disk.UsageWithContext(ctx, path); err == nil {
		fmt.Fprintf(&out, "newapi_data_disk_free_bytes %d\nnewapi_data_disk_total_bytes %d\n", usage.Free, usage.Total)
	}
	db, err := m.db.DB()
	if err != nil || db.PingContext(ctx) != nil {
		out.WriteString("newapi_database_up 0\n")
		return out.String()
	}
	out.WriteString("newapi_database_up 1\n")
	pool := db.Stats()
	fmt.Fprintf(&out, "newapi_database_pool_open %d\nnewapi_database_pool_in_use %d\nnewapi_database_pool_wait_total %d\nnewapi_database_pool_wait_seconds_total %g\n", pool.OpenConnections, pool.InUse, pool.WaitCount, pool.WaitDuration.Seconds())
	var pending, failed, budget int64
	queries := []struct {
		model     any
		condition string
		args      []any
		count     *int64
	}{
		{&Notification{}, "status IN ?", []any{[]string{"pending", "sending"}}, &pending},
		{&Notification{}, "status = ?", []any{"failed"}, &failed},
		{&ProbeTask{}, "status = ? AND created_at >= ?", []any{"budget_blocked", time.Now().Add(-24 * time.Hour).Unix()}, &budget},
	}
	queryOK := true
	for _, item := range queries {
		if m.db.WithContext(ctx).Model(item.model).Where(item.condition, item.args...).Count(item.count).Error != nil {
			queryOK = false
			break
		}
	}
	if queryOK {
		fmt.Fprintf(&out, "newapi_line_mail_pending %d\nnewapi_line_mail_failed %d\nnewapi_line_probe_budget_blocked_24h %d\n", pending, failed, budget)
	}
	probeConfig := m.Snapshot().Config.Probes.normalized()
	location, err := time.LoadLocation(probeConfig.Timezone)
	if err == nil {
		var ledger ProbeBudgetLedger
		day := time.Now().In(location).Format("2006-01-02")
		if m.db.WithContext(ctx).Where("id = ?", probeLedgerID(day, "global")).Find(&ledger).Error == nil {
			fmt.Fprintf(&out, "newapi_line_probe_calls_today %d\nnewapi_line_probe_accounted_tokens_today %d\nnewapi_line_probe_unknown_usage_today %d\n", ledger.Calls, ledger.Tokens, ledger.Unknown)
			currency := ledger.CostCurrency
			if currency == "" {
				currency = probeConfig.CostCurrency
			}
			fmt.Fprintf(&out, "newapi_line_probe_reserved_or_verified_cost_micros_today{currency=%q} %d\n", currency, ledger.CostMicros)
		}
	}
	var sample CapacitySample
	if m.db.WithContext(ctx).Order("hour DESC").First(&sample).Error == nil {
		fmt.Fprintf(&out, "newapi_capacity_sample_timestamp_seconds %d\nnewapi_diagnostic_estimated_bytes %d\n", sample.Hour, sample.DiagnosticBytes)
		if sample.DatabaseBytes != nil {
			fmt.Fprintf(&out, "newapi_primary_database_bytes %d\n", *sample.DatabaseBytes)
		}
	}
	return out.String()
}
