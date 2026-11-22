package routekit

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"
)

func channel(id int, names ...string) Channel {
	c := Channel{ID: id, Enabled: true, Weight: 1, ModelMode: Priority}
	for _, name := range names {
		c.Models = append(c.Models, Model{Name: name, Enabled: true})
	}
	return c
}
func config(channels ...Channel) Config {
	return Config{Bindings: Bindings{Global: "main"}, Lines: []Line{{ID: "main", Version: 1, Enabled: true, Pools: []Pool{{Alias: "a", Mode: Sequential, Channels: channels}}}}}
}
func router(t *testing.T, c Config) *Router {
	t.Helper()
	r, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func begin(t *testing.T, r *Router) *Session {
	t.Helper()
	s, err := r.Begin(Request{Alias: "a", Authorized: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func next(t *testing.T, s *Session) Target {
	t.Helper()
	v, err := s.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func failure(t *testing.T, s *Session) {
	t.Helper()
	if err := s.Record(Result{Retryable: true}); err != nil {
		t.Fatal(err)
	}
}
func first(t *testing.T, r *Router) Target {
	t.Helper()
	s := begin(t, r)
	v := next(t, s)
	if err := s.Record(Result{Success: true}); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestModelPriorityAcrossChannels(t *testing.T) {
	a, b := channel(1, "a", "b"), channel(2, "c", "d")
	a.Models[0].Position, a.Models[1].Position = 1, 3
	b.Models[0].Position, b.Models[1].Position = 4, 2
	b.Priority = 999
	c := config(a, b)
	c.Lines[0].Pools[0].Mode = ModelPriority
	r := router(t, c)
	for _, tc := range []struct {
		name   string
		result Result
		want   []string
	}{
		{"model failures", Result{Retryable: true, NextModel: true}, []string{"a", "d", "b", "c"}},
		{"channel failures", Result{Retryable: true, NextChannel: true}, []string{"a", "d"}},
		{"candidate and channel budgets", Result{Retryable: true}, []string{"a", "a", "d", "d"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := begin(t, r)
			for _, want := range tc.want {
				if got := next(t, s); got.Model != want {
					t.Fatalf("expected %s, dispatched %+v", want, got)
				}
				if err := s.Record(tc.result); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.Next(context.Background()); !errors.Is(err, ErrExhausted) {
				t.Fatalf("expected exhaustion, got %v", err)
			}
		})
	}
	s := begin(t, r)
	s.SetEligibility(func(v Target) bool { return v.Model != "d" })
	s.SetDeprioritized(func(v Target) bool { return v.Model == "a" })
	if got := next(t, s); got.Model != "b" {
		t.Fatalf("expected first healthy eligible model b: %+v", got)
	}
	if err := s.RedirectBeforeDispatch(s.LastTarget()); err != nil {
		t.Fatal(err)
	}
	if got := next(t, s); got.Model != "c" || got.Attempt != 1 {
		t.Fatalf("redirect must skip channel without using an attempt: %+v", got)
	}
	c.Lines[0].Pools[0].Channels[0].Enabled = false
	c.Lines[0].Pools[0].Channels[1].Models[1].Enabled = false
	if got := first(t, router(t, c)); got.Model != "c" {
		t.Fatalf("disabled routes were selected: %+v", got)
	}
}

func TestRedistributedSelectionUsesOnlyRealDispatchBudget(t *testing.T) {
	firstLine := config(channel(1, "a1", "a2"))
	firstLine.Lines[0].Budget = Budget{Candidate: 1, Channel: 1, Line: 1, Total: 1}
	firstLine.Lines[0].Fallbacks = []string{"backup"}
	firstLine.Lines = append(firstLine.Lines, Line{ID: "backup", Version: 1, Enabled: true,
		Pools: []Pool{{Alias: "a", Mode: Sequential, Channels: []Channel{channel(1, "a3"), channel(2, "b")}}}})
	s := begin(t, router(t, firstLine))
	one := next(t, s)
	if err := s.RedirectBeforeDispatch(one); err != nil {
		t.Fatal(err)
	}
	two := next(t, s)
	if two.ChannelID != 2 || two.Attempt != 1 || s.Counts().Failures != 0 {
		t.Fatalf("redirect dispatched or penalized the skipped channel: %+v %+v", two, s.Counts())
	}
	if err := s.RedirectBeforeDispatch(one); !errors.Is(err, ErrStaleAttempt) {
		t.Fatal(err)
	}
	s.MarkResponseWritten()
	if err := s.RedirectBeforeDispatch(two); !errors.Is(err, ErrResponseWritten) {
		t.Fatal(err)
	}
}

func TestResolveAndNativeBoundaries(t *testing.T) {
	b := Bindings{Global: "global", Groups: map[string]string{"vip": "group"}, Tokens: map[string]string{"1": "token"}}
	for _, tc := range []struct{ token, group, want, source string }{{"1", "vip", "token", "token"}, {"2", "vip", "group", "group"}, {"2", "standard", "global", "global"}} {
		id, source := Resolve(b, tc.token, tc.group)
		if id != tc.want || source != tc.source {
			t.Fatalf("resolve = %q/%q", id, source)
		}
	}
	c := config(channel(1, "actual"))
	r := router(t, c)
	if _, err := r.Begin(Request{Alias: "a"}, nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if _, err := r.Begin(Request{Alias: "missing", Authorized: true}, nil); !errors.Is(err, ErrModelMissing) {
		t.Fatal(err)
	}
	c.Bindings = Bindings{}
	r = router(t, c)
	if _, err := r.Begin(Request{Alias: "a", Authorized: true}, nil); !errors.Is(err, ErrUnmanaged) {
		t.Fatal(err)
	}
	c.Bindings.Global = "main"
	c.Lines[0].Enabled = false
	r = router(t, c)
	if _, err := r.Begin(Request{Alias: "a", Authorized: true}, nil); !errors.Is(err, ErrLineMissing) {
		t.Fatal(err)
	}
}

func TestTwoLevelRotationAndCursorIsolation(t *testing.T) {
	c := config(channel(1, "m1", "m2"), channel(2, "n1", "n2"))
	for i := range c.Lines[0].Pools[0].Channels {
		c.Lines[0].Pools[0].Channels[i].ModelMode = Rotate
	}
	p := c.Lines[0].Pools[0]
	p.Alias = "b"
	c.Lines[0].Pools = append(c.Lines[0].Pools, p)
	r := router(t, c)
	want := []string{"1/m1", "2/n1", "1/m2", "2/n2", "1/m1"}
	for _, w := range want {
		v := first(t, r)
		if got := fmt.Sprintf("%d/%s", v.ChannelID, v.Model); got != w {
			t.Fatalf("got %s want %s", got, w)
		}
	}
	s, err := r.Begin(Request{Alias: "b", Authorized: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := next(t, s)
	if v.ChannelID != 1 || v.Model != "m1" {
		t.Fatalf("aliases shared cursor: %+v", v)
	}
}

func TestWeightedShareIgnoresModelCount(t *testing.T) {
	a, b := channel(1, "x", "y", "z"), channel(2, "only")
	a.Weight = 7
	b.Weight = 3
	c := config(a, b)
	c.Lines[0].Pools[0].Mode = Weighted
	r := router(t, c)
	counts := map[int]int{}
	for i := 0; i < 100; i++ {
		counts[first(t, r).ChannelID]++
	}
	if counts[1] != 70 || counts[2] != 30 {
		t.Fatal(counts)
	}
}

func TestNestedBudgetAndFallback(t *testing.T) {
	c := config(channel(1, "x", "y"), channel(2, "z"))
	c.Lines[0].Fallbacks = []string{"backup"}
	c.Lines = append(c.Lines, Line{ID: "backup", Version: 1, Enabled: true, Pools: []Pool{{Alias: "a", Mode: Sequential, Channels: []Channel{channel(3, "other")}}}})
	s := begin(t, router(t, c))
	got := []string{}
	for i := 0; i < 6; i++ {
		v := next(t, s)
		got = append(got, fmt.Sprintf("%s/%d/%s", v.LineID, v.ChannelID, v.Model))
		if v.Attempt != i+1 || v.FirstAssignment != (i == 0) {
			t.Fatal(v)
		}
		failure(t, s)
	}
	want := []string{"main/1/x", "main/1/x", "main/1/y", "main/2/z", "backup/3/other", "backup/3/other"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if _, err := s.Next(context.Background()); !errors.Is(err, ErrTotalBudget) {
		t.Fatal(err)
	}
	counts := s.Counts()
	if counts.Total != 6 || counts.Failures != 6 || counts.Channels[1] != 3 || counts.Lines["main"] != 4 {
		t.Fatal(counts)
	}
	counts.Channels[1] = 100
	if s.Counts().Channels[1] != 3 {
		t.Fatal("mutable counts")
	}
}

func TestSkipFailedModelsAcrossChannelsAndFallbacks(t *testing.T) {
	c := config(channel(1, "A"), channel(2, "A", "B"))
	c.Lines[0].SkipFailedModels = true
	c.Lines[0].Fallbacks = []string{"backup"}
	backup := config(channel(3, "A", "B", "C")).Lines[0]
	backup.ID = "backup"
	c.Lines = append(c.Lines, backup)
	r := router(t, c)
	s := begin(t, r)
	for i, want := range []string{"A", "B", "C"} {
		v := next(t, s)
		if v.Model != want || v.ChannelID != i+1 || v.Attempt != i+1 {
			t.Fatalf("attempt %d: got %+v, want model %s on channel %d", i+1, v, want, i+1)
		}
		failure(t, s)
	}
	if _, err := s.Next(context.Background()); !errors.Is(err, ErrExhausted) {
		t.Fatal(err)
	}
	if v := first(t, r); v.Model != "A" || v.ChannelID != 2 {
		t.Fatalf("next request should be able to start on channel 2/A: %+v", v)
	}
}

func TestCandidateAndChannelBudgetsDoNotResetAcrossLines(t *testing.T) {
	c := config(channel(1, "x"))
	c.Lines[0].Budget = Budget{Candidate: 2, Channel: 3, Line: 1, Total: 10}
	c.Lines[0].Fallbacks = []string{"b"}
	c.Lines = append(c.Lines, Line{ID: "b", Version: 1, Enabled: true, Budget: Budget{Line: 10}, Pools: []Pool{{Alias: "a", Mode: Sequential, Channels: []Channel{channel(1, "x", "y"), channel(2, "z")}}}})
	s := begin(t, router(t, c))
	want := []string{"main/1/x", "b/1/x", "b/1/y", "b/2/z", "b/2/z"}
	for _, w := range want {
		v := next(t, s)
		if got := fmt.Sprintf("%s/%d/%s", v.LineID, v.ChannelID, v.Model); got != w {
			t.Fatalf("%s != %s", got, w)
		}
		failure(t, s)
	}
	if _, err := s.Next(context.Background()); !errors.Is(err, ErrExhausted) {
		t.Fatal(err)
	}
	if s.Counts().Channels[1] != 3 || s.Counts().Candidates[CandidateKey(1, "x")] != 2 {
		t.Fatal(s.Counts())
	}
}

func TestPriorityAndImmediateSkip(t *testing.T) {
	low, high, peer := channel(1, "low"), channel(2, "x", "y"), channel(3, "p")
	high.Priority = 10
	peer.Priority = 10
	c := config(low, high, peer)
	c.Lines[0].Budget = Budget{Candidate: 3, Channel: 6, Line: 20, Total: 20}
	s := begin(t, router(t, c))
	v := next(t, s)
	if v.ChannelID != 2 || v.Model != "x" {
		t.Fatal(v)
	}
	if err := s.Record(Result{Retryable: true, NextModel: true}); err != nil {
		t.Fatal(err)
	}
	v = next(t, s)
	if v.ChannelID != 2 || v.Model != "y" {
		t.Fatal(v)
	}
	if err := s.Record(Result{Retryable: true, NextChannel: true}); err != nil {
		t.Fatal(err)
	}
	v = next(t, s)
	if v.ChannelID != 3 {
		t.Fatal(v)
	}
	if err := s.Record(Result{Retryable: true, NextChannel: true}); err != nil {
		t.Fatal(err)
	}
	v = next(t, s)
	if v.ChannelID != 1 {
		t.Fatal(v)
	}
}

func TestDynamicEligibilityAndResponseBoundary(t *testing.T) {
	r := router(t, config(channel(1, "x", "y"), channel(2, "z")))
	disabled := false
	s, err := r.Begin(Request{Alias: "a", Authorized: true}, func(v Target) bool { return !(disabled && v.ChannelID == 1) })
	if err != nil {
		t.Fatal(err)
	}
	v := next(t, s)
	if v.ChannelID != 1 {
		t.Fatal(v)
	}
	if _, err := s.Next(context.Background()); !errors.Is(err, ErrInFlight) {
		t.Fatal(err)
	}
	if err := s.Record(Result{Attempt: 99, Retryable: true}); !errors.Is(err, ErrStaleAttempt) {
		t.Fatal(err)
	}
	failure(t, s)
	disabled = true
	v = next(t, s)
	if v.ChannelID != 2 {
		t.Fatal(v)
	}
	s.MarkResponseWritten()
	failure(t, s)
	if _, err := s.Next(context.Background()); !errors.Is(err, ErrResponseWritten) {
		t.Fatal(err)
	}
	if err := s.Record(Result{}); !errors.Is(err, ErrStaleAttempt) {
		t.Fatal(err)
	}
}

func TestCancellationDeadlineAndTerminalErrors(t *testing.T) {
	r := router(t, config(channel(1, "x")))
	s := begin(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Next(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if s.Counts().Total != 0 {
		t.Fatal(s.Counts())
	}
	s = begin(t, r)
	s.metadata.Deadline = time.Now().Add(-time.Second)
	if _, err := s.Next(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	s = begin(t, r)
	next(t, s)
	if err := s.Record(Result{Retryable: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Next(context.Background()); !errors.Is(err, ErrFinished) {
		t.Fatal(err)
	}
}

func TestImmutableSnapshotAndVersion(t *testing.T) {
	c := config(channel(1, "old"))
	r := router(t, c)
	s := begin(t, r)
	c.Lines[0].Pools[0].Channels[0].Models[0].Name = "new"
	if err := r.Publish(c); err == nil {
		t.Fatal("accepted version mutation")
	}
	c.Lines[0].Version = 2
	if err := r.Publish(c); err != nil {
		t.Fatal(err)
	}
	if next(t, s).Model != "old" || first(t, r).Model != "new" {
		t.Fatal("in-flight snapshot changed")
	}
	exported := s.Snapshot()
	exported.Lines[0].Pools[0].Channels[0].Models[0].Name = "tampered"
	if s.Snapshot().Lines[0].Pools[0].Channels[0].Models[0].Name != "old" {
		t.Fatal("snapshot aliases internal storage")
	}
	exported = r.Config()
	exported.Lines[0].Enabled = false
	if !r.Config().Lines[0].Enabled {
		t.Fatal("config aliases internal storage")
	}
}

func TestGroupRouteWithoutDefaultOrLocalModels(t *testing.T) {
	cfg := config(channel(1))
	cfg.Bindings = Bindings{Groups: map[string]string{"team": "main"}}
	cfg.Lines[0].Fallbacks = []string{"backup"}
	cfg.Lines = append(cfg.Lines, Line{ID: "backup", Enabled: true, Version: 1,
		Pools: []Pool{{Alias: "a", Mode: Sequential, Channels: []Channel{channel(2, "upstream")}}}})
	r := router(t, cfg)
	session, err := r.Begin(Request{Group: "team", Alias: "a", Authorized: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := next(t, session)
	if target.LineID != "backup" || target.ChannelID != 2 || target.Model != "upstream" || target.Attempt != 1 {
		t.Fatalf("unexpected dispatch: %+v", target)
	}
}

func TestValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
	}{
		{"negative budget", func(c *Config) { c.Lines[0].Budget.Total = -1 }},
		{"negative weight", func(c *Config) { c.Lines[0].Pools[0].Channels[0].Weight = -1 }},
		{"zero weighted tier", func(c *Config) { c.Lines[0].Pools[0].Mode = Weighted; c.Lines[0].Pools[0].Channels[0].Weight = 0 }},
		{"cycle", func(c *Config) { c.Lines[0].Fallbacks = []string{"main"} }},
		{"missing fallback", func(c *Config) { c.Lines[0].Fallbacks = []string{"other"} }},
		{"duplicate channel", func(c *Config) {
			c.Lines[0].Pools[0].Channels = append(c.Lines[0].Pools[0].Channels, channel(1, "other"))
		}},
		{"missing bound line", func(c *Config) { c.Bindings.Global = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config(channel(1, "x"))
			tc.mutate(&c)
			if Validate(c) == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
	c := config(channel(1, "x"))
	c.Lines[0].Pools[0].Channels[0].Weight = 0
	if Validate(c) != nil {
		t.Fatal("sequential zero weight rejected")
	}
}

func TestConcurrentSequentialDistribution(t *testing.T) {
	r := router(t, config(channel(1, "x"), channel(2, "y")))
	results := make(chan int, 200)
	errs := make(chan error, 200)
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := r.Begin(Request{Alias: "a", Authorized: true}, nil)
			if err != nil {
				errs <- err
				return
			}
			v, err := s.Next(context.Background())
			if err != nil {
				errs <- err
				return
			}
			results <- v.ChannelID
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	counts := map[int]int{}
	for id := range results {
		counts[id]++
	}
	if counts[1] != 100 || counts[2] != 100 {
		t.Fatal(counts)
	}
}

func TestDeprioritizedStillAvailable(t *testing.T) {
	r := router(t, config(channel(1, "x"), channel(2, "y", "z")))
	s := begin(t, r)
	s.SetDeprioritized(func(v Target) bool { return v.ChannelID == 1 || v.Model == "y" })
	v := next(t, s)
	if v.ChannelID != 2 || v.Model != "z" {
		t.Fatal(v)
	}
	if err := s.Record(Result{Retryable: true, NextChannel: true}); err != nil {
		t.Fatal(err)
	}
	v = next(t, s)
	if v.ChannelID != 1 {
		t.Fatal("deprioritized channel was disabled", v)
	}
}
