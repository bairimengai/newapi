package routekit

import (
	"context"
	"errors"
	"testing"
)

func mixedFixture() Config {
	c := config(channel(1, "A", "B"), channel(2, "C"), channel(3, "D"))
	p := &c.Lines[0].Pools[0]
	p.MixOrdered = new(bool) // Exercise explicit weighted routing across config snapshots.
	backup := CandidateRef{2, "C"}
	p.MixGroups = []MixGroup{{ID: "g", Weight: 7, Members: []MixMember{
		{CandidateRef: CandidateRef{1, "A"}, Weight: 3, Backup: &backup},
		{CandidateRef: CandidateRef{1, "B"}, Weight: 2},
	}}}
	p.MixSingles = []MixSingle{{CandidateRef: CandidateRef{3, "D"}, Weight: 3}}
	return c
}
func TestMixWeightAndReplacement(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		r := router(t, mixedFixture())
		hits := map[string]int{}
		for i := 0; i < 100; i++ {
			s := begin(t, r)
			s.SetEligibility(func(v Target) bool { return !unavailable || v.Model != "A" })
			hits[next(t, s).Model]++
		}
		primary := "A"
		if unavailable {
			primary = "C"
		}
		if hits[primary] != 42 || hits["D"] != 30 || hits["B"] != 28 || len(hits) != 3 {
			t.Fatal(hits)
		}
	}
}
func TestMixedAdmissionPreservesBudgetAndGroup(t *testing.T) {
	c := mixedFixture()
	c.Lines[0].Budget.Channel = 1
	s := begin(t, router(t, c))
	orig := next(t, s)
	if orig.Model != "A" {
		t.Fatal(orig)
	}
	candidates := s.AdmissionTargets()
	if len(candidates) != 2 || candidates[1].Model != "B" {
		t.Fatal(candidates)
	}
	bad := orig
	bad.Model = "C"
	bad.ChannelID = 2
	if _, err := s.AdmitTarget(bad); !errors.Is(err, ErrStaleAttempt) {
		t.Fatal(err)
	}
	target, err := s.AdmitTarget(candidates[1])
	if err != nil || target.Model != "B" || !target.FirstAssignment || target.Attempt != 1 || target.ChannelAttempt != 1 {
		t.Fatal(target, err)
	}
	counts := s.Counts()
	if counts.Total != 1 || counts.Candidates[CandidateKey(1, "A")] != 0 || counts.Candidates[CandidateKey(1, "B")] != 1 {
		t.Fatal(counts)
	}
}
func TestMixedRetryOnlyUsesBackupForUnwrittenRetryableErrors(t *testing.T) {
	for _, tc := range []struct {
		result Result
		err    error
	}{{Result{Retryable: true}, nil}, {Result{Retryable: true, ResponseWritten: true}, ErrResponseWritten}, {Result{}, ErrFinished}} {
		s := begin(t, router(t, mixedFixture()))
		if got := next(t, s); got.Model != "A" {
			t.Fatal(got)
		}
		if err := s.Record(tc.result); err != nil {
			t.Fatal(err)
		}
		got, err := s.Next(context.Background())
		if !errors.Is(err, tc.err) || (err == nil && (got.Model != "C" || got.Attempt != 2)) {
			t.Fatal(got, err)
		}
	}
}
func TestMixedWaitingModelBecomesDisabled(t *testing.T) {
	s := begin(t, router(t, mixedFixture()))
	unavailable := false
	s.SetEligibility(func(v Target) bool { return !unavailable || v.Model != "A" })
	next(t, s)
	unavailable = true
	targets := s.AdmissionTargets()
	if len(targets) != 2 || targets[0].Model != "C" {
		t.Fatal(targets)
	}
	got, err := s.AdmitTarget(targets[0])
	if err != nil || got.Model != "C" || got.Attempt != 1 {
		t.Fatal(got, err)
	}
}
func TestRejectInvalidMixedReferences(t *testing.T) {
	for _, mutate := range []func(p *Pool){
		func(p *Pool) { p.MixGroups[0].Members[0].Backup = &CandidateRef{1, "B"} },
		func(p *Pool) { p.MixGroups[0].Members[0].Weight = 0 },
		func(p *Pool) { p.MixGroups[0].Members = append(p.MixGroups[0].Members, p.MixGroups[0].Members[0]) },
		func(p *Pool) { p.MixSingles[0].Model = "missing" },
		func(p *Pool) { p.Channels[0].Models[0].MaxInflight = -1 },
	} {
		c := mixedFixture()
		mutate(&c.Lines[0].Pools[0])
		if err := Validate(c); err == nil {
			t.Fatal("invalid config accepted")
		}
	}
}

