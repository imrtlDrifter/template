package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/imrtlDrifter/template/internal/domain/models"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.uber.org/mock/gomock"
)

func TestTripCompletedEvent(t *testing.T) {
	for _, test := range []struct {
		err    error
		result string
	}{{result: "ok"}, {result: "error", err: errors.New("broker unavailable")}} {
		t.Run(test.result, func(t *testing.T) {
			const topic = "trip.events.v1"
			ctx := t.Context()
			ctrl := gomock.NewController(t)
			writer := NewMockwriter(ctrl)
			log := NewMockeventLogger(ctrl)
			reader := metric.NewManualReader()
			provider := metric.NewMeterProvider(metric.WithReader(reader))
			t.Cleanup(func() { _ = provider.Shutdown(context.WithoutCancel(ctx)) })
			counter, err := provider.Meter("test").Int64Counter("tripgo.events.published")
			if err != nil {
				t.Fatal(err)
			}
			endedAt := time.Now()
			trip := &models.Trip{ID: uuid.New(), UserID: uuid.New(), DriverID: uuid.New(), Price: 1450, StartedAt: endedAt.Add(-time.Hour), FinishedAt: &endedAt}
			writer.EXPECT().Write(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, record *kgo.Record) error {
				checkEvent(t, record, topic, trip)
				return test.err
			})
			if test.err != nil {
				log.EXPECT().ErrorContext(ctx, test.err, "publish_trip_completed_failed")
			}
			NewTripEvents(writer, log, counter, topic).Completed(ctx, trip)

			var data metricdata.ResourceMetrics
			if err := reader.Collect(ctx, &data); err != nil {
				t.Fatal(err)
			}
			if len(data.ScopeMetrics) != 1 || len(data.ScopeMetrics[0].Metrics) != 1 {
				t.Fatalf("missing published counter: %v", data.ScopeMetrics)
			}
			points := data.ScopeMetrics[0].Metrics[0].Data.(metricdata.Sum[int64]).DataPoints
			result, _ := points[0].Attributes.Value("result")
			if points[0].Value != 1 || result.AsString() != test.result {
				t.Fatalf("published counter data points: %+v", points)
			}
		})
	}
}

func checkEvent(t *testing.T, record *kgo.Record, topic string, trip *models.Trip) {
	t.Helper()
	headers := Headers{Record: record}
	var event tripCompletedEvent
	if err := json.Unmarshal(record.Value, &event); err != nil {
		t.Fatal(err)
	}
	if record.Topic != topic || string(record.Key) != trip.ID.String() || headers.Get("content-type") != "application/json" {
		t.Fatalf("unexpected topic, key or content type: %v", record)
	}
	if event.EventID == uuid.Nil || headers.Get("event_id") != event.EventID.String() || headers.Get("event_type") != tripCompleted || event.EventType != tripCompleted {
		t.Fatalf("unexpected event identity: %+v, headers: %v", event, record.Headers)
	}
	if event.TripID != trip.ID || event.UserID != trip.UserID || event.DriverID != trip.DriverID || event.Price != trip.Price ||
		event.OccurredAt.IsZero() || !event.FinishedAt.Equal(*trip.FinishedAt) || !event.StartedAt.Equal(trip.StartedAt) {
		t.Fatalf("unexpected event fields: %+v", event)
	}
}
