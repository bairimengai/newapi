package healthkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

func testEngine(t *testing.T, r Rule) *Engine {
	t.Helper()
	e, err := New(r)
	if err != nil {
		t.Fatal(err)
	}
	return e
}
func sample(t *testing.T, e *Engine, key, id string, at time.Time, o Outcome) (State, *Event) {
	t.Helper()
	s := e.Snapshot(key)
	result, ev, err := e.Observe(key, Sample{RequestID: id, Epoch: s.Epoch, At: at, Outcome: o})
	if err != nil {
		t.Fatal(err)
	}
	return result, ev
}

func TestStagedWindowsPublishOnlyCommittedKeys(t *testing.T) {
	e := testEngine(t, DefaultRule())
	now := time.Now()
	sample(t, e, "a", "one", now, Success)
	staged, publish := e.Stage([]string{"a"})
	sample(t, staged, "a", "two", now, Failure)
	_ = staged.Snapshot("b")
	sample(t, e, "b", "other", now, Success)
	if s := e.Snapshot("a"); s.ValidSamples() != 1 || !s.Seen["two"].IsZero() {
		t.Fatal("uncommitted sample visible", s)
	}
	publish()
	staged.SetComplete("a", false)
	publish()
	if s := e.Snapshot("a"); s.Failures != 1 || s.Successes != 1 || !s.Complete {
		t.Fatal("published state lost or still shared", s)
	}
	if s := e.Snapshot("b"); s.Successes != 1 {
		t.Fatal("unrelated window overwritten", s)
	}
}

func TestSnapshotIsolatesEvidenceAndRecovery(t *testing.T) {
	e := testEngine(t, DefaultRule())
	s, _ := sample(t, e, "model", "request", time.Now(), Unknown)
	s.Recovery = RecoveryState{
		Seen:         map[string]bool{"probe": true},
		Requirements: map[string]RecoveryRequirement{"m": {Attempts: 2, Successes: 1}},
		Targets:      map[string]*RecoveryState{"m": {Seen: map[string]bool{"probe": true}}},
	}
	if err := e.Restore([]State{s}); err != nil {
		t.Fatal(err)
	}
	view := e.Snapshot("model")
	view.Samples[0].Outcome = Failure
	delete(view.Seen, "request")
	delete(view.ExcludedByOutcome, Unknown)
	delete(view.Recovery.Seen, "probe")
	delete(view.Recovery.Requirements, "m")
	delete(view.Recovery.Targets["m"].Seen, "probe")
	delete(view.Recovery.Targets, "m")
	got := e.Snapshot("model")
	if got.Samples[0].Outcome != Unknown || got.Seen["request"].IsZero() || got.ExcludedByOutcome[Unknown] != 1 {
		t.Fatal("snapshot changed observation history", got)
	}
	r := got.Recovery
	if !r.Seen["probe"] || r.Requirements["m"].Attempts != 2 || r.Targets["m"] == nil || !r.Targets["m"].Seen["probe"] {
		t.Fatal("snapshot changed recovery progress", r)
	}
}

func TestSuccessBoundaryAndDedup(t *testing.T) {
	r := DefaultRule()
	e := testEngine(t, r)
	now := time.Now()
	key := "channel:1"
	var state State
	for i := 0; i < 20; i++ {
		o := Success
		if i >= 16 {
			o = Failure
		}
		state, _ = sample(t, e, key, fmt.Sprint(i), now, o)
	}
	if state.Phase != Available || state.Successes != 16 || state.Failures != 4 {
		t.Fatal(state)
	}
	state, ev := sample(t, e, key, "19", now, Failure)
	if ev != nil || state.ValidSamples() != 20 {
		t.Fatal("duplicate counted")
	}
	state, ev = sample(t, e, key, "20", now, Failure)
	if state.Phase != Disabled || ev == nil || ev.Reason != "success_below_threshold" {
		t.Fatal(state, ev)
	}
}
func TestFailureInclusiveAndMinimumSamples(t *testing.T) {
	r := DefaultRule()
	r.Comparison = FailureAtLeast
	r.Threshold = .2
	r.MinSamples = 5
	e := testEngine(t, r)
	now := time.Now()
	s, _ := sample(t, e, "k", "first", now, Failure)
	if s.Phase != Available {
		t.Fatal("first failure disabled entity")
	}
	for i := 0; i < 3; i++ {
		sample(t, e, "k", fmt.Sprint(i), now, Success)
	}
	s, ev := sample(t, e, "k", "last", now, Success)
	if s.Phase != Disabled || ev == nil {
		t.Fatal("inclusive boundary did not trigger")
	}
}

