package tenant

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/config"
)

func TestCreateLookupRevoke(t *testing.T) {
	mr := miniredis.RunT(t)
	s := NewStore(redis.NewClient(&redis.Options{Addr: mr.Addr()}),
		[]config.Tenant{{Name: "file-team", APIKeySHA256: Hash("sk-file")}})
	ctx := context.Background()

	if _, ok := s.Lookup(ctx, "sk-file"); !ok {
		t.Fatal("file tenant not found")
	}
	key, err := s.Create(ctx, "rohini", config.Tenant{RequestsPerMinute: 20}, "signup")
	if err != nil {
		t.Fatal(err)
	}
	tn, ok := s.Lookup(ctx, key)
	if !ok || tn.Name != "rohini" || tn.RequestsPerMinute != 20 {
		t.Fatalf("lookup got %+v %v", tn, ok)
	}
	if _, err := s.Create(ctx, "ROHINI", config.Tenant{}, "signup"); err != ErrExists {
		t.Fatalf("duplicate name should fail, got %v", err)
	}
	if _, err := s.Create(ctx, "file-team", config.Tenant{}, "signup"); err != ErrExists {
		t.Fatalf("file tenant name should be reserved, got %v", err)
	}
	if _, err := s.Create(ctx, "x", config.Tenant{}, "signup"); err != ErrBadName {
		t.Fatalf("short name should fail, got %v", err)
	}
	list, _ := s.List(ctx)
	if len(list) != 2 || list[0].APIKeySHA256 != "" {
		t.Fatalf("list %+v", list)
	}
	if ok, _ := s.Revoke(ctx, "rohini"); !ok {
		t.Fatal("revoke failed")
	}
	if _, ok := s.Lookup(ctx, key); ok {
		t.Fatal("revoked key still works")
	}
}
