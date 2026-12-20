package tripcommands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/imrtlDrifter/template/internal/domain/models"
	"github.com/imrtlDrifter/template/internal/domainerrors"
	"github.com/imrtlDrifter/template/internal/infra/kafka"
	"github.com/imrtlDrifter/template/pkg/utils"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type Handler struct {
	trips    tripCreator
	writer   writer
	tracer   trace.Tracer
	log      consumerLogger
	consumed metric.Int64Counter
	dlqTopic string
}

type command struct {
	IssuedAt   time.Time          `json:"issued_at"`
	CommandID  uuid.UUID          `json:"command_id"`
	UserID     uuid.UUID          `json:"user_id"`
	DriverID   uuid.UUID          `json:"driver_id"`
	StartPoint models.Coordinates `json:"start_point"`
	EndPoint   models.Coordinates `json:"end_point"`
	Price      int64              `json:"price"`
}

func (c command) trip() *models.CreateTripCommand {
	return &models.CreateTripCommand{UserID: c.UserID, DriverID: c.DriverID, StartPoint: c.StartPoint, EndPoint: c.EndPoint, Price: c.Price}
}

func NewHandler(trips tripCreator, writer writer, tracer trace.Tracer, log consumerLogger, consumed metric.Int64Counter, dlqTopic string) *Handler {
	return &Handler{trips: trips, writer: writer, tracer: tracer, log: log, consumed: consumed, dlqTopic: dlqTopic}
}

func (h *Handler) Handle(ctx context.Context, record *kgo.Record) error {
	ctx = propagation.TraceContext{}.Extract(ctx, kafka.Headers{Record: record})
	ctx, span := h.tracer.Start(ctx, "consume "+record.Topic, trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	defer span.End()

	result, reason, err := h.process(ctx, record)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, reason)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if dlqErr := h.deadLetter(ctx, record, reason, err); dlqErr != nil {
			return dlqErr
		}
		result = "dlq"
	}
	h.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	return nil
}

func (h *Handler) process(ctx context.Context, record *kgo.Record) (string, string, error) {
	var cmd command
	if err := json.Unmarshal(record.Value, &cmd); err != nil {
		return "", "invalid_json", fmt.Errorf("decode trip command: %w", err)
	}
	if err := validateCommand(record, &cmd); err != nil {
		return "", "validation_error", err
	}
	created, err := h.trips.CreateFromCommand(ctx, cmd.CommandID, cmd.trip())
	if err != nil {
		var validation *domainerrors.ValidationError
		if errors.As(err, &validation) {
			return "", "validation_error", err
		}
		return "", "processing_error", err
	}
	if !created {
		return "duplicate", "", nil
	}
	return "ok", "", nil
}

func validateCommand(record *kgo.Record, cmd *command) error {
	if err := utils.ValidateCreateTripRequiredFields(record.Value); err != nil {
		return err
	}
	switch {
	case cmd.CommandID == uuid.Nil:
		return &domainerrors.ValidationError{Field: "command_id", Message: "must be a non-empty UUID"}
	case cmd.IssuedAt.IsZero():
		return &domainerrors.ValidationError{Field: "issued_at", Message: "is required"}
	case string(record.Key) != cmd.DriverID.String():
		return &domainerrors.ValidationError{Field: "key", Message: "must equal driver_id"}
	default:
		return nil
	}
}

func (h *Handler) deadLetter(ctx context.Context, record *kgo.Record, reason string, cause error) error {
	headers := append(slices.Clone(record.Headers),
		kgo.RecordHeader{Key: "dlq.reason", Value: []byte(reason)},
		kgo.RecordHeader{Key: "dlq.error", Value: []byte(cause.Error())},
		kgo.RecordHeader{Key: "dlq.original_topic", Value: []byte(record.Topic)},
		kgo.RecordHeader{Key: "dlq.original_partition", Value: []byte(strconv.FormatInt(int64(record.Partition), 10))},
		kgo.RecordHeader{Key: "dlq.original_offset", Value: []byte(strconv.FormatInt(record.Offset, 10))},
		kgo.RecordHeader{Key: "dlq.occurred_at", Value: []byte(time.Now().UTC().Format(time.RFC3339Nano))},
	)
	if err := h.writer.Write(ctx, &kgo.Record{Topic: h.dlqTopic, Key: record.Key, Value: record.Value, Headers: headers}); err != nil {
		h.log.ErrorContext(ctx, err, "command_dlq_publish_failed", "reason", reason, "partition", record.Partition, "offset", record.Offset)
		return err
	}
	h.log.ErrorContext(ctx, cause, "command_sent_to_dlq", "reason", reason, "partition", record.Partition, "offset", record.Offset)
	return nil
}
