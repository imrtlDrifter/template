package tripcommands

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/imrtlDrifter/template/internal/domain/models"
	"github.com/imrtlDrifter/template/internal/infra/kafka"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"
)

const invalidJSONReason = "invalid_json"

func TestHandleCommand(t *testing.T) {
	const topic = "trip.commands.v1"
	const dlq = "trip.commands.v1.dlq"
	commandID := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	input := &models.CreateTripCommand{
		UserID:     uuid.MustParse("00000000-0000-4000-8000-000000000002"),
		DriverID:   uuid.MustParse("00000000-0000-4000-8000-000000000003"),
		StartPoint: models.Coordinates{Latitude: 59, Longitude: 30},
		EndPoint:   models.Coordinates{Latitude: 60, Longitude: 31},
		Price:      500,
	}
	const body = `{
		"command_id": "00000000-0000-4000-8000-000000000001",
		"user_id": "00000000-0000-4000-8000-000000000002",
		"driver_id": "00000000-0000-4000-8000-000000000003",
		"start_point": {"latitude": 59, "longitude": 30},
		"end_point": {"latitude": 60, "longitude": 31},
		"issued_at": "2026-01-01T12:00:00Z",
		"price": 500
	}`
	unavailable := errors.New("broker unavailable")

	tests := []struct {
		wantErr   error
		name      string
		body      string
		key       string
		dlqReason string
		created   bool
	}{
		{name: "creates trip", body: body, key: input.DriverID.String(), created: true},
		{name: "acknowledges duplicate", body: body, key: input.DriverID.String()},
		{name: "sends malformed JSON to DLQ", body: "{", key: input.DriverID.String(), dlqReason: invalidJSONReason},
		{name: "rejects a key that differs from driver ID", body: body, key: input.UserID.String(), dlqReason: "validation_error"},
		{name: "returns DLQ write error", body: "{", key: input.DriverID.String(), dlqReason: invalidJSONReason, wantErr: unavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			trips := NewMocktripCreator(ctrl)
			writer := NewMockwriter(ctrl)
			log := NewMockconsumerLogger(ctrl)
			record := &kgo.Record{
				Topic: topic, Key: []byte(tt.key), Value: []byte(tt.body), Partition: 2, Offset: 13,
				Headers: []kgo.RecordHeader{{Key: "source", Value: []byte("producer")}},
			}
			switch {
			case tt.dlqReason == "":
				trips.EXPECT().CreateFromCommand(gomock.Any(), commandID, input).Return(tt.created, nil)
			case tt.wantErr != nil:
				writer.EXPECT().Write(gomock.Any(), gomock.Any()).Return(tt.wantErr)
				log.EXPECT().ErrorContext(gomock.Any(), tt.wantErr, "command_dlq_publish_failed", "reason", tt.dlqReason, "partition", record.Partition, "offset", record.Offset)
			default:
				writer.EXPECT().Write(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, sent *kgo.Record) error {
					checkDLQ(t, record, sent, dlq, tt.dlqReason)
					return nil
				})
				log.EXPECT().ErrorContext(gomock.Any(), gomock.Any(), "command_sent_to_dlq", "reason", tt.dlqReason, "partition", record.Partition, "offset", record.Offset)
			}
			handler := NewHandler(trips, writer, tracenoop.NewTracerProvider().Tracer("test"), log, metricnoop.Int64Counter{}, dlq)
			if err := handler.Handle(t.Context(), record); !errors.Is(err, tt.wantErr) {
				t.Fatalf("Handle() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestHandleContinuesProducerTrace(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.WithoutCancel(t.Context())) })
	tracer := provider.Tracer("test")
	ctx, parent := tracer.Start(t.Context(), "publish")
	parent.End()

	record := &kgo.Record{Topic: "trip.commands.v1", Value: []byte("{")}
	propagation.TraceContext{}.Inject(ctx, kafka.Headers{Record: record})
	ctrl := gomock.NewController(t)
	writer := NewMockwriter(ctrl)
	writer.EXPECT().Write(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, sent *kgo.Record) error {
		if got, want := (kafka.Headers{Record: sent}).Get("traceparent"), (kafka.Headers{Record: record}).Get("traceparent"); got != want {
			t.Fatalf("DLQ traceparent = %q, want %q", got, want)
		}
		return nil
	})
	log := NewMockconsumerLogger(ctrl)
	log.EXPECT().ErrorContext(gomock.Any(), gomock.Any(), "command_sent_to_dlq", "reason", invalidJSONReason, "partition", int32(0), "offset", int64(0))
	handler := NewHandler(NewMocktripCreator(ctrl), writer, tracer, log, metricnoop.Int64Counter{}, "trip.commands.v1.dlq")
	if err := handler.Handle(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	spans := recorder.Ended()
	if len(spans) != 2 || !spans[1].Parent().Equal(parent.SpanContext().WithRemote(true)) {
		t.Fatalf("unexpected consume spans: %v", spans)
	}
}

func checkDLQ(t *testing.T, original, sent *kgo.Record, topic, reason string) {
	t.Helper()
	if sent.Topic != topic || !bytes.Equal(sent.Key, original.Key) || !bytes.Equal(sent.Value, original.Value) {
		t.Fatalf("unexpected DLQ record: %v", sent)
	}
	headers := kafka.Headers{Record: sent}
	for key, want := range map[string]string{
		"dlq.reason": reason, "dlq.original_topic": original.Topic,
		"dlq.original_partition": "2", "dlq.original_offset": "13", "source": "producer",
	} {
		if got := headers.Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, headers.Get("dlq.occurred_at")); err != nil || headers.Get("dlq.error") == "" {
		t.Fatalf("missing DLQ error or timestamp: %v", sent.Headers)
	}
}