func TestDecimalBoundaryDoesNotRoundThresholdProductUp(t *testing.T) {
	r := DefaultRule()
	r.Threshold = .07
	r.MinSamples = 100
	r.MaxSamples = 100
	e := testEngine(t, r)
	now := time.Now()
	for i := 0; i < 100; i++ {
		outcome := Failure
		if i < 7 {
			outcome = Success
		}
		sample(t, e, "k", fmt.Sprint(i), now, outcome)
	}
	if e.Snapshot("k").Phase != Available {
		t.Fatal("7/100 equals 7%, not strictly below")
	}
}
func TestExcludedWindowAndSampleCap(t *testing.T) {
	r := DefaultRule()
	r.MinSamples = 3
	r.MaxSamples = 3
	r.WindowSeconds = 10
	r.Threshold = 0
	e := testEngine(t, r)
	now := time.Now()
	sample(t, e, "k", "first", now, Failure)
	for i := 0; i < 3; i++ {
		sample(t, e, "k", fmt.Sprint(i), now, Success)
	}
	s, _ := sample(t, e, "k", "unknown", now, Unknown)
	if s.ValidSamples() != 3 || s.Failures != 0 || s.Excluded != 1 {
		t.Fatal(s)
	}
	s, _ = sample(t, e, "k", "first", now, Failure)
	if s.Failures != 0 {
		t.Fatal("evicted sample counted twice")
	}
	e.Tick(now.Add(11 * time.Second))
	s = e.Snapshot("k")
	if s.ValidSamples() != 0 || s.Excluded != 0 {
		t.Fatal(s)
	}
}
func TestForceExpiryAndEpochIsolation(t *testing.T) {
	r := DefaultRule()
	r.MinSamples = 2
	r.InstantFailure = true
	e := testEngine(t, r)
	now := time.Now()
	disabled, _ := sample(t, e, "k", "fail", now, Failure)
	if disabled.Phase != Disabled {
		t.Fatal(disabled)
	}
	forced, _ := e.Force("k", now.Add(time.Minute), now)
	_, _, err := e.Observe("k", Sample{RequestID: "late", Epoch: disabled.Epoch, At: now, Outcome: Failure})
	if !errors.Is(err, ErrStaleEpoch) {
		t.Fatal(err)
	}
	s, _ := sample(t, e, "k", "forced-fail", now, Failure)
	if s.Phase != Forced || s.Failures != 1 {
		t.Fatal(s)
	}
	events := e.Tick(now.Add(time.Minute))
	s = e.Snapshot("k")
	if len(events) != 1 || s.Phase != Available || s.ValidSamples() != 0 || s.Epoch <= forced.Epoch {
		t.Fatal(s, events)
	}
}
func TestRecoveryRoundsAndManualDisable(t *testing.T) {
	r := DefaultRule()
	r.InstantFailure = true
	r.CooldownSeconds = 0
	r.RecoveryAttempts = 3
	r.RecoverySuccesses = 2
	e := testEngine(t, r)
	now := time.Now()
	s, _ := sample(t, e, "k", "fail", now, Failure)
	now = s.Since // The first snapshot may initialize the state after the sample timestamp.
	probe := func(round, id string, o Outcome) (State, *Event, error) {
		return e.Recover("k", Probe{RoundID: round, RequestID: id, Epoch: s.Epoch, At: now, Outcome: o})
	}
	probe("one", "1", Success)
	probe("one", "2", Failure)
	state, _, _ := probe("one", "3", Success)
	if state.Phase != Disabled {
		t.Fatal("nonconsecutive success restored")
	}
	if _, _, err := probe("one", "4", Success); !errors.Is(err, ErrProbeBudget) {
		t.Fatal(err)
	}
	probe("two", "1", Success)
	state, ev, err := probe("two", "2", Success)
	if err != nil || ev == nil || state.Phase != Available || state.ValidSamples() != 0 {
		t.Fatal(state, ev, err)
	}
	manual, _ := e.Disable("k", true, now)
	forced, ev := e.Force("k", time.Time{}, now)
	if forced.Phase != Disabled || ev != nil {
		t.Fatal("force overrode manual disable")
	}
	state, _, err = e.Recover("k", Probe{RoundID: "manual", RequestID: "1", Epoch: manual.Epoch, At: now, Outcome: Success})
	if err != nil || state.Recovery.Attempts != 0 {
		t.Fatal(state, err)
	}
}
func TestPersistenceAndIncompleteStatistics(t *testing.T) {
	r := DefaultRule()
	r.InstantFailure = true
	e := testEngine(t, r)
	now := time.Now()
	e.SetComplete("k", false)
	s, _ := sample(t, e, "k", "fail", now, Failure)
	if s.Phase != Available {
		t.Fatal("incomplete data caused action")
	}
	e.SetComplete("k", true)
	s, _ = sample(t, e, "k", "fail2", now, Failure)
	if s.Phase != Disabled {
		t.Fatal(s)
	}
	encoded, err := json.Marshal(e.SnapshotAll())
	if err != nil {
		t.Fatal(err)
	}
	var states []State
	if err = json.Unmarshal(encoded, &states); err != nil {
		t.Fatal(err)
	}
	restored := testEngine(t, r)
	if err = restored.Restore(states); err != nil {
		t.Fatal(err)
	}
	state := restored.Snapshot("k")
	if state.Phase != Disabled || state.Failures != 2 || state.Epoch != s.Epoch {
		t.Fatal(state)
	}
	states[0].Samples[0].Outcome = Success
	if restored.Snapshot("k").Failures != 2 {
		t.Fatal("restore not deep copied")
	}
}
func TestQualityEvidence(t *testing.T) {
	r := QualityRule{MinOutputTokens: 10, EmptyIsFailure: true, UnknownUsage: "observe"}
	zero, twenty := int64(0), int64(20)
	for _, tc := range []struct {
		name   string
		e      Evidence
		want   Outcome
		reason string
	}{
		{"known token failure", Evidence{Completed: true, TextPresent: true, OutputTokens: &zero, UsageSource: "upstream"}, Failure, "output_tokens_below_minimum"},
		{"unknown not zero", Evidence{Completed: true, TextPresent: true}, Unknown, "insufficient_evidence"},
		{"empty dominates unknown", Evidence{Completed: true}, Failure, "empty_response"},
		{"tool result", Evidence{Completed: true, ProtocolValid: true, OutputTokens: &twenty, UsageSource: "upstream"}, Success, ""},
		{"incomplete", Evidence{TextPresent: true, OutputTokens: &twenty, UsageSource: "upstream"}, Unknown, "insufficient_evidence"},
		{"observation truncated", Evidence{Completed: true, ObservationIncomplete: true}, Unknown, "insufficient_evidence"},
		{"caller", Evidence{Error: "invalid", Attribution: "caller"}, CallerError, "caller_error"},
		{"cancellation", Evidence{Cancelled: true}, Cancelled, "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Assess(r, tc.e)
			if got.Outcome != tc.want || got.Primary != tc.reason {
				t.Fatal(got)
			}
		})
	}
	got := Assess(r, Evidence{Completed: true, OutputTokens: &zero, UsageSource: "upstream", Error: "503", Attribution: "upstream"})
	if got.Primary != "upstream_error" || len(got.Reasons) != 3 {
		t.Fatal(got)
	}
}

