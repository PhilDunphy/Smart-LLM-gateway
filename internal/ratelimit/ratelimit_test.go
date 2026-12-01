package ratelimit

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newLimiter(t *testing.T) (*Limiter, *time.Time) {
	mr := miniredis.RunT(t)
	l := New(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	return l, &now
}

func TestTokenBucket(t *testing.T) {
	l, now := newLimiter(t)
	ctx := context.Background()
	// 60/min = 1 per second, burst 3: three pass, the fourth is rejected.
	for i := 0; i < 3; i++ {
		if ok, _, err := l.Allow(ctx, "alpha", 60, 3); err != nil || !ok {
			t.Fatalf("request %d rejected (err=%v)", i, err)
		}
	}
	ok, retry, _ := l.Allow(ctx, "alpha", 60, 3)
	if ok || retry <= 0 || retry > time.Second {
		t.Fatalf("expected rejection with retry<=1s, got ok=%v retry=%v", ok, retry)
	}
	// Other tenants are isolated.
	if ok, _, _ := l.Allow(ctx, "beta", 60, 3); !ok {
		t.Fatal("beta should not be affected by alpha")
	}
	// After one second a token is refilled.
	*now = now.Add(time.Second)
	if ok, _, _ := l.Allow(ctx, "alpha", 60, 3); !ok {
		t.Fatal("expected refill after 1s")
	}
}

func TestBudget(t *testing.T) {
	l, now := newLimiter(t)
	ctx := context.Background()
	_ = l.Spend(ctx, "alpha", 120)
	_ = l.Spend(ctx, "alpha", 30)
	if used, _ := l.BudgetUsed(ctx, "alpha"); used != 150 {
		t.Fatalf("used=%d", used)
	}
	*now = now.Add(24 * time.Hour) // new UTC day resets the budget
	if used, _ := l.BudgetUsed(ctx, "alpha"); used != 0 {
		t.Fatalf("budget did not reset, used=%d", used)
	}
}
