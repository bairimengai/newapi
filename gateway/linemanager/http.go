package linemanager

import (
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// Register is mounted only behind the gateway's AdminAuth and native cookie
// origin guard. API keys used for model calls cannot access these operations.
func Register(group *gin.RouterGroup) {
	group.Use(func(c *gin.Context) {
		if Default == nil {
			c.AbortWithStatusJSON(503, gin.H{"success": false, "message": "Line manager is unavailable"})
			return
		}
		if err := Default.refreshClusterConfig(c.Request.Context()); err != nil {
			c.AbortWithStatusJSON(503, gin.H{"success": false, "message": "Shared configuration is temporarily unavailable"})
			return
		}
		c.Next()
	})
	RegisterPresets(group)
	RegisterHealthPolicies(group)
	RegisterNotifications(group)
	RegisterDiagnostics(group)
	RegisterAnalytics(group)
	RegisterExports(group)
	group.GET("/traffic", trafficHTTP)
	group.GET("/mix-traffic", mixTrafficHTTP)
	group.GET("/operations/window", operationsWindowHTTP)
	RegisterExecutionMetrics(group)
	RegisterSpoolManagement(group)
	RegisterCluster(group)
	RegisterCapacity(group)
	group.POST("/channels/:id/redistribute", redistributeQueueHTTP)
	group.GET("/protocols", func(c *gin.Context) { ok(c, ProtocolCapabilities()) })
	group.GET("/logs/:id/tasks", func(c *gin.Context) { Default.ProtocolTaskStatusHTTP(c) })
	group.GET("/config", func(c *gin.Context) { ok(c, Default.Snapshot()) })
	group.GET("/status", func(c *gin.Context) {
		Default.mu.RLock()
		defer Default.mu.RUnlock()
		ok(c, gin.H{"ready": true, "revision": Default.snapshot.Revision, "worker_running": Default.workerRunning, "single_instance": !Default.clustered()})
	})
	group.GET("/channels", func(c *gin.Context) {
		var channels []model.Channel
		if err := Default.db.Select("id", "name", "status", "models", "group", "priority").Order("id").Find(&channels).Error; err != nil {
			fail(c, err)
			return
		}
		result := make([]gin.H, 0, len(channels))
		for _, ch := range channels {
			result = append(result, gin.H{"id": ch.Id, "name": ch.Name, "status": ch.Status, "models": ch.Models, "group": ch.Group, "priority": ch.GetPriority()})
		}
		ok(c, result)
	})
	group.POST("/preview", func(c *gin.Context) {
		var input struct {
			Config Config `json:"config"`
			Quick  bool   `json:"quick_enable"`
		}
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20), &input); err != nil {
			fail(c, err)
			return
		}
		input.Config.normalizeModelHealth()
		if err := input.Config.Validate(); err != nil {
			fail(c, err)
			return
		}
		impacts, warnings := Default.Preview(input.Config)
		if input.Quick {
			impacts = append(impacts, Default.quickHealthPreview(input.Config)...)
		}
		ok(c, gin.H{"impacts": impacts, "warnings": warnings})
	})
	group.PUT("/config", func(c *gin.Context) {
		var input struct {
			Quick    bool            `json:"quick_enable"`
			Edits    []candidateEdit `json:"candidate_edits"`
			Expected int64           `json:"expected_revision"`
			Config   Config          `json:"config"`
			Note     string          `json:"note"`
		}
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20), &input); err != nil {
			fail(c, err)
			return
		}
		snapshot, err := Default.publish(input.Expected, input.Config, c.GetInt("id"), input.Note, input.Quick, input.Edits...)
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, snapshot)
	})
	group.GET("/versions", func(c *gin.Context) {
		var versions []Version
		if err := Default.db.Order("id DESC").Limit(200).Find(&versions).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, versions)
	})
	group.POST("/rollback", func(c *gin.Context) {
		var input struct {
			Revision int64  `json:"revision"`
			Expected int64  `json:"expected_revision"`
			Note     string `json:"note"`
		}
		if err := common.DecodeJson(c.Request.Body, &input); err != nil {
			fail(c, err)
			return
		}
		var version Version
		if err := Default.db.First(&version, input.Revision).Error; err != nil {
			fail(c, err)
			return
		}
		var cfg Config
		if err := common.UnmarshalJsonStr(string(version.Payload), &cfg); err != nil {
			fail(c, err)
			return
		}
		snapshot, err := Default.Publish(input.Expected, cfg, c.GetInt("id"), fmt.Sprintf("Rollback to %d: %s", input.Revision, input.Note))
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, snapshot)
	})
	group.GET("/states", func(c *gin.Context) { ok(c, Default.States()) })
	epochAction := func(action, resultKey string) gin.HandlerFunc {
		return func(c *gin.Context) {
			var input struct {
				Key   string `json:"key"`
				Epoch uint64 `json:"epoch"`
			}
			if err := common.DecodeJson(c.Request.Body, &input); err != nil || input.Epoch == 0 || input.Key == "" {
				fail(c, errors.New("key and positive epoch required"))
				return
			}
			err := Default.applyHealthAction(input.Key, action, 0, fmt.Sprintf("%s by administrator #%d", action, c.GetInt("id")), input.Epoch)
			if err != nil && !errors.Is(err, errAutoEnableSkipped) {
				fail(c, err)
				return
			}
			ok(c, gin.H{resultKey: err == nil})
		}
	}
	group.POST("/states/enable-auto", epochAction("enable_auto", "enabled"))
	group.POST("/states/disable-selected", epochAction("disable_selected", "disabled"))
	group.POST("/states/probe-disabled", epochAction("probe_disabled", "queued"))
	group.POST("/states/probe-auto", epochAction("probe_auto", "queued"))
	group.POST("/states/action", func(c *gin.Context) {
		var input struct {
			Key      string `json:"key"`
			Action   string `json:"action"`
			Duration int    `json:"duration_seconds"`
			Reason   string `json:"reason"`
		}
		if err := common.DecodeJson(c.Request.Body, &input); err != nil {
			fail(c, err)
			return
		}
		if err := Default.Action(input.Key, input.Action, input.Duration, input.Reason); err != nil {
			fail(c, err)
			return
		}
		ok(c, Default.States())
	})
	group.GET("/concurrency", func(c *gin.Context) {
		var userID *int
		if v := c.Query("user_id"); v != "" {
			id, err := strconv.Atoi(v)
			if err != nil || id < 0 {
				fail(c, errors.New("invalid user id"))
				return
			}
			userID = &id
		}
		filter := concurrencyFilter{UserID: userID, Alias: c.Query("alias"), Model: c.Query("model"), ReturnedModel: c.Query("returned_model")}
		stats, err := Default.concurrency(c.Request.Context(), filter, time.Now())
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, stats)
	})
	group.GET("/traces", func(c *gin.Context) {
		page, size := pagination(c)
		query, err := traceQuery(c, Default.db)
		if err != nil {
			fail(c, err)
			return
		}
		var total int64
		if err := query.Count(&total).Error; err != nil {
			fail(c, err)
			return
		}
		var traces []Trace
		if err := query.Order("created_at DESC").Offset((page - 1) * size).Limit(size).Find(&traces).Error; err != nil {
			fail(c, err)
			return
		}
		coverage, err := traceFilterCoverage(c, Default.db)
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"items": traces, "total": total, "coverage": coverage})
	})
	group.GET("/traces/export", func(c *gin.Context) {
		coverage, err := traceFilterCoverage(c, Default.db)
		if err != nil {
			fail(c, err)
			return
		}
		if coverage.AttemptFilterIncomplete {
			fail(c, errors.New("matching time range contains expired attempt details; narrow the range or remove attempt filters"))
			return
		}
		query, err := traceQuery(c, Default.db)
		if err != nil {
			fail(c, err)
			return
		}
		var traces []Trace
		if err = query.Order("created_at DESC").Limit(10000).Find(&traces).Error; err != nil {
			fail(c, err)
			return
		}
		c.Header("Content-Type", "text/csv; charset=utf-8")
		c.Header("Content-Disposition", `attachment; filename="line-traces.csv"`)
		_, _ = c.Writer.WriteString("\uFEFF")
		writer := csv.NewWriter(c.Writer)
		_ = writer.Write([]string{"request_id", "created_at", "user_id", "token_id", "alias", "line_id", "revision", "success", "attempts", "failures", "first_packet_ms", "first_text_ms", "complete_ms", "input_tokens", "output_tokens", "usage_source", "error"})
		for _, trace := range traces {
			packet, text := "", ""
			if trace.FirstPacketMS != nil {
				packet = strconv.FormatInt(*trace.FirstPacketMS, 10)
			}
			if trace.FirstTextMS != nil {
				text = strconv.FormatInt(*trace.FirstTextMS, 10)
			}
			_ = writer.Write([]string{csvCell(trace.ID), time.Unix(trace.CreatedAt, 0).UTC().Format(time.RFC3339), strconv.Itoa(trace.UserID), strconv.Itoa(trace.TokenID), csvCell(trace.Alias), csvCell(trace.LineID), strconv.FormatInt(trace.Revision, 10), strconv.FormatBool(trace.Success), strconv.Itoa(trace.AttemptsCount), strconv.Itoa(trace.FailuresCount), packet, text, strconv.FormatInt(trace.CompleteMS, 10), TokenCSV(trace.InputTokens, trace.UsageSource), TokenCSV(trace.OutputTokens, trace.UsageSource), UsageCSVSource(trace.UsageSource), csvCell(trace.Error)})
		}
		writer.Flush()
	})
	group.GET("/traces/:id", func(c *gin.Context) {
		trace, err := Default.TraceDetail(c.Param("id"))
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, trace)
	})
	group.GET("/traces/:id/billing", func(c *gin.Context) {
		var trace Trace
		if err := Default.db.First(&trace, "id = ?", c.Param("id")).Error; err != nil {
			fail(c, err)
			return
		}
		status, bills := nativeBills(trace)
		ok(c, gin.H{"status": status, "items": bills})
	})
	group.GET("/incidents", func(c *gin.Context) {
		page, size := pagination(c)
		var total int64
		query := Default.db.Model(&Incident{})
		if err := query.Count(&total).Error; err != nil {
			fail(c, err)
			return
		}
		var incidents []Incident
		if err := query.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&incidents).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"items": incidents, "total": total})
	})
}
func csvCell(value string) string {
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + value
	}
	return value
}
func ok(c *gin.Context, data any) { c.JSON(200, gin.H{"success": true, "data": data}) }
func fail(c *gin.Context, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, ErrConflict) {
		status = http.StatusConflict
	}
	c.JSON(status, gin.H{"success": false, "message": err.Error()})
}
func pagination(c *gin.Context) (int, int) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	return max(1, page), min(100, max(1, size))
}

