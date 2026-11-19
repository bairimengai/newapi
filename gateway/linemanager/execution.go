package linemanager

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

// Limits apply to this gateway process. Zero preserves native transport limits.
type ExecutionConfig struct {
	RetryBaseMS            int  `json:"retry_base_ms"`
	RetryMaxMS             int  `json:"retry_max_ms"`
	DisableBackoff         bool `json:"disable_backoff"`
	MaxInflightPerChannel  int  `json:"max_inflight_per_channel"`
	MaxQueuedPerChannel    int  `json:"max_queued_per_channel"`
	QueueTimeoutMS         int  `json:"queue_timeout_ms"`
	AttemptTimeoutMS       int  `json:"attempt_timeout_ms"`
	FirstResponseTimeoutMS int  `json:"first_response_timeout_ms"`
	StreamIdleTimeoutMS    int  `json:"stream_idle_timeout_ms"`
}

func DefaultExecution() ExecutionConfig { return ExecutionConfig{} }
func (e ExecutionConfig) normalized() ExecutionConfig {
	if e.RetryBaseMS == 0 {
		e.RetryBaseMS = 100
	}
	if e.RetryMaxMS == 0 {
		e.RetryMaxMS = 2000
	}
	if e.QueueTimeoutMS == 0 {
		e.QueueTimeoutMS = 1000
	}
	return e
}
func (e ExecutionConfig) Validate() error {
	for _, v := range []int{e.RetryBaseMS, e.RetryMaxMS, e.QueueTimeoutMS, e.AttemptTimeoutMS, e.FirstResponseTimeoutMS, e.StreamIdleTimeoutMS} {
		if v < 0 || v > 3600000 {
			return errors.New("execution timeout must be between zero and one hour")
		}
	}
	if e.MaxInflightPerChannel < 0 || e.MaxInflightPerChannel > 10000 || e.MaxQueuedPerChannel < 0 || e.MaxQueuedPerChannel > 10000 {
		return errors.New("invalid per-channel concurrency limit")
	}
	e = e.normalized()
	if e.RetryMaxMS < e.RetryBaseMS {
		return errors.New("retry maximum must not be below retry base")
	}
	return nil
}

type channelAdmission struct {
	active, queued int
	changed        chan struct{}
}
type executionControl struct {
	mu               sync.Mutex
	channels         map[int]*channelAdmission
	selections       int64
	selectionNS      int64
	rejected         int64
	selectionBuckets [7]int64
}

func (x *executionControl) acquire(ctx context.Context, channel int, cfg ExecutionConfig) (func(), error) {
	x.mu.Lock()
	if x.channels == nil {
		x.channels = map[int]*channelAdmission{}
	}
	s := x.channels[channel]
	if s == nil {
		s = &channelAdmission{changed: make(chan struct{})}
		x.channels[channel] = s
	}
	queued := false
	defer func() {
		if queued {
			s.queued--
		}
		if s.active == 0 && s.queued == 0 {
			delete(x.channels, channel)
		}
		x.mu.Unlock()
	}()
	timer := time.NewTimer(time.Duration(cfg.normalized().QueueTimeoutMS) * time.Millisecond)
	defer timer.Stop()
	for cfg.MaxInflightPerChannel > 0 && s.active >= cfg.MaxInflightPerChannel {
		if !queued {
			if s.queued >= cfg.MaxQueuedPerChannel {
				x.rejected++
				return nil, errors.New("channel concurrency and queue capacity exhausted")
			}
			s.queued++
			queued = true
		}
		changed := s.changed
		x.mu.Unlock()
		var err error
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-timer.C:
			err = errors.New("channel admission queue timed out")
		case <-changed:
		}
		x.mu.Lock()
		if err != nil {
			x.rejected++
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.active++
	var once sync.Once
	return func() {
		once.Do(func() {
			x.mu.Lock()
			s.active--
			close(s.changed)
			s.changed = make(chan struct{})
			if s.active == 0 && s.queued == 0 {
				delete(x.channels, channel)
			}
			x.mu.Unlock()
		})
	}, nil
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
		return time.Duration(min(seconds, int64(86400))) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return min(at.Sub(now), 24*time.Hour)
	}
	return 0
}

