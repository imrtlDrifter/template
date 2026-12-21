package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/imrtlDrifter/template/internal/config"
	"github.com/imrtlDrifter/template/internal/consumer/tripcommands"
	"github.com/imrtlDrifter/template/internal/gateway/push"
	grpcmiddleware "github.com/imrtlDrifter/template/internal/grpc/middlewares"
	grpctrip "github.com/imrtlDrifter/template/internal/grpc/trip"
	grpccreate "github.com/imrtlDrifter/template/internal/grpc/trip/create"
	grpcfinish "github.com/imrtlDrifter/template/internal/grpc/trip/finish"
	grpcget "github.com/imrtlDrifter/template/internal/grpc/trip/get"
	grpcpositions "github.com/imrtlDrifter/template/internal/grpc/trip/positions"
	"github.com/imrtlDrifter/template/internal/grpc/trip/watch"
	"github.com/imrtlDrifter/template/internal/handlers"
	"github.com/imrtlDrifter/template/internal/handlers/middlewares"
	handlerv1 "github.com/imrtlDrifter/template/internal/handlers/v1"
	createhandler "github.com/imrtlDrifter/template/internal/handlers/v1/trip/create"
	finishhandler "github.com/imrtlDrifter/template/internal/handlers/v1/trip/finish"
	gethandler "github.com/imrtlDrifter/template/internal/handlers/v1/trip/get"
	positionshandler "github.com/imrtlDrifter/template/internal/handlers/v1/trip/positions"
	"github.com/imrtlDrifter/template/internal/infra/cache"
	"github.com/imrtlDrifter/template/internal/infra/kafka"
	"github.com/imrtlDrifter/template/internal/infra/postgres"
	"github.com/imrtlDrifter/template/internal/infra/postgres/transaction"
	"github.com/imrtlDrifter/template/internal/infra/server"
	"github.com/imrtlDrifter/template/internal/infra/telemetry"
	"github.com/imrtlDrifter/template/internal/infra/telemetry/logger"
	"github.com/imrtlDrifter/template/internal/infra/telemetry/tracing"
	postgresrepo "github.com/imrtlDrifter/template/internal/repositories/postgres"
	"github.com/imrtlDrifter/template/internal/service"
	createservice "github.com/imrtlDrifter/template/internal/service/trip/create"
	finishservice "github.com/imrtlDrifter/template/internal/service/trip/finish"
	getservice "github.com/imrtlDrifter/template/internal/service/trip/get"
	positionsservice "github.com/imrtlDrifter/template/internal/service/trip/positions"
	"github.com/imrtlDrifter/template/internal/worker/positions"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	metricSDK "go.opentelemetry.io/otel/sdk/metric"
	traceSDK "go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc"
)

type Container struct {
	db              *postgres.Database
	tripCache       *cache.Cache
	server          *server.Server
	grpcServer      *server.GRPCServer
	kafka           *kafka.Client
	consumer        *kafka.Consumer
	feed            *positionsservice.Feed
	consumerLag     metric.Registration
	logger          *logger.Logger
	metrics         *metricSDK.MeterProvider
	tracing         *traceSDK.TracerProvider
	activeTrips     metric.Registration
	pushGateway     *push.Gateway
	positions       *positions.Worker
	shutdownTimeout time.Duration
}

