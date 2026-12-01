package provider

import (
	"sync"
	"time"
)

// Breaker is a classic three-state circuit breaker.
//
//	CLOSED    normal; count consecutive failures
//	OPEN      after `threshold` failures: fail fast for `cooldown`, so we stop
//	          hammering a dead provider and stop making users wait on it
//	HALF-OPEN after cooldown: let ONE trial request through; success closes
//	          the circuit, failure re-opens it
//
// It is in-memory per replica on purpose: each pod judges provider health
// from its own vantage point and needs no network hop to decide.
type Breaker struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	failures  int
	openUntil time.Time
	trial     bool
	now       func() time.Time
}

const (
	Closed   = 0
	HalfOpen = 1
	Open     = 2
)

func NewBreaker(threshold int, cooldown time.Duration) *Breaker {
	return &Breaker{threshold: threshold, cooldown: cooldown, now: time.Now}
}

func (b *Breaker) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failures < b.threshold {
		return true
	}
	if b.now().Before(b.openUntil) || b.trial {
		return false
	}
	b.trial = true // half-open: exactly one probe
	return true
}

func (b *Breaker) Success() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures, b.trial = 0, false
}

func (b *Breaker) Failure() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	b.trial = false
	if b.failures >= b.threshold {
		b.openUntil = b.now().Add(b.cooldown)
	}
}

func (b *Breaker) State() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.failures < b.threshold:
		return Closed
	case b.now().Before(b.openUntil):
		return Open
	default:
		return HalfOpen
	}
}
