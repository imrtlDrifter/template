package tripcommands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/imrtlDrifter/template/internal/domain/models"
	"github.com/imrtlDrifter/template/internal/infra/kafka"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"
)

func TestHandleCommand(t *testing.T) {
	const topic = "trip.commands.v1"
	const dlq = "trip.commands.v1.dlq"
	ctrl := gomock.NewController(t)
	trips := NewMocktripCreator(ctrl)
	writer := NewMockwriter(ctrl)
	log := NewMockconsumerLogger(ctrl)
	counter, err := noop.NewMeterProvider().Meter("test").Int64Counter("commands")
	if err != nil {
		t.Fatal(err)
	}
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	ctx := t.Context()
	t.Cleanup(func() { _ = provider.Shutdown(context.WithoutCancel(ctx)) })
	tracer := provider.Tracer("test")
	publishCtx, parent := tracer.Start(ctx, "publish")
	parent.End()

	input := &models.CreateTripCommand{DriverID: uuid.New(), UserID: uuid.New(), Price: 500}
	cmd := command{CommandID: uuid.New(), IssuedAt: time.Now().UTC(), UserID: input.UserID, DriverID: input.DriverID, Price: input.Price}
	body, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	record := &kgo.Record{Topic: topic, Key: []byte(input.DriverID.String()), Value: body, Partition: 2, Offset: 14}
	propagation.TraceContext{}.Inject(publishCtx, kafka.Headers{Record: record})
	broken := &kgo.Record{Topic: topic, Key: record.Key, Value: []byte("{"), Headers: record.Headers, Partition: 2, Offset: 13}

	gomock.InOrder(
		writer.EXPECT().Write(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, sent *kgo.Record) error {
			checkDLQ(t, broken, sent, dlq)
			return nil
		}),
		log.EXPECT().ErrorContext(gomock.Any(), gomock.Any(), "command_sent_to_dlq", "reason", "invalid_json", "partition", int32(2), "offset", int64(13)),
		trips.EXPECT().CreateFromCommand(gomock.Any(), cmd.CommandID, input).DoAndReturn(func(ctx context.Context, _ uuid.UUID, _ *models.CreateTripCommand) (bool, error) {
			if trace.SpanContextFromContext(ctx).TraceID() != parent.SpanContext().TraceID() {
				t.Fatal("consumer did not continue the publish trace")
			}
			return true, nil
		}),
		trips.EXPECT().CreateFromCommand(gomock.Any(), cmd.CommandID, input).Return(false, nil),
	)
	handler := NewHandler(trips, writer, tracer, log, counter, dlq)
	for _, record := range []*kgo.Record{broken, record, record} {
		if err := handler.Handle(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	spans := recorder.Ended()
	if len(spans) != 4 || spans[2].Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Fatalf("unexpected consume spans: %v", spans)
	}
}

func TestHandleCommandDLQFailure(t *testing.T) {
	ctrl := gomock.NewController(t)
	writer := NewMockwriter(ctrl)
	log := NewMockconsumerLogger(ctrl)
	counter, err := noop.NewMeterProvider().Meter("test").Int64Counter("commands")
	if err != nil {
		t.Fatal(err)
	}
	unavailable := errors.New("broker unavailable")
	writer.EXPECT().Write(gomock.Any(), gomock.Any()).Return(unavailable)
	log.EXPECT().ErrorContext(gomock.Any(), unavailable, "command_dlq_publish_failed", "reason", "invalid_json", "partition", int32(0), "offset", int64(0))
	handler := NewHandler(nil, writer, tracenoop.NewTracerProvider().Tracer("test"), log, counter, "trip.commands.v1.dlq")
	if err := handler.Handle(t.Context(), &kgo.Record{Value: []byte("{")}); !errors.Is(err, unavailable) {
		t.Fatalf("DLQ write result = %v", err)
	}
}

func checkDLQ(t *testing.T, original, sent *kgo.Record, topic string) {
	t.Helper()
	headers := kafka.Headers{Record: sent}
	if sent.Topic != topic || !bytes.Equal(sent.Key, original.Key) || !bytes.Equal(sent.Value, original.Value) {
		t.Fatalf("broken message was modified: %v", sent)
	}
	for key, value := range map[string]string{
		"dlq.reason": "invalid_json", "dlq.original_topic": original.Topic, "dlq.original_partition": "2", "dlq.original_offset": "13",
		"traceparent": kafka.Headers{Record: original}.Get("traceparent"),
	} {
		if headers.Get(key) != value {
			t.Fatalf("%s = %q, want %q", key, headers.Get(key), value)
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, headers.Get("dlq.occurred_at")); err != nil || headers.Get("dlq.error") == "" {
		t.Fatalf("missing DLQ error or timestamp: %v", sent.Headers)
	}
}
