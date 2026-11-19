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
	release, err := x.acquire(context.Background(), 7, cfg, false)
	require.NoError(t, err)
	_, err = x.acquire(context.Background(), 7, cfg, false)
	require.ErrorContains(t, err, "capacity")
	other, err := x.acquire(context.Background(), 8, cfg, false)
	require.NoError(t, err)
	other()
	release()
	release()
	next, err := x.acquire(context.Background(), 7, cfg, false)
	require.NoError(t, err)
	next()
	require.Empty(t, x.channels)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = x.acquire(ctx, 7, cfg, false)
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

func TestRedistributeOnlySignalsCurrentEligibleWaiters(t *testing.T) {
	x := &executionControl{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := ExecutionConfig{MaxInflightPerChannel: 1, MaxQueuedPerChannel: 3, QueueTimeoutMS: 10000}
	active, err := x.acquire(ctx, 7, cfg, true)
	require.NoError(t, err)
	defer active()
	wait := func(redirectable bool) <-chan error {
		done := make(chan error, 1)
		go func() {
			release, err := x.acquire(ctx, 7, cfg, redirectable)
			if err == nil {
				release()
			}
			done <- err
		}()
		return done
	}
	text, other := wait(true), wait(false)
	waitForQueue := func(count int) {
		t.Helper()
		require.Eventually(t, func() bool {
			x.mu.Lock()
			defer x.mu.Unlock()
			return x.channels[7] != nil && x.channels[7].queued == count
		}, 3*time.Second, time.Millisecond)
	}
	waitForQueue(2)
	require.Zero(t, x.redistribute(8))
	require.Equal(t, 1, x.redistribute(7))
	require.Zero(t, x.redistribute(7))
	require.ErrorIs(t, <-text, errQueueRedistributed)
	newcomer := wait(true)
	waitForQueue(2)
	active()
	require.NoError(t, <-other)
	require.NoError(t, <-newcomer)
}
