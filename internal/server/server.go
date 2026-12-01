// Package server wires the pipeline together. Every chat request flows:
//
//	auth -> rate limit -> budget -> guardrails -> router -> cache
//	     -> provider (bandit order, retries, circuit breaker, failover)
//	     -> accounting (budget, metrics, cache fill)
package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	mrand "math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/api"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/cache"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/config"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/guard"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/metrics"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/provider"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/ratelimit"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/router"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/tenant"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/web"
)

type Server struct {
	cfg      *config.Config
	rdb      *redis.Client
	limiter  *ratelimit.Limiter
	cache    *cache.Cache
	bandit   *router.Bandit
	clients  map[string]*provider.Client
	byTier   map[string][]config.Provider
	tenants  *tenant.Store
	largeRef float64 // cheapest large-tier price, baseline for "saved $"
	log      *slog.Logger
}

func New(cfg *config.Config, rdb *redis.Client, log *slog.Logger) *Server {
	s := &Server{
		cfg: cfg, rdb: rdb, log: log,
		limiter:  ratelimit.New(rdb),
		cache:    cache.New(rdb, cfg.CacheTTL),
		bandit:   router.NewBandit(rdb, cfg.Epsilon, cfg.CostWeight),
		clients:  map[string]*provider.Client{},
		byTier:   map[string][]config.Provider{},
		tenants:  tenant.NewStore(rdb, cfg.Tenants),
		largeRef: math.MaxFloat64,
	}
	for _, p := range cfg.Providers {
		s.clients[p.Name] = provider.NewClient(p, provider.NewBreaker(cfg.BreakerThreshold, cfg.BreakerCooldown))
		s.byTier[p.Tier] = append(s.byTier[p.Tier], p)
		if p.Tier == "large" && p.CostPer1K < s.largeRef {
			s.largeRef = p.CostPer1K
		}
	}
	if s.largeRef == math.MaxFloat64 { // no large tier configured
		s.largeRef = 0
	}
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", s.chat)
	mux.HandleFunc("POST /v1/feedback", s.feedback)
	mux.HandleFunc("GET /v1/models", s.models)
	mux.HandleFunc("GET /v1/router/stats", s.stats)
	mux.HandleFunc("GET /v1/info", s.info)
	mux.HandleFunc("POST /v1/signup", s.signup)
	mux.HandleFunc("GET /admin/tenants", s.adminList)
	mux.HandleFunc("POST /admin/tenants", s.adminCreate)
	mux.HandleFunc("DELETE /admin/tenants/{name}", s.adminRevoke)
	mux.Handle("GET /{$}", web.Handler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /readyz", s.ready)
	mux.Handle("GET /metrics", promhttp.Handler())
	return s.recoverer(mux)
}

// WatchBreakers exports circuit-breaker state as a gauge for dashboards/alerts.
func (s *Server) WatchBreakers(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		for name, c := range s.clients {
			metrics.CircuitState.WithLabelValues(name).Set(float64(c.Breaker.State()))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	reqID := newID()
	w.Header().Set("X-Request-ID", reqID)
	ctx := r.Context()

	t, ok := s.auth(r)
	if !ok {
		writeErr(w, 401, "invalid_api_key", "missing or invalid API key")
		return
	}

	var req api.ChatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, 400, "invalid_request", "body must be a JSON chat completion request")
		return
	}
	if len(req.Messages) == 0 {
		writeErr(w, 400, "invalid_request", "messages must not be empty")
		return
	}
	if req.Stream {
		writeErr(w, 400, "unsupported", "streaming is planned for phase 2; send stream=false")
		return
	}

	if req.MaxTokens <= 0 || req.MaxTokens > s.cfg.MaxOutputTokens {
		req.MaxTokens = s.cfg.MaxOutputTokens // protects free-tier quotas
	}

	// 1. Rate limit. If Redis is down we FAIL OPEN: a brief window without
	// limits is better than a full outage of every team's AI features.
	allowed, retry, err := s.limiter.Allow(ctx, t.Name, t.RequestsPerMinute, t.Burst)
	if err != nil {
		s.log.Warn("rate limiter unavailable, failing open", "err", err)
	} else if !allowed {
		metrics.Rejected.WithLabelValues(t.Name, "rate_limit").Inc()
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(retry.Seconds()))))
		writeErr(w, 429, "rate_limited", fmt.Sprintf("tenant %s exceeded %d req/min", t.Name, t.RequestsPerMinute))
		return
	}

	// Bring-your-own-key: callers may attach their own provider keys as
	// X-Provider-Key-<Name> headers. They are used for this request only,
	// never stored or logged, and calls made with them don't touch the
	// tenant's budget (the caller pays their own provider).
	keys := s.userKeys(r)

	// 2. Daily token budget. Over budget with own keys = keep going, but
	// only on providers the caller has a key for.
	ownKeysOnly := false
	if t.DailyTokenBudget > 0 {
		if used, err := s.limiter.BudgetUsed(ctx, t.Name); err == nil && used >= t.DailyTokenBudget {
			if len(keys) == 0 {
				metrics.Rejected.WithLabelValues(t.Name, "budget").Inc()
				writeErr(w, 429, "budget_exceeded", fmt.Sprintf("daily token budget of %d used up; add your own provider key to keep going", t.DailyTokenBudget))
				return
			}
			ownKeysOnly = true
		}
	}

	// 3. Guardrails (redacts PII in place before anything leaves the gateway).
	g := guard.Check(req.Messages)
	for kind, n := range g.Redactions {
		metrics.Guardrail.WithLabelValues("pii_" + kind).Add(float64(n))
		w.Header().Add("X-Guardrail-Redacted", kind)
	}
	if g.Injection {
		metrics.Guardrail.WithLabelValues("prompt_injection").Inc()
		if s.cfg.InjectionMode == "block" {
			metrics.Rejected.WithLabelValues(t.Name, "prompt_injection").Inc()
			writeErr(w, 400, "prompt_injection", "request blocked by guardrail: \""+g.Reason+"\"")
			return
		}
		w.Header().Set("X-Guardrail-Flag", "prompt_injection")
	}

	// 4. Route: difficulty picks the tier, task type picks the specialists.
	f := router.Classify(req.Messages)
	tier := router.Tier(req.Model, f, s.cfg.RouterThreshold)
	task, forcedTask := router.ForcedTask(req.Model)
	if !forcedTask {
		task, _ = router.ClassifyTask(req.Messages)
	}
	forced := req.Model == "small" || req.Model == "large" || forcedTask
	metrics.Difficulty.Observe(f.Score)
	metrics.RouterDecisions.WithLabelValues(tier, task, strconv.FormatBool(forced)).Inc()
	w.Header().Set("X-Gateway-Tier", tier)
	w.Header().Set("X-Gateway-Task", task)
	w.Header().Set("X-Gateway-Difficulty", strconv.FormatFloat(f.Score, 'f', 2, 64))

	// 5. Cache.
	var ckey string
	if cache.Cacheable(&req) {
		ckey = cache.Key(tier, &req)
		if hit, ok := s.cache.Get(ctx, ckey); ok {
			metrics.Cache.WithLabelValues("hit").Inc()
			metrics.Requests.WithLabelValues(t.Name, tier, "cache", "200").Inc()
			metrics.SavedUSD.WithLabelValues(t.Name, "cache").Add(float64(hit.Usage.TotalTokens) / 1000 * s.largeRef)
			metrics.Latency.WithLabelValues(tier, "hit").Observe(time.Since(start).Seconds())
			hit.ID = reqID
			w.Header().Set("X-Cache", "HIT")
			writeJSON(w, 200, hit)
			return
		}
		metrics.Cache.WithLabelValues("miss").Inc()
	}

	// 6. Call providers.
	resp, p, byok, err := s.callWithFailover(ctx, task, tier, req, keys, ownKeysOnly)
	if err != nil {
		metrics.Requests.WithLabelValues(t.Name, tier, "none", "503").Inc()
		s.log.Error("all providers failed", "req", reqID, "tier", tier, "err", err)
		writeErr(w, 503, "providers_unavailable", "all model providers failed; try again shortly")
		return
	}

	// 7. Accounting.
	tokens := resp.Usage.TotalTokens
	if tokens == 0 {
		tokens = estimateTokens(req, resp)
		resp.Usage.TotalTokens = tokens
	}
	if !byok {
		if err := s.limiter.Spend(ctx, t.Name, tokens); err != nil {
			s.log.Warn("budget accounting failed", "err", err)
		}
	}
	metrics.Tokens.WithLabelValues(t.Name, p.Name, "prompt").Add(float64(resp.Usage.PromptTokens))
	metrics.Tokens.WithLabelValues(t.Name, p.Name, "completion").Add(float64(resp.Usage.CompletionTokens))
	if !byok { // own-key spend is the caller's, not ours
		metrics.CostUSD.WithLabelValues(t.Name, p.Name).Add(float64(tokens) / 1000 * p.CostPer1K)
	}
	if saved := float64(tokens) / 1000 * (s.largeRef - p.CostPer1K); saved > 0 {
		metrics.SavedUSD.WithLabelValues(t.Name, "routing").Add(saved)
	}
	metrics.Requests.WithLabelValues(t.Name, tier, p.Name, "200").Inc()
	metrics.Latency.WithLabelValues(tier, "miss").Observe(time.Since(start).Seconds())

	s.rdb.Set(ctx, "reqmeta:"+reqID, t.Name+"|"+task+"|"+p.Name, time.Hour) // for /v1/feedback
	if ckey != "" {
		s.cache.Set(ctx, ckey, resp)
	}

	resp.ID = reqID
	w.Header().Set("X-Gateway-Provider", p.Name)
	if p.Tier != tier {
		w.Header().Set("X-Gateway-Failover-Tier", p.Tier)
	}
	w.Header().Set("X-Gateway-Specialist", strconv.FormatBool(p.HasTask(task)))
	if byok {
		w.Header().Set("X-Gateway-Key", "own")
	} else {
		w.Header().Set("X-Gateway-Key", "gateway")
	}
	if ckey != "" {
		w.Header().Set("X-Cache", "MISS")
	}
	s.log.Info("chat", "req", reqID, "tenant", t.Name, "tier", tier, "task", task, "provider", p.Name, "own_key", byok,
		"difficulty", f.Score, "tokens", tokens, "ms", time.Since(start).Milliseconds())
	writeJSON(w, 200, resp)
}

