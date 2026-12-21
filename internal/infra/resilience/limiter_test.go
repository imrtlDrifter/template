package resilience

import (
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestLimiterRefill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limiter := NewLimiter(10, 3)
		for range 3 {
			if !limiter.Allow() {
				t.Fatal("initial burst was not available")
			}
		}
		if limiter.Allow() {
			t.Fatal("burst limit exceeded")
		}
		allowed := 0
		for range 10 {
			time.Sleep(100 * time.Millisecond)
			if limiter.Allow() {
				allowed++
			}
			if limiter.Allow() {
				t.Fatal("admitted a second request before refilling")
			}
		}
		if allowed != 10 {
			t.Fatalf("allowed %d requests in one second, want 10", allowed)
		}
		time.Sleep(time.Second)
		for range 3 {
			if !limiter.Allow() {
				t.Fatal("bucket did not refill")
			}
		}
		if limiter.Allow() {
			t.Fatal("refill exceeded burst")
		}
	})
}

func TestLimiterConcurrentBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const burst = 10
		limiter := NewLimiter(10, burst)
		var calls sync.WaitGroup
		var allowed atomic.Int32
		for range 100 {
			calls.Go(func() {
				if limiter.Allow() {
					allowed.Add(1)
				}
			})
		}
		calls.Wait()
		if got := allowed.Load(); got != burst {
			t.Fatalf("allowed %d concurrent calls, want %d", got, burst)
		}
	})
}
