package config

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

type Retry struct {
	Initial     time.Duration
	Max         time.Duration
	MaxAttempts int
	Multiplier  float64
	Jitter      float64
}

type PushProtection struct {
	CircuitOpenFor   time.Duration
	CircuitFailures  int
	CircuitSuccesses int
	RateBurst        int
	RateRPS          float64
}

type Cache struct {
	TTL        time.Duration
	MaxEntries int
	Shards     int
}

func (l *envLoader) decimal(name, fallback string, min, max float64) float64 {
	value := l.string(name, fallback)
	if l.err != nil {
		return 0
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < min || n > max {
		l.err = fmt.Errorf("%s must be a finite number in [%g, %g]", name, min, max)
	}
	return n
}