// candidates orders every provider for this request:
//
//  1. specialists for the task in the chosen tier (bandit-ranked)
//  2. the other providers in that tier
//  3. specialists in the other tier
//  4. everyone else
//
// So a coding prompt reaches a coding model first, but the request still
// succeeds if every coding model is down.
//
// Providers the request can't authenticate to are left out: no server key
// and no caller key, or (ownKeysOnly) no caller key. Within each group,
// providers the caller brought a key for go first, so their own quota is
// used before the shared one.
func (s *Server) candidates(ctx context.Context, task, tier string, keys map[string]string, ownKeysOnly bool) []config.Provider {
	var out []config.Provider
	add := func(ps []config.Provider) {
		ranked, _ := s.bandit.Rank(ctx, task, ps)
		var own, shared []config.Provider
		for _, p := range ranked {
			if keys[p.KeyName()] != "" && p.KeyName() != "" {
				own = append(own, p)
			} else {
				shared = append(shared, p)
			}
		}
		out = append(append(out, own...), shared...)
	}
	for _, t := range []string{tier, otherTier(tier)} {
		var spec, rest []config.Provider
		for _, p := range s.byTier[t] {
			hasOwn := p.KeyName() != "" && keys[p.KeyName()] != ""
			if (p.NoServerKey || ownKeysOnly) && !hasOwn {
				continue
			}
			if p.HasTask(task) {
				spec = append(spec, p)
			} else {
				rest = append(rest, p)
			}
		}
		add(spec)
		add(rest)
	}
	return out
}