func (m *Manager) Preview(cfg Config) ([]string, []string) {
	impacts, warnings := []string{}, []string{}
	if cfg.Diagnostics.Enabled {
		p, err := m.RetentionPreview(cfg.Diagnostics, time.Now())
		if err != nil {
			warnings = append(warnings, "Diagnostic retention count unavailable; do not enable expiry until this is resolved")
		} else {
			impacts = append(impacts, fmt.Sprintf("Diagnostic expiry: %d attempt details and %d request summaries qualify; native bills are preserved", p.Details, p.Summaries))
		}
	}
	m.mu.RLock()
	for key, e := range m.healthEntities {
		if m.snapshot.Config.entityPolicyVersion(e) != cfg.entityPolicyVersion(e) {
			impacts = append(impacts, "New health sample window (existing penalties preserved): "+key)
		}
	}
	m.mu.RUnlock()
	for _, line := range cfg.Routing.Lines {
		impacts = append(impacts, fmt.Sprintf("Line %s: %d model pools; new requests use the published version", line.ID, len(line.Pools)))
		for _, pool := range line.Pools {
			for _, candidate := range pool.Channels {
				var ch model.Channel
				err := m.db.Select("id", "status", "models", "group").First(&ch, candidate.ID).Error
				if err != nil {
					warnings = append(warnings, fmt.Sprintf("%s/%s: channel %d is missing; remaining configured candidates will be selected", line.ID, pool.Alias, candidate.ID))
					continue
				}
				if ch.Status != common.ChannelStatusEnabled {
					warnings = append(warnings, fmt.Sprintf("%s/%s: channel %d is disabled; remaining configured candidates will be selected", line.ID, pool.Alias, candidate.ID))
				}
				for _, target := range candidate.Models {
					if target.Name != pool.Alias {
						warnings = append(warnings, fmt.Sprintf("%s/%s -> channel %d model %s: explicit substitution; native entry-model pricing is unchanged", line.ID, pool.Alias, candidate.ID, target.Name))
					}
					if !strings.Contains(","+ch.Models+",", ","+target.Name+",") {
						warnings = append(warnings, fmt.Sprintf("Channel %d does not list model %s; explicit configured target will still be sent", candidate.ID, target.Name))
					}
				}
			}
		}
	}
	return impacts, warnings
}
