package linemanager

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExecutionHonorsRetryAfterAndDoesNotRetryCancelledWait(t *testing.T) {
	now := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	require.Equal(t, 3*time.Second, parseRetryAfter("3", now))
	require.Equal(t, 5*time.Second, parseRetryAfter(now.Add(5*time.Second).Format(http.TimeFormat), now))
	require.Zero(t, parseRetryAfter("not-a-date", now))
	for range 10 {
		require.GreaterOrEqual(t, retryDelay(DefaultExecution(), 2, 3*time.Second), 3*time.Second)
	}
	require.Equal(t, 2*time.Second, retryDelay(DefaultExecution(), 20, 0))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := &Request{context: ctx, retryDelay: time.Hour}
	require.ErrorIs(t, r.WaitRetry(nil), context.Canceled)
}

func TestChannelAdmissionRejectsOverflowAndReleasesExactlyOnce(t *testing.T) {
	x := &executionControl{}
	cfg := ExecutionConfig{MaxInflightPerChannel: 1}
	release, err := x.acquire(context.Background(), 7, cfg)
	require.NoError(t, err)
	_, err = x.acquire(context.Background(), 7, cfg)
	require.ErrorContains(t, err, "capacity")
	other, err := x.acquire(context.Background(), 8, cfg)
	require.NoError(t, err)
	other()
	release()
	release()
	next, err := x.acquire(context.Background(), 7, cfg)
	require.NoError(t, err)
	next()
	require.Empty(t, x.channels)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = x.acquire(ctx, 7, cfg)
	require.ErrorIs(t, err, context.Canceled)
}

func TestAttemptTimeoutDoesNotCancelParentRequest(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, stop := context.WithCancelCause(parent)
	released := 0
	a := &attemptExecution{cancel: stop, release: func() { released++ }}
	a.timeout("upstream first response timeout")
	require.ErrorContains(t, context.Cause(ctx), "first response")
	require.NoError(t, parent.Err())
	a.close()
	a.close()
	require.Equal(t, 1, released)
}