func New(ctx context.Context, cfg *config.Configuration) (*Container, error) {
	elastic, err := logger.NewElastic(ctx, cfg.Telemetry)
	if err != nil {
		return nil, fmt.Errorf("init elastic logger: %w", err)
	}
	var level slog.Level
	if levelErr := level.UnmarshalText([]byte(cfg.LogLevel)); levelErr != nil {
		return nil, fmt.Errorf("parse log level: %w", levelErr)
	}
	log := logger.NewLogger(os.Stdout, logger.Config{Service: cfg.Telemetry.ServiceName, Level: level}, elastic)
	app := &Container{logger: log, shutdownTimeout: cfg.Server.ShutdownTimeout}
	initialized := false
	defer func() {
		if !initialized {
			shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.Server.ShutdownTimeout)
			defer cancel()
			if closeErr := app.Close(shutdownCtx); closeErr != nil {
				log.ErrorContext(shutdownCtx, closeErr, "initialization cleanup failed")
			}
		}
	}()
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		log.WarnContext(context.WithoutCancel(ctx), err, "telemetry export failed")
	}))
	app.tracing, err = tracing.InitTracing(ctx, cfg.Telemetry)
	if err != nil {
		return nil, fmt.Errorf("init tracing: %w", err)
	}
	app.metrics, err = telemetry.InitMetrics(ctx, cfg.Telemetry)
	if err != nil {
		return nil, fmt.Errorf("init metrics: %w", err)
	}
	metrics, err := telemetry.NewMetrics(app.metrics, log)
	if err != nil {
		return nil, fmt.Errorf("create metrics: %w", err)
	}
	positionMetrics, err := telemetry.NewPositionMetrics(app.metrics)
	if err != nil {
		return nil, fmt.Errorf("create position metrics: %w", err)
	}
	poolConfig, err := postgres.NewConfig(cfg.PostgreSQL)
	if err != nil {
		return nil, fmt.Errorf("init postgres config: %w", err)
	}
	poolConfig.ConnConfig.Tracer = telemetry.NewPostgresTracer(app.tracing, metrics.DBDuration)
	connectCtx, cancel := context.WithTimeout(ctx, cfg.PostgreSQL.ConnectTimeout)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(connectCtx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create postgres pool: %w", err)
	}
	app.db = postgres.NewDatabase(pool, cfg.PostgreSQL.QueryTimeout)
	if pingErr := pool.Ping(connectCtx); pingErr != nil {
		return nil, fmt.Errorf("ping postgres: %w", pingErr)
	}
	txManager := transaction.NewTransactionManager(pool, cfg.PostgreSQL.QueryTimeout)
	tripRepo := postgresrepo.NewTripRepository(pool, cfg.PostgreSQL.QueryTimeout)
	statusHistoryRepo := postgresrepo.NewStatusHistoryRepository(pool, cfg.PostgreSQL.QueryTimeout)
	idempotencyRepo := postgresrepo.NewIdempotencyRepository(pool, cfg.PostgreSQL.QueryTimeout)
	repositoryErrors := postgresrepo.NewRepositoryErrors()
	app.activeTrips, err = metrics.ObserveActiveTrips(tripRepo)
	if err != nil {
		return nil, fmt.Errorf("register active trips: %w", err)
	}
	app.tripCache, err = cache.New(cfg.Cache, tripRepo.GetByID, app.metrics.Meter("trip-service"))
	if err != nil {
		return nil, fmt.Errorf("init trip cache: %w", err)
	}
	tripGet := getservice.NewTripService(app.tripCache, repositoryErrors)
	tracer := app.tracing.Tracer(cfg.Telemetry.ServiceName)
	messaging, err := app.initMessaging(cfg, tracer)
	if err != nil {
		return nil, err
	}
	app.feed = positionsservice.NewFeed()
	events := tripEvents{
		metrics: metrics, positions: positionMetrics, feed: app.feed, cache: app.tripCache,
		producer: kafka.NewTripEvents(app.kafka, log, messaging.EventsPublished, cfg.Kafka.EventsTopic),
	}
	tripCreate := createservice.NewTripService(tripRepo, statusHistoryRepo, idempotencyRepo, txManager, repositoryErrors, events)
	tripFinish := finishservice.NewTripService(tripRepo, statusHistoryRepo, txManager, repositoryErrors, events)

	inbox := postgresrepo.NewProcessedCommandsRepository(pool, cfg.PostgreSQL.QueryTimeout)
	commands := createservice.NewCommandService(tripCreate, inbox)
	commandHandler := tripcommands.NewHandler(commands, app.kafka, tracer, log, messaging.CommandsConsumed, cfg.Kafka.DLQTopic)
	app.consumer, err = kafka.NewConsumer(cfg.Kafka, commandHandler, log)
	if err != nil {
		return nil, err
	}
	app.positions = positions.NewWorker(tripRepo, app.pushGateway, positionMetrics, log, tracer, cfg.Positions)
	tripPositions := positionsservice.NewTripService(tripRepo, txManager, repositoryErrors, app.positions, events, time.Now)
	services, err := service.NewService(tripCreate, tripGet, tripFinish, tripPositions)
	if err != nil {
		return nil, fmt.Errorf("init service: %w", err)
	}
	createHandler := createhandler.NewHandler(services.TripCreate)
	getHandler := gethandler.NewHandler(services.TripGet)
	live := positionsservice.NewLive(services.TripPositions, services.TripFinish, app.feed)
	finishHandler := finishhandler.NewHandler(live)
	handlerV1 := handlerv1.NewHandler(app.db, createHandler, getHandler, finishHandler, positionshandler.NewHandler(live))
	httpHandler := handlers.NewHandler(handlerV1, middlewares.NewRecovery(log).Middleware, middlewares.NewTracing(tracer, tracing.NewPropagator()).Middleware, log.GinMiddleware, (middlewares.Metrics{RequestDuration: metrics.RequestDuration, ActiveRequests: metrics.ActiveRequests}).Middleware, logger.WithRequestID())
	app.server = server.NewServer(cfg, httpHandler.Init())
	grpcHandler := grpctrip.NewServer(grpccreate.NewHandler(services.TripCreate), grpcget.NewHandler(services.TripGet), grpcfinish.NewHandler(live), grpcpositions.NewHandler(live), watch.NewHandler(services.TripGet, app.feed))
	interceptors := grpcmiddleware.NewInterceptors(log, tracer, messaging.RPCServer)
	app.grpcServer = server.NewGRPCServer(cfg.Server.GRPCAddr, grpcHandler, grpc.UnaryInterceptor(interceptors.Unary), grpc.StreamInterceptor(interceptors.Stream))
	initialized = true
	return app, nil
}

func (c *Container) Close(ctx context.Context) error {
	var closeErr error
	if c.consumerLag != nil {
		closeErr = errors.Join(closeErr, c.consumerLag.Unregister())
	}
	if c.activeTrips != nil {
		closeErr = errors.Join(closeErr, c.activeTrips.Unregister())
	}
	if c.metrics != nil {
		closeErr = errors.Join(closeErr, c.metrics.Shutdown(ctx))
	}
	if c.consumer != nil {
		closeErr = errors.Join(closeErr, c.consumer.Close(ctx))
	}
	if c.kafka != nil {
		c.kafka.Close()
	}
	if c.pushGateway != nil {
		closeErr = errors.Join(closeErr, c.pushGateway.Close())
	}
	if c.tracing != nil {
		closeErr = errors.Join(closeErr, c.tracing.Shutdown(ctx))
	}
	if c.db != nil {
		c.db.Close()
	}
	return errors.Join(closeErr, c.logger.Shutdown(ctx))
}
