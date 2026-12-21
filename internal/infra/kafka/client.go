package kafka

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/imrtlDrifter/template/internal/config"
	"github.com/imrtlDrifter/template/internal/infra/resilience"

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

func NewClient(cfg config.Kafka, retry config.Retry, tracer trace.Tracer, duration metric.Float64Histogram) (*Client, error) {
	backoff := resilience.NewRetry(retry)
	retries := retry.MaxAttempts - 1
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.DialTimeout(cfg.Timeout),
		kgo.RequiredAcks(kgo.AllISRAcks()), kgo.RecordRetries(retries), kgo.UnknownTopicRetries(retries),
		kgo.RequestRetries(retries), kgo.AllowIdempotentProduceCancellation(), kgo.RecordDeliveryTimeout(cfg.Timeout),
		kgo.RetryBackoffFn(func(failures int) time.Duration { return backoff.Delay(max(0, failures-1)) }))
	if err != nil {
		return nil, fmt.Errorf("create Kafka producer: %w", err)
	}
	return &Client{client: client, admin: kadm.NewClient(client), tracer: tracer, duration: duration, cfg: cfg}, nil
}

func (c *Client) Write(ctx context.Context, record *kgo.Record) error {
	destination := attribute.String("messaging.destination.name", record.Topic)
	ctx, span := c.tracer.Start(ctx, "publish "+record.Topic, trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(destination))
	defer span.End()
	// The producer can still own the record when the caller's deadline expires.
	message := *record
	message.Key = bytes.Clone(record.Key)
	message.Value = bytes.Clone(record.Value)
	message.Headers = slices.Clone(record.Headers)
	for i := range message.Headers {
		message.Headers[i].Value = bytes.Clone(message.Headers[i].Value)
	}
	headers := Headers{Record: &message}
	if headers.Get("traceparent") == "" {
		propagation.TraceContext{}.Inject(ctx, headers)
	}

	writeCtx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	start := time.Now()
	done := make(chan error, 1)
	c.client.Produce(writeCtx, &message, func(_ *kgo.Record, err error) { done <- err })
	var err error
	select {
	case err = <-done:
	case <-writeCtx.Done():
		err = writeCtx.Err()
	}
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
