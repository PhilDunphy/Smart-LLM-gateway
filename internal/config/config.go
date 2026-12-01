// Package config loads gateway settings from environment variables and two
// JSON files (tenants and providers). JSON keeps the binary dependency-free;
// in Kubernetes these files are mounted from a ConfigMap / Secret.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Tenant struct {
	Name              string `json:"name"`
	APIKeySHA256      string `json:"api_key_sha256"` // never store raw keys
	RequestsPerMinute int    `json:"requests_per_minute"`
	Burst             int    `json:"burst"`
	DailyTokenBudget  int64  `json:"daily_token_budget"`
	Priority          string `json:"priority"`
}

type Provider struct {
	Name         string  `json:"name"`
	Tier         string  `json:"tier"` // "small" or "large"
	BaseURL      string  `json:"base_url"`
	Model        string  `json:"model"`
	CostPer1K    float64 `json:"cost_per_1k_tokens"`
	TimeoutMS    int     `json:"timeout_ms"`
	APIKeyEnv    string  `json:"api_key_env,omitempty"`
	LatencySLOMS int     `json:"latency_slo_ms"`
	// Tasks this model is a specialist for: coding, research, teaching.
	// Empty means a generalist.
	Tasks []string `json:"tasks,omitempty"`
	// NoServerKey is set when api_key_env is configured but empty on this
	// server: the provider is then only used for callers who bring their
	// own key for it.
	NoServerKey bool `json:"-"`
}

// KeyName is the short name users pass their own key under, derived from
// api_key_env: GROQ_API_KEY -> "groq" (header X-Provider-Key-Groq).
// Empty for providers that need no key (local/mock models).
func (p Provider) KeyName() string {
	return strings.ToLower(strings.TrimSuffix(p.APIKeyEnv, "_API_KEY"))
}

// HasTask reports whether the provider declared itself good at task.
func (p Provider) HasTask(task string) bool {
	for _, t := range p.Tasks {
		if t == task {
			return true
		}
	}
	return false
}

type Config struct {
	ListenAddr       string
	RedisURL         string // redis:// or rediss:// (Upstash); wins over RedisAddr
	RedisAddr        string // host:port; if both are empty an embedded Redis is used
	AdminToken       string // enables /admin/tenants when set
	SignupCode       string // enables public /v1/signup when set (invite code)
	MaxOutputTokens  int    // caps max_tokens per request to protect free quotas
	FreeTier         Tenant // limits for self-service signups
	CacheTTL         time.Duration
	Epsilon          float64 // bandit exploration rate
	CostWeight       float64 // how much the bandit penalises expensive providers
	RouterThreshold  float64 // difficulty score at/above which we use the large tier
	InjectionMode    string  // "block" or "flag"
	BreakerThreshold int
	BreakerCooldown  time.Duration
	Tenants          []Tenant
	Providers        []Provider
	Skipped          []string // providers dropped because their key is missing
}

func Load() (*Config, error) {
	c := &Config{
		ListenAddr:      listenAddr(),
		RedisURL:        os.Getenv("REDIS_URL"),
		RedisAddr:       os.Getenv("REDIS_ADDR"),
		AdminToken:      os.Getenv("ADMIN_TOKEN"),
		SignupCode:      os.Getenv("SIGNUP_INVITE_CODE"),
		MaxOutputTokens: envInt("MAX_OUTPUT_TOKENS", 1024),
		FreeTier: Tenant{
			RequestsPerMinute: envInt("FREE_TIER_RPM", 20),
			Burst:             envInt("FREE_TIER_BURST", 5),
			DailyTokenBudget:  int64(envInt("FREE_TIER_DAILY_TOKENS", 50000)),
			Priority:          "low",
		},
		CacheTTL:         time.Duration(envInt("CACHE_TTL_SECONDS", 600)) * time.Second,
		Epsilon:          envFloat("BANDIT_EPSILON", 0.1),
		CostWeight:       envFloat("BANDIT_COST_WEIGHT", 50),
		RouterThreshold:  envFloat("ROUTER_THRESHOLD", 0.5),
		InjectionMode:    env("GUARD_INJECTION_MODE", "block"),
		BreakerThreshold: envInt("BREAKER_FAILURE_THRESHOLD", 5),
		BreakerCooldown:  time.Duration(envInt("BREAKER_COOLDOWN_SECONDS", 15)) * time.Second,
	}
	if err := readJSON(env("TENANTS_FILE", "config/tenants.json"), &c.Tenants); err != nil {
		return nil, err
	}
	if err := readJSON(env("PROVIDERS_FILE", "config/providers.json"), &c.Providers); err != nil {
		return nil, err
	}
	return c, c.validate()
}

// validate fills defaults and marks providers whose API key is missing, so
// one config file works whether you have 1 key or 5. Those providers stay
// available to callers who bring their own key; they are listed in Skipped
// so main can log them.
func (c *Config) validate() error {
	if c.AdminToken == "" && c.SignupCode == "" && len(c.Tenants) == 0 {
		return fmt.Errorf("no tenants configured and no ADMIN_TOKEN / SIGNUP_INVITE_CODE to create them")
	}
	var kept []Provider
	for _, p := range c.Providers {
		if p.Tier != "small" && p.Tier != "large" {
			return fmt.Errorf("provider %q: tier must be small or large", p.Name)
		}
		if p.APIKeyEnv != "" && os.Getenv(p.APIKeyEnv) == "" {
			c.Skipped = append(c.Skipped, p.Name+" (no "+p.APIKeyEnv+")")
			p.NoServerKey = true
		}
		if p.TimeoutMS == 0 {
			p.TimeoutMS = 10000
		}
		if p.LatencySLOMS == 0 {
			p.LatencySLOMS = 2000
		}
		kept = append(kept, p)
	}
	c.Providers = kept
	if len(c.Providers) == 0 {
		return fmt.Errorf("no providers configured")
	}
	return nil
}

func listenAddr() string {
	if v := os.Getenv("LISTEN_ADDR"); v != "" {
		return v
	}
	if p := os.Getenv("PORT"); p != "" { // Render, Fly, Railway, Heroku convention
		return ":" + p
	}
	return ":8080"
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(k), 64); err == nil {
		return v
	}
	return def
}