func retryDelay(cfg ExecutionConfig, attempts int, retryAfter time.Duration) time.Duration {
	cfg = cfg.normalized()
	delay := time.Duration(0)
	if !cfg.DisableBackoff {
		base := int64(cfg.RetryBaseMS) << min(max(attempts-1, 0), 20)
		base = min(base, int64(cfg.RetryMaxMS))
		// Bounded jitter desynchronizes callers without shortening Retry-After.
		delay = time.Duration(min(int64(cfg.RetryMaxMS), base+rand.Int64N(max(1, base/5+1)))) * time.Millisecond
	}
	return max(delay, retryAfter)
}

func (r *Request) WaitRetry(c *gin.Context) error {
	if r.retryDelay <= 0 {
		return r.context.Err()
	}
	timer := time.NewTimer(r.retryDelay)
	defer timer.Stop()
	select {
	case <-r.context.Done():
		return r.context.Err()
	case <-timer.C:
		return nil
	}
}

type attemptExecution struct {
	mu                                 sync.Mutex
	cancel                             context.CancelCauseFunc
	release                            func()
	headerTimer, idleTimer, totalTimer *time.Timer
	closed                             bool
	idleMS                             int
	headerReceived                     bool
	idleDeadline                       time.Time
}

func (a *attemptExecution) timeout(reason string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed {
		a.cancel(errors.New(reason))
	}
}
func (a *attemptExecution) receivedHeader(stream bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	if a.headerTimer != nil {
		a.headerTimer.Stop()
	}
	a.headerReceived = true
	if stream && a.idleMS > 0 {
		a.idleDeadline = time.Now().Add(time.Duration(a.idleMS) * time.Millisecond)
		a.idleTimer = time.AfterFunc(time.Duration(a.idleMS)*time.Millisecond, a.checkIdle)
	}
}
func (a *attemptExecution) read() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed && a.idleTimer != nil {
		a.idleDeadline = time.Now().Add(time.Duration(a.idleMS) * time.Millisecond)
		a.idleTimer.Reset(time.Duration(a.idleMS) * time.Millisecond)
	}
}
func (a *attemptExecution) checkIdle() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.idleTimer == nil {
		return
	}
	if remaining := time.Until(a.idleDeadline); remaining > 0 {
		a.idleTimer.Reset(remaining)
		return
	}
	a.cancel(errors.New("upstream stream idle timeout"))
}
func (a *attemptExecution) upstreamDone() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.headerReceived = true
	for _, timer := range []*time.Timer{a.headerTimer, a.idleTimer, a.totalTimer} {
		if timer != nil {
			timer.Stop()
		}
	}
	a.idleTimer = nil
	a.totalTimer = nil
}
func (a *attemptExecution) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	a.closed = true
	for _, timer := range []*time.Timer{a.headerTimer, a.idleTimer, a.totalTimer} {
		if timer != nil {
			timer.Stop()
		}
	}
	a.cancel(nil)
	a.release()
}

func (r *Request) beginExecution(c *gin.Context) error {
	release, err := r.Manager.execution.acquire(r.context, r.Target.ChannelID, r.Config.Execution)
	if err != nil {
		return err
	}
	// Queuing may outlive a native manual disable, key rotation or health
	// transition. Recheck immediately after admission, before any dispatch.
	channel, err := r.selectedChannel(r.Target.ChannelID)
	if err != nil {
		release()
		return err
	}
	if channel.Status != common.ChannelStatusEnabled || !r.Manager.EligibleState(r.Target) {
		release()
		return errors.New("selected channel became unavailable while queued")
	}
	if channel.ChannelInfo.IsMultiKey {
		selectedKey := common.GetContextKeyString(c, constant.ContextKeyChannelKey)
		usable := false
		for index, key := range channel.GetKeys() {
			if key == selectedKey {
				status, exists := channel.ChannelInfo.MultiKeyStatusList[index]
				usable = !exists || status == common.ChannelStatusEnabled
				break
			}
		}
		if !usable {
			release()
			return errors.New("selected channel credential became unavailable while queued")
		}
	}
	ctx, cancel := context.WithCancelCause(r.context)
	a := &attemptExecution{cancel: cancel, release: release, idleMS: r.Config.Execution.StreamIdleTimeoutMS}
	r.execution = a
	c.Request = c.Request.WithContext(ctx)
	return nil
}

