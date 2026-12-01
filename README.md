# Smart LLM Gateway

A multi-tenant **LLM inference gateway** that sits between your apps and your models. It **routes each prompt to the cheapest model that can handle it**, caches repeat answers, enforces per-team rate limits and budgets, redacts PII, blocks prompt injection, and **fails over automatically when a provider goes down**. Every decision is visible in Grafana.

It is OpenAI-compatible: point any OpenAI SDK at `http://localhost:8080/v1` and it just works.

![Grafana dashboard](docs/images/grafana-dashboard.png)

## Why

Teams default to the biggest model for every prompt, nobody knows what each team spends, and one provider outage takes every AI feature down. This gateway fixes that in one place.

**Results from the included load test** (90 s, ~42 req/s, primary provider killed mid-test):
**0 failed requests** during the outage · **~85%** of prompts served by the cheap tier · **~80%** cache hit rate · **129 ms p95** · noisy tenant throttled while others were unaffected. Details in [docs/DESIGN.md](docs/DESIGN.md#7-measured-results-local-docker-compose-laptop-class-vm).

## Architecture

```mermaid
flowchart LR
    C[Apps / OpenAI SDK] --> A
    subgraph Gateway [Gateway, stateless replicas]
      A[Auth] --> RL[Rate limit + budget] --> GR[Guardrails] --> RT[Difficulty router] --> CA{Cache}
      CA -->|miss| BD[Bandit picks provider] --> CB[Retry + circuit breaker + failover]
    end
    RL & CA & BD <--> R[(Redis)]
    CB --> S[Small tier: cheap local models]
    CB --> L[Large tier: strong models]
    Gateway --> P[Prometheus] --> GF[Grafana]
```

| Feature | How |
|---|---|
| Learned routing | Difficulty classifier picks small vs large tier; an epsilon-greedy **multi-armed bandit** ranks providers by quality minus cost and learns from latency, errors and user feedback (`POST /v1/feedback`). |
| Caching | Redis exact-match cache on normalised prompts (semantic cache in phase 2). |
| Multi-tenancy | Hashed API keys, per-team **token-bucket rate limits** (atomic Redis Lua script), **daily token budgets**, cost per team. |
| Guardrails | PII redaction (email, phone, card, Aadhaar) and prompt-injection blocking before anything leaves the gateway. |
| Resilience | Timeouts, retries with jittered backoff, per-provider **circuit breakers**, failover within and across tiers, graceful shutdown. |
| Observability | Prometheus metrics + provisioned Grafana dashboard, structured logs with request IDs. |

## Quick start (no GPU, no API keys)

Needs Docker.

```bash
make up          # gateway, Redis, 4 mock models, Prometheus, Grafana
make demo        # guided tour: routing, cache, PII, injection, failover
make load        # k6 load test
```

* Gateway: http://localhost:8080
* Grafana: http://localhost:3000 (dashboard opens by default)
* Prometheus: http://localhost:9090

Demo API keys: `sk-alpha-demo` (high limits) and `sk-beta-demo` (low limits).

```bash
curl -s localhost:8080/v1/chat/completions \
  -H 'Authorization: Bearer sk-alpha-demo' -H 'Content-Type: application/json' \
  -d '{"model":"auto","messages":[{"role":"user","content":"What is the capital of France?"}]}' -i
# X-Gateway-Tier: small   X-Gateway-Provider: small-a   X-Cache: MISS   X-Gateway-Difficulty: 0.01
```

`model` can be `auto` (let the router decide), `small` or `large`.

**Chaos:** `make chaos` makes the primary large model return errors 100% of the time; watch the circuit-breaker and failover panels, then `make heal`.

**Real local models:** `PROVIDERS=providers.ollama.json docker compose --profile ollama up -d`, then `docker compose exec ollama ollama pull qwen2.5:0.5b && docker compose exec ollama ollama pull llama3.2:3b`.

## API

| Endpoint | Purpose |
|---|---|
| `POST /v1/chat/completions` | OpenAI-compatible chat (non-streaming in phase 1) |
| `POST /v1/feedback` | `{request_id, score 0..1}` teaches the bandit |
| `GET /v1/router/stats` | Bandit values and circuit state per provider |
| `GET /v1/models` | `auto`, `small`, `large` |
| `GET /metrics`, `/healthz`, `/readyz` | Ops |

Response headers explain every decision: `X-Gateway-Tier`, `X-Gateway-Difficulty`, `X-Gateway-Provider`, `X-Cache`, `X-Gateway-Failover-Tier`, `X-Guardrail-Redacted`, `X-Request-ID`.

## Project layout

```
cmd/gateway        gateway server
cmd/mockllm        fake OpenAI-compatible model with a chaos switch
internal/router    difficulty classifier + bandit
internal/ratelimit Redis token bucket (Lua) + daily budgets
internal/cache     response cache
internal/guard     PII redaction + injection detection
internal/provider  OpenAI-compatible client + circuit breaker
internal/server    request pipeline, failover, feedback
internal/metrics   Prometheus metrics
config/            tenants and providers
deploy/            Prometheus + Grafana provisioning
loadtest/          k6 scenarios
docs/DESIGN.md     system design doc with trade-offs
```

## Development

```bash
make test   # unit + end-to-end tests, Redis is faked with miniredis, no Docker needed
make lint
```

## Roadmap

- [x] **Phase 1:** gateway, routing, bandit, cache, guardrails, limits, failover, metrics, docker-compose, k6, CI
- [ ] **Phase 2:** Helm chart, kind cluster, KEDA autoscaling, streaming, semantic cache, OpenTelemetry tracing
- [ ] **Phase 3:** Terraform on AWS (EKS, spot + scale-to-zero GPU node group, ElastiCache), Argo CD GitOps
- [ ] **Phase 4:** Chaos Mesh experiments, priority queues, trained difficulty classifier

See [docs/DESIGN.md](docs/DESIGN.md) for the full design, trade-offs and interview notes.
