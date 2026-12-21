package push

import (
	"context"
	"sync"
	"time"

	"github.com/imrtlDrifter/template/internal/config"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type circuitState string

const (
	closed   circuitState = "closed"
	open     circuitState = "open"
	halfOpen circuitState = "half_open"
)

type breaker struct {
	until       time.Time
	transitions metric.Int64Counter
	state       circuitState
	cfg         config.PushProtection
	generation  uint64
	mu          sync.Mutex
	failures    int
	successes   int
	probing     bool
}

func (b *breaker) allow(ctx context.Context) (uint64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state == open {
		if time.Now().Before(b.until) {
			return 0, false
		}
		b.transition(ctx, halfOpen)
	}
	if b.state == halfOpen {
		if b.probing {
			return 0, false
		}
		b.probing = true
	}

	return b.generation, true
}

func (b *breaker) complete(ctx context.Context, generation uint64, observed, failed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if generation != b.generation {
		return
	}

	b.probing = false
	if !observed {
		return
	}
	if failed {
		b.failures++
		if b.state == halfOpen || b.failures >= b.cfg.CircuitFailures {
			b.until = time.Now().Add(b.cfg.CircuitOpenFor)
			b.transition(ctx, open)
		}
		return
	}

	b.failures = 0
	if b.state == halfOpen {
		b.successes++
		if b.successes >= b.cfg.CircuitSuccesses {
			b.transition(ctx, closed)
		}
	}
}

func (b *breaker) transition(ctx context.Context, state circuitState) {
	b.state = state
	b.failures = 0
	b.successes = 0
	b.generation++
	b.transitions.Add(ctx, 1, metric.WithAttributes(attribute.String("state", string(state))))
}