func TestMixedReplacementSharesOneTargetAndCanSpillWithinGroup(t *testing.T) {
	c := mixedFixture()
	// C has its own branch as well as covering A's slot.
	c.Lines[0].Pools[0].MixSingles[0] = MixSingle{CandidateRef: CandidateRef{2, "C"}, Weight: 3}
	c.Lines[0].Pools[0].Channels = c.Lines[0].Pools[0].Channels[:2]
	r := router(t, c)
	hits := map[string]int{}
	checked := false
	for i := 0; i < 100; i++ {
		s := begin(t, r)
		s.SetEligibility(func(v Target) bool { return v.Model != "A" })
		selected := next(t, s)
		hits[selected.Model]++
		if !checked && selected.MixGroup == "g" && selected.Model == "C" {
			options := s.AdmissionTargets()
			if len(options) != 2 || options[1].Model != "B" {
				t.Fatal(options)
			}
			if _, err := s.AdmitTarget(options[1]); err != nil {
				t.Fatal(err)
			}
			checked = true
		}
	}
	if !checked || hits["C"] != 72 || hits["B"] != 28 {
		t.Fatal(hits)
	}
}

func TestOrderedMixedFallback(t *testing.T) {
	c := mixedFixture()
	p := &c.Lines[0].Pools[0]
	p.MixOrdered = nil
	p.MixGroups[0].AfterSingles = 1
	r := router(t, c)
	hits := map[string]int{}
	for i := 0; i < 50; i++ {
		s := begin(t, r)
		if m := next(t, s).Model; m != "D" {
			t.Fatal(m)
		}
		if got := s.AdmissionTargets(); len(got) != 1 {
			t.Fatal(got)
		}
		if err := s.Record(Result{Retryable: true}); err != nil {
			t.Fatal(err)
		}
		hits[next(t, s).Model]++
		if got := s.AdmissionTargets(); len(got) != 2 {
			t.Fatal(got)
		}
	}
	if hits["A"] != 30 || hits["B"] != 20 {
		t.Fatal(hits)
	}
	s := begin(t, r)
	s.SetEligibility(func(v Target) bool { return v.Model != "D" })
	if m := next(t, s); m.MixGroup != "g" {
		t.Fatal(m)
	}
	p.MixGroups[0].AfterSingles = 0
	s = begin(t, router(t, c))
	for _, name := range []string{"A", "C", "B", "D"} {
		if got := next(t, s).Model; got != name {
			t.Fatalf("want %s, got %s", name, got)
		}
		if err := s.Record(Result{Retryable: true}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPositionedMixKeepsWeightedEntryShare(t *testing.T) {
	c := mixedFixture()
	c.Lines[0].Pools[0].MixGroups[0].AfterSingles = 19
	r := router(t, c)
	hits := map[string]int{}
	for i := 0; i < 100; i++ {
		hits[next(t, begin(t, r)).Model]++
	}
	if hits["D"] != 30 || hits["A"] != 42 || hits["B"] != 28 {
		t.Fatal(hits)
	}
}

func TestIndependentOrderAcrossGroup(t *testing.T) {
	c := mixedFixture()
	p := &c.Lines[0].Pools[0]
	ordered := true
	p.MixOrdered = &ordered
	p.MixGroups[0].AfterSingles = 1
	p.Channels = append(p.Channels, channel(4, "E"))
	p.Channels[3].Models[0].MixPosition = 1
	p.Channels[2].Models[0].MixPosition = 2
	r := router(t, c)
	s := begin(t, r)
	if got := next(t, s).Model; got != "E" {
		t.Fatal(got)
	}
	if err := s.Record(Result{Retryable: true}); err != nil {
		t.Fatal(err)
	}
	if got := next(t, s); got.MixGroup != "g" {
		t.Fatal(got)
	}
	s = begin(t, r)
	s.SetEligibility(func(v Target) bool { return v.Model == "D" || v.Model == "C" })
	if got := next(t, s); got.Model != "C" || got.MixGroup != "g" {
		t.Fatal(got)
	}
}
