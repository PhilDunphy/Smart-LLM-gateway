# Smart LLM Gateway

A multi-tenant **LLM inference gateway** that sits between your apps and your models. It **detects what kind of question each prompt is (coding, research, teaching) and how hard it is, then sends it to the best-suited, cheapest model**, caches repeat answers, enforces per-team rate limits and budgets, redacts PII, blocks prompt injection, and **fails over automatically when a provider goes down**. Every decision is visible in Grafana.

It is OpenAI-compatible: point any OpenAI SDK at it and it just works. It also ships a **built-in chat page**, so people can use it from a browser.

Runs on **real free-tier models** (Groq, Google Gemini, OpenRouter) or on bundled mock models with no keys at all.

![Chat UI](docs/images/chat-ui.png)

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
| Task routing | Classifies each prompt as **coding, research, teaching or general** and tries that task's specialist models first (e.g. gpt-oss for code, Gemini for research), then generalists, then the other tier. |
| Learned routing | Difficulty classifier picks small vs large tier; an epsilon-greedy **multi-armed bandit** ranks providers by quality minus cost and learns from latency, errors and user feedback (`POST /v1/feedback`). |
| Caching | Redis exact-match cache on normalised prompts (semantic cache in phase 2). |
| Bring your own key | Users can attach their own Groq/Gemini/OpenRouter keys per request (`X-Provider-Key-<name>` headers or the chat page). Those calls skip the shared budget, keep working after it runs out, and keys are never stored. |
| Self-service keys | Invite-code signup in the web UI, admin API to create, list and revoke keys. Keys are shown once and stored hashed. |
| Multi-tenancy | Hashed API keys, per-team **token-bucket rate limits** (atomic Redis Lua script), **daily token budgets**, cost per team. |
| Guardrails | PII redaction (email, phone, card, Aadhaar) and prompt-injection blocking before anything leaves the gateway. |
| Resilience | Timeouts, retries with jittered backoff, per-provider **circuit breakers**, failover within and across tiers, graceful shutdown. |
| Observability | Prometheus metrics + provisioned Grafana dashboard, structured logs with request IDs. |

## Ways to run it

| You have | Do this |
|---|---|
| Nothing but a browser | Use a deployed instance. Deploy your own for free in about 15 minutes: [docs/DEPLOY.md](docs/DEPLOY.md) |
| A laptop, no Docker, no Go | Download a binary from **Releases** and follow [docs/QUICKSTART-BINARY.md](docs/QUICKSTART-BINARY.md) |
| Go installed | `make run` (mock models) or `GROQ_API_KEY=... make run-cloud` (real models), then open http://localhost:8080 |
| Docker | the full stack with Prometheus + Grafana below |

When no Redis is configured, the gateway starts an **embedded in-memory Redis**, so a single binary works with zero setup.

## Quick start with Docker (full stack, no API keys)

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

`model` can be `auto` (let the router decide), a task (`coding`, `research`, `teaching`, `general`) or a tier (`small`, `large`).

**Chaos:** `make chaos` makes the primary large model return errors 100% of the time; watch the circuit-breaker and failover panels, then `make heal`.

**Real local models:** `PROVIDERS=providers.ollama.json docker compose --profile ollama up -d`, then `docker compose exec ollama ollama pull qwen2.5:0.5b && docker compose exec ollama ollama pull llama3.2:3b`.

## API

| Endpoint | Purpose |
|---|---|
| `POST /v1/chat/completions` | OpenAI-compatible chat (non-streaming in phase 1) |
| `POST /v1/feedback` | `{request_id, score 0..1}` teaches the bandit |
| `POST /v1/signup` | `{name, invite_code}` returns a new API key (when `SIGNUP_INVITE_CODE` is set) |
| `GET/POST /admin/tenants`, `DELETE /admin/tenants/{name}` | key management with `ADMIN_TOKEN` |
| `GET /` | web chat UI |
| `GET /v1/router/stats` | Bandit values and circuit state per provider |
| `GET /v1/models` | `auto`, `small`, `large` |
| `GET /metrics`, `/healthz`, `/readyz` | Ops |

Response headers explain every decision: `X-Gateway-Task`, `X-Gateway-Specialist`, `X-Gateway-Tier`, `X-Gateway-Difficulty`, `X-Gateway-Provider`, `X-Cache`, `X-Gateway-Failover-Tier`, `X-Guardrail-Redacted`, `X-Request-ID`.

## Project layout

```
cmd/gateway        gateway server
cmd/mockllm        fake OpenAI-compatible model with a chaos switch
internal/router    difficulty + task classifiers, per-task bandit
internal/tenant    API key store (file + Redis), signup/admin
internal/web       embedded chat UI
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
- [x] **Phase 2:** real free-tier models, task-type routing, web chat UI, signup + admin keys, embedded Redis, release binaries, one-click Render deploy
- [ ] **Phase 2.5:** streaming, semantic cache, OpenTelemetry tracing, Helm chart + KEDA on kind
- [ ] **Phase 3:** Terraform on AWS (EKS, spot + scale-to-zero GPU node group, ElastiCache), Argo CD GitOps
- [ ] **Phase 4:** Chaos Mesh experiments, priority queues, trained difficulty classifier

See [docs/DESIGN.md](docs/DESIGN.md) for the full design, trade-offs and interview notes.
