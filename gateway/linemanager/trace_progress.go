package linemanager

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// StartAttempt registers intent immediately before the one upstream dispatch.
// A crash can prove dispatch was admitted, never whether the provider executed it.
func (r *Request) StartAttempt(c *gin.Context) error {
	if err := r.beginExecution(c); err != nil {
		return err
	}
	entry := Attempt{Phase: "running", Number: r.Target.Attempt, ChannelID: r.Target.ChannelID, Model: r.Target.Model, LineID: r.Target.LineID, Alias: r.Alias, StartedMS: time.Since(r.Started).Milliseconds(), Quality: "unknown", UsageSource: "unknown"}
	if ch := r.Channels[entry.ChannelID]; ch != nil {
		entry.ChannelName = ch.Name
	}
	trace := r.progressTrace(c)
	trace.Attempts = append(trace.Attempts, entry)
	trace.AttemptsCount = len(trace.Attempts)
	r.pendingAttempt = &entry
	if err := r.Manager.SaveTrace(trace); err != nil {
		r.pendingAttempt.Phase = "not_dispatched"
		r.pendingAttempt.Error = "attempt registration failed; upstream dispatch was not started"
		r.execution.close()
		r.execution = nil
		c.Request = c.Request.WithContext(r.context)
		return err
	}
	if err := c.Request.Context().Err(); err != nil {
		r.pendingAttempt.Phase = "not_dispatched"
		r.pendingAttempt.Error = "request ended before upstream dispatch"
		return err
	}
	// Database registration and admission time are local overhead, not evidence
	// that the upstream failed its first-response/attempt deadline.
	r.armExecution()
	return nil
}

func (r *Request) progressTrace(c *gin.Context) Trace {
	trace := r.traceBase(c)
	trace.Status = "running"
	trace.UsageSource = "unknown"
	trace.Quality = "unknown"
	trace.Attempts = append([]Attempt(nil), r.Attempts...)
	trace.AttemptsCount = len(trace.Attempts)
	trace.CompleteMS = time.Since(r.Started).Milliseconds()
	for _, attempt := range trace.Attempts {
		if !attempt.Success && attempt.Quality == "failure" {
			trace.FailuresCount++
		}
	}
	if trace.ID == "" {
		trace.ID = common.NewRequestId()
	}
	return trace
}
