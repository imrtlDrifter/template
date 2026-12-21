package push

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/imrtlDrifter/template/internal/config"
	"github.com/imrtlDrifter/template/internal/domain/models"
	pushv1 "github.com/imrtlDrifter/template/internal/generated/push/v1"
	"github.com/imrtlDrifter/template/internal/infra/resilience"

	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestRequestPositionRetries(t *testing.T) {
	for _, test := range []struct {
		name       string
		retryAfter string
		times      []time.Duration
		firstCode  codes.Code
		wantCode   codes.Code
		burst      int
	}{
		{name: "unavailable", firstCode: codes.Unavailable, wantCode: codes.OK, burst: 2, times: []time.Duration{0, 100 * time.Millisecond}},
		{name: "timeout", firstCode: codes.DeadlineExceeded, wantCode: codes.OK, burst: 2, times: []time.Duration{0, 100 * time.Millisecond}},
		{name: "invalid argument", firstCode: codes.InvalidArgument, wantCode: codes.InvalidArgument, burst: 2, times: []time.Duration{0}},
		{name: "retry after", firstCode: codes.ResourceExhausted, wantCode: codes.OK, burst: 2, retryAfter: "1", times: []time.Duration{0, time.Second}},
		{name: "no token for retry", firstCode: codes.Unavailable, wantCode: codes.ResourceExhausted, burst: 1, times: []time.Duration{0}},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var times []time.Duration
				var requestID string
				client := pushClientFunc(func(ctx context.Context, req *pushv1.SendPushRequest, opts ...grpc.CallOption) (*pushv1.SendPushResponse, error) {
					times = append(times, time.Since(start))
					if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(start.Add(2*time.Second)) {
						t.Errorf("RPC deadline = %v, want %v", deadline, start.Add(2*time.Second))
					}
					if len(times) == 1 {
						requestID = req.GetRequestId()
						for _, opt := range opts {
							if trailer, ok := opt.(grpc.TrailerCallOption); ok && test.retryAfter != "" {
								*trailer.TrailerAddr = metadata.Pairs("retry-after", test.retryAfter)
							}
						}
						return nil, status.Error(test.firstCode, "push failed")
					}
					if requestID == "" || req.GetRequestId() != requestID {
						t.Errorf("retry request ID = %q, want %q", req.GetRequestId(), requestID)
					}
					return &pushv1.SendPushResponse{}, nil
				})

				g := Gateway{
					client: client, timeout: 2 * time.Second,
					limiter: resilience.NewLimiter(1, test.burst),
					retry:   resilience.NewRetry(config.Retry{MaxAttempts: 3, Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2}),
					breaker: &breaker{cfg: config.PushProtection{CircuitFailures: 5}, state: closed, transitions: metricnoop.Int64Counter{}},
					tracer:  tracenoop.NewTracerProvider().Tracer("test"), duration: metricnoop.Float64Histogram{}, decisions: metricnoop.Int64Counter{},
				}
				err := g.RequestPosition(t.Context(), models.StaleTrip{})
				if status.Code(err) != test.wantCode || !slices.Equal(times, test.times) {
					t.Fatalf("RPC calls at %v, error %v; want %v, %v", times, err, test.times, test.wantCode)
				}
			})
		})
	}
}

func TestBreakerRecovery(t *testing.T) {
	for _, test := range []struct {
		name  string
		want  circuitState
		fails bool
	}{
		{name: "successful probes close", want: closed},
		{name: "failed probe reopens", fails: true, want: open},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				cfg := config.PushProtection{CircuitFailures: 2, CircuitSuccesses: 2, CircuitOpenFor: time.Second}
				b := breaker{cfg: cfg, state: closed, transitions: metricnoop.Int64Counter{}}
				first, _ := b.allow(ctx)
				for range cfg.CircuitFailures {
					generation, ok := b.allow(ctx)
					if !ok {
						t.Fatal("circuit opened early")
					}
					b.complete(ctx, generation, true, true)
				}
				b.complete(ctx, first, true, false)
				if _, ok := b.allow(ctx); ok || b.state != open {
					t.Fatal("open circuit accepted a call")
				}

				time.Sleep(cfg.CircuitOpenFor)
				for range cfg.CircuitSuccesses {
					generation, ok := b.allow(ctx)
					if !ok || b.state != halfOpen {
						t.Fatal("half-open circuit did not accept a probe")
					}
					if _, ok := b.allow(ctx); ok {
						t.Fatal("half-open circuit accepted a second in-flight probe")
					}
					b.complete(ctx, generation, true, test.fails)
					if test.fails {
						break
					}
				}
				if _, ok := b.allow(ctx); ok == test.fails || b.state != test.want {
					t.Fatalf("state = %s, allowed = %v; want %s", b.state, ok, test.want)
				}
			})
		})
	}
}

type pushClientFunc func(context.Context, *pushv1.SendPushRequest, ...grpc.CallOption) (*pushv1.SendPushResponse, error)

func (f pushClientFunc) SendPush(ctx context.Context, req *pushv1.SendPushRequest, opts ...grpc.CallOption) (*pushv1.SendPushResponse, error) {
	return f(ctx, req, opts...)
}
