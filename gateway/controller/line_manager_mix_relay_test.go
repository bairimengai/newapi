package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/linemanager"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"local/newapi/routekit"
)

// Exercise admission and failover through authenticated, billed HTTP requests.
// The backup is a separate endpoint so even an unrecorded dispatch is visible.
func verifyMixedGroupRelay(t *testing.T, manager *linemanager.Manager, cfg linemanager.Config, channel model.Channel, handler http.Handler, request func(string) *http.Request) {
	var hold, fail atomic.Bool
	var calls [3]atomic.Int32
	entered := make(chan int, 4)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	pool := routekit.Pool{Alias: "lm-alias", Mode: routekit.Sequential}
	for i := range calls {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls[i].Add(1)
			if hold.Load() {
				entered <- i
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			if i == 0 && fail.Load() {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":{"message":"temporary upstream failure","type":"upstream_error"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"id":"mixed","object":"chat.completion","model":"lm-real","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
		}))
		t.Cleanup(up.Close)
		ch := channel
		ch.Id, ch.Name, ch.BaseURL = 7301+i, fmt.Sprintf("mixed-%d", i), &up.URL
		require.NoError(t, model.DB.Create(&ch).Error)
		pool.Channels = append(pool.Channels, routekit.Channel{ID: ch.Id, Enabled: true, Weight: 1, ModelMode: routekit.Rotate, Models: []routekit.Model{{Name: "lm-real", Enabled: true, MaxInflight: 1}}})
	}
	t.Cleanup(release)
	a := routekit.CandidateRef{ChannelID: 7301, Model: "lm-real"}
	b := routekit.CandidateRef{ChannelID: 7302, Model: "lm-real"}
	c := routekit.CandidateRef{ChannelID: 7303, Model: "lm-real"}
	pool.MixGroups = []routekit.MixGroup{{ID: "pair", Weight: 1, Members: []routekit.MixMember{{CandidateRef: a, Weight: 7, Backup: &c}, {CandidateRef: b, Weight: 3}}}}
	cfg.Routing.Lines = slices.Clone(cfg.Routing.Lines)
	cfg.Routing.Lines[0].Pools = []routekit.Pool{pool}
	cfg.Execution = linemanager.ExecutionConfig{DisableBackoff: true, MaxInflightPerChannel: 4, MaxQueuedPerChannel: 4, QueueTimeoutMS: 250}
	_, err := manager.Publish(manager.Snapshot().Revision, cfg, 1, "mixed relay fixture")
	require.NoError(t, err)
	send := func(id string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, request("mixed-"+id))
		return w
	}
	for i := range 10 {
		w := send(fmt.Sprint(i))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	require.EqualValues(t, 7, calls[0].Load())
	require.EqualValues(t, 3, calls[1].Load())
	require.Zero(t, calls[2].Load())

	hold.Store(true)
	done := make(chan *httptest.ResponseRecorder, 2)
	var occupied []int
	for i := range 2 {
		go func() { done <- send(fmt.Sprintf("hold-%d", i)) }()
		select {
		case member := <-entered:
			occupied = append(occupied, member)
		case <-time.After(5 * time.Second):
			t.Fatal("healthy group member never received the request")
		}
	}
	require.ElementsMatch(t, []int{0, 1}, occupied)
	waiter := send("queue-timeout")
	require.Equal(t, http.StatusServiceUnavailable, waiter.Code, waiter.Body.String())
	require.Zero(t, calls[2].Load(), "saturation must never dispatch to the idle backup")
	hold.Store(false)
	release()
	for range 2 {
		select {
		case w := <-done:
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		case <-time.After(5 * time.Second):
			t.Fatal("held request did not complete")
		}
	}
	fail.Store(true)
	for i := 0; i < 5 && calls[2].Load() == 0; i++ {
		w := send(fmt.Sprintf("fault-%d", i))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	require.EqualValues(t, 1, calls[2].Load(), "retryable failure must dispatch once to the designated backup")
}
