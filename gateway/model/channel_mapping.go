package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/reasoning"
)

// ResolveChannelModel follows the same mapping chain for a direct request
// and for a model selected through an alias.
func ResolveChannelModel(name, mapping string) (string, error) {
	if mapping == "" || mapping == "{}" {
		return name, nil
	}
	var entries map[string]string
	if err := common.UnmarshalJsonStr(mapping, &entries); err != nil {
		return "", errors.New("unmarshal_model_mapping_failed")
	}
	seen := make(map[string]bool)
	for {
		if seen[name] {
			return "", errors.New("model_mapping_contains_cycle")
		}
		seen[name] = true
		next := entries[name]
		if next == "" {
			next = entries[reasoning.BaseModelName(name)]
		}
		if next == "" || next == name {
			return name, nil
		}
		name = next
	}
}
