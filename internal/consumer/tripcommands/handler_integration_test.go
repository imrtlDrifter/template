//go:build integration

package tripcommands

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/imrtlDrifter/template/internal/config"
	"github.com/imrtlDrifter/template/internal/infra/kafka"
	"github.com/imrtlDrifter/template/internal/infra/postgres/transaction"
	"github.com/imrtlDrifter/template/internal/infra/telemetry"
	"github.com/imrtlDrifter/template/internal/infra/telemetry/logger"
	"github.com/imrtlDrifter/template/internal/repositories/postgres"
	"github.com/imrtlDrifter/template/internal/service/trip/create"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

func TestCommandDelivery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cfg, admin, producer := testBroker(t, ctx)
	pool := testPool(t, ctx)
	log := logger.NewLogger(io.Discard, logger.Config{}, nil)
	tracer := tracenoop.NewTracerProvider().Tracer("test")
	meter := noop.NewMeterProvider()
	metrics, err := telemetry.NewMessagingMetrics(meter)
	if err != nil {
		t.Fatal(err)
	}
	business, err := telemetry.NewMetrics(meter, log)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := kafka.NewClient(cfg, config.Retry{MaxAttempts: 3, Initial: 100 * time.Millisecond, Max: 2 * time.Second, Multiplier: 2, Jitter: .2}, tracer, metrics.PublishDuration)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	timeout := cfg.Timeout
	repo := postgres.NewTripRepository(pool, timeout)
	trips := create.NewTripService(repo, postgres.NewStatusHistoryRepository(pool, timeout), postgres.NewIdempotencyRepository(pool, timeout), transaction.NewTransactionManager(pool, timeout), postgres.NewRepositoryErrors(), business)
	commands := create.NewCommandService(trips, postgres.NewProcessedCommandsRepository(pool, timeout))
	consumer, err := kafka.NewConsumer(cfg, NewHandler(commands, writer, tracer, log, metrics.CommandsConsumed, cfg.DLQTopic), log)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := consumer.Close(context.WithoutCancel(ctx)); closeErr != nil {
			t.Error(closeErr)
		}
	}()

	first := testCommand()
	conflict := first
	conflict.CommandID = uuid.New()
	next := testCommand()
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer stop()
		if _, cleanupErr := pool.Exec(cleanupCtx, "DELETE FROM trips WHERE driver_id IN ($1, $2)", first.DriverID, next.DriverID); cleanupErr != nil {
			t.Error(cleanupErr)
		}
	})

	publishCommand(t, ctx, producer, cfg.CommandsTopic, first)
	publishCommand(t, ctx, producer, cfg.CommandsTopic, first)
	publishCommand(t, ctx, producer, cfg.CommandsTopic, conflict)
	broken := &kgo.Record{Topic: cfg.CommandsTopic, Partition: 0, Key: []byte(first.DriverID.String()), Value: []byte("{"), Headers: []kgo.RecordHeader{{Key: "content-type", Value: []byte("application/json")}}}
	if produceErr := producer.ProduceSync(ctx, broken).FirstErr(); produceErr != nil {
		t.Fatal(produceErr)
	}
	last := publishCommand(t, ctx, producer, cfg.CommandsTopic, next)

	pollCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		consumer.Run(pollCtx, ctx)
	}()
	defer func() {
		stop()
		<-done
	}()
	waitCommit(t, ctx, admin, cfg, last)
	assertStored(t, ctx, pool, first, 1)
	assertStored(t, ctx, pool, next, 1)

	var reservation bool
	err = pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM processed_commands WHERE command_id = $1)", conflict.CommandID).Scan(&reservation)
	if err != nil || reservation {
		t.Fatalf("driver conflict kept an inbox reservation: exists = %v, err = %v", reservation, err)
	}

	checkDeadLetters(t, ctx, cfg, broken)
	if lag, err := writer.Lag(ctx); err != nil || lag != 0 {
		t.Fatalf("group lag = %d, err = %v", lag, err)
	}
}

