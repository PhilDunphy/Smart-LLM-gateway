package provider

import (
	"testing"
	"time"
)

func TestBreakerLifecycle(t *testing.T) {
	now := time.Unix(0, 0)
	b := NewBreaker(3, 10*time.Second)
	b.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		if !b.Allow() {
			t.Fatal("closed breaker should allow")
		}
		b.Failure()
	}
	if b.State() != Open || b.Allow() {
		t.Fatal("should be open after 3 failures")
	}
	now = now.Add(11 * time.Second)
	if b.State() != HalfOpen {
		t.Fatal("should be half-open after cooldown")
	}
	if !b.Allow() {
		t.Fatal("half-open should allow one probe")
	}
	if b.Allow() {
		t.Fatal("half-open should allow ONLY one probe")
	}
	b.Failure()
	if b.State() != Open {
		t.Fatal("failed probe should re-open")
	}
	now = now.Add(11 * time.Second)
	b.Allow()
	b.Success()
	if b.State() != Closed {
		t.Fatal("successful probe should close")
	}
}
