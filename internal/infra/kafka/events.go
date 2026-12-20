package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/imrtlDrifter/template/internal/domain/models"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const tripCompleted = "trip.completed"

type TripEvents struct {
	writer    writer
	log       eventLogger
	published metric.Int64Counter
	topic     string
}

type tripCompletedEvent struct {
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	OccurredAt time.Time `json:"occurred_at"`
	EventType  string    `json:"event_type"`
	EventID    uuid.UUID `json:"event_id"`
	TripID     uuid.UUID `json:"trip_id"`
	UserID     uuid.UUID `json:"user_id"`
	DriverID   uuid.UUID `json:"driver_id"`
	Price      int64     `json:"price"`
}

func NewTripEvents(writer writer, log eventLogger, published metric.Int64Counter, topic string) *TripEvents {
	return &TripEvents{writer: writer, log: log, published: published, topic: topic}
}

func (p *TripEvents) Completed(ctx context.Context, trip *models.Trip) {
	result := "ok"
	if err := p.publishCompleted(ctx, trip); err != nil {
		result = "error"
		p.log.ErrorContext(ctx, err, "publish_trip_completed_failed")
	}
	p.published.Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", tripCompleted), attribute.String("result", result)))
}

func (p *TripEvents) publishCompleted(ctx context.Context, trip *models.Trip) error {
	if trip.FinishedAt == nil {
		return errors.New("completed trip has no finish time")
	}
	event := tripCompletedEvent{
		EventID: uuid.New(), EventType: tripCompleted, TripID: trip.ID,
		UserID: trip.UserID, DriverID: trip.DriverID, Price: trip.Price,
		StartedAt: trip.StartedAt.UTC(), FinishedAt: trip.FinishedAt.UTC(), OccurredAt: time.Now().UTC(),
	}
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return p.writer.Write(ctx, &kgo.Record{
		Topic: p.topic, Key: []byte(trip.ID.String()), Value: body,
		Headers: []kgo.RecordHeader{
			{Key: "event_type", Value: []byte(tripCompleted)},
			{Key: "event_id", Value: []byte(event.EventID.String())},
			{Key: "content-type", Value: []byte("application/json")},
		},
	})
}
