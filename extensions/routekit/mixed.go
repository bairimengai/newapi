package routekit

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

func (p Pool) mixed() bool { return len(p.MixGroups) > 0 || len(p.MixSingles) > 0 }

// An omitted scheduling preference uses ordered fallback. Explicit false selects weighted entry routing.
func (p Pool) orderedMix() bool { return p.MixOrdered == nil || *p.MixOrdered }

func validateMix(p Pool) error {
	if !p.mixed() {
		return nil
	}
	defined := map[CandidateRef]bool{}
	for _, ch := range p.Channels {
		for _, m := range ch.Models {
			defined[CandidateRef{ch.ID, m.Name}] = true
		}
	}
	groups := map[string]bool{}
	owners := map[CandidateRef]bool{}
	backups := map[CandidateRef]bool{}
	validWeight := func(w int) bool { return w > 0 && w <= 1000000000 }
	for _, g := range p.MixGroups {
		if g.AfterSingles < 0 || strings.TrimSpace(g.ID) == "" || groups[g.ID] || !validWeight(g.Weight) || len(g.Members) == 0 {
			return fmt.Errorf("invalid or duplicate mix group %q", g.ID)
		}
		groups[g.ID] = true
		for _, m := range g.Members {
			if !defined[m.CandidateRef] || owners[m.CandidateRef] || !validWeight(m.Weight) {
				return fmt.Errorf("invalid or repeated mixed member %d/%s", m.ChannelID, m.Model)
			}
			owners[m.CandidateRef] = true
			if m.Backup != nil {
				if !defined[*m.Backup] {
					return fmt.Errorf("unknown backup %v", *m.Backup)
				}
				backups[*m.Backup] = true
			}
		}
	}
	for b := range backups {
		if owners[b] {
			return fmt.Errorf("backup must be outside mix groups: %v", b)
		}
	}
	for _, v := range p.MixSingles {
		if !defined[v.CandidateRef] || owners[v.CandidateRef] || !validWeight(v.Weight) {
			return fmt.Errorf("invalid or repeated independent candidate %v", v.CandidateRef)
		}
		owners[v.CandidateRef] = true
	}
	return nil
}

// Branches, including independent candidates, retain stable indices when live health changes.
func (p Pool) mixBranches() []MixGroup {
	branches := append([]MixGroup(nil), p.MixGroups...)
	used := map[CandidateRef]bool{}
	for _, g := range p.MixGroups {
		for _, m := range g.Members {
			used[m.CandidateRef] = true
			if m.Backup != nil {
				used[*m.Backup] = true
			}
		}
	}
	add := func(r CandidateRef, w int) {
		branches = append(branches, MixGroup{Weight: w, Members: []MixMember{{CandidateRef: r, Weight: 1}}})
		used[r] = true
	}
	for _, m := range p.MixSingles {
		add(m.CandidateRef, m.Weight)
	}
	positions := map[CandidateRef]int{}
	for _, ch := range p.Channels {
		for _, m := range ch.Models {
			r := CandidateRef{ch.ID, m.Name}
			if m.MixPosition > 0 {
				positions[r] = m.MixPosition
			}
			if !used[r] {
				add(r, 1)
			}
		}
	}
	singles := branches[len(p.MixGroups):]
	if len(positions) > 0 {
		slices.SortStableFunc(singles, func(a, b MixGroup) int {
			pa, pb := positions[a.Members[0].CandidateRef], positions[b.Members[0].CandidateRef]
			if pa == 0 || pb == 0 {
				return cmp.Compare(pb, pa)
			}
			return cmp.Compare(pa, pb)
		})
	}
	if !p.orderedMix() {
		return branches
	}
	slots := make([][]MixGroup, len(singles)+1)
	for _, g := range p.MixGroups {
		at := min(g.AfterSingles, len(singles))
		slots[at] = append(slots[at], g)
	}
	ordered := make([]MixGroup, 0, len(branches))
	for i, groups := range slots {
		ordered = append(ordered, groups...)
		if i < len(singles) {
			ordered = append(ordered, singles[i])
		}
	}
	return ordered
}

type mixLayout struct {
	branches []MixGroup
	entries  map[CandidateRef]rankedModel
}

func compileMix(p Pool) *mixLayout {
	layout := &mixLayout{branches: p.mixBranches(), entries: map[CandidateRef]rankedModel{}}
	for i := range p.Channels {
		ch := &p.Channels[i]
		if !ch.Enabled {
			continue
		}
		for _, m := range ch.Models {
			if m.Enabled {
				layout.entries[CandidateRef{ch.ID, m.Name}] = rankedModel{ch, m}
			}
		}
	}
	return layout
}

type mixSelection struct {
	failedInBranch bool
	nextBranch     int
	group          MixGroup
	active         MixMember
	used           map[CandidateRef]bool
	entries        map[CandidateRef]rankedModel
}

