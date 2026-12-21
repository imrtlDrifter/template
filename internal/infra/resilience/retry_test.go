package resilience

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/imrtlDrifter/template/internal/config"
)

func TestBackoff(t *testing.T) {
	r := NewRetry(config.Retry{Initial: 100 * time.Millisecond, Max: 400 * time.Millisecond, Multiplier: 2, Jitter: .2})
	for attempt, want := range []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 400 * time.Millisecond} {
		if got := r.delay(attempt, .5); got != want {
			t.Errorf("delay at attempt %d = %s, want %s", attempt, got, want)
		}
	}
	for _, test := range []struct {
		got  time.Duration
		want time.Duration
	}{
		{got: r.delay(0, 0), want: 80 * time.Millisecond},
		{got: r.delay(0, 1), want: 120 * time.Millisecond},
		{got: r.delay(3, 0), want: 320 * time.Millisecond},
		{got: r.delay(3, 1), want: 400 * time.Millisecond},
	} {
		if test.got != test.want {
			t.Errorf("delay with jitter = %s, want %s", test.got, test.want)
		}
	}
}

func TestRetryAttempts(t *testing.T) {
	remoteErr := errors.New("remote failure")
	r := NewRetry(config.Retry{MaxAttempts: 3, Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2})
	for _, test := range []struct {
		name      string
		want      []time.Duration
		after     time.Duration
		budget    time.Duration
		retryable bool
	}{
		{name: "backoff", retryable: true, after: -1, budget: time.Second, want: []time.Duration{0, 100 * time.Millisecond, 300 * time.Millisecond}},
		{name: "permanent error", after: -1, budget: time.Second, want: []time.Duration{0}},
		{name: "server delay", retryable: true, after: 250 * time.Millisecond, budget: time.Second, want: []time.Duration{0, 250 * time.Millisecond, 500 * time.Millisecond}},
		{name: "zero server delay", retryable: true, budget: time.Second, want: []time.Duration{0, 0, 0}},
		{name: "delay exceeds remaining budget", retryable: true, after: -1, budget: 250 * time.Millisecond, want: []time.Duration{0, 100 * time.Millisecond}},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), test.budget)
				defer cancel()
				start := time.Now()
				var attempts []time.Duration
				err := r.Do(ctx, func() (time.Duration, bool, error) {
					attempts = append(attempts, time.Since(start))
					return test.after, test.retryable, remoteErr
				})
				if !errors.Is(err, remoteErr) || !slices.Equal(attempts, test.want) {
					t.Fatalf("attempts = %v, error = %v; want %v, %v", attempts, err, test.want, remoteErr)
				}
			})
		})
	}
}

func TestRetryCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r := NewRetry(config.Retry{MaxAttempts: 3, Initial: time.Second, Max: time.Second, Multiplier: 2})

		start := time.Now()
		done := make(chan error, 1)
		go func() {
			done <- r.Do(ctx, func() (time.Duration, bool, error) {
				return -1, true, errors.New("retryable failure")
			})
		}()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || time.Since(start) != 0 {
			t.Fatalf("retry returned %v after %v", err, time.Since(start))
		}
	})
}
