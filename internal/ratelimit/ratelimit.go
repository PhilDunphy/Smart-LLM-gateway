// Package ratelimit enforces two per-tenant limits in Redis:
//
//  1. A token bucket on REQUESTS (smooths bursts, protects providers).
//  2. A daily budget on LLM TOKENS (protects the bill).
//
// Both live in Redis so the limits hold across every gateway replica.
// The token bucket runs as a Lua script so read-modify-write is atomic:
// two replicas can never both spend the last token.
package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

var bucketScript = redis.NewScript(`
local key   = KEYS[1]
local rate  = tonumber(ARGV[1])   -- tokens refilled per second
local burst = tonumber(ARGV[2])   -- bucket size
local now   = tonumber(ARGV[3])   -- unix ms
local cost  = tonumber(ARGV[4])
local data  = redis.call('HMGET', key, 'tokens', 'ts')
local tokens = tonumber(data[1])
local ts     = tonumber(data[2])
if tokens == nil then tokens = burst; ts = now end
local elapsed = math.max(0, now - ts) / 1000
tokens = math.min(burst, tokens + elapsed * rate)
local allowed, retry = 0, 0
if tokens >= cost then
  tokens = tokens - cost
  allowed = 1
else
  retry = math.ceil((cost - tokens) / rate * 1000)
end
redis.call('HSET', key, 'tokens', tostring(tokens), 'ts', tostring(now))
redis.call('PEXPIRE', key, math.ceil(burst / rate * 1000) + 1000)
return {allowed, retry}
`)

type Limiter struct {
	rdb *redis.Client
	now func() time.Time
}

func New(rdb *redis.Client) *Limiter { return &Limiter{rdb: rdb, now: time.Now} }

// Allow takes one request token from the tenant's bucket. retryAfter is how
// long until a token is available when the request is rejected.
func (l *Limiter) Allow(ctx context.Context, tenant string, perMinute, burst int) (ok bool, retryAfter time.Duration, err error) {
	if perMinute <= 0 {
		return true, 0, nil
	}
	if burst <= 0 {
		burst = perMinute
	}
	rate := float64(perMinute) / 60.0
	res, err := bucketScript.Run(ctx, l.rdb, []string{"rl:" + tenant},
		rate, burst, l.now().UnixMilli(), 1).Int64Slice()
	if err != nil {
		return false, 0, err
	}
	return res[0] == 1, time.Duration(res[1]) * time.Millisecond, nil
}

func budgetKey(tenant string, t time.Time) string {
	return fmt.Sprintf("budget:%s:%s", tenant, t.UTC().Format("2006-01-02"))
}

// BudgetUsed returns how many LLM tokens the tenant has spent today (UTC).
func (l *Limiter) BudgetUsed(ctx context.Context, tenant string) (int64, error) {
	v, err := l.rdb.Get(ctx, budgetKey(tenant, l.now())).Int64()
	if err == redis.Nil {
		return 0, nil
	}
	return v, err
}

// Spend adds tokens to today's counter. The key expires after 48h so Redis
// cleans itself up.
func (l *Limiter) Spend(ctx context.Context, tenant string, tokens int) error {
	k := budgetKey(tenant, l.now())
	pipe := l.rdb.TxPipeline()
	pipe.IncrBy(ctx, k, int64(tokens))
	pipe.Expire(ctx, k, 48*time.Hour)
	_, err := pipe.Exec(ctx)
	return err
}