func (r *Request) armExecution() {
	a := r.execution
	a.mu.Lock()
	defer a.mu.Unlock()
	if ms := r.Config.Execution.FirstResponseTimeoutMS; ms > 0 {
		a.headerTimer = time.AfterFunc(time.Duration(ms)*time.Millisecond, func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if !a.closed && !a.headerReceived {
				a.cancel(errors.New("upstream first response timeout"))
			}
		})
	}
	if ms := r.Config.Execution.AttemptTimeoutMS; ms > 0 {
		a.totalTimer = time.AfterFunc(time.Duration(ms)*time.Millisecond, func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if !a.closed && a.totalTimer != nil {
				a.cancel(errors.New("upstream attempt timeout"))
			}
		})
	}
}

func (m *Manager) recordSelection(start time.Time) {
	x := &m.execution
	x.mu.Lock()
	defer x.mu.Unlock()
	ns := time.Since(start).Nanoseconds()
	x.selections++
	x.selectionNS += ns
	for i, limit := range []int64{1000000, 5000000, 10000000, 20000000, 50000000, 100000000, 1000000000} {
		if ns <= limit {
			x.selectionBuckets[i]++
		}
	}
}
func (m *Manager) ExecutionStatus() gin.H {
	x := &m.execution
	x.mu.Lock()
	defer x.mu.Unlock()
	active, queued := 0, 0
	for _, s := range x.channels {
		active += s.active
		queued += s.queued
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	status := gin.H{"single_instance": true, "counter_scope": "since_process_start", "limited_channel_inflight": active, "channel_queued": queued, "admission_rejections": x.rejected, "selections": x.selections, "selection_total_ms": float64(x.selectionNS) / 1e6, "process_heap_bytes": mem.HeapAlloc, "goroutines": runtime.NumGoroutine(), "system": common.GetSystemStatus()}
	if db, err := m.db.DB(); err == nil {
		status["database_pool"] = db.Stats()
	}
	return status
}
func RegisterExecutionMetrics(group *gin.RouterGroup) {
	group.GET("/metrics", func(c *gin.Context) {
		m := Default
		x := &m.execution
		x.mu.Lock()
		active, queued := 0, 0
		for _, s := range x.channels {
			active += s.active
			queued += s.queued
		}
		var out strings.Builder
		fmt.Fprintf(&out, "# TYPE newapi_line_selection_seconds histogram\nnewapi_line_selection_seconds_count %d\nnewapi_line_selection_seconds_sum %g\n", x.selections, float64(x.selectionNS)/1e9)
		for i, limit := range []string{"0.001", "0.005", "0.01", "0.02", "0.05", "0.1", "1"} {
			fmt.Fprintf(&out, "newapi_line_selection_seconds_bucket{le=%q} %d\n", limit, x.selectionBuckets[i])
		}
		fmt.Fprintf(&out, "newapi_line_selection_seconds_bucket{le=\"+Inf\"} %d\nnewapi_line_channel_inflight %d\nnewapi_line_channel_queued %d\nnewapi_line_admission_rejections_total %d\n", x.selections, active, queued, x.rejected)
		x.mu.Unlock()
		spool := m.SpoolStatus()
		fmt.Fprintf(&out, "newapi_line_spool_pending %d\nnewapi_line_spool_bytes %d\nnewapi_line_spool_oldest_seconds %d\nnewapi_line_spool_lost_total %d\n", spool.Pending, spool.Bytes, spool.OldestSeconds, spool.Lost)
		c.Data(http.StatusOK, "text/plain; version=0.0.4; charset=utf-8", []byte(out.String()))
	})
}
