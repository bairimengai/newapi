package linemanager

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

// HealthPolicies is opt-in for an existing installation: legacy global states
// retain their meaning until the administrator explicitly enables local rules.
// Shared is deliberately independent from all route-specific overrides.
type HealthPolicies struct {
	Templates []HealthTemplate `json:"templates,omitempty"`
	Enabled   bool             `json:"enabled"`
	Shared    *EffectivePolicy `json:"shared,omitempty"`
	Overrides []PolicyOverride `json:"overrides"`
}
type HealthTemplate struct {
	Name   string          `json:"name"`
	Policy EffectivePolicy `json:"policy"`
}

type PolicyOverride struct {
	CandidateHealthOnly bool            `json:"candidate_health_only,omitempty"`
	Scope               string          `json:"scope"`
	LineID              string          `json:"line_id"`
	Alias               string          `json:"alias,omitempty"`
	ChannelID           int             `json:"channel_id,omitempty"`
	Model               string          `json:"model,omitempty"`
	Quality             *QualityConfig  `json:"quality,omitempty"`
	Health              *HealthConfig   `json:"health,omitempty"`
	Recovery            *RecoveryConfig `json:"recovery,omitempty"`
}
type EffectivePolicy struct {
	Quality  QualityConfig     `json:"quality"`
	Health   HealthConfig      `json:"health"`
	Recovery RecoveryConfig    `json:"recovery"`
	Sources  map[string]string `json:"sources,omitempty"`
}
type HealthEntity struct {
	Scope     string `json:"scope"`
	LineID    string `json:"line_id,omitempty"`
	Alias     string `json:"alias,omitempty"`
	ChannelID int    `json:"channel_id,omitempty"`
	Model     string `json:"model,omitempty"`
}

func (e HealthEntity) Key() string {
	if e.Scope == "channel" {
		return "channel:" + strconv.Itoa(e.ChannelID)
	}
	if e.Scope == "model" {
		return "model:" + strconv.Itoa(e.ChannelID) + ":" + e.Model
	}
	data, _ := common.Marshal(e)
	sum := sha256.Sum256(data)
	return e.Scope + ":" + hex.EncodeToString(sum[:])
}
func (e HealthEntity) Target() routekit.Target {
	return routekit.Target{LineID: e.LineID, Alias: e.Alias, ChannelID: e.ChannelID, Model: e.Model}
}
func (c Config) PolicyFor(target routekit.Target) EffectivePolicy {
	p := EffectivePolicy{Quality: c.Quality, Health: c.Health, Recovery: c.Recovery, Sources: map[string]string{"quality": "global", "health": "global", "recovery": "global"}}
	if !c.Policies.Enabled {
		return p
	}
	for _, scope := range []string{"line", "alias", "candidate"} {
		for _, o := range c.Policies.Overrides {
			if o.Scope != scope || o.LineID != target.LineID || (scope != "line" && o.Alias != target.Alias) || (scope == "candidate" && (o.ChannelID != target.ChannelID || o.Model != target.Model)) {
				continue
			}
			if o.Quality != nil {
				p.Quality = *o.Quality
				p.Sources["quality"] = scope
			}
			if o.Health != nil {
				p.Health = *o.Health
				p.Sources["health"] = scope
			}
			if o.Recovery != nil {
				p.Recovery = *o.Recovery
				p.Sources["recovery"] = scope
			}
		}
	}
	return p
}
func (c Config) policyForEntity(e HealthEntity) EffectivePolicy {
	if (e.Scope == "channel" || e.Scope == "model") && c.Policies.Enabled && c.Policies.Shared != nil {
		return *c.Policies.Shared
	}
	return c.PolicyFor(e.Target())
}
func policyVersion(p EffectivePolicy) int64 {
	p.Sources = nil
	data, _ := common.Marshal(p)
	sum := sha256.Sum256(data)
	return int64(binary.BigEndian.Uint64(sum[:8])%0x7ffffffffffffffe) + 1
}
func policyRule(p EffectivePolicy) healthkit.Rule {
	return healthRule(Config{Quality: p.Quality, Health: p.Health, Recovery: p.Recovery}, policyVersion(p))
}

// Line and alias policies supply defaults to their candidates. The runtime
// never aggregates automatic penalties at a broader scope than one model.
func (c Config) observesEntity(e HealthEntity) bool {
	return e.Scope == "model" || e.Scope == "route_candidate"
}

