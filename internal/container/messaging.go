package container

import (
	"context"
	"fmt"

	"github.com/imrtlDrifter/template/internal/config"
	"github.com/imrtlDrifter/template/internal/domain/models"
	"github.com/imrtlDrifter/template/internal/gateway/push"
	"github.com/imrtlDrifter/template/internal/infra/kafka"
	"github.com/imrtlDrifter/template/internal/infra/telemetry"
	positionsservice "github.com/imrtlDrifter/template/internal/service/trip/positions"

	"go.opentelemetry.io/otel/trace"
)

type completionEvents struct {
	metrics  *telemetry.Metrics
	producer *kafka.TripEvents
	feed     *positionsservice.Feed
}

func (e completionEvents) Completed(ctx context.Context, trip *models.Trip) {
	e.feed.Complete(trip.ID)
	e.metrics.Completed(ctx, trip)
	e.producer.Completed(ctx, trip)
}

func (c *Container) initMessaging(cfg *config.Configuration, tracer trace.Tracer) (*telemetry.MessagingMetrics, error) {
	metrics, err := telemetry.NewMessagingMetrics(c.metrics)
	if err != nil {
		return nil, fmt.Errorf("create messaging metrics: %w", err)
	}
	c.pushGateway, err = push.NewGateway(cfg.Positions.PushAddr, cfg.Positions.PushTimeout, tracer, metrics.RPCClient)
	if err != nil {
		return nil, fmt.Errorf("init push gateway: %w", err)
	}
	c.kafka, err = kafka.NewClient(cfg.Kafka, tracer, metrics.PublishDuration)
	if err != nil {
		return nil, err
	}
	c.consumerLag, err = metrics.ObserveLag(c.kafka)
	if err != nil {
		return nil, fmt.Errorf("register consumer lag: %w", err)
	}
	return metrics, nil
}
