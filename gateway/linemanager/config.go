// Package linemanager adds explicit, versioned routing to New API. It never
// replaces native authentication, token permissions, or the billing session.
package linemanager

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"local/newapi/routekit"
)

type QualityConfig struct {
	MaxFirstTextMS       int    `json:"max_first_text_ms"`
	MinOutputTokens      int    `json:"min_output_tokens"`
	MaxOutputTokens      int    `json:"max_output_tokens"`
	AllowEstimatedTokens bool   `json:"allow_estimated_tokens"`
	UnknownUsage         string `json:"unknown_usage"`
	RequireText          bool   `json:"require_text"`
	EmptyIsFailure       bool   `json:"empty_is_failure"`
}
type HealthConfig struct {
	MaxSamples       int     `json:"max_samples"`
	Comparison       string  `json:"comparison"`
	WindowSeconds    int     `json:"window_seconds"`
	MinSamples       int     `json:"min_samples"`
	SuccessThreshold float64 `json:"success_threshold"`
	FailureThreshold float64 `json:"failure_threshold"`
	InstantFailure   bool    `json:"instant_failure"`
	Action           string  `json:"action"`
	Scope            string  `json:"scope"`
}
type RecoveryConfig struct {
	Mode            string `json:"mode,omitempty"`
	CoverageMode    string `json:"coverage_mode"`
	CooldownSeconds *int   `json:"cooldown_seconds,omitempty"`
	ProbeIntervalMS int    `json:"probe_interval_ms"`
	Enabled         bool   `json:"enabled"`
	IntervalSeconds int    `json:"interval_seconds"`
	Attempts        int    `json:"attempts"`
	Successes       int    `json:"successes"`
	Consecutive     bool   `json:"consecutive"`
	Timezone        string `json:"timezone"`
	StartHour       int    `json:"start_hour"`
	EndHour         int    `json:"end_hour"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
}
type NotificationsConfig struct {
	DigestSeconds        int                 `json:"digest_seconds,omitempty"`
	FailureWindowSeconds int                 `json:"failure_window_seconds,omitempty"`
	FailureMinRequests   int                 `json:"failure_min_requests,omitempty"`
	FailurePercent       int                 `json:"failure_percent,omitempty"`
	Enabled              bool                `json:"enabled"`
	Recipients           []string            `json:"recipients"`
	MaxRetries           int                 `json:"max_retries"`
	Groups               []NotificationGroup `json:"groups"`
	Events               []string            `json:"events"`
	MergeWindowSeconds   int                 `json:"merge_window_seconds"`
	MaxPerMinute         int                 `json:"max_per_minute"`
}
type Config struct {
	ModelOrder            map[string][]int    `json:"model_order,omitempty"`
	Maintenance           bool                `json:"maintenance,omitempty"`
	AutomaticProbesPaused bool                `json:"automatic_probes_paused,omitempty"`
	Routing               routekit.Config     `json:"routing"`
	Quality               QualityConfig       `json:"quality"`
	Health                HealthConfig        `json:"health"`
	Recovery              RecoveryConfig      `json:"recovery"`
	Notifications         NotificationsConfig `json:"notifications"`
	Policies              HealthPolicies      `json:"policies"`
	Probes                ProbeConfig         `json:"probes"`
	Diagnostics           DiagnosticsConfig   `json:"diagnostics"`
	Execution             ExecutionConfig     `json:"execution"`
}
type Snapshot struct {
	Revision int64  `json:"revision"`
	Config   Config `json:"config"`
}

func DefaultConfig() Config {
	return Config{
		Routing:       routekit.Config{Lines: []routekit.Line{}, Bindings: routekit.Bindings{Groups: map[string]string{}, Tokens: map[string]string{}}},
		Quality:       QualityConfig{UnknownUsage: "observe", EmptyIsFailure: true},
		Health:        HealthConfig{MaxSamples: 100, Comparison: "success_below", WindowSeconds: 600, MinSamples: 20, SuccessThreshold: .8, FailureThreshold: .2, Action: "disable", Scope: "model"},
		Recovery:      RecoveryConfig{IntervalSeconds: 300, Attempts: 3, Successes: 2, Consecutive: true, Timezone: "Asia/Shanghai", EndHour: 24, TimeoutSeconds: 30},
		Notifications: NotificationsConfig{Recipients: []string{}, MaxRetries: 5, Groups: []NotificationGroup{}, Events: []string{}, MergeWindowSeconds: 300, MaxPerMinute: 10},
		Probes:        DefaultProbeConfig(),
		Diagnostics:   DefaultDiagnostics(),
		Execution:     DefaultExecution(),
	}
}

func (c Config) Validate() error {
	for name, ids := range c.ModelOrder {
		seen := map[int]bool{}
		if strings.TrimSpace(name) == "" {
			return errors.New("invalid model name")
		}
		for _, id := range ids {
			if id <= 0 || seen[id] {
				return errors.New("invalid model channel order")
			}
			seen[id] = true
		}
	}
	if len(c.Routing.Lines) > 1000 {
		return errors.New("too many lines")
	}
	for _, line := range c.Routing.Lines {
		if len(line.ID) > 120 || len(line.Pools) > 1000 {
			return errors.New("line ID or model pool count exceeds the limit")
		}
		for _, pool := range line.Pools {
			if len(pool.Alias) > 200 || len(pool.Channels) > 500 {
				return errors.New("alias or channel count exceeds the limit")
			}
			for _, channel := range pool.Channels {
				if len(channel.Models) > 1000 {
					return errors.New("too many models in a channel")
				}
				for _, model := range channel.Models {
					if strings.TrimSpace(model.Name) != model.Name {
						return errors.New("model names must not contain leading or trailing whitespace")
					}
					if len(model.Name) > 200 {
						return errors.New("model name exceeds 200 bytes")
					}
				}
			}
		}
	}
	routing := c.Routing
	routing.Lines = append([]routekit.Line(nil), c.Routing.Lines...)
	for i := range routing.Lines {
		if routing.Lines[i].Version < 1 {
			routing.Lines[i].Version = 1
		}
	}
	if _, err := routekit.New(routing); err != nil {
		return err
	}
	if err := validatePolicy(EffectivePolicy{Quality: c.Quality, Health: c.Health, Recovery: c.Recovery}); err != nil {
		return err
	}
	if err := c.validatePolicies(); err != nil {
		return err
	}
	if err := c.Probes.Validate(); err != nil {
		return err
	}
	if err := c.Diagnostics.Validate(); err != nil {
		return err
	}
	if err := c.Execution.Validate(); err != nil {
		return err
	}
	return validateNotifications(c.Notifications)
}

func validatePolicy(p EffectivePolicy) error {
	q, h, r := p.Quality, p.Health, p.Recovery
	if r.Mode != "" && r.Mode != "inspect" && r.Mode != "restore" {
		return errors.New("unsupported recovery mode")
	}
	if r.Mode != "" && (r.Successes < 1 || r.Successes > r.Attempts) {
		return errors.New("successes must be between one and attempts")
	}
	if r.CoverageMode != "" && r.CoverageMode != "per_alias" && r.CoverageMode != "all" {
		return errors.New("recovery coverage_mode must be per_alias or all")
	}
	if (r.CooldownSeconds != nil && (*r.CooldownSeconds < 0 || *r.CooldownSeconds > 604800)) || r.ProbeIntervalMS < 0 || r.ProbeIntervalMS > 60000 {
		return errors.New("invalid recovery cooldown or probe interval")
	}
	if h.MaxSamples < 0 || h.MaxSamples > 100000 || (h.MaxSamples > 0 && h.MaxSamples < h.MinSamples) {
		return errors.New("max_samples must be at least min_samples and at most 100000")
	}
	if h.Comparison != "success_below" && h.Comparison != "failure_at_least" {
		return errors.New("invalid health comparison")
	}
	if q.MaxFirstTextMS < 0 {
		return errors.New("max_first_text_ms must be nonnegative")
	}
	if q.MinOutputTokens < 0 || q.MaxOutputTokens < 0 || (q.MaxOutputTokens > 0 && q.MaxOutputTokens < q.MinOutputTokens) {
		return errors.New("invalid output token limits")
	}
	if q.UnknownUsage != "observe" && q.UnknownUsage != "fail" {
		return errors.New("unknown_usage must be observe or fail")
	}
	if h.WindowSeconds < 1 || h.WindowSeconds > 86400*7 || h.MinSamples < 1 || h.MinSamples > 100000 {
		return errors.New("invalid health sampling window")
	}
	if h.SuccessThreshold < 0 || h.SuccessThreshold > 1 || h.FailureThreshold < 0 || h.FailureThreshold > 1 {
		return errors.New("health thresholds must be between zero and one")
	}
	if h.Action != "disable" && h.Action != "deprioritize" && h.Action != "observe" {
		return errors.New("invalid health action")
	}
	if h.Scope != "model" {
		return errors.New("invalid health scope")
	}
	if r.IntervalSeconds < 10 || r.IntervalSeconds > 604800 || r.Attempts < 1 || r.Attempts > 100 || r.TimeoutSeconds < 1 || r.TimeoutSeconds > 300 || r.StartHour < 0 || r.StartHour > 23 || r.EndHour < 0 || r.EndHour > 24 {
		return errors.New("invalid recovery schedule")
	}
	if _, err := time.LoadLocation(r.Timezone); err != nil {
		return fmt.Errorf("invalid recovery timezone: %w", err)
	}
	return nil
}

func cloneConfig(c Config) Config {
	data, _ := common.Marshal(c)
	var result Config
	_ = common.Unmarshal(data, &result)
	return result
}
