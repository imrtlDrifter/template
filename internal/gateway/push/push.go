package push

import (
	"context"
	"fmt"
	"time"

	"github.com/imrtlDrifter/template/internal/domain/models"
	pushv1 "github.com/imrtlDrifter/template/internal/generated/push/v1"
	"github.com/imrtlDrifter/template/internal/infra/telemetry/tracing"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type Gateway struct {
	conn     *grpc.ClientConn
	client   pushv1.PushServiceClient
	tracer   trace.Tracer
	duration metric.Float64Histogram
	timeout  time.Duration
}

func NewGateway(addr string, timeout time.Duration, tracer trace.Tracer, duration metric.Float64Histogram) (*Gateway, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("create push gRPC client: %w", err)
	}
	return &Gateway{conn: conn, client: pushv1.NewPushServiceClient(conn), tracer: tracer, duration: duration, timeout: timeout}, nil
}

func (g *Gateway) RequestPosition(ctx context.Context, trip models.StaleTrip) error {
	const method = pushv1.PushService_SendPush_FullMethodName
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	ctx, span := g.tracer.Start(ctx, method, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attribute.String("rpc.system", "grpc"), attribute.String("rpc.method", method)))
	defer span.End()

	md, _ := metadata.FromOutgoingContext(ctx)
	if md == nil {
		md = metadata.MD{}
	}
	propagation.TraceContext{}.Inject(ctx, tracing.MetadataCarrier(md))
	ctx = metadata.NewOutgoingContext(ctx, md)
	start := time.Now()
	_, err := g.client.SendPush(ctx, &pushv1.SendPushRequest{
		RequestId: uuid.NewString(), RecipientId: trip.DriverID.String(),
		Kind: pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data: map[string]string{"trip_id": trip.ID.String()},
	})
	code := status.Code(err)
	codeAttr := attribute.Int64("rpc.grpc.status_code", int64(code))
	g.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("rpc.method", method), codeAttr))
	span.SetAttributes(codeAttr)
	if err != nil {
		span.SetStatus(otelcodes.Error, code.String())
		return fmt.Errorf("send push: %s", code)
	}
	return nil
}

func (g *Gateway) Close() error {
	return g.conn.Close()
}
