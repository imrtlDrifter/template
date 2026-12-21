package cache

import (
	"container/list"
	"context"
	"fmt"
	"hash/maphash"
	"sync"
	"time"

	"github.com/imrtlDrifter/template/internal/config"
	"github.com/imrtlDrifter/template/internal/domain/models"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type Cache struct {
	requests  metric.Int64Counter
	size      metric.Int64UpDownCounter
	evictions metric.Int64Counter
	load      func(context.Context, uuid.UUID) (*models.Trip, error)
	shards    []shard
	ttl       time.Duration
	seed      maphash.Seed
}

type shard struct {
	entries map[uuid.UUID]*list.Element
	loads   map[uuid.UUID]*load
	lru     list.List
	mu      sync.Mutex
	limit   int
}

type entry struct {
	expires time.Time
	trip    *models.Trip
	id      uuid.UUID
}

type load struct {
	err      error
	done     chan struct{}
	trip     *models.Trip
	canceled bool
}

func New(cfg config.Cache, get func(context.Context, uuid.UUID) (*models.Trip, error), meter metric.Meter) (*Cache, error) {
	requests, err := meter.Int64Counter("tripgo.cache.requests")
	if err != nil {
		return nil, fmt.Errorf("create cache requests counter: %w", err)
	}
	size, err := meter.Int64UpDownCounter("tripgo.cache.size")
	if err != nil {
		return nil, fmt.Errorf("create cache size counter: %w", err)
	}
	evictions, err := meter.Int64Counter("tripgo.cache.evictions")
	if err != nil {
		return nil, fmt.Errorf("create cache evictions counter: %w", err)
	}
	c := &Cache{ttl: cfg.TTL, load: get, seed: maphash.MakeSeed(), shards: make([]shard, cfg.Shards), requests: requests, size: size, evictions: evictions}
	for i := range c.shards {
		s := &c.shards[i]
		s.entries = make(map[uuid.UUID]*list.Element)
		s.loads = make(map[uuid.UUID]*load)
		s.limit = cfg.MaxEntries / cfg.Shards
		if i < cfg.MaxEntries%cfg.Shards {
			s.limit++
		}
	}
	return c, nil
}

func (c *Cache) GetByID(ctx context.Context, id uuid.UUID) (*models.Trip, error) {
	s := c.shard(id)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if e := s.entries[id]; e != nil {
			item := e.Value.(entry)
			if time.Now().Before(item.expires) {
				s.lru.MoveToFront(e)
				s.mu.Unlock()
				c.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "hit")))
				return cloneTrip(item.trip), nil
			}
			c.remove(ctx, s, e, "expired")
		}
		current := s.loads[id]
		if current == nil {
			current = &load{done: make(chan struct{})}
			s.loads[id] = current
			s.mu.Unlock()

			c.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "miss")))
			return c.loadTrip(ctx, s, id, current)
		}
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			c.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "miss")))
			return nil, ctx.Err()
		case <-current.done:
			if !current.canceled {
				c.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "miss")))
				return cloneTrip(current.trip), current.err
			}
		}
	}
}

func (c *Cache) loadTrip(ctx context.Context, s *shard, id uuid.UUID, current *load) (*models.Trip, error) {
	trip, err := c.load(ctx, id)
	s.mu.Lock()
	defer s.mu.Unlock()
	current.trip, current.err = cloneTrip(trip), err
	current.canceled = err != nil && ctx.Err() != nil
	if s.loads[id] == current {
		delete(s.loads, id)
		if err == nil && trip != nil {
			if len(s.entries) == s.limit {
				c.remove(ctx, s, s.lru.Back(), "capacity")
			}
			s.entries[id] = s.lru.PushFront(entry{trip: current.trip, id: id, expires: time.Now().Add(c.ttl)})
			c.size.Add(ctx, 1)
		}
	}
	close(current.done)
	return trip, err
}

func (c *Cache) Invalidate(ctx context.Context, id uuid.UUID) {
	s := c.shard(id)
	s.mu.Lock()
	defer s.mu.Unlock()

	// A query that started before the write may still return to its caller.
	delete(s.loads, id)
	if e := s.entries[id]; e != nil {
		c.remove(ctx, s, e, "invalidated")
	}
}

func (c *Cache) Run(ctx context.Context) {
	ticker := time.NewTicker(c.ttl)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.expire(ctx)
		}
	}
}

func (c *Cache) expire(ctx context.Context) {
	now := time.Now()
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		for _, e := range s.entries {
			if !now.Before(e.Value.(entry).expires) {
				c.remove(ctx, s, e, "expired")
			}
		}
		s.mu.Unlock()
	}
}

func (c *Cache) shard(id uuid.UUID) *shard {
	return &c.shards[maphash.Comparable(c.seed, id)%uint64(len(c.shards))]
}

func (c *Cache) remove(ctx context.Context, s *shard, e *list.Element, reason string) {
	item := s.lru.Remove(e).(entry)
	delete(s.entries, item.id)
	c.size.Add(ctx, -1)
	c.evictions.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

func cloneTrip(trip *models.Trip) *models.Trip {
	if trip == nil {
		return nil
	}
	copy := *trip
	if trip.FinishedAt != nil {
		finishedAt := *trip.FinishedAt
		copy.FinishedAt = &finishedAt
	}
	if trip.LastPositionAt != nil {
		lastPositionAt := *trip.LastPositionAt
		copy.LastPositionAt = &lastPositionAt
	}
	return &copy
}
