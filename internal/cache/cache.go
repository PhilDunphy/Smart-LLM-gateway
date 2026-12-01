// Package cache stores LLM responses in Redis so repeated prompts are
// answered in ~1ms for $0.
//
// Phase 1 is an EXACT-match cache on the normalised conversation. Phase 2
// adds a SEMANTIC layer (embed the prompt, nearest-neighbour search in
// Qdrant/Redis vector index, hit if cosine similarity > threshold) behind
// the same Get/Set interface.
package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/api"
)

type Cache struct {
	rdb *redis.Client
	ttl time.Duration
}

func New(rdb *redis.Client, ttl time.Duration) *Cache { return &Cache{rdb: rdb, ttl: ttl} }

// Cacheable: only near-deterministic requests are cached. With a high
// temperature the caller explicitly wants varied answers.
func Cacheable(req *api.ChatRequest) bool {
	return req.Temperature == nil || *req.Temperature <= 0.3
}

// Key normalises whitespace and case so trivial differences still hit.
// The tier is part of the key: a "large" answer is not reused for "small".
func Key(tier string, req *api.ChatRequest) string {
	h := sha256.New()
	h.Write([]byte(tier))
	for _, m := range req.Messages {
		h.Write([]byte{0})
		h.Write([]byte(m.Role))
		h.Write([]byte{0})
		h.Write([]byte(strings.ToLower(strings.Join(strings.Fields(m.Content), " "))))
	}
	return "cache:" + hex.EncodeToString(h.Sum(nil))
}

func (c *Cache) Get(ctx context.Context, key string) (*api.ChatResponse, bool) {
	b, err := c.rdb.Get(ctx, key).Bytes()
	if err != nil {
		return nil, false
	}
	var r api.ChatResponse
	if json.Unmarshal(b, &r) != nil {
		return nil, false
	}
	return &r, true
}

func (c *Cache) Set(ctx context.Context, key string, r *api.ChatResponse) {
	if b, err := json.Marshal(r); err == nil {
		c.rdb.Set(ctx, key, b, c.ttl)
	}
}
