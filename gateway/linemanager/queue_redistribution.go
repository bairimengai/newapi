package linemanager

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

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
	close(s.changed)
	s.changed = make(chan struct{})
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
	canRedistribute := !r.Manager.clustered() && r.Config.Execution.MaxInflightPerChannel > 0 && ProtocolForRequest(c).Kind == "text"
	for {
		ch, err := r.Next(c)
		if err != nil || !canRedistribute {
			return ch, err
		}
		release, err := r.Manager.execution.acquire(r.context, ch.Id, r.Config.Execution, !c.Writer.Written())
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
