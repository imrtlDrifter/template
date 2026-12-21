package push

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/imrtlDrifter/template/internal/config"
	"github.com/imrtlDrifter/template/internal/domain/models"
	pushv1 "github.com/imrtlDrifter/template/internal/generated/push/v1"
	"github.com/imrtlDrifter/template/internal/infra/resilience"
	"github.com/imrtlDrifter/template/internal/infra/telemetry/tracing"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type Gateway struct {
	conn      *grpc.ClientConn
	limiter   *resilience.Limiter
	breaker   *breaker
	client    pushv1.PushServiceClient
	tracer    trace.Tracer
	duration  metric.Float64Histogram
	decisions metric.Int64Counter
	retry     resilience.Retry
	timeout   time.Duration
}

func NewGateway(cfg *config.Configuration, tracer trace.Tracer, duration metric.Float64Histogram, meter metric.Meter) (*Gateway, error) {
	decisions, err := meter.Int64Counter("tripgo.ratelimit.decisions")
	if err != nil {
		return nil, fmt.Errorf("create rate limit counter: %w", err)
	}
	transitions, err := meter.Int64Counter("tripgo.circuitbreaker.transitions")
	if err != nil {
		return nil, fmt.Errorf("create circuit breaker counter: %w", err)
	}
	conn, err := grpc.NewClient(cfg.Positions.PushAddr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDisableRetry())
	if err != nil {
		return nil, fmt.Errorf("create push gRPC client: %w", err)
	}
	return &Gateway{
		conn: conn, client: pushv1.NewPushServiceClient(conn), tracer: tracer, duration: duration, decisions: decisions,
		timeout: cfg.Positions.PushTimeout, retry: resilience.NewRetry(cfg.Retry),
		limiter: resilience.NewLimiter(cfg.Push.RateRPS, cfg.Push.RateBurst),
		breaker: &breaker{cfg: cfg.Push, state: closed, transitions: transitions},
	}, nil
}

func (g *Gateway) RequestPosition(ctx context.Context, trip models.StaleTrip) error {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()

	request := &pushv1.SendPushRequest{
		RequestId: uuid.NewString(), RecipientId: trip.DriverID.String(),
		Kind: pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data: map[string]string{"trip_id": trip.ID.String()},
	}
	err := g.retry.Do(ctx, func() (time.Duration, bool, error) {
		generation, allowed := g.breaker.allow(ctx)
		if !allowed {
			return -1, false, status.Error(codes.Unavailable, "push circuit breaker open")
		}
		if !g.limiter.Allow() {
			g.decisions.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "rejected")))
			g.breaker.complete(ctx, generation, false, false)
			return -1, false, status.Error(codes.ResourceExhausted, "push rate limit exceeded")
		}
		g.decisions.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "allowed")))

		after, err := g.send(ctx, request)
		code := status.Code(err)
		retry := code == codes.Unavailable || code == codes.DeadlineExceeded || code == codes.ResourceExhausted
		g.breaker.complete(ctx, generation, err == nil || retry, retry)
		return after, retry, err
	})
	if err != nil {
		return fmt.Errorf("send push: %w", err)
	}
	return nil
}

func (g *Gateway) send(ctx context.Context, request *pushv1.SendPushRequest) (time.Duration, error) {
	const method = pushv1.PushService_SendPush_FullMethodName
	ctx, span := g.tracer.Start(ctx, method, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attribute.String("rpc.system", "grpc"), attribute.String("rpc.method", method)))
	defer span.End()

	md, _ := metadata.FromOutgoingContext(ctx)
	if md == nil {
		md = metadata.MD{}
	}
	propagation.TraceContext{}.Inject(ctx, tracing.MetadataCarrier(md))
	ctx = metadata.NewOutgoingContext(ctx, md)
	var header, trailer metadata.MD
	start := time.Now()
	_, err := g.client.SendPush(ctx, request, grpc.Header(&header), grpc.Trailer(&trailer))
	code := status.Code(err)
	codeAttr := attribute.Int64("rpc.grpc.status_code", int64(code))
	g.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("rpc.method", method), codeAttr))
	span.SetAttributes(codeAttr)
	if err != nil {
		span.SetStatus(otelcodes.Error, code.String())
	}
	if code == codes.ResourceExhausted {
		return retryAfter(header, trailer), err
	}
	return -1, err
}

func retryAfter(headers ...metadata.MD) time.Duration {
	for _, header := range headers {
		for _, raw := range header.Get("retry-after") {
			value := strings.TrimSpace(raw)
			if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
				return time.Duration(min(seconds, uint64(math.MaxInt64/int64(time.Second)))) * time.Second
			}
			if at, err := http.ParseTime(value); err == nil {
				return max(0, time.Until(at))
			}
		}
	}
	return -1
}

func (g *Gateway) Close() error {
	return g.conn.Close()
}
