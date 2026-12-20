package linemanager

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type requestDiagnostic struct {
	registered  int64
	concurrency int64
	slot        *writeSlot[diagnosticWrite]
}

type diagnosticWrite struct {
	trace    Trace
	eventID  string
	incident *Incident
}

// When both SQL and the spool fail, keep only the identity and actual end
// time. A failed INSERT needs no cleanup. A previous running snapshot does.
type traceClosure struct {
	id                 string
	registered, closed int64
}

const lostDiagnostic = "final diagnostic unavailable after storage failure"

func (w *requestWriters) unclosedCount() int {
	w.lostMu.Lock()
	defer w.lostMu.Unlock()
	return len(w.unclosed)
}

// Only maintenance and shutdown call this. No queue lock is held across SQL.
func (m *Manager) closeLostTraces(ctx context.Context) error {
	w := m.writers
	if w == nil {
		return nil
	}
	w.lostMu.Lock()
	var batch []traceClosure
	for item := range w.unclosed {
		batch = append(batch, item)
		if len(batch) == 32 {
			break
		}
	}
	w.lostMu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	err := coordinationTransaction(ctx, m.db, func(tx *gorm.DB) error {
		for _, item := range batch {
			result := tx.Model(&Trace{}).Where("id = ? AND registered_ns = ? AND status = ?", item.id, item.registered, "running").
				Updates(map[string]any{"status": "unknown", "closed_ns": item.closed, "quality": "unknown", "error": lostDiagnostic})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 0 {
				if err := tx.Model(&AttemptRecord{}).Where("trace_id = ? AND phase = ?", item.id, "running").
					Updates(map[string]any{"phase": "unknown", "quality": "unknown", "error": lostDiagnostic}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil {
		w.lostMu.Lock()
		for _, item := range batch {
			delete(w.unclosed, item)
		}
		w.lostMu.Unlock()
	}
	return err
}

func (r *Request) registerDiagnostic(c *gin.Context) error {
	m := r.Manager
	trace := r.traceBase(c)
	if m.writers != nil {
		trace.RegisteredNS = time.Now().UnixNano()
		n := m.writers.active.Add(1)
		trace.StartConcurrency = &n
		trace.Status, trace.Quality, trace.UsageSource = "running", "unknown", "unknown"
		reserve := traceBytes(trace) + 2048
		r.local = &requestDiagnostic{
			registered: trace.RegisteredNS, concurrency: n,
			slot: m.writers.diagnostics.put(nil, diagnosticWrite{trace: trace}, reserve, reserve, false),
		}
		return nil
	}
	// The shared store and its leases remain mandatory in cluster mode.
	sqlDB, err := m.db.DB()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.context, 2*time.Second)
	err = sqlDB.PingContext(ctx)
	cancel()
	if err != nil {
		return errors.New("line state database unavailable")
	}
	if err = m.ReserveTraceSpool(trace.ID); err != nil {
		return err
	}
	if err = m.StartTraceContext(r.context, trace); err != nil {
		m.ReleaseTraceSpool(trace.ID)
		return errors.New("line request registration unavailable")
	}
	return nil
}

func (r *Request) saveProgress(trace Trace) error {
	if r.local == nil {
		return r.Manager.SaveTrace(trace)
	}
	r.saveLocalTrace(trace, false)
	return nil
}

func (r *Request) saveLocalTrace(trace Trace, final bool) {
	w := r.Manager.writers
	if final {
		w.active.Add(-1)
	}
	if r.local.slot == nil {
		return // The whole trace was declined at registration.
	}
	trace.RegisteredNS = r.local.registered
	trace.StartConcurrency = new(r.local.concurrency)
	trace = sanitizeSpoolTrace(trace)
	// A diagnostic never takes ownership of a live observer or its evidence.
	for i := range trace.Attempts {
		a := &trace.Attempts[i]
		a.Evidence = nil
		a.Error = strings.Clone(a.Error)
		a.ReturnedModel = strings.Clone(a.ReturnedModel)
		a.UpstreamRequestID = strings.Clone(a.UpstreamRequestID)
		if a.FirstPacketMS != nil {
			a.FirstPacketMS = new(*a.FirstPacketMS)
		}
		if a.FirstTextMS != nil {
			a.FirstTextMS = new(*a.FirstTextMS)
		}
	}
	if w.diagnostics.put(r.local.slot, diagnosticWrite{trace: trace}, traceBytes(trace), 0, final) != nil || !final {
		return
	}
	// Capacity pressure can discard detail, but must not strand a running row.
	trace.Attempts = nil
	trace.DetailsExpired = true
	trace.Error = "diagnostic detail exceeded the queue budget"
	w.diagnostics.put(r.local.slot, diagnosticWrite{trace: trace}, traceBytes(trace), 0, true)
}

// Charge variable strings in addition to a conservative allowance for the
// structs, pointers and slot. This is an admission budget, not heap telemetry.
func traceBytes(t Trace) int {
	size := 1024 + len(t.ID) + len(t.Alias) + len(t.LineID) + len(t.GroupName) + len(t.ActualLineID) + len(t.Error)
	for _, a := range t.Attempts {
		size += 640 + len(a.Alias) + len(a.ChannelName) + len(a.Model) + len(a.ReturnedModel) + len(a.LineID) + len(a.Error) + len(a.ErrorCode) + len(a.QualityReason) + len(a.UpstreamRequestID) + len(a.TaskID) + len(a.UpstreamTaskID)
	}
	return size
}

func (m *Manager) writeDiagnostics(jobs []diagnosticWrite) {
	for _, job := range jobs {
		var err error
		switch {
		case job.incident != nil:
			err = m.persistIncident(job.eventID, *job.incident)
		case job.trace.Status == "running":
			err = m.SaveTrace(job.trace)
		default:
			err = m.PersistFinalTrace(job.trace)
			if err != nil && job.trace.RegisteredNS != 0 {
				w := m.writers
				w.lostMu.Lock()
				if len(w.unclosed) < w.diagnostics.limit {
					w.unclosed[traceClosure{strings.Clone(job.trace.ID), job.trace.RegisteredNS, job.trace.ClosedNS}] = struct{}{}
				}
				w.lostMu.Unlock()
			}
		}
		if err != nil {
			m.writers.diagnostics.failedWrite(1, "could not persist diagnostic evidence")
		}
	}
}

func (m *Manager) submitIncident(eventID string, incident Incident) error {
	if m.writers == nil {
		return m.persistIncident(eventID, incident)
	}
	size := 1024 + len(incident.Detail) + len(incident.Recipients) + len(incident.RequestID) + len(incident.Key)
	m.writers.diagnostics.put(nil, diagnosticWrite{eventID: eventID, incident: &incident}, size, 0, true)
	return nil
}
