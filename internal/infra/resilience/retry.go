package resilience

import (
	"context"
	"math"
	"math/rand/v2"
	"time"

	"github.com/imrtlDrifter/template/internal/config"
)

type Retry struct {
	cfg config.Retry
}

func NewRetry(cfg config.Retry) Retry {
	return Retry{cfg: cfg}
}

func (r Retry) Delay(attempt int) time.Duration {
	return r.delay(attempt, rand.Float64()) //nolint:gosec // Jitter only spreads retry timing.
}

func (r Retry) delay(attempt int, random float64) time.Duration {
	limit := float64(r.cfg.Max)
	base := min(limit, float64(r.cfg.Initial)*math.Pow(r.cfg.Multiplier, float64(attempt)))
	delay := base * (1 + r.cfg.Jitter*(2*random-1))
	if delay >= limit {
		return r.cfg.Max
	}

	return time.Duration(delay)
}

func (r Retry) Do(ctx context.Context, call func() (after time.Duration, retry bool, err error)) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		after, retry, err := call()
		if err == nil || !retry || attempt+1 >= r.cfg.MaxAttempts {
			return err
		}

		if after < 0 {
			after = r.Delay(attempt)
		}
		if deadline, ok := ctx.Deadline(); ok && after >= time.Until(deadline) {
			return err
		}
		timer := time.NewTimer(after)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
