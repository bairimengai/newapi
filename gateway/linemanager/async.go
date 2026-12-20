package linemanager

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Only the standalone relay uses these writers. Cluster registration and
// fenced state transitions retain their existing cross-node guarantees.
type requestWriters struct {
	// Writers hold Manager.mu first and take this second lock only to
	// publish routing/configuration and committed state records, never SQL.
	relayMu     sync.RWMutex
	diagnostics writeQueue[diagnosticWrite]
	health      writeQueue[healthObservation]
	active      atomic.Int64
	lostMu      sync.Mutex
	unclosed    map[traceClosure]struct{}
	// Protected by health.mu.
	gaps     map[string]entityObservation
	resetAll bool
}

func (m *Manager) initRequestWriters() {
	m.writers = &requestWriters{
		unclosed:    make(map[traceClosure]struct{}),
		diagnostics: writeQueue[diagnosticWrite]{name: "diagnostic", limit: 8192, byteLimit: 64 << 20, batch: 1, write: m.writeDiagnostics},
		health:      writeQueue[healthObservation]{name: "health", limit: 8192, byteLimit: 16 << 20, batch: 64, write: m.writeObservations},
	}
	m.writers.health.onDrop = m.writers.lostHealth
}

// A slot may be reused for running snapshots of a request. Admission reserves
// enough space for its terminal summary, even when other producers fill the
// queue. The consumer takes ownership of a snapshot under mu and does all I/O
// after releasing it. No slot contains a Gin context or a request body.
type writeSlot[T any] struct {
	value   T
	bytes   int
	reserve int
	queued  bool
	final   bool
}

type writeQueue[T any] struct {
	mu                         sync.Mutex
	name                       string
	limit, byteLimit, batch    int
	slots, bytes               int
	pending                    []*writeSlot[T]
	idle                       chan struct{}
	closed, gapPending         bool
	write                      func([]T)
	onDrop                     func(T)
	dropped, failed, coalesced atomic.Uint64
	lastErrorLog               time.Time // owned by the serial consumer
}

type writeStats struct {
	Pending   int    `json:"pending"`
	Reserved  int    `json:"reserved"`
	Capacity  int    `json:"capacity"`
	Bytes     int    `json:"bytes"`
	ByteLimit int    `json:"byte_limit"`
	Busy      bool   `json:"busy"`
	Dropped   uint64 `json:"dropped"`
	Failed    uint64 `json:"failed"`
	Coalesced uint64 `json:"coalesced"`
}

func (q *writeQueue[T]) stats() writeStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	return writeStats{
		Pending: len(q.pending), Reserved: q.slots, Capacity: q.limit,
		Bytes: q.bytes, ByteLimit: q.byteLimit, Busy: q.idle != nil,
		Dropped: q.dropped.Load(), Failed: q.failed.Load(), Coalesced: q.coalesced.Load(),
	}
}

func (q *writeQueue[T]) failedWrite(count int, reason string) {
	q.failed.Add(uint64(max(1, count)))
	if time.Since(q.lastErrorLog) >= time.Minute {
		q.lastErrorLog = time.Now()
		common.SysError(common.LogText("line manager %s writer: %s", q.name, reason))
	}
}

func (q *writeQueue[T]) startLocked() {
	if q.idle == nil {
		q.idle = make(chan struct{})
		go q.drain()
	}
}

// A nil slot represents a new item. A nonzero reserve keeps the slot alive
// between a running snapshot and its final result.
func (q *writeQueue[T]) put(slot *writeSlot[T], value T, size, reserve int, final bool) *writeSlot[T] {
	q.mu.Lock()
	defer q.mu.Unlock()
	old := 0
	if slot != nil {
		old, reserve = slot.bytes, slot.reserve
	}
	size = max(size, reserve)
	if q.closed || (slot == nil && q.slots >= q.limit) || q.bytes-old+size > q.byteLimit {
		q.dropped.Add(1)
		if q.onDrop != nil && !q.closed {
			q.onDrop(value)
			q.gapPending = true
			q.startLocked()
		}
		return nil
	}
	if slot == nil {
		q.slots++
		slot = &writeSlot[T]{reserve: reserve}
	}
	q.bytes += size - old
	slot.value, slot.bytes, slot.final = value, size, final
	if slot.queued {
		q.coalesced.Add(1)
		return slot
	}
	slot.queued = true
	q.pending = append(q.pending, slot)
	q.startLocked()
	return slot
}

// One serial consumer per queue, independent of the number of requests.
// On-demand workers also work for embedded gateways without the periodic
// maintenance worker. An idle queue retains no goroutine.
func (q *writeQueue[T]) drain() {
	// Coalesce the initial registration, pre-dispatch and fast responses.
	time.Sleep(2 * time.Millisecond)
	for {
		q.mu.Lock()
		n := min(len(q.pending), q.batch)
		if n == 0 && !q.gapPending {
			q.pending = nil
			close(q.idle)
			q.idle = nil
			q.mu.Unlock()
			return
		}
		q.gapPending = false
		values := make([]T, n)
		for i, slot := range q.pending[:n] {
			values[i] = slot.value
			var zero T
			slot.value, slot.queued = zero, false
			q.bytes -= slot.bytes
			if slot.final {
				q.slots--
			} else {
				slot.bytes = slot.reserve
				q.bytes += slot.reserve
			}
			q.pending[i] = nil
		}
		q.pending = q.pending[n:]
		q.mu.Unlock()
		q.writeSafely(values)
	}
}

func (q *writeQueue[T]) writeSafely(values []T) {
	defer func() {
		if recover() != nil {
			// Never retry a panicking payload or include provider data in logs.
			// Mark affected health windows as incomplete before later samples.
			if q.onDrop != nil && len(values) != 0 {
				q.mu.Lock()
				for _, value := range values {
					q.onDrop(value)
				}
				q.gapPending = true
				q.mu.Unlock()
			}
			q.failedWrite(len(values), "recovered from panic")
		}
	}()
	q.write(values)
}

func (q *writeQueue[T]) idleSignal(stop bool) <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	if stop {
		q.closed = true
	}
	return q.idle
}

// FlushObservations waits for admitted work. Call it after producers have
// finished, never from an HTTP handler.
func (m *Manager) FlushObservations(ctx context.Context) error {
	return m.flushObservations(ctx, false)
}

func (m *Manager) flushObservations(ctx context.Context, stop bool) error {
	if m.writers == nil {
		return nil
	}
	// Close admission on both queues before waiting for either writer.
	for _, idle := range []<-chan struct{}{m.writers.health.idleSignal(stop), m.writers.diagnostics.idleSignal(stop)} {
		if idle != nil {
			select {
			case <-idle:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return nil
}
