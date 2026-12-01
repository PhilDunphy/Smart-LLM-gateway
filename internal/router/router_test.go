package router

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/api"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/config"
)

func TestClassifierEasyVsHard(t *testing.T) {
	easy := Classify([]api.Message{{Role: "user", Content: "What is 2+2?"}})
	hard := Classify([]api.Message{{Role: "user", Content: "Explain step by step why this Go code deadlocks and design a fix:\n```go\nfunc main() { ch := make(chan int); ch <- 1 }\n```"}})
	if Tier("auto", easy, 0.5) != "small" {
		t.Fatalf("easy prompt routed large: %+v", easy)
	}
	if Tier("auto", hard, 0.5) != "large" {
		t.Fatalf("hard prompt routed small: %+v", hard)
	}
	if Tier("large", easy, 0.5) != "large" {
		t.Fatal("explicit tier should win")
	}
}

func TestBanditLearnsBetterProvider(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	b := NewBandit(rdb, 0, 0) // no exploration, no cost weight: pure quality
	ctx := context.Background()
	ps := []config.Provider{{Name: "a"}, {Name: "b"}}
	for i := 0; i < 10; i++ {
		_ = b.Update(ctx, "general", "a", 0.3)
		_ = b.Update(ctx, "general", "b", 0.9)
	}
	ranked, _ := b.Rank(ctx, "general", ps)
	if ranked[0].Name != "b" {
		t.Fatalf("expected b first, got %s", ranked[0].Name)
	}
}

func TestBanditPenalisesCost(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	b := NewBandit(rdb, 0, 50)
	ctx := context.Background()
	ps := []config.Provider{{Name: "pricey", CostPer1K: 0.01}, {Name: "cheap", CostPer1K: 0}}
	for i := 0; i < 10; i++ {
		_ = b.Update(ctx, "general", "pricey", 0.9)
		_ = b.Update(ctx, "general", "cheap", 0.8)
	}
	ranked, _ := b.Rank(ctx, "general", ps)
	if ranked[0].Name != "cheap" {
		t.Fatalf("slightly better but 0.5 value-points pricier should lose, got %s", ranked[0].Name)
	}
}
