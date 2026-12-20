package kafka

import (
	"context"
	"fmt"
	"time"

	"github.com/imrtlDrifter/template/internal/config"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type Client struct {
	client   *kgo.Client
	admin    *kadm.Client
	tracer   trace.Tracer
	duration metric.Float64Histogram
	cfg      config.Kafka
}

func NewClient(cfg config.Kafka, tracer trace.Tracer, duration metric.Float64Histogram) (*Client, error) {
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.DialTimeout(cfg.Timeout),
		kgo.RequiredAcks(kgo.AllISRAcks()), kgo.RecordRetries(0), kgo.RecordDeliveryTimeout(cfg.Timeout))
	if err != nil {
		return nil, fmt.Errorf("create Kafka producer: %w", err)
	}
	return &Client{client: client, admin: kadm.NewClient(client), tracer: tracer, duration: duration, cfg: cfg}, nil
}

func (c *Client) Write(ctx context.Context, record *kgo.Record) error {
	destination := attribute.String("messaging.destination.name", record.Topic)
	ctx, span := c.tracer.Start(ctx, "publish "+record.Topic, trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(destination))
	defer span.End()
	headers := Headers{Record: record}
	if headers.Get("traceparent") == "" {
		propagation.TraceContext{}.Inject(ctx, headers)
	}

	writeCtx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	start := time.Now()
	err := c.client.ProduceSync(writeCtx, record).FirstErr()
	c.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(destination))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "publish failed")
		return fmt.Errorf("publish to %s: %w", record.Topic, err)
	}
	return nil
}

func (c *Client) Lag(ctx context.Context) (int64, error) {
	queryCtx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	lags, err := c.admin.Lag(queryCtx, c.cfg.ConsumerGroup)
	if err != nil {
		return 0, err
	}
	group := lags[c.cfg.ConsumerGroup]
	if err := group.Error(); err != nil {
		return 0, err
	}
	var lag int64
	for _, partition := range group.Lag[c.cfg.CommandsTopic] {
		if partition.Err != nil {
			return 0, partition.Err
		}
		lag += partition.Lag
	}
	return lag, nil
}

func (c *Client) Close() {
	c.client.Close()
}

type Headers struct {
	Record *kgo.Record
}

func (h Headers) Get(key string) string {
	for _, header := range h.Record.Headers {
		if header.Key == key {
			return string(header.Value)
		}
	}
	return ""
}

func (h Headers) Set(key, value string) {
	h.Record.Headers = append(h.Record.Headers, kgo.RecordHeader{Key: key, Value: []byte(value)})
}

func (h Headers) Keys() []string {
	keys := make([]string, 0, len(h.Record.Headers))
	for _, header := range h.Record.Headers {
		keys = append(keys, header.Key)
	}
	return keys
}
