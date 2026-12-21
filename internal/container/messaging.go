package container

import (
	"context"
	"fmt"

	"github.com/imrtlDrifter/template/internal/config"
	"github.com/imrtlDrifter/template/internal/domain/models"
	"github.com/imrtlDrifter/template/internal/gateway/push"
	"github.com/imrtlDrifter/template/internal/infra/cache"
	"github.com/imrtlDrifter/template/internal/infra/kafka"
	"github.com/imrtlDrifter/template/internal/infra/telemetry"
	positionsservice "github.com/imrtlDrifter/template/internal/service/trip/positions"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
)

type tripEvents struct {
	metrics   *telemetry.Metrics
	positions *telemetry.PositionMetrics
	cache     *cache.Cache
	producer  *kafka.TripEvents
	feed      *positionsservice.Feed
}

func (e tripEvents) Created(ctx context.Context, trip *models.Trip) {
	e.cache.Invalidate(ctx, trip.ID)
	e.metrics.Created(ctx, trip)
}

func (e tripEvents) PositionSaved(ctx context.Context, id uuid.UUID) {
	e.cache.Invalidate(ctx, id)
	e.positions.PositionSaved(ctx)
}

func (e tripEvents) Completed(ctx context.Context, trip *models.Trip) {
	e.cache.Invalidate(ctx, trip.ID)
	e.feed.Complete(trip.ID)
	e.metrics.Completed(ctx, trip)
	e.producer.Completed(ctx, trip)
}

func (c *Container) initMessaging(cfg *config.Configuration, tracer trace.Tracer) (*telemetry.MessagingMetrics, error) {
	metrics, err := telemetry.NewMessagingMetrics(c.metrics)
	if err != nil {
		return nil, fmt.Errorf("create messaging metrics: %w", err)
	}
	c.pushGateway, err = push.NewGateway(cfg, tracer, metrics.RPCClient, c.metrics.Meter("trip-service"))
	if err != nil {
		return nil, fmt.Errorf("init push gateway: %w", err)
	}
	c.kafka, err = kafka.NewClient(cfg.Kafka, cfg.Retry, tracer, metrics.PublishDuration)
	if err != nil {
		return nil, err
	}
	c.consumerLag, err = metrics.ObserveLag(c.kafka)
	if err != nil {
		return nil, fmt.Errorf("register consumer lag: %w", err)
	}
	return metrics, nil
}