// Older clients, templates and saved revisions can contain broader scopes.
func (c *Config) normalizeModelHealth() {
	modelOnly := func(h *HealthConfig) {
		if h.Scope == "channel" || h.Scope == "both" {
			h.Scope = "model"
		}
	}
	modelOnly(&c.Health)
	if shared := c.Policies.Shared; shared != nil {
		modelOnly(&shared.Health)
	}
	for i := range c.Policies.Templates {
		modelOnly(&c.Policies.Templates[i].Policy.Health)
	}
	for i := range c.Policies.Overrides {
		o := &c.Policies.Overrides[i]
		if o.Health != nil {
			modelOnly(o.Health)
			o.CandidateHealthOnly = o.Scope == "line" || o.Scope == "alias"
		}
	}
}

func (c Config) entityPolicyVersion(e HealthEntity) int64 {
	version := policyVersion(c.policyForEntity(e))
	if c.observesEntity(e) {
		return version
	}
	// Distinguish a disabled ancestor rule from the same explicit rule values.
	sum := sha256.Sum256([]byte(fmt.Sprintf("inactive:%d", version)))
	return int64(binary.BigEndian.Uint64(sum[:8])%0x7ffffffffffffffe) + 1
}

// HealthEntities includes ancestors even when the candidate is already stopped,
// so forcing one entity cannot silently bypass another entity's restriction.
func (c Config) HealthEntities(t routekit.Target) []HealthEntity {
	entities := []HealthEntity{}
	if !c.Policies.Enabled || c.Policies.Shared != nil {
		entities = append(entities, HealthEntity{Scope: "channel", ChannelID: t.ChannelID}, HealthEntity{Scope: "model", ChannelID: t.ChannelID, Model: t.Model})
	}
	if c.Policies.Enabled && t.LineID != "" {
		entities = append(entities, HealthEntity{Scope: "route_line", LineID: t.LineID}, HealthEntity{Scope: "route_alias", LineID: t.LineID, Alias: t.Alias}, HealthEntity{Scope: "route_candidate", LineID: t.LineID, Alias: t.Alias, ChannelID: t.ChannelID, Model: t.Model})
	}
	return entities
}
func (c Config) validatePolicies() error {
	// Validate stored overrides even while disabled; enabling them later must
	// not expose a policy that bypassed validation while it was inactive.
	c.Policies.Enabled = true
	if len(c.Policies.Overrides) > 10000 {
		return errors.New("too many health policy overrides")
	}
	if len(c.Policies.Templates) > 100 {
		return errors.New("too many health rule templates")
	}
	names := map[string]bool{}
	for _, template := range c.Policies.Templates {
		if strings.TrimSpace(template.Name) == "" || template.Name != strings.TrimSpace(template.Name) || len([]rune(template.Name)) > 80 || names[template.Name] {
			return errors.New("invalid or duplicate health rule template name")
		}
		names[template.Name] = true
		if err := validatePolicy(template.Policy); err != nil {
			return fmt.Errorf("health rule template %s: %w", template.Name, err)
		}
	}
	if c.Policies.Shared != nil {
		if err := validatePolicy(*c.Policies.Shared); err != nil {
			return fmt.Errorf("shared policy: %w", err)
		}
	}
	seen := map[string]bool{}
	for _, o := range c.Policies.Overrides {
		if o.Scope != "line" && o.Scope != "alias" && o.Scope != "candidate" {
			return errors.New("invalid health policy scope")
		}
		key := HealthEntity{Scope: o.Scope, LineID: o.LineID, Alias: o.Alias, ChannelID: o.ChannelID, Model: o.Model}.Key()
		if seen[key] {
			return errors.New("duplicate health policy scope")
		}
		seen[key] = true
		found := false
		for _, line := range c.Routing.Lines {
			if line.ID != o.LineID {
				continue
			}
			if o.Scope == "line" {
				found = o.Alias == "" && o.ChannelID == 0 && o.Model == ""
				break
			}
			for _, pool := range line.Pools {
				if pool.Alias != o.Alias {
					continue
				}
				if o.Scope == "alias" {
					found = o.ChannelID == 0 && o.Model == ""
					break
				}
				for _, ch := range pool.Channels {
					if ch.ID != o.ChannelID {
						continue
					}
					for _, m := range ch.Models {
						if m.Name == o.Model {
							found = true
						}
					}
				}
			}
		}
		if !found {
			return errors.New("health policy references an unknown or invalid route entity")
		}
		if o.Quality == nil && o.Health == nil && o.Recovery == nil {
			return errors.New("empty health policy override")
		}
		if err := validatePolicy(c.PolicyFor(routekit.Target{LineID: o.LineID, Alias: o.Alias, ChannelID: o.ChannelID, Model: o.Model})); err != nil {
			return err
		}
	}
	// Validate every inherited combination; valid individual sections may still
	// conflict after inheritance (for example successes exceeds attempts).
	for _, line := range c.Routing.Lines {
		for _, pool := range line.Pools {
			for _, ch := range pool.Channels {
				for _, m := range ch.Models {
					if err := validatePolicy(c.PolicyFor(routekit.Target{LineID: line.ID, Alias: pool.Alias, ChannelID: ch.ID, Model: m.Name})); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}
func (m *Manager) entityLocked(key string) (HealthEntity, error) {
	if e, ok := m.healthEntities[key]; ok {
		return e, nil
	}
	id, name, err := parseHealthKey(key)
	if err != nil {
		return HealthEntity{}, err
	}
	scope := "channel"
	if name != "" {
		scope = "model"
	}
	return HealthEntity{Scope: scope, ChannelID: id, Model: name}, nil
}
func (m *Manager) targetHealthKeys(t routekit.Target) []string {
	lock := m.relayLock()
	lock.RLock()
	defer lock.RUnlock()
	return m.targetHealthKeysLocked(t)
}
func (m *Manager) targetHealthKeysLocked(t routekit.Target) []string {
	entities := m.snapshot.Config.HealthEntities(t)
	result := make([]string, 0, len(entities))
	for _, e := range entities {
		result = append(result, e.Key())
	}
	// Existing shared manual/native constraints remain effective even after the
	// local-policy feature is enabled without shared automatic observations.
	for _, key := range healthKeys(t.ChannelID, t.Model) {
		if _, ok := m.states[key]; ok {
			result = append(result, key)
		}
	}
	for _, e := range []HealthEntity{{Scope: "route_line", LineID: t.LineID}, {Scope: "route_alias", LineID: t.LineID, Alias: t.Alias}, {Scope: "route_candidate", LineID: t.LineID, Alias: t.Alias, ChannelID: t.ChannelID, Model: t.Model}} {
		if _, ok := m.states[e.Key()]; ok {
			result = append(result, e.Key())
		}
	}
	return result
}

type HealthWindow struct {
	ID         string    `gorm:"primaryKey;size:100" json:"id"`
	Key        string    `gorm:"size:240;index" json:"key"`
	Epoch      uint64    `json:"epoch"`
	ArchivedAt int64     `gorm:"index" json:"archived_at"`
	Payload    LargeText `json:"payload"`
}

func (HealthWindow) TableName() string { return "line_manager_health_windows" }
func healthModels() []any {
	return []any{&HealthWindow{}, &ProbeTask{}, &ProbeAttempt{}, &ProbeBudgetLedger{}, &ProbeBatch{}, &ProbeBatchAction{}}
}

func RegisterHealthPolicies(group *gin.RouterGroup) {
	group.GET("/policies/effective", func(c *gin.Context) {
		cfg := Default.Snapshot().Config
		id, _ := strconv.Atoi(c.Query("channel_id"))
		t := routekit.Target{LineID: c.Query("line_id"), Alias: c.Query("alias"), ChannelID: id, Model: c.Query("model")}
		ok(c, gin.H{"policy": cfg.PolicyFor(t), "entities": cfg.HealthEntities(t), "shared": cfg.Policies.Shared})
	})
	group.GET("/policies/windows", func(c *gin.Context) {
		var rows []HealthWindow
		q := Default.db.Order("archived_at DESC").Limit(200)
		if key := strings.TrimSpace(c.Query("key")); key != "" {
			q = q.Where("key = ?", key)
		}
		if err := q.Find(&rows).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, rows)
	})
	group.POST("/policies/preview", func(c *gin.Context) {
		var input struct {
			Config Config `json:"config"`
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
		Default.mu.RLock()
		defer Default.mu.RUnlock()
		changed := []string{}
		for key, e := range Default.healthEntities {
			if Default.snapshot.Config.entityPolicyVersion(e) != input.Config.entityPolicyVersion(e) {
				changed = append(changed, key)
			}
		}
		sort.Strings(changed)
		ok(c, gin.H{"new_window_keys": changed, "penalties_preserved": true, "manual_disables_preserved": true})
	})
	registerProbeHTTP(group)
}
