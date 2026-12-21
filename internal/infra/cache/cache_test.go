package cache

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/imrtlDrifter/template/internal/config"
	"github.com/imrtlDrifter/template/internal/domain/models"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/goleak"
)

func TestCacheHitAndInvalidation(t *testing.T) {
	ctx := t.Context()
	id := uuid.New()
	status := models.TripStatusActive
	now := time.Now()
	calls := 0
	c := newCache(t, func(_ context.Context, id uuid.UUID) (*models.Trip, error) {
		calls++
		return &models.Trip{ID: id, Status: status, LastPositionAt: &now}, nil
	})

	first := getTrip(t, c, id)
	first.Status = models.TripStatusCompleted
	first.LastPositionAt = nil
	if hit := getTrip(t, c, id); hit.Status != models.TripStatusActive || hit.LastPositionAt == nil || calls != 1 {
		t.Fatalf("hit = %v, repository calls = %d", hit, calls)
	}

	status = models.TripStatusCompleted
	c.Invalidate(ctx, id)
	if fresh := getTrip(t, c, id); fresh.Status != models.TripStatusCompleted || calls != 2 {
		t.Fatalf("after invalidation = %v, repository calls = %d", fresh, calls)
	}
}

func TestCacheLRU(t *testing.T) {
	calls := make(map[uuid.UUID]int)
	c := newCache(t, func(_ context.Context, id uuid.UUID) (*models.Trip, error) {
		calls[id]++
		return &models.Trip{ID: id}, nil
	})

	first, second, third := uuid.New(), uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{first, second, first, third, first, second} {
		getTrip(t, c, id)
	}
	if calls[first] != 1 || calls[second] != 2 || calls[third] != 1 {
		t.Fatalf("unexpected repository calls: %v", calls)
	}
}

func TestCacheTTL(t *testing.T) {
	defer goleak.VerifyNone(t)
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		c := newCache(t, func(_ context.Context, id uuid.UUID) (*models.Trip, error) {
			calls++
			return &models.Trip{ID: id}, nil
		})
		id, swept := uuid.New(), uuid.New()
		getTrip(t, c, id)
		getTrip(t, c, swept)
		time.Sleep(time.Minute)
		getTrip(t, c, id)
		if calls != 3 {
			t.Fatalf("expired entry was returned, calls = %d", calls)
		}

		go c.Run(t.Context())
		synctest.Wait()
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(c.shards[0].entries) != 0 {
			t.Fatal("background sweep did not remove expired entries")
		}
	})
}

func TestCacheSingleFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := uuid.New()
		release := make(chan struct{})
		var calls atomic.Int32
		c := newCache(t, func(_ context.Context, id uuid.UUID) (*models.Trip, error) {
			calls.Add(1)
			<-release
			return &models.Trip{ID: id}, nil
		})

		var requests sync.WaitGroup
		for range 100 {
			requests.Go(func() {
				got, err := c.GetByID(t.Context(), id)
				if err != nil || got == nil || got.ID != id {
					t.Errorf("GetByID() = %v, %v", got, err)
				}
			})
		}
		synctest.Wait()
		if got := calls.Load(); got != 1 {
			t.Errorf("concurrent repository calls = %d, want 1", got)
		}
		close(release)
		requests.Wait()
		if got := calls.Load(); got != 1 {
			t.Errorf("total repository calls = %d, want 1", got)
		}
	})
}

func TestCacheInvalidationDuringLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := uuid.New()
		release := make(chan struct{})
		var calls atomic.Int32
		c := newCache(t, func(_ context.Context, id uuid.UUID) (*models.Trip, error) {
			if calls.Add(1) == 1 {
				<-release
				return &models.Trip{ID: id, Status: models.TripStatusActive}, nil
			}
			return &models.Trip{ID: id, Status: models.TripStatusCompleted}, nil
		})

		done := make(chan struct{})
		go func() {
			defer close(done)
			if _, err := c.GetByID(t.Context(), id); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		c.Invalidate(t.Context(), id)
		defer func() {
			close(release)
			<-done
			if got := getTrip(t, c, id); got.Status != models.TripStatusCompleted || calls.Load() != 2 {
				t.Errorf("stale load repopulated cache: %v, calls = %d", got, calls.Load())
			}
		}()
		if got := getTrip(t, c, id); got.Status != models.TripStatusCompleted {
			t.Errorf("read after invalidation = %v", got)
		}
	})
}

func newCache(t *testing.T, get func(context.Context, uuid.UUID) (*models.Trip, error)) *Cache {
	t.Helper()
	c, err := New(config.Cache{TTL: time.Minute, Shards: 1, MaxEntries: 2}, get, noop.Meter{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func getTrip(t *testing.T, c *Cache, id uuid.UUID) *models.Trip {
	t.Helper()
	trip, err := c.GetByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return trip
}