// callWithFailover tries candidates in order. Each provider gets up to 2
// attempts with jittered exponential backoff; providers whose circuit is
// open are skipped instantly.
func (s *Server) callWithFailover(ctx context.Context, task, tier string, req api.ChatRequest, keys map[string]string, ownKeysOnly bool) (*api.ChatResponse, config.Provider, bool, error) {
	cands := s.candidates(ctx, task, tier, keys, ownKeysOnly)

	lastErr := errors.New("no provider available (all circuits open, or no key for any provider)")
	for i, p := range cands {
		c := s.clients[p.Name]
		userKey := ""
		if p.KeyName() != "" {
			userKey = keys[p.KeyName()]
		}
		if !c.Breaker.Allow() {
			metrics.ProviderAttempts.WithLabelValues(p.Name, "circuit_open").Inc()
			continue
		}
		for attempt := 0; attempt < 2; attempt++ {
			if attempt > 0 {
				backoff := time.Duration(100*(1<<attempt)+mrand.IntN(100)) * time.Millisecond
				select {
				case <-ctx.Done():
					return nil, p, false, ctx.Err()
				case <-time.After(backoff):
				}
			}
			t0 := time.Now()
			resp, err := c.Chat(ctx, req, userKey)
			if err == nil {
				c.Breaker.Success()
				metrics.ProviderAttempts.WithLabelValues(p.Name, "ok").Inc()
				// Implicit reward: success within SLO = 1, slow success = 0.5.
				// Explicit user feedback (/v1/feedback) adds quality signal on top.
				reward := 1.0
				if time.Since(t0) > time.Duration(p.LatencySLOMS)*time.Millisecond {
					reward = 0.5
				}
				_ = s.bandit.Update(ctx, task, p.Name, reward)
				if i > 0 {
					metrics.Failovers.WithLabelValues(tier, p.Tier).Inc()
				}
				return resp, p, userKey != "", nil
			}
			lastErr = err
			c.Breaker.Failure()
			metrics.ProviderAttempts.WithLabelValues(p.Name, "error").Inc()
			s.log.Warn("provider call failed", "provider", p.Name, "attempt", attempt, "err", err)
			if !provider.IsRetryable(err) || ctx.Err() != nil || !c.Breaker.Allow() {
				break
			}
		}
		_ = s.bandit.Update(ctx, task, p.Name, 0)
	}
	return nil, config.Provider{}, false, lastErr
}