func (s *Session) mixAvailable(ls *lineState, ref CandidateRef) bool {
	entry, ok := ls.mix.entries[ref]
	if !ok || ls.visited[ref.ChannelID] || s.skippedChannels[ref.ChannelID] || s.counts.Channels[ref.ChannelID] >= s.metadata.Budget.Channel || s.modelExhausted(ref.ChannelID, ref.Model) {
		return false
	}
	return s.eligible == nil || s.eligible(s.target(ls, *entry.channel, entry.model))
}
func (s *Session) resolveSlot(ls *lineState, slot MixMember, available func(CandidateRef) bool) (CandidateRef, bool) {
	for _, r := range []*CandidateRef{&slot.CandidateRef, slot.Backup} {
		if r != nil && !ls.mix.used[*r] && available(*r) {
			return *r, true
		}
	}
	return CandidateRef{}, false
}

func (s *Session) mixHealthy(ls *lineState, ref CandidateRef) bool {
	if s.deprioritized == nil {
		return true
	}
	e := ls.mix.entries[ref]
	return !s.deprioritized(s.target(ls, *e.channel, e.model)) && !s.deprioritized(s.target(ls, *e.channel, Model{}))
}
func (s *Session) memberChoices(ls *lineState, g MixGroup, available, healthyRef func(CandidateRef) bool) ([]Channel, bool) {
	var choices, healthy []Channel
	for i, m := range g.Members {
		if ref, ok := s.resolveSlot(ls, m, available); ok {
			c := Channel{ID: i + 1, Weight: m.Weight}
			choices = append(choices, c)
			if healthyRef(ref) {
				healthy = append(healthy, c)
			}
		}
	}
	if len(healthy) > 0 {
		return healthy, true
	}
	return choices, false
}

// The coordinator uses line version as part of its cursor namespace. Real
// versions are positive; the negative namespace isolates mixed weights.
func (s *Session) pickMix(ctx context.Context, ls *lineState, level string, choices []Channel) (int, error) {
	if len(choices) == 1 {
		return choices[0].ID - 1, nil
	}
	line := ls.line
	line.Version = -line.Version
	p := Pool{Alias: key(ls.pool.Alias, level), Mode: Weighted}
	c, err := s.router.pickChannel(ctx, line, p, choices)
	return c.ID - 1, err
}
func (s *Session) activateMix(ls *lineState, m MixMember, ref CandidateRef) {
	e := ls.mix.entries[ref]
	ls.mix.active = m
	ls.mix.used[ref] = true
	ls.channel = e.channel
	ls.models = []Model{e.model}
	ls.modelIndex = 0
}
func memoRef(check func(CandidateRef) bool) func(CandidateRef) bool {
	seen := map[CandidateRef]bool{}
	return func(r CandidateRef) bool {
		if v, ok := seen[r]; ok {
			return v
		}
		v := check(r)
		seen[r] = v
		return v
	}
}

func (s *Session) nextMixed(ctx context.Context, ls *lineState) (bool, error) {
	// Eligibility can consult live native state. Cache only for this selection;
	// Next still performs its final pre-dispatch eligibility check.
	available := memoRef(func(r CandidateRef) bool { return s.mixAvailable(ls, r) })
	healthyRef := memoRef(func(r CandidateRef) bool { return s.mixHealthy(ls, r) })
	layout := s.snapshot.mixLayouts[[2]string{ls.line.ID, ls.pool.Alias}]
	first := ls.mix == nil
	if first {
		ls.mix = &mixSelection{entries: layout.entries, used: map[CandidateRef]bool{}}
	}
	x := ls.mix
	if first && !ls.pool.orderedMix() {
		branches := layout.branches
		memberOptions := make([][]Channel, len(branches))
		var choices, healthy []Channel
		for i, g := range branches {
			members, normal := s.memberChoices(ls, g, available, healthyRef)
			memberOptions[i] = members
			if len(members) > 0 {
				c := Channel{ID: i + 1, Weight: g.Weight}
				choices = append(choices, c)
				if normal {
					healthy = append(healthy, c)
				}
			}
		}
		if len(healthy) > 0 {
			choices = healthy
		}
		if len(choices) == 0 {
			return false, nil
		}
		idx, err := s.pickMix(ctx, ls, "", choices)
		if err != nil {
			return false, err
		}
		x.group = branches[idx]
		choices = memberOptions[idx]
		if len(choices) == 0 {
			return false, nil
		}
		idx, err = s.pickMix(ctx, ls, x.group.ID, choices)
		if err != nil {
			return false, err
		}
		m := x.group.Members[idx]
		if ref, ok := s.resolveSlot(ls, m, available); ok {
			s.activateMix(ls, m, ref)
			return true, nil
		}
	}
	if b := x.active.Backup; b != nil && !x.used[*b] && available(*b) {
		s.activateMix(ls, x.active, *b)
		return true, nil
	}
	choices, _ := s.memberChoices(ls, x.group, available, healthyRef)
	for _, c := range choices {
		m := x.group.Members[c.ID-1]
		if ref, ok := s.resolveSlot(ls, m, available); ok {
			s.activateMix(ls, m, ref)
			return true, nil
		}
	}
	if ls.pool.orderedMix() {
		for x.nextBranch < len(layout.branches) {
			g := layout.branches[x.nextBranch]
			x.nextBranch++
			members, _ := s.memberChoices(ls, g, available, healthyRef)
			if len(members) == 0 {
				continue
			}
			idx, err := s.pickMix(ctx, ls, g.ID, members)
			if err != nil {
				return false, err
			}
			m := g.Members[idx]
			if ref, ok := s.resolveSlot(ls, m, available); ok {
				x.group = g
				x.failedInBranch = false
				s.activateMix(ls, m, ref)
				return true, nil
			}
		}
	}
	return false, nil
}

