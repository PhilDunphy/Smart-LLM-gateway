// Package tenant manages API keys. Tenants come from two places:
//
//   - the static JSON file (handy for local demos and GitOps), and
//   - Redis, for keys created at runtime by an admin or by self-service
//     signup.
//
// Only SHA-256 hashes of keys are stored. The raw key is shown exactly once,
// when it is created, like GitHub or OpenAI tokens.
package tenant

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/config"
)

const (
	byKey  = "tenants:bykey"  // sha256(key) -> tenant JSON
	byName = "tenants:byname" // name -> sha256(key)
)

var (
	ErrExists  = errors.New("tenant name already taken")
	ErrBadName = errors.New("name must be 3-32 chars: letters, digits, - or _")
	nameRe     = regexp.MustCompile(`^[a-zA-Z0-9_-]{3,32}$`)
)

type Record struct {
	config.Tenant
	CreatedAt time.Time `json:"created_at"`
	Source    string    `json:"source"` // file, admin, signup
}

type Store struct {
	rdb    *redis.Client
	static map[string]config.Tenant
}

func NewStore(rdb *redis.Client, fileTenants []config.Tenant) *Store {
	s := &Store{rdb: rdb, static: map[string]config.Tenant{}}
	for _, t := range fileTenants {
		s.static[strings.ToLower(t.APIKeySHA256)] = t
	}
	return s
}

func Hash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func (s *Store) Lookup(ctx context.Context, rawKey string) (config.Tenant, bool) {
	h := Hash(rawKey)
	if t, ok := s.static[h]; ok {
		return t, true
	}
	b, err := s.rdb.HGet(ctx, byKey, h).Bytes()
	if err != nil {
		return config.Tenant{}, false
	}
	var r Record
	if json.Unmarshal(b, &r) != nil {
		return config.Tenant{}, false
	}
	return r.Tenant, true
}

// Create makes a tenant with the given limits and returns its raw API key.
func (s *Store) Create(ctx context.Context, name string, limits config.Tenant, source string) (string, error) {
	if !nameRe.MatchString(name) {
		return "", ErrBadName
	}
	for _, t := range s.static {
		if strings.EqualFold(t.Name, name) {
			return "", ErrExists
		}
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	key := "sk-" + hex.EncodeToString(raw)
	h := Hash(key)
	ok, err := s.rdb.HSetNX(ctx, byName, strings.ToLower(name), h).Result()
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrExists
	}
	limits.Name = name
	limits.APIKeySHA256 = h
	b, _ := json.Marshal(Record{Tenant: limits, CreatedAt: time.Now().UTC(), Source: source})
	if err := s.rdb.HSet(ctx, byKey, h, b).Err(); err != nil {
		s.rdb.HDel(ctx, byName, strings.ToLower(name))
		return "", err
	}
	return key, nil
}

func (s *Store) List(ctx context.Context) ([]Record, error) {
	out := []Record{}
	for _, t := range s.static {
		out = append(out, Record{Tenant: t, Source: "file"})
	}
	all, err := s.rdb.HGetAll(ctx, byKey).Result()
	if err != nil {
		return out, err
	}
	for _, v := range all {
		var r Record
		if json.Unmarshal([]byte(v), &r) == nil {
			out = append(out, r)
		}
	}
	for i := range out {
		out[i].APIKeySHA256 = "" // never expose hashes either
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Revoke deletes a runtime tenant. File tenants are revoked by editing the file.
func (s *Store) Revoke(ctx context.Context, name string) (bool, error) {
	h, err := s.rdb.HGet(ctx, byName, strings.ToLower(name)).Result()
	if err == redis.Nil {
		return false, nil
	} else if err != nil {
		return false, err
	}
	pipe := s.rdb.TxPipeline()
	pipe.HDel(ctx, byKey, h)
	pipe.HDel(ctx, byName, strings.ToLower(name))
	_, err = pipe.Exec(ctx)
	return err == nil, err
}
