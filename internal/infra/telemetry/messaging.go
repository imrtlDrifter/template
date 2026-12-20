package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

type MessagingMetrics struct {
	meter            metric.Meter
	RPCServer        metric.Float64Histogram
	RPCClient        metric.Float64Histogram
	PublishDuration  metric.Float64Histogram
	EventsPublished  metric.Int64Counter
	CommandsConsumed metric.Int64Counter
	ConsumerLag      metric.Int64ObservableGauge
}

type lagReader interface {
	Lag(ctx context.Context) (int64, error)
}

func NewMessagingMetrics(provider metric.MeterProvider) (*MessagingMetrics, error) {
	meter := provider.Meter("trip-service")
	server, err := meter.Float64Histogram("rpc.server.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create gRPC server histogram: %w", err)
	}
	client, err := meter.Float64Histogram("rpc.client.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create gRPC client histogram: %w", err)
	}
	publish, err := meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create Kafka publish histogram: %w", err)
	}
	events, err := meter.Int64Counter("tripgo.events.published", metric.WithUnit("{message}"))
	if err != nil {
		return nil, fmt.Errorf("create published events counter: %w", err)
	}
	commands, err := meter.Int64Counter("tripgo.commands.consumed", metric.WithUnit("{message}"))
	if err != nil {
		return nil, fmt.Errorf("create consumed commands counter: %w", err)
	}
	lag, err := meter.Int64ObservableGauge("tripgo.consumer.lag", metric.WithUnit("{message}"))
	if err != nil {
		return nil, fmt.Errorf("create consumer lag gauge: %w", err)
	}
	return &MessagingMetrics{meter: meter, RPCServer: server, RPCClient: client, PublishDuration: publish, EventsPublished: events, CommandsConsumed: commands, ConsumerLag: lag}, nil
}

func (m *MessagingMetrics) ObserveLag(reader lagReader) (metric.Registration, error) {
	return m.meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		lag, err := reader.Lag(ctx)
		if err != nil {
			return fmt.Errorf("read consumer lag: %w", err)
		}
		observer.ObserveInt64(m.ConsumerLag, lag)
		return nil
	}, m.ConsumerLag)
}
