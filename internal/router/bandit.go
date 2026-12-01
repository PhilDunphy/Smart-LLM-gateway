package router

import (
	"context"
	"math/rand/v2"
	"sort"
	"strconv"

	"github.com/redis/go-redis/v9"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/config"
)

// Bandit is an epsilon-greedy multi-armed bandit over providers.
//
//   - Exploit (1-epsilon of the time): pick the provider with the best
//     value = mean quality reward - costWeight * cost per 1k tokens.
//   - Explore (epsilon of the time): put a random provider first, so a
//     provider that got unlucky early still gets a fair chance later.
//
// Stats live in Redis, not memory, so every gateway replica learns from the
// traffic of all replicas and nothing is lost on a pod restart.
type Bandit struct {
	rdb        *redis.Client
	epsilon    float64
	costWeight float64
}

type ArmStats struct {
	Provider string  `json:"provider"`
	Pulls    float64 `json:"pulls"`
	Mean     float64 `json:"mean_reward"`
	Value    float64 `json:"value"`
}

func NewBandit(rdb *redis.Client, epsilon, costWeight float64) *Bandit {
	return &Bandit{rdb: rdb, epsilon: epsilon, costWeight: costWeight}
}

// Stats are kept per (task, provider): a model can be great at coding and
// mediocre at teaching, so it gets a separate score for each.
func key(task, p string) string { return "bandit:" + task + ":" + p }

// Rank returns the providers ordered best-first. Callers try them in order,
// which doubles as the failover order.
func (b *Bandit) Rank(ctx context.Context, task string, ps []config.Provider) ([]config.Provider, []ArmStats) {
	stats := b.Stats(ctx, task, ps)
	idx := make([]int, len(ps))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, c int) bool { return stats[idx[a]].Value > stats[idx[c]].Value })
	if len(idx) > 1 && rand.Float64() < b.epsilon {
		j := rand.IntN(len(idx))
		idx[0], idx[j] = idx[j], idx[0]
	}
	out := make([]config.Provider, len(ps))
	for i, j := range idx {
		out[i] = ps[j]
	}
	return out, stats
}

func (b *Bandit) Stats(ctx context.Context, task string, ps []config.Provider) []ArmStats {
	pipe := b.rdb.Pipeline()
	cmds := make([]*redis.SliceCmd, len(ps))
	for i, p := range ps {
		cmds[i] = pipe.HMGet(ctx, key(task, p.Name), "pulls", "reward")
	}
	_, _ = pipe.Exec(ctx) // on Redis failure every arm looks new: still safe
	out := make([]ArmStats, len(ps))
	for i, p := range ps {
		var pulls, reward float64
		if vals, err := cmds[i].Result(); err == nil {
			pulls = toF(vals[0])
			reward = toF(vals[1])
		}
		mean := 1.0 // optimistic start: untried providers get tried
		if pulls > 0 {
			mean = reward / pulls
		}
		out[i] = ArmStats{Provider: p.Name, Pulls: pulls, Mean: mean, Value: mean - b.costWeight*p.CostPer1K}
	}
	return out
}

// Update records one observed reward in [0,1] for a provider.
func (b *Bandit) Update(ctx context.Context, task, provider string, reward float64) error {
	pipe := b.rdb.TxPipeline()
	pipe.HIncrByFloat(ctx, key(task, provider), "pulls", 1)
	pipe.HIncrByFloat(ctx, key(task, provider), "reward", reward)
	_, err := pipe.Exec(ctx)
	return err
}

func toF(v any) float64 {
	s, ok := v.(string)
	if !ok {
		return 0
	}
	f, _ := strconv.ParseFloat(s, 64)
	return f
}
