// Package metrics defines the Prometheus metrics behind the Grafana
// dashboard: cost per team, cache hit rate, p95 latency, router decisions,
// provider health and guardrail activity.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	Requests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_requests_total", Help: "Chat requests by outcome.",
	}, []string{"tenant", "tier", "provider", "status"})

	Latency = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name: "gateway_request_duration_seconds", Help: "End-to-end gateway latency.",
		Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2, 4, 8, 16},
	}, []string{"tier", "cache"})

	Tokens = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_tokens_total", Help: "LLM tokens consumed.",
	}, []string{"tenant", "provider", "kind"})

	CostUSD = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_cost_usd_total", Help: "Estimated spend in USD.",
	}, []string{"tenant", "provider"})

	SavedUSD = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_saved_usd_total", Help: "Estimated USD saved vs always using the large tier.",
	}, []string{"tenant", "reason"})

	Cache = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_cache_requests_total", Help: "Cache lookups.",
	}, []string{"result"})

	RouterDecisions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_router_decisions_total", Help: "Tier and task chosen by the router.",
	}, []string{"tier", "task", "forced"})

	Difficulty = promauto.NewHistogram(prometheus.HistogramOpts{
		Name: "gateway_router_difficulty_score", Help: "Classifier difficulty score.",
		Buckets: prometheus.LinearBuckets(0, 0.1, 11),
	})

	ProviderAttempts = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_provider_attempts_total", Help: "Calls to providers by result.",
	}, []string{"provider", "result"})

	CircuitState = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "gateway_circuit_state", Help: "0=closed 1=half-open 2=open",
	}, []string{"provider"})

	Failovers = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_failovers_total", Help: "Requests served by a non-first-choice provider.",
	}, []string{"from_tier", "to_tier"})

	Guardrail = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_guardrail_events_total", Help: "PII redactions and injection detections.",
	}, []string{"type"})

	Rejected = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_rejected_total", Help: "Requests rejected before reaching a model.",
	}, []string{"tenant", "reason"})

	Feedback = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name: "gateway_feedback_score", Help: "User quality feedback.",
		Buckets: prometheus.LinearBuckets(0, 0.1, 11),
	}, []string{"provider"})
)