// userKeys reads X-Provider-Key-<Name> headers for configured providers.
func (s *Server) userKeys(r *http.Request) map[string]string {
	keys := map[string]string{}
	for _, p := range s.cfg.Providers {
		name := p.KeyName()
		if name == "" {
			continue
		}
		if v := strings.TrimSpace(r.Header.Get("X-Provider-Key-" + name)); v != "" && len(v) < 512 {
			keys[name] = v
		}
	}
	return keys
}

func (s *Server) feedback(w http.ResponseWriter, r *http.Request) {
	t, ok := s.auth(r)
	if !ok {
		writeErr(w, 401, "invalid_api_key", "missing or invalid API key")
		return
	}
	var fb api.FeedbackRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&fb); err != nil || fb.Score < 0 || fb.Score > 1 {
		writeErr(w, 400, "invalid_request", "need request_id and score between 0 and 1")
		return
	}
	meta, err := s.rdb.Get(r.Context(), "reqmeta:"+fb.RequestID).Result()
	parts := strings.Split(meta, "|")
	if err != nil || len(parts) != 3 || parts[0] != t.Name {
		writeErr(w, 404, "not_found", "unknown or expired request_id")
		return
	}
	task, prov := parts[1], parts[2]
	_ = s.bandit.Update(r.Context(), task, prov, fb.Score)
	metrics.Feedback.WithLabelValues(prov).Observe(fb.Score)
	writeJSON(w, 202, map[string]string{"status": "recorded", "provider": prov, "task": task})
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.auth(r); !ok {
		writeErr(w, 401, "invalid_api_key", "missing or invalid API key")
		return
	}
	out := map[string]any{}
	for _, task := range router.Tasks {
		tiers := map[string]any{}
		for tier, ps := range s.byTier {
			arms := s.bandit.Stats(r.Context(), task, ps)
			rows := make([]map[string]any, len(arms))
			for i, a := range arms {
				rows[i] = map[string]any{
					"provider": a.Provider, "pulls": a.Pulls, "mean_reward": round(a.Mean),
					"value": round(a.Value), "specialist": ps[i].HasTask(task),
					"circuit": []string{"closed", "half-open", "open"}[s.clients[a.Provider].Breaker.State()],
				}
			}
			tiers[tier] = rows
		}
		out[task] = tiers
	}
	writeJSON(w, 200, out)
}

func (s *Server) models(w http.ResponseWriter, _ *http.Request) {
	data := []map[string]string{}
	for _, id := range []string{"auto", "small", "large", "coding", "research", "teaching", "general"} {
		data = append(data, map[string]string{"id": id, "object": "model", "owned_by": "smart-llm-gateway"})
	}
	writeJSON(w, 200, map[string]any{"object": "list", "data": data})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	if err := s.rdb.Ping(ctx).Err(); err != nil {
		http.Error(w, "redis unavailable", 503)
		return
	}
	w.Write([]byte("ready"))
}

func (s *Server) auth(r *http.Request) (config.Tenant, bool) {
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if key == "" {
		key = r.Header.Get("X-API-Key")
	}
	if key == "" {
		return config.Tenant{}, false
	}
	return s.tenants.Lookup(r.Context(), key)
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.log.Error("panic", "err", v, "path", r.URL.Path)
				writeErr(w, 500, "internal_error", "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func otherTier(t string) string {
	if t == "small" {
		return "large"
	}
	return "small"
}

func estimateTokens(req api.ChatRequest, resp *api.ChatResponse) int {
	n := 0
	for _, m := range req.Messages {
		n += len(m.Content)
	}
	for _, c := range resp.Choices {
		n += len(c.Message.Content)
	}
	return n/4 + 1 // ~4 chars per token for English
}

func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "req_" + hex.EncodeToString(b)
}

func round(f float64) float64 { return math.Round(f*1000) / 1000 }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, typ, msg string) {
	writeJSON(w, code, api.ErrorBody{Error: api.ErrorDetail{Message: msg, Type: typ, Code: typ}})
}
