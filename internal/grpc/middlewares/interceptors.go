package middlewares

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/imrtlDrifter/template/internal/infra/telemetry/tracing"

	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type rpcLogger interface {
	InfoContext(ctx context.Context, msg string, extra ...any)
	ErrorContext(ctx context.Context, err error, msg string, extra ...any)
}

type Interceptors struct {
	log      rpcLogger
	tracer   trace.Tracer
	duration metric.Float64Histogram
}

func NewInterceptors(log rpcLogger, tracer trace.Tracer, duration metric.Float64Histogram) *Interceptors {
	return &Interceptors{log: log, tracer: tracer, duration: duration}
}

func (i *Interceptors) Unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (response any, err error) {
	ctx, span := i.start(ctx, info.FullMethod)
	start := time.Now()
	defer i.finish(ctx, info.FullMethod, start, span, &err)
	return handler(ctx, req)
}

func (i *Interceptors) Stream(server any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
	ctx, span := i.start(stream.Context(), info.FullMethod)
	start := time.Now()
	defer i.finish(ctx, info.FullMethod, start, span, &err)
	return handler(server, serverStream{ServerStream: stream, ctx: ctx})
}

func (i *Interceptors) start(ctx context.Context, method string) (context.Context, trace.Span) {
	md, _ := metadata.FromIncomingContext(ctx)
	ctx = propagation.TraceContext{}.Extract(ctx, tracing.MetadataCarrier(md))
	return i.tracer.Start(ctx, method, trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(attribute.String("rpc.system", "grpc"), attribute.String("rpc.method", method)))
}

func (i *Interceptors) finish(ctx context.Context, method string, start time.Time, span trace.Span, callErr *error) {
	defer span.End()
	elapsed := time.Since(start)
	var cause error
	var stack []byte
	if recovered := recover(); recovered != nil {
		cause = fmt.Errorf("panic: %v", recovered)
		stack = debug.Stack()
		*callErr = status.Error(codes.Internal, "internal error")
	}

	code := status.Code(*callErr)
	codeAttr := attribute.Int64("rpc.grpc.status_code", int64(code))
	i.duration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(attribute.String("rpc.method", method), codeAttr))
	span.SetAttributes(codeAttr)
	if code != codes.OK {
		span.SetStatus(otelcodes.Error, code.String())
	}

	fields := []any{"rpc.method", method, "rpc.grpc.status_code", int64(code), "duration_ms", elapsed.Milliseconds()}
	if code == codes.Internal {
		if cause == nil {
			cause = errors.Unwrap(*callErr)
			if cause == nil {
				cause = *callErr
			}
		}
		span.RecordError(cause)
		if len(stack) != 0 {
			fields = append(fields, "error.stack", string(stack))
		}
		i.log.ErrorContext(ctx, cause, "grpc_request", fields...)
		return
	}
	i.log.InfoContext(ctx, "grpc_request", fields...)
}

type serverStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s serverStream) Context() context.Context { return s.ctx }