// AdmissionTargets lists the outstanding permit followed by eligible, primary
// siblings. A capacity wait alone never activates a standby or another branch.
func (s *Session) AdmissionTargets() []Target {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.admissionTargets(nil)
}
func (s *Session) admissionTargets(only *CandidateRef) []Target {
	if !s.inFlight || s.written || s.current == nil || !time.Now().Before(s.metadata.Deadline) {
		return nil
	}
	ls := s.current
	var out []Target
	current := CandidateRef{s.last.ChannelID, s.last.Model}
	isSelected := only == nil || *only == current
	backupRequested := ls.mix != nil && ls.mix.active.Backup != nil && only != nil && *ls.mix.active.Backup == *only
	available := false
	if isSelected || backupRequested {
		available = s.eligible == nil || s.eligible(s.last)
	}
	if isSelected && available {
		out = append(out, s.last)
	}
	if ls.mix == nil || s.last.MixGroup == "" || (ls.mix.failedInBranch || (!ls.pool.orderedMix() && s.counts.Failures > 0)) || (only != nil && isSelected && available) {
		return out
	}
	// If the selected primary became unhealthy while queued, its designated
	// backup can now serve this slot. A merely full primary does not qualify.
	if !available && (only == nil || backupRequested) && ls.mix.active.CandidateRef == current {
		if b := ls.mix.active.Backup; b != nil && !ls.mix.used[*b] && s.mixAvailableForExchange(ls, *b) {
			e := ls.mix.entries[*b]
			t := s.target(ls, *e.channel, e.model)
			t.Attempt = s.last.Attempt
			out = append(out, t)
		}
	}
	if len(ls.mix.group.Members) == 1 {
		return out
	}
	var deprioritized []Target
	for _, slot := range ls.mix.group.Members {
		r := slot.CandidateRef
		if (only != nil && *only != r) || ls.mix.used[r] || !s.mixAvailableForExchange(ls, r) {
			continue
		}
		e := ls.mix.entries[r]
		t := s.target(ls, *e.channel, e.model)
		t.Attempt = s.last.Attempt
		if s.mixHealthy(ls, r) {
			out = append(out, t)
		} else {
			deprioritized = append(deprioritized, t)
		}
	}
	return append(out, deprioritized...)
}
func (s *Session) mixAvailableForExchange(ls *lineState, r CandidateRef) bool {
	// Account for replacing, rather than consuming, the pending channel permit.
	s.counts.Channels[s.last.ChannelID]--
	defer func() { s.counts.Channels[s.last.ChannelID]++ }()
	return s.mixAvailable(ls, r)
}

// AdmitTarget commits a single pre-dispatch exchange. Reuse the returned permit
// when recording the upstream attempt; the queued selection never ran.
func (s *Session) AdmitTarget(chosen Target) (Target, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref := CandidateRef{chosen.ChannelID, chosen.Model}
	for _, t := range s.admissionTargets(&ref) {
		if chosen.Attempt != t.Attempt || chosen.LineID != t.LineID || chosen.ChannelID != t.ChannelID || chosen.Model != t.Model {
			continue
		}
		if t == s.last {
			return t, nil
		}
		old := s.last
		ls := s.current
		r := CandidateRef{t.ChannelID, t.Model}
		for _, slot := range ls.mix.group.Members {
			if slot.CandidateRef == r || (slot.CandidateRef == ls.mix.active.CandidateRef && slot.Backup != nil && *slot.Backup == r) {
				if slot.CandidateRef == r {
					delete(ls.mix.used, CandidateRef{old.ChannelID, old.Model})
				}
				s.activateMix(ls, slot, r)
				s.counts.Channels[old.ChannelID]--
				s.counts.Candidates[CandidateKey(old.ChannelID, old.Model)]--
				s.counts.Channels[t.ChannelID]++
				s.counts.Candidates[CandidateKey(t.ChannelID, t.Model)]++
				t.CandidateAttempt = s.counts.Candidates[CandidateKey(t.ChannelID, t.Model)]
				t.ChannelAttempt = s.counts.Channels[t.ChannelID]
				t.FirstAssignment = old.FirstAssignment
				t.LineAttempt = old.LineAttempt
				s.last = t
				return t, nil
			}
		}
	}
	return Target{}, ErrStaleAttempt
}
