package linemanager

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

// Compare enabled targets by identity. Slice indices change when a model moves.
type quickRank struct {
	order       int
	primary     bool
	modelOrder  bool
	soleChannel bool
	soleModel   bool
}

func quickTargets(cfg Config) map[HealthEntity]quickRank {
	result := make(map[HealthEntity]quickRank)
	for _, line := range cfg.Routing.Lines {
		if !line.Enabled {
			continue
		}
		for _, pool := range line.Pools {
			members := make(map[int]bool)
			ranks := make(map[HealthEntity]quickRank)
			first := math.MaxInt
			for _, ch := range pool.Channels {
				if !ch.Enabled {
					continue
				}
				for _, m := range ch.Models {
					if !m.Enabled {
						continue
					}
					members[ch.ID] = true
					rank := quickRank{order: -ch.Priority, modelOrder: pool.Mode == routekit.ModelPriority}
					if pool.Mode == routekit.ModelPriority {
						rank.order = m.Position
						if rank.order == 0 {
							rank.order = math.MaxInt
						}
					}
					first = min(first, rank.order)
					ranks[HealthEntity{Scope: "route_candidate", LineID: line.ID, Alias: pool.Alias, ChannelID: ch.ID, Model: m.Name}] = rank
				}
			}
			for e, rank := range ranks {
				rank.primary = rank.order == first
				rank.soleChannel = len(members) == 1
				rank.soleModel = len(ranks) == 1
				result[e] = rank
			}
		}
	}
	return result
}

func quickPromotions(before, after Config) []HealthEntity {
	old := quickTargets(before)
	var promoted []HealthEntity
	for e, rank := range quickTargets(after) {
		prev, exists := old[e]
		raised := rank.modelOrder == prev.modelOrder && rank.order < prev.order
		becamePreferred := rank.primary && !prev.primary
		becameSole := (rank.soleChannel && !prev.soleChannel) || (rank.soleModel && !prev.soleModel)
		if !exists || raised || becamePreferred || becameSole {
			promoted = append(promoted, e)
		}
	}
	return promoted
}

type candidateEdit struct {
	HealthEntity
	Epoch  uint64          `json:"epoch"`
	Status healthkit.Phase `json:"status"`
}

// The config CAS, health epochs, archived samples and audit events commit together.
func (m *Manager) commitQuickLocked(cfg Config, targets []HealthEntity, actor int, save func(*gorm.DB) error, edits []candidateEdit) error {
	actions := map[HealthEntity]healthkit.Phase{}
	explicit := map[HealthEntity]bool{}
	if len(edits) > 0 {
		enabled := quickTargets(cfg)
		if !cfg.Policies.Enabled {
			return fmt.Errorf("line-specific health policies are disabled")
		}
		for _, edit := range edits {
			e := edit.HealthEntity
			if _, ok := enabled[e]; !ok || explicit[e] {
				return fmt.Errorf("candidate is missing, disabled or duplicated: %s / %s / #%d / %s", e.LineID, e.Alias, e.ChannelID, e.Model)
			}
			if edit.Status != healthkit.Available && edit.Status != healthkit.Disabled && edit.Status != healthkit.Deprioritized {
				return fmt.Errorf("invalid candidate status")
			}
			if m.states[e.Key()].Epoch != edit.Epoch {
				return fmt.Errorf("%w: candidate health changed; refresh before saving", ErrConflict)
			}
			explicit[e] = true
			actions[e] = edit.Status
			targets = append(targets, e)
		}
	}
	channels := make(map[int]bool)
	for _, target := range targets {
		if explicit[target] && actions[target] != healthkit.Available {
			continue
		}
		channels[target.ChannelID] = true
		for _, e := range cfg.HealthEntities(target.Target()) {
			k := e.Key()
			record := m.states[k]
			if record.Status != string(healthkit.Disabled) && record.Status != string(healthkit.Deprioritized) {
				continue
			}
			if e.Scope != "route_candidate" || (!explicit[e] && m.engine.Snapshot(k).Manual) {
				return fmt.Errorf("线路 %s / %s / #%d / %s 受 %s 健康状态 %s 限制，请先处理该限制", target.LineID, target.Alias, target.ChannelID, target.Model, e.Scope, record.Status)
			}
			actions[e] = healthkit.Available
		}
	}
	ids := make([]int, 0, len(channels))
	for id := range channels {
		ids = append(ids, id)
	}
	saveChecked := func(tx *gorm.DB) error {
		var rows []model.Channel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "status").Where("id IN ?", ids).Order("id").Find(&rows).Error; err != nil {
			return err
		}
		for _, ch := range rows {
			if ch.Status != common.ChannelStatusEnabled {
				return fmt.Errorf("原生渠道 #%d 已停用，无法快捷启用", ch.Id)
			}
			delete(channels, ch.Id)
		}
		for id := range channels {
			return fmt.Errorf("原生渠道 #%d 不存在", id)
		}
		return save(tx)
	}
	var newEntities []string
	var before []healthkit.State
	if len(actions) > 0 {
		before = m.engine.SnapshotAll()
	}
	rollback := func() {
		_ = m.engine.Restore(before)
		for _, key := range newEntities {
			delete(m.healthEntities, key)
		}
	}
	var states []healthkit.State
	var events []healthkit.Event
	for e, desired := range actions {
		k := e.Key()
		now := time.Now()
		rule := policyRule(cfg.policyForEntity(e))
		rule.Version = cfg.entityPolicyVersion(e)
		if err := m.engine.Configure(k, rule, now); err != nil {
			rollback()
			return err
		}
		if _, ok := m.healthEntities[k]; !ok {
			newEntities = append(newEntities, k)
			m.healthEntities[k] = e
		}
		var state healthkit.State
		var event *healthkit.Event
		switch desired {
		case healthkit.Disabled:
			state, event = m.engine.Disable(k, true, now)
		case healthkit.Deprioritized:
			state, event = m.engine.Deprioritize(k, now)
		default:
			state, event = m.engine.Enable(k, now)
		}
		states = append(states, state)
		events = append(events, *event)
	}
	err := m.commitHealthLocked(states, events, "", fmt.Sprintf("quick publish by administrator #%d", actor), saveChecked)
	if err != nil && len(states) > 0 {
		rollback()
	}
	return err
}

func (m *Manager) quickHealthPreview(cfg Config) []string {
	targets := quickPromotions(m.Snapshot().Config, cfg)
	if len(targets) == 0 {
		return nil
	}
	byKey := map[string]StateRecord{}
	for _, r := range m.States() {
		byKey[r.Key] = r
	}
	var details []string
	for _, target := range targets {
		for _, entity := range cfg.HealthEntities(target.Target()) {
			r := byKey[entity.Key()]
			if r.Status != string(healthkit.Disabled) && r.Status != string(healthkit.Deprioritized) {
				continue
			}
			action := "需先解除限制"
			if entity.Scope == "route_candidate" && (r.AutoDisabled || r.Status == string(healthkit.Deprioritized)) {
				action = "发布时恢复此候选"
			}
			details = append(details, fmt.Sprintf("%s / %s / #%d / %s · %s · %s · %s", target.LineID, target.Alias, target.ChannelID, target.Model, entity.Scope, r.Status, action))
		}
	}
	slices.Sort(details)
	return details
}
