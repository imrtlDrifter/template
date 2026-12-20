package positions

import (
	"context"
	"errors"
	"sync"

	"github.com/imrtlDrifter/template/internal/domain/models"

	"github.com/google/uuid"
)

const subscriberBuffer = 32

var (
	ErrSlowSubscriber = errors.New("position subscriber is too slow")
	ErrFeedClosed     = errors.New("position feed is closed")
)

type Feed struct {
	trips  map[uuid.UUID]*tripFeed
	mu     sync.Mutex
	closed bool
}

type tripFeed struct {
	writeGate   chan struct{}
	subscribers map[*Subscription]struct{}
	writers     int
}

type Subscription struct {
	positions chan models.TripPosition
	done      chan struct{}
	err       error
}

func NewFeed() *Feed {
	return &Feed{trips: make(map[uuid.UUID]*tripFeed)}
}

func (f *Feed) Subscribe(id uuid.UUID) (*Subscription, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, nil, ErrFeedClosed
	}
	trip := f.trip(id)
	sub := &Subscription{positions: make(chan models.TripPosition, subscriberBuffer), done: make(chan struct{})}
	trip.subscribers[sub] = struct{}{}
	return sub, func() { f.unsubscribe(id, trip, sub) }, nil
}

func (s *Subscription) Positions() <-chan models.TripPosition { return s.positions }
func (s *Subscription) Done() <-chan struct{}                 { return s.done }

func (s *Subscription) Err() error {
	select {
	case <-s.done:
		return s.err
	default:
		return nil
	}
}

func (f *Feed) unsubscribe(id uuid.UUID, trip *tripFeed, sub *Subscription) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := trip.subscribers[sub]; ok {
		delete(trip.subscribers, sub)
		close(sub.done)
		f.cleanup(id, trip)
	}
}

func (f *Feed) Publish(position models.TripPosition) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if trip := f.trips[position.TripID]; trip != nil {
		for sub := range trip.subscribers {
			select {
			case sub.positions <- position:
			default:
				sub.err = ErrSlowSubscriber
				close(sub.done)
				delete(trip.subscribers, sub)
			}
		}
		f.cleanup(position.TripID, trip)
	}
}

func (f *Feed) Complete(id uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if trip := f.trips[id]; trip != nil {
		for sub := range trip.subscribers {
			close(sub.done)
			delete(trip.subscribers, sub)
		}
		f.cleanup(id, trip)
	}
}

func (f *Feed) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	for id, trip := range f.trips {
		for sub := range trip.subscribers {
			close(sub.done)
			delete(trip.subscribers, sub)
		}
		f.cleanup(id, trip)
	}
}

func (f *Feed) lockWrite(ctx context.Context, id uuid.UUID) (func(), error) {
	f.mu.Lock()
	trip := f.trip(id)
	trip.writers++
	f.mu.Unlock()

	select {
	case trip.writeGate <- struct{}{}:
		return func() {
			<-trip.writeGate
			f.releaseWriter(id, trip)
		}, nil
	case <-ctx.Done():
		f.releaseWriter(id, trip)
		return nil, ctx.Err()
	}
}

func (f *Feed) releaseWriter(id uuid.UUID, trip *tripFeed) {
	f.mu.Lock()
	defer f.mu.Unlock()
	trip.writers--
	f.cleanup(id, trip)
}

func (f *Feed) trip(id uuid.UUID) *tripFeed {
	trip := f.trips[id]
	if trip == nil {
		trip = &tripFeed{writeGate: make(chan struct{}, 1), subscribers: make(map[*Subscription]struct{})}
		f.trips[id] = trip
	}
	return trip
}

func (f *Feed) cleanup(id uuid.UUID, trip *tripFeed) {
	if trip.writers == 0 && len(trip.subscribers) == 0 {
		delete(f.trips, id)
	}
}
