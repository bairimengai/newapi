package routekit

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

type smoothState struct {
	signature string
	current   map[int]int64
}

// Router is concurrency-safe. Cursors are local by default; a host-provided
// Coordinator supplies atomic cross-process cursors and explicit failure.
type Router struct {
	coordinator Coordinator
	active      atomic.Pointer[snapshot]
	mu          sync.Mutex
	hashes      map[string]string
	cursors     map[string]int
	weighted    map[string]*smoothState
}

// Coordinator supplies atomic cross-process cursors. Failure stops dispatch;
// it never silently changes globally coordinated routing to local routing.
type Coordinator interface {
	PickChannel(context.Context, Line, Pool, []Channel) (Channel, error)
	ModelOrder(context.Context, Line, Pool, Channel, []Model) ([]Model, error)
}

// SetCoordinator is called before this Router serves requests.
func (r *Router) SetCoordinator(c Coordinator) { r.coordinator = c }

func New(c Config) (*Router, error) {
	r := &Router{hashes: map[string]string{}, cursors: map[string]int{}, weighted: map[string]*smoothState{}}
	if err := r.Publish(c); err != nil {
		return nil, err
	}
	return r, nil
}

// Publish atomically installs a validated, deeply copied configuration. Reusing
// a line ID/version for different contents is rejected; rollback can republish
// a previous unchanged version. Existing sessions retain their original snapshot.
func (r *Router) Publish(c Config) error {
	s, err := makeSnapshot(c)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range s.config.Lines {
		k, h := key(l.ID, l.Version), lineHash(l)
		if old, ok := r.hashes[k]; ok && old != h {
			return fmt.Errorf("line %q version %d is immutable", l.ID, l.Version)
		}
	}
	for _, l := range s.config.Lines {
		r.hashes[key(l.ID, l.Version)] = lineHash(l)
	}
	r.active.Store(s)
	return nil
}

func (r *Router) Config() Config {
	if s := r.active.Load(); s != nil {
		return cloneConfig(s.config)
	}
	return Config{}
}

func (r *Router) Begin(req Request, eligible Eligibility) (*Session, error) {
	if !req.Authorized {
		return nil, ErrUnauthorized
	}
	snap := r.active.Load()
	if snap == nil {
		return nil, ErrUnmanaged
	}
	id, source := Resolve(snap.config.Bindings, req.TokenID, req.Group)
	return r.beginLine(snap, req, eligible, id, source)
}

// BeginAlias uses the host's resolved alias while retaining the same budgets,
// health checks and scheduler state as a legacy bound request.
func (r *Router) BeginAlias(req Request, id, source string) (*Session, error) {
	if !req.Authorized {
		return nil, ErrUnauthorized
	}
	return r.beginLine(r.active.Load(), req, nil, id, source)
}

func (r *Router) beginLine(snap *snapshot, req Request, eligible Eligibility, id, source string) (*Session, error) {
	if id == "" || snap == nil {
		return nil, ErrUnmanaged
	}
	l, ok := snap.lines[id]
	if !ok || !l.Enabled {
		return nil, ErrLineMissing
	}
	if _, ok := poolFor(l, req.Alias); !ok {
		return nil, ErrModelMissing
	}
	budget := l.Budget.WithDefaults()
	now := time.Now()
	meta := Metadata{BindingSource: source, BoundLine: id, BoundVersion: l.Version, Alias: req.Alias, Group: req.Group, Budget: budget, StartedAt: now, Deadline: now.Add(time.Duration(budget.TimeoutMS) * time.Millisecond)}
	ids := []string{}
	seen := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
		for _, next := range snap.lines[id].Fallbacks {
			visit(next)
		}
	}
	visit(id)
	session := &Session{router: r, snapshot: snap, metadata: meta, eligible: eligible, lineIDs: ids, counts: Counts{Candidates: map[string]int{}, Channels: map[int]int{}, Lines: map[string]int{}}}
	if l.SkipFailedModels {
		session.failedModels = make(map[string]bool)
	}
	return session, nil
}

// pickChannel updates global state only for the first selection on this line in
// a request. Retries scan the remaining configured members without advancing it.
func (r *Router) pickChannel(ctx context.Context, l Line, p Pool, candidates []Channel) (Channel, error) {
	if r.coordinator != nil {
		return r.coordinator.PickChannel(ctx, l, p, candidates)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	stateKey := key(l.ID, l.Version, p.Alias, candidates[0].Priority, "channel")
	if p.Mode == Weighted {
		parts := make([]any, 0, len(candidates)*2)
		for _, c := range candidates {
			parts = append(parts, c.ID, c.Weight)
		}
		signature := key(parts...)
		state := r.weighted[stateKey]
		if state == nil || state.signature != signature {
			state = &smoothState{signature: signature, current: map[int]int64{}}
			r.weighted[stateKey] = state
		}
		var chosen Channel
		var best int64
		var total int64
		for i, c := range candidates {
			w := int64(c.Weight)
			total += w
			state.current[c.ID] += w
			if i == 0 || state.current[c.ID] > best {
				chosen = c
				best = state.current[c.ID]
			}
		}
		state.current[chosen.ID] -= total
		return chosen, nil
	}
	allowed := map[int]Channel{}
	for _, c := range candidates {
		allowed[c.ID] = c
	}
	start := r.cursors[stateKey] % len(p.Channels)
	for offset := 0; offset < len(p.Channels); offset++ {
		idx := (start + offset) % len(p.Channels)
		if ch, ok := allowed[p.Channels[idx].ID]; ok {
			r.cursors[stateKey] = (idx + 1) % len(p.Channels)
			return ch, nil
		}
	}
	panic("routekit: nonempty candidates must belong to pool")
}

func (r *Router) modelOrder(ctx context.Context, l Line, p Pool, ch Channel, eligible []Model) ([]Model, error) {
	if r.coordinator != nil {
		return r.coordinator.ModelOrder(ctx, l, p, ch, eligible)
	}
	allowed := map[string]bool{}
	for _, m := range eligible {
		allowed[m.Name] = true
	}
	start := 0
	if ch.ModelMode == Rotate {
		r.mu.Lock()
		k := key(l.ID, l.Version, p.Alias, ch.ID, "model")
		cursor := r.cursors[k] % len(ch.Models)
		for offset := 0; offset < len(ch.Models); offset++ {
			idx := (cursor + offset) % len(ch.Models)
			if allowed[ch.Models[idx].Name] {
				start = idx
				r.cursors[k] = (idx + 1) % len(ch.Models)
				break
			}
		}
		r.mu.Unlock()
	}
	result := make([]Model, 0, len(eligible))
	for i := 0; i < len(ch.Models); i++ {
		m := ch.Models[(start+i)%len(ch.Models)]
		if allowed[m.Name] {
			result = append(result, m)
		}
	}
	return result, nil
}
