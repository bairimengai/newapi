package linemanager

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"local/newapi/routekit"
)

type admissionModel struct {
	channel int
	model   string
}
type admissionGroup struct{ line, alias, id string }

func groupOf(t routekit.Target) admissionGroup { return admissionGroup{t.LineID, t.Alias, t.MixGroup} }
func modelOf(t routekit.Target) admissionModel { return admissionModel{t.ChannelID, t.Model} }

type queueTicket struct{ candidates []routekit.Target }
type groupSlots struct {
	active  int
	waiting []*queueTicket
}

func (r *Request) admissionChoices(siblings bool) []routekit.Target {
	targets := []routekit.Target{r.Target}
	if siblings {
		targets = r.Session.AdmissionTargets()
	}
	for i, t := range targets {
		targets[i].MaxInflight = r.modelLimits[modelOf(t)]
	}
	return targets
}

func physicalLimits(cfg Config) map[admissionModel]int {
	limits := map[admissionModel]int{}
	for _, l := range cfg.Routing.Lines {
		for _, p := range l.Pools {
			for _, c := range p.Channels {
				for _, m := range c.Models {
					k := admissionModel{c.ID, m.Name}
					if m.MaxInflight > 0 && (limits[k] == 0 || m.MaxInflight < limits[k]) {
						limits[k] = m.MaxInflight
					}
				}
			}
		}
	}
	return limits
}

// An unconfigured legacy channel queue rejects immediately. A newly created
// mixed group can still absorb a bounded burst without a second setup step.
func admissionQueueLimit(cfg ExecutionConfig, grouped bool) int {
	if grouped && cfg.MaxQueuedPerChannel == 0 {
		return 64
	}
	return cfg.MaxQueuedPerChannel
}
func (m *Manager) reserveAdmission(ctx context.Context, targets []routekit.Target, cfg ExecutionConfig, redirect bool) (routekit.Target, func(), error) {
	if len(targets) == 0 {
		return routekit.Target{}, nil, routekit.ErrExhausted
	}
	if m.clustered() {
		return m.reserveCluster(ctx, targets, cfg)
	}
	return m.execution.reserve(ctx, targets, cfg, redirect)
}
func (x *executionControl) notifyAdmission() {
	if x.changed != nil {
		close(x.changed)
		x.changed = nil
	}
}
func (x *executionControl) free(t routekit.Target, cfg ExecutionConfig) bool {
	ch := x.channels[t.ChannelID]
	return (cfg.MaxInflightPerChannel == 0 || ch == nil || ch.active < cfg.MaxInflightPerChannel) && (t.MaxInflight == 0 || x.models[modelOf(t)] < t.MaxInflight)
}
func (x *executionControl) channel(id int) *channelAdmission {
	if x.channels[id] == nil {
		x.channels[id] = &channelAdmission{}
	}
	return x.channels[id]
}
func (x *executionControl) trimChannel(id int) {
	if c := x.channels[id]; c != nil && c.active == 0 && c.queued == 0 {
		delete(x.channels, id)
	}
}
func (x *executionControl) trimGroup(k admissionGroup) {
	if g := x.groups[k]; g != nil && g.active == 0 && len(g.waiting) == 0 {
		delete(x.groups, k)
	}
}

// A group owns one waiting ticket per request. Reserving the member and its
// shared channel under one mutex prevents two requests taking the last slot.
func (x *executionControl) reserve(ctx context.Context, targets []routekit.Target, cfg ExecutionConfig, redirect bool) (routekit.Target, func(), error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.channels == nil {
		x.channels = map[int]*channelAdmission{}
	}
	if x.models == nil {
		x.models = map[admissionModel]int{}
	}
	key := groupOf(targets[0])
	var g *groupSlots
	if key.id != "" {
		if x.groups == nil {
			x.groups = map[admissionGroup]*groupSlots{}
		}
		g = x.groups[key]
		if g == nil {
			g = &groupSlots{}
			x.groups[key] = g
		}
		defer x.trimGroup(key)
	}
	var ticket *queueTicket
	var gen uint64
	id := targets[0].ChannelID
	var timer *time.Timer
	for {
		if err := ctx.Err(); err != nil {
			return routekit.Target{}, nil, err
		}
		if g == nil && ticket != nil && redirect && x.channels[id].redirectGeneration != gen {
			return routekit.Target{}, nil, errQueueRedistributed
		}
		turn := true
		if g != nil {
			for _, w := range g.waiting {
				if w == ticket {
					break
				}
				if slices.ContainsFunc(w.candidates, func(t routekit.Target) bool { return x.free(t, cfg) }) {
					turn = false
					break
				}
			}
		}
		if turn {
			for _, t := range targets {
				if !x.free(t, cfg) {
					continue
				}
				c := x.channel(t.ChannelID)
				c.active++
				k := modelOf(t)
				x.models[k]++
				if g != nil {
					g.active++
				}
				return t, sync.OnceFunc(func() {
					x.mu.Lock()
					defer x.mu.Unlock()
					c.active--
					x.trimChannel(t.ChannelID)
					x.models[k]--
					if x.models[k] == 0 {
						delete(x.models, k)
					}
					if g != nil {
						g.active--
						x.trimGroup(key)
					}
					x.notifyAdmission()
				}), nil
			}
		}
		if ticket == nil {
			n := 0
			if g != nil {
				n = len(g.waiting)
			} else if c := x.channels[id]; c != nil {
				n = c.queued
			}
			if n >= admissionQueueLimit(cfg, g != nil) {
				x.rejected++
				return routekit.Target{}, nil, errors.New("channel concurrency and queue capacity exhausted")
			}
			ticket = &queueTicket{targets}
			if g != nil {
				g.waiting = append(g.waiting, ticket)
				defer func() {
					g.waiting = slices.DeleteFunc(g.waiting, func(w *queueTicket) bool { return w == ticket })
					x.notifyAdmission()
				}()
			} else {
				c := x.channel(id)
				gen = c.redirectGeneration
				c.queued++
				if redirect {
					c.redirectable++
				}
				defer func() {
					c.queued--
					if redirect && gen == c.redirectGeneration {
						c.redirectable--
					}
					x.trimChannel(id)
				}()
			}
			timer = time.NewTimer(time.Duration(cfg.normalized().QueueTimeoutMS) * time.Millisecond)
			defer timer.Stop()
		}
		if x.changed == nil {
			x.changed = make(chan struct{})
		}
		changed := x.changed
		x.mu.Unlock()
		timedOut := false
		select {
		case <-changed:
		case <-ctx.Done():
		case <-timer.C:
			timedOut = true
		}
		x.mu.Lock()
		if timedOut {
			x.rejected++
			return routekit.Target{}, nil, errors.New("channel admission queue timed out")
		}
	}
}