func TestRecoveryRequiresEveryCoverageTarget(t *testing.T) {
	r := DefaultRule()
	r.CooldownSeconds = 0
	r.InstantFailure = true
	r.RecoverySuccesses = 1
	e := testEngine(t, r)
	now := time.Now()
	s, _ := sample(t, e, "channel:1", "failed", now, Failure)
	now = s.Since // The first snapshot may initialize the state after the sample timestamp.
	probe := Probe{RoundID: "round", RequestID: "m1-1", Epoch: s.Epoch, At: now, Outcome: Success, CoverageTarget: "m1", CoverageTargets: []string{"m1", "m2"}}
	state, event, err := e.Recover("channel:1", probe)
	if err != nil || event != nil || state.Phase != Disabled {
		t.Fatal(state, event, err)
	}
	probe.RequestID = "m2-1"
	probe.CoverageTarget = "m2"
	probe.Outcome = Unknown
	state, event, err = e.Recover("channel:1", probe)
	if err != nil || event != nil || state.Phase != Disabled {
		t.Fatal(state, event, err)
	}
	probe.RequestID = "m2-2"
	probe.Outcome = Success
	state, event, err = e.Recover("channel:1", probe)
	if err != nil || event == nil || state.Phase != Available {
		t.Fatal(state, event, err)
	}
}

func TestFirstVisibleTextThreshold(t *testing.T) {
	elapsed := func(ms int64) *int64 { return &ms }
	for _, tc := range []struct {
		name     string
		limit    int64
		observed *int64
		outcome  Outcome
		reason   string
	}{
		{"disabled", 0, elapsed(1200), Success, ""},
		{"non-streaming or tool response", 1000, nil, Success, ""},
		{"at limit", 1000, elapsed(1000), Success, ""},
		{"above limit", 1000, elapsed(1001), Failure, "first_text_too_slow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Assess(QualityRule{MaxFirstTextMS: tc.limit}, Evidence{Completed: true, ProtocolValid: true, FirstTextMS: tc.observed})
			if got.Outcome != tc.outcome || got.Primary != tc.reason {
				t.Fatalf("unexpected assessment: %+v", got)
			}
		})
	}
}
