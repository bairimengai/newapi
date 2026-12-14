package linemanager

import (
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/routekit"
)

// A unique alias is addressable directly. Old duplicate names still need
// their original binding to avoid choosing an arbitrary line.
func resolveAlias(cfg routekit.Config, name, token, group string) (string, string) {
	bound, source := routekit.Resolve(cfg.Bindings, token, group)
	match := ""
	matches := 0
	for _, line := range cfg.Lines {
		for _, pool := range line.Pools {
			if pool.Alias != name {
				continue
			}
			if line.ID == bound {
				return bound, source
			}
			match = line.ID
			matches++
		}
	}
	if matches > 1 {
		return bound, source
	}
	return match, "alias"
}

func aliasCounts(cfg routekit.Config) map[string]int {
	names := make(map[string]int)
	for _, line := range cfg.Lines {
		for _, pool := range line.Pools {
			names[pool.Alias]++
		}
	}
	return names
}

var errNameConflict = errors.New("Model alias conflicts with an existing model or alias")

// Serialize channel additions with publication on the same config head.
// Existing channel/alias collisions from earlier versions can still be edited.
func CheckChannelNames(tx *gorm.DB, channels []model.Channel) error {
	var head ConfigHead
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&head, 1).Error; err != nil {
		return err
	}
	var cfg Config
	if err := common.UnmarshalJsonStr(string(head.Payload), &cfg); err != nil {
		return err
	}
	aliases := aliasCounts(cfg.Routing)
	for _, ch := range channels {
		var old model.Channel
		if ch.Id != 0 {
			if err := tx.Select("models").First(&old, ch.Id).Error; err != nil {
				return err
			}
		}
		for _, name := range ch.GetModels() {
			if aliases[strings.TrimSpace(name)] > 0 && !slices.Contains(old.GetModels(), name) {
				return errNameConflict
			}
		}
	}
	return nil
}

func validateNewAliases(tx *gorm.DB, old, next routekit.Config) error {
	existing := aliasCounts(old)
	added := make(map[string]bool)
	for name, count := range aliasCounts(next) {
		if count <= existing[name] {
			continue
		}
		if count > 1 || name != strings.TrimSpace(name) || strings.ContainsAny(name, ",\r\n") {
			return errNameConflict
		}
		added[name] = true
	}
	if len(added) == 0 {
		return nil
	}
	var channels []model.Channel
	if err := tx.Select("models").Find(&channels).Error; err != nil {
		return err
	}
	for _, ch := range channels {
		for _, name := range ch.GetModels() {
			if added[strings.TrimSpace(name)] {
				return errNameConflict
			}
		}
	}
	return nil
}

// ModelCatalog returns the legacy flat list plus the alias subset. Group
// membership is read from live channels, never copied into alias configuration.
func ModelCatalog(groups []string) ([]string, []string, error) {
	names := service.GetGroupsEnabledModels(groups)
	aliases := []string{}
	if Default == nil || len(groups) == 0 {
		return names, aliases, nil
	}
	cfg := Default.Snapshot().Config.Routing
	if len(cfg.Lines) == 0 {
		return names, aliases, nil
	}
	var channels []model.Channel
	if err := Default.db.Select("id", "group").Where("status = ?", common.ChannelStatusEnabled).Find(&channels).Error; err != nil {
		return nil, nil, err
	}
	eligible := make(map[int]bool)
	for _, ch := range channels {
		for _, group := range groups {
			if groupContains(ch.Group, group) {
				eligible[ch.Id] = true
				break
			}
		}
	}
	seen := make(map[string]bool)
	for _, name := range names {
		seen[name] = true
	}
	listed := make(map[string]bool)
	for _, line := range cfg.Lines {
		if !line.Enabled {
			continue
		}
		for _, pool := range line.Pools {
			if listed[pool.Alias] {
				continue
			}
			for _, ch := range pool.Channels {
				if !ch.Enabled || !eligible[ch.ID] || !slices.ContainsFunc(ch.Models, func(m routekit.Model) bool { return m.Enabled }) {
					continue
				}
				listed[pool.Alias] = true
				aliases = append(aliases, pool.Alias)
				if !seen[pool.Alias] {
					names = append(names, pool.Alias)
					seen[pool.Alias] = true
				}
				break
			}
		}
	}
	return names, aliases, nil
}
