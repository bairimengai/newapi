package conversationlog

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestUpstreamConversationExpires(t *testing.T) {
	r := miniredis.RunT(t)
	previous, ttl := common.RDB, retention
	common.RDB = redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { common.RDB.Close(); common.RDB, retention = previous, ttl })
	body := `{"messages":[{"role":"user","content":"` + strings.Repeat("x", 512<<10) + `"}]}`
	reply := "data: " + strings.Repeat("a", maxBody) + "\n\ndata: [DONE]\n\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		received, e := io.ReadAll(req.Body)
		if e != nil || string(received) != body {
			http.Error(w, "unexpected input", 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, reply)
	}))
	defer server.Close()
	send := func(id string, duration time.Duration) {
		t.Helper()
		retention = duration
		req, e := http.NewRequest(http.MethodPost, server.URL, strings.NewReader(body))
		require.NoError(t, e)
		resp, e := Do(server.Client(), req, id, 3, "upstream-model")
		require.NoError(t, e)
		received, e := io.ReadAll(resp.Body)
		require.NoError(t, e)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, reply, string(received))
		if duration == 0 {
			require.Empty(t, r.Keys())
		}
	}
	send("req-1", 0)
	send("req-1", time.Minute)
	send("req-1", time.Minute)
	send("cleared", time.Minute)
	require.NoError(t, Clear(t.Context(), "cleared"))
	send("cleared", time.Minute)
	cleared, err := Lookup(t.Context(), "cleared")
	require.NoError(t, err)
	require.Empty(t, cleared)
	rows, e := Lookup(context.Background(), "req-1")
	require.NoError(t, e)
	require.Len(t, rows, 2)
	require.Equal(t, Body{Text: body}, rows[0].Request)
	require.Equal(t, 200, rows[0].Status)
	require.Equal(t, Body{Text: reply[:maxBody], Partial: true}, rows[0].Response)
	r.FastForward(time.Minute)
	rows, e = Lookup(context.Background(), "req-1")
	require.NoError(t, e)
	require.Empty(t, rows)
}
