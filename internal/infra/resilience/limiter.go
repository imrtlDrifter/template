package resilience

import (
	"sync"
	"time"
)

type Limiter struct {
	last   time.Time
	mu     sync.Mutex
	rps    float64
	burst  float64
	tokens float64
}

func NewLimiter(rps float64, burst int) *Limiter {
	return &Limiter{last: time.Now(), rps: rps, burst: float64(burst), tokens: float64(burst)}
}

func (l *Limiter) Allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	l.tokens = min(l.burst, l.tokens+now.Sub(l.last).Seconds()*l.rps)
	l.last = now
	if l.tokens < 1 {
		return false
	}

	l.tokens--
	return true
}
