package linemanager

import (
	"errors"
	"fmt"
	"local/newapi/routekit"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

var errQueueRedistributed = errors.New("administrator requested queue redistribution")

// redistribute wakes only text callers waiting in this generation. Other
// protocols continue to wait on the same slot, and future callers join the
// next generation. The admission mutex orders this operation against release.
func (x *executionControl) redistribute(channel int) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	s := x.channels[channel]
	if s == nil || s.redirectable == 0 {
		return 0
	}
	count := s.redirectable
	s.redirectGeneration++
	s.redirectable = 0
	x.notifyAdmission()
	return count
}

func redistributeQueueHTTP(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		fail(c, errors.New("invalid channel ID"))
		return
	}
	if Default.clustered() {
		c.JSON(http.StatusNotImplemented, gin.H{"success": false, "message": "Queue redistribution is available in single-instance mode only."})
		return
	}
	count := Default.execution.redistribute(id)
	logger.LogInfo(c, fmt.Sprintf("Queue redistribution: administrator %d signaled %d waiting requests on channel %d", c.GetInt("id"), count, id))
	ok(c, gin.H{"signaled": count})
}

// NextForRelay reserves a local text slot before the controller records a
// dispatch or sets up the final channel. StartAttempt revalidates access and
// registers the actual upstream attempt after the controller selects it.
func (r *Request) NextForRelay(c *gin.Context) (*model.Channel, error) {
	defer r.Manager.recordSelection(time.Now())
	for {
		if err := r.nextPermit(c); err != nil {
			return nil, err
		}
		if r.Target.MixGroup != "" {
			return r.admitMixed(c)
		}
		ch, err := r.channelForTarget(c)
		if err != nil {
			return nil, err
		}
		redirectable := !r.Manager.clustered() && r.Config.Execution.MaxInflightPerChannel > 0 && ProtocolForRequest(c).Kind == "text"
		if !redirectable {
			return ch, nil
		}
		_, release, err := r.Manager.reserveAdmission(r.context, r.admissionChoices(false), r.Config.Execution, !c.Writer.Written())
		if err == nil {
			r.releaseAdmission = release
			return ch, nil
		}
		if !errors.Is(err, errQueueRedistributed) || c.Writer.Written() {
			return nil, err
		}
		if err := r.context.Err(); err != nil {
			return nil, err
		}
		if err := r.Session.RedirectBeforeDispatch(r.Target); err != nil {
			return nil, err
		}
		service.RequestPolicy(c).AddEvent(service.PolicyEvent{ChannelID: ch.Id, Decision: service.PolicyDecision{Action: "reroute", Reason: "queued_channel_redistributed", Source: "line_manager"}})
	}
}

// Health and access may change during a capacity wait. Re-select within the
// pending permit and the original wait deadline, before any upstream dispatch.
func (r *Request) admitMixed(c *gin.Context) (*model.Channel, error) {
	cfg := r.Config.Execution.normalized()
	until := time.Now().Add(time.Duration(cfg.QueueTimeoutMS) * time.Millisecond)
	for {
		choices := r.admissionChoices(true)
		t, release, err := r.Manager.reserveAdmission(r.context, choices, cfg, false)
		if err != nil {
			return nil, err
		}
		chosen, err := r.Session.AdmitTarget(t)
		if err == nil {
			r.Target = chosen
			ch, err := r.channelForTarget(c)
			if err != nil {
				release()
				return nil, err
			}
			r.releaseAdmission = release
			return ch, nil
		}
		release()
		cfg.QueueTimeoutMS = int(time.Until(until).Milliseconds())
		if !errors.Is(err, routekit.ErrStaleAttempt) || cfg.QueueTimeoutMS < 1 {
			return nil, err
		}
	}
}
