// Package config loads gateway settings from environment variables and two
// JSON files (tenants and providers). JSON keeps the binary dependency-free;
// in Kubernetes these files are mounted from a ConfigMap / Secret.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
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
}

type Config struct {
	ListenAddr       string
	RedisAddr        string
	CacheTTL         time.Duration
	Epsilon          float64 // bandit exploration rate
	CostWeight       float64 // how much the bandit penalises expensive providers
	RouterThreshold  float64 // difficulty score at/above which we use the large tier
	InjectionMode    string  // "block" or "flag"
	BreakerThreshold int
	BreakerCooldown  time.Duration
	Tenants          []Tenant
	Providers        []Provider
}

func Load() (*Config, error) {
	c := &Config{
		ListenAddr:       env("LISTEN_ADDR", ":8080"),
		RedisAddr:        env("REDIS_ADDR", "localhost:6379"),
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

func (c *Config) validate() error {
	if len(c.Tenants) == 0 {
		return fmt.Errorf("no tenants configured")
	}
	tiers := map[string]int{}
	for i, p := range c.Providers {
		if p.Tier != "small" && p.Tier != "large" {
			return fmt.Errorf("provider %q: tier must be small or large", p.Name)
		}
		if p.TimeoutMS == 0 {
			c.Providers[i].TimeoutMS = 10000
		}
		if p.LatencySLOMS == 0 {
			c.Providers[i].LatencySLOMS = 2000
		}
		tiers[p.Tier]++
	}
	if tiers["small"] == 0 || tiers["large"] == 0 {
		return fmt.Errorf("need at least one small and one large provider")
	}
	return nil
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