func testBroker(t *testing.T, ctx context.Context) (config.Kafka, *kadm.Client, *kgo.Client) {
	t.Helper()
	brokers := os.Getenv("BROKER_BROKERS")
	if brokers == "" {
		t.Fatal("BROKER_BROKERS is required for integration tests")
	}
	name := "tripgo-it-" + uuid.NewString()
	cfg := config.Kafka{Brokers: strings.Split(brokers, ","), CommandsTopic: name, DLQTopic: name + ".dlq", ConsumerGroup: name, Timeout: 3 * time.Second}
	producer, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.RecordPartitioner(kgo.ManualPartitioner()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	admin := kadm.NewClient(producer)
	created, err := admin.CreateTopics(ctx, 3, 1, nil, cfg.CommandsTopic, cfg.DLQTopic)
	if err != nil || created.Error() != nil {
		t.Fatalf("create test topics: %v, %v", err, created.Error())
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.Timeout)
		defer cancel()
		if response, err := admin.DeleteGroups(cleanupCtx, cfg.ConsumerGroup); err != nil || response.Error() != nil {
			t.Errorf("delete test group: %v, %v", err, response.Error())
		}
		if response, err := admin.DeleteTopics(cleanupCtx, cfg.CommandsTopic, cfg.DLQTopic); err != nil || response.Error() != nil {
			t.Errorf("delete test topics: %v, %v", err, response.Error())
		}
	})
	return cfg, admin, producer
}

func testPool(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	address := os.Getenv("DATABASE_URL")
	if address == "" {
		t.Fatal("DATABASE_URL is required for integration tests")
	}
	pool, err := pgxpool.New(ctx, address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func testCommand() command {
	return command{CommandID: uuid.New(), IssuedAt: time.Now().UTC(), UserID: uuid.New(), DriverID: uuid.New(), Price: 100}
}

func publishCommand(t *testing.T, ctx context.Context, producer *kgo.Client, topic string, cmd command) *kgo.Record {
	t.Helper()
	value, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	record := &kgo.Record{Topic: topic, Partition: 0, Key: []byte(cmd.DriverID.String()), Value: value}
	if err := producer.ProduceSync(ctx, record).FirstErr(); err != nil {
		t.Fatal(err)
	}
	return record
}

func waitCommit(t *testing.T, ctx context.Context, admin *kadm.Client, cfg config.Kafka, record *kgo.Record) {
	t.Helper()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		offsets, err := admin.FetchOffsets(ctx, cfg.ConsumerGroup)
		if offset := offsets[record.Topic][record.Partition]; err == nil && offset.Err == nil && offset.At == record.Offset+1 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("offset not committed: %v", ctx.Err())
		case <-ticker.C:
		}
	}
}

func assertStored(t *testing.T, ctx context.Context, pool *pgxpool.Pool, cmd command, want int) {
	t.Helper()
	var count, inboxCount int
	err := pool.QueryRow(ctx, `SELECT count(*), count(p.command_id)
		FROM trips t LEFT JOIN processed_commands p ON p.trip_id = t.id AND p.command_id = $1
		WHERE t.driver_id = $2 AND t.user_id = $3`, cmd.CommandID, cmd.DriverID, cmd.UserID).Scan(&count, &inboxCount)
	if err != nil || count != want || inboxCount != want {
		t.Fatalf("trip count = %d, inbox count = %d, err = %v, want %d", count, inboxCount, err, want)
	}
}

func checkDeadLetters(t *testing.T, ctx context.Context, cfg config.Kafka, broken *kgo.Record) {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.ConsumeTopics(cfg.DLQTopic))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	reasons := make(map[string]int)
	for count := 0; count < 2; {
		fetches := client.PollRecords(ctx, 2-count)
		if err := fetches.Err(); err != nil {
			t.Fatal(err)
		}
		for _, record := range fetches.Records() {
			headers := kafka.Headers{Record: record}
			reason := headers.Get("dlq.reason")
			reasons[reason]++
			count++
			if reason == invalidJSONReason && string(record.Value) != string(broken.Value) {
				t.Fatal("invalid command payload changed in DLQ")
			}
		}
	}
	if reasons[invalidJSONReason] != 1 || reasons["processing_error"] != 1 {
		t.Fatalf("unexpected DLQ reasons: %v", reasons)
	}
}
