package routekit

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type snapshot struct {
	config      Config
	lines       map[string]Line
	mixLayouts  map[[2]string]*mixLayout
	modelOrders map[[2]string][]rankedModel
}

type rankedModel struct {
	channel *Channel
	model   Model
}

func key(parts ...any) string { b, _ := json.Marshal(parts); return string(b) }

func cloneConfig(c Config) Config {
	b, _ := json.Marshal(c)
	var out Config
	_ = json.Unmarshal(b, &out)
	return out
}

func lineHash(l Line) string { b, _ := json.Marshal(l); return fmt.Sprintf("%x", sha256.Sum256(b)) }

// Validate checks structural rules only; model names are deliberately not
// checked against a capability catalog. Native access checks remain external.
func Validate(c Config) error {
	lines := make(map[string]Line, len(c.Lines))
	for _, l := range c.Lines {
		if strings.TrimSpace(l.ID) == "" || l.Version < 1 {
			return fmt.Errorf("line ID and positive version required")
		}
		if _, ok := lines[l.ID]; ok {
			return fmt.Errorf("duplicate line %q", l.ID)
		}
		lines[l.ID] = l
		b := l.Budget
		if b.Candidate < 0 || b.Channel < 0 || b.Line < 0 || b.Total < 0 || b.TimeoutMS < 0 || b.TimeoutMS > 24*60*60*1000 {
			return fmt.Errorf("line %q: invalid attempt budget or timeout (maximum 24h)", l.ID)
		}
		aliases := map[string]bool{}
		for _, p := range l.Pools {
			if strings.TrimSpace(p.Alias) == "" || aliases[p.Alias] {
				return fmt.Errorf("line %q: missing or duplicate alias %q", l.ID, p.Alias)
			}
			aliases[p.Alias] = true
			if p.Mode != Sequential && p.Mode != Weighted && p.Mode != ModelPriority {
				return fmt.Errorf("line %q alias %q: invalid channel mode", l.ID, p.Alias)
			}
			ids := map[int]bool{}
			weights := map[int]int64{}
			for _, ch := range p.Channels {
				if ch.ID < 1 || ids[ch.ID] {
					return fmt.Errorf("line %q alias %q: invalid or duplicate channel ID %d", l.ID, p.Alias, ch.ID)
				}
				ids[ch.ID] = true
				if ch.Weight < 0 || ch.Weight > 1000000000 {
					return fmt.Errorf("channel %d: weight must be between 0 and 1000000000", ch.ID)
				}
				if ch.ModelMode != Rotate && ch.ModelMode != Priority {
					return fmt.Errorf("channel %d: invalid model mode", ch.ID)
				}
				models := map[string]bool{}
				active := false
				for _, m := range ch.Models {
					if m.MaxInflight < 0 || m.MaxInflight > 10000 {
						return fmt.Errorf("channel %d: invalid model concurrency limit", ch.ID)
					}
					if m.Position < 0 || m.MixPosition < 0 {
						return fmt.Errorf("channel %d: negative model position", ch.ID)
					}
					if strings.TrimSpace(m.Name) == "" || models[m.Name] {
						return fmt.Errorf("channel %d: missing or duplicate model %q", ch.ID, m.Name)
					}
					models[m.Name] = true
					active = active || m.Enabled
				}
				if ch.Enabled && active {
					weights[ch.Priority] += int64(ch.Weight)
				}
			}
			if err := validateMix(p); err != nil {
				return fmt.Errorf("line %q alias %q: %w", l.ID, p.Alias, err)
			}
			if p.Mode == Weighted && !p.mixed() {
				for tier, sum := range weights {
					if sum == 0 {
						return fmt.Errorf("line %q alias %q priority %d: all enabled weights are zero", l.ID, p.Alias, tier)
					}
				}
			}
		}
	}
	for _, l := range c.Lines {
		seen := map[string]bool{}
		for _, target := range l.Fallbacks {
			if _, ok := lines[target]; !ok {
				return fmt.Errorf("line %q references missing fallback %q", l.ID, target)
			}
			if seen[target] {
				return fmt.Errorf("line %q repeats fallback %q", l.ID, target)
			}
			seen[target] = true
		}
	}
	visiting, visited := map[string]bool{}, map[string]bool{}
	var walk func(string) error
	walk = func(id string) error {
		if visiting[id] {
			return fmt.Errorf("fallback cycle at %q", id)
		}
		if visited[id] {
			return nil
		}
		visiting[id] = true
		for _, child := range lines[id].Fallbacks {
			if err := walk(child); err != nil {
				return err
			}
		}
		delete(visiting, id)
		visited[id] = true
		return nil
	}
	for id := range lines {
		if err := walk(id); err != nil {
			return err
		}
	}
	refs := []string{c.Bindings.Global}
	for _, id := range c.Bindings.Tokens {
		refs = append(refs, id)
	}
	for _, id := range c.Bindings.Groups {
		refs = append(refs, id)
	}
	for _, id := range refs {
		if id != "" {
			if _, ok := lines[id]; !ok {
				return fmt.Errorf("binding references missing line %q", id)
			}
		}
	}
	return nil
}

func makeSnapshot(c Config) (*snapshot, error) {
	if err := Validate(c); err != nil {
		return nil, err
	}
	copy := cloneConfig(c)
	s := &snapshot{mixLayouts: make(map[[2]string]*mixLayout), config: copy, lines: make(map[string]Line, len(copy.Lines)), modelOrders: make(map[[2]string][]rankedModel)}
	for _, l := range copy.Lines {
		s.lines[l.ID] = l
		for _, pool := range l.Pools {
			if pool.mixed() {
				s.mixLayouts[[2]string{l.ID, pool.Alias}] = compileMix(pool)
				continue
			}
			if pool.Mode != ModelPriority {
				continue
			}
			var order []rankedModel
			for i := range pool.Channels {
				ch := &pool.Channels[i]
				if ch.Enabled {
					for _, m := range ch.Models {
						if m.Enabled {
							order = append(order, rankedModel{ch, m})
						}
					}
				}
			}
			slices.SortStableFunc(order, func(a, b rankedModel) int {
				if a.model.Position == 0 || b.model.Position == 0 {
					return cmp.Compare(b.model.Position, a.model.Position)
				}
				return cmp.Compare(a.model.Position, b.model.Position)
			})
			s.modelOrders[[2]string{l.ID, pool.Alias}] = order
		}
	}
	return s, nil
}

func poolFor(l Line, alias string) (Pool, bool) {
	for _, p := range l.Pools {
		if p.Alias == alias {
			return p, true
		}
	}
	return Pool{}, false
}

// Resolve follows token, group, global precedence. A non-empty explicit binding
// is authoritative even if the selected line is disabled or lacks the alias.
func Resolve(b Bindings, tokenID, group string) (lineID, source string) {
	if id := b.Tokens[tokenID]; tokenID != "" && id != "" {
		return id, "token"
	}
	if id := b.Groups[group]; group != "" && id != "" {
		return id, "group"
	}
	if b.Global != "" {
		return b.Global, "global"
	}
	return "", ""
}
