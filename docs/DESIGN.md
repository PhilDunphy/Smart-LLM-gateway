# Smart LLM Gateway: System Design

**Status:** Phase 1 (gateway, router, cache, guardrails, limits, failover, observability) and Phase 2 (real models, task routing, web UI, self-service keys, public deploy) implemented. Later phases planned below.

## 1. Problem

Companies now have many teams calling many LLMs. Without a central layer, every team re-implements retries and API-key handling, nobody knows what each team spends, one runaway script can burn the monthly budget, prompts containing customer PII leave the company, and when a provider has an outage every product breaks at once.

Most prompts are also **easy** ("summarise this", "what's the capital of..."), yet teams default to the biggest, priciest model for everything.

## 2. Goals and non-goals

**Goals**
1. One OpenAI-compatible endpoint for every team (change only the base URL).
2. Cut cost by routing easy prompts to cheap models and caching repeats, without hurting quality on hard prompts.
3. Survive provider outages with no user-visible errors.
4. Per-team isolation: rate limits, daily token budgets, cost visibility.
5. Stop PII leaks and obvious prompt-injection attempts at the edge.
6. Everything observable: cost per team, cache hit rate, p95 latency, router decisions, provider health.

**Non-goals (for now):** training or hosting frontier models, output moderation, fine-tuning, a UI for tenants.

## 3. Requirements

| | Target | Why |
|---|---|---|
| Gateway overhead | < 10 ms p95 (excluding model time) | The model already takes 100 ms to seconds; we must not add noticeably. |
| Availability | 99.9% even when one provider is down | Failover is the main reason to have a gateway. |
| Throughput | 1k req/s per replica, horizontally scalable | Stateless replicas, shared state in Redis. |
| Isolation | One tenant cannot starve another | Per-tenant token buckets and budgets. |
| Cost | Runs on a laptop for free; cloud demo for a few dollars | Student budget. |

## 4. Architecture

```mermaid
flowchart LR
    C[Client apps<br/>OpenAI SDK] -->|/v1/chat/completions| G

    subgraph G[Gateway replica, stateless, N pods]
      A[Auth<br/>API key to tenant] --> RL[Rate limit +<br/>token budget]
      RL --> GR[Guardrails<br/>PII redact, injection]
      GR --> RT[Router<br/>difficulty classifier]
      RT --> CA{Cache}
      CA -->|miss| BD[Bandit ranks<br/>providers in tier]
      BD --> CB[Retries + circuit<br/>breaker + failover]
    end

    RL <--> R[(Redis<br/>buckets, budgets,<br/>cache, bandit stats)]
    CA <--> R
    BD <--> R

    CB --> S1[Small tier<br/>local 1-3B / Ollama]
    CB --> S2[Large tier<br/>70B+ / hosted API]

    G -->|/metrics| P[Prometheus] --> GF[Grafana]
```

### Request lifecycle

1. **Auth.** `Authorization: Bearer <key>`. We hash the key (SHA-256) and look up the tenant. Raw keys are never stored.
2. **Rate limit.** Token bucket per tenant in Redis (atomic Lua script). Rejects with `429` and `Retry-After`.
3. **Budget.** If today's token usage is over the tenant's daily budget, reject with `429 budget_exceeded`.
4. **Guardrails.** Redact emails, phone numbers, card and Aadhaar numbers in place. Block (or flag) prompt-injection phrases.
5. **Route.** The classifier scores difficulty 0 to 1. At or above the threshold (0.5) the request goes to the large tier. Callers can force `model: "small"` or `"large"`.
6. **Cache.** For near-deterministic requests (temperature ≤ 0.3) look up an exact-match key. Hit means return in ~1 ms for $0.
7. **Call providers.** The bandit orders providers in the tier best-first. Try each: up to 2 attempts with jittered exponential backoff, skipping any with an open circuit. If the whole tier fails, fall back to the other tier.
8. **Account.** Add tokens to the budget, emit cost and token metrics, store the response in cache, remember `request_id → provider` for feedback.
9. **Feedback (optional).** `POST /v1/feedback {request_id, score}` feeds the quality score back into the bandit.

## 5. Key design decisions and trade-offs

### 5.1 OpenAI-compatible API
Every serious backend (OpenAI, Groq, Together, vLLM, Ollama, TGI) speaks it. One client covers all providers, and client teams migrate by changing one URL. **Trade-off:** provider-specific features (e.g. Anthropic prompt caching parameters) need an adapter later.

### 5.2 Routing: classifier picks the tier, bandit picks the provider
Two separate questions:

* **How hard is this prompt?** (decides small vs large tier). Phase 1 uses an explainable heuristic: length, code, reasoning keywords ("explain", "design", "debug"...), number of questions, turns. It's microseconds, needs no GPU, and you can explain any decision. *Phase 2* replaces it with logistic regression on sentence embeddings, trained on logged prompts labelled by feedback scores. Alternative considered: ask a small LLM to grade difficulty. Rejected for now because it adds 100+ ms and cost to every request.
* **Which provider in that tier?** An **epsilon-greedy multi-armed bandit**. Value = mean reward − cost_weight × price. 90% of the time pick the best value (exploit), 10% put a random one first (explore) so providers recover from bad luck. Reward is 1 for a fast success, 0.5 for a slow success, 0 for failure, plus explicit user feedback scores. Untried providers start optimistic (1.0) so they get tried. *Why not Thompson sampling or UCB?* Both are better in theory; epsilon-greedy is one line to explain and good enough at this scale. It's a drop-in upgrade.

Bandit stats live in **Redis**, so all replicas learn together and a restart loses nothing.

### 5.2b Task-type routing (phase 2)
Difficulty tells us *how strong* a model must be; task type tells us *what kind* of model. Each provider declares `tasks` it specialises in (e.g. gpt-oss-120b: coding + research; Gemini Flash: research + teaching; Llama 8B: teaching). The task classifier labels each prompt coding, research, teaching or general, using weighted keywords with the **latest user turn weighted most** ("now explain it simply" switches a coding chat to teaching) and code blocks as a strong coding signal.

Candidate order = specialists in the chosen tier → other models in that tier → specialists in the other tier → everyone else. The bandit ranks *within* each group, and its stats are kept **per (task, provider)**, because a model can be excellent at code and average at teaching. A specialist outage therefore never fails the request, it just degrades to a generalist, and the response headers (`X-Gateway-Task`, `X-Gateway-Specialist`) show what happened.

*Trade-off:* keyword classification is cheap and explainable but misses phrasing it hasn't seen. The labelled traffic plus 👍/👎 feedback is exactly the dataset needed to train an embedding classifier later.

### 5.2c Bring your own key (BYOK)
Shared free quotas run out when many people use one deployment. Callers can attach their own provider keys as `X-Provider-Key-<name>` headers. For that request, providers they have a key for are tried first (their quota before the shared one), the call doesn't count against the tenant's daily budget, and when the budget *is* exhausted the request is still served, but only by providers the caller has a key for. Providers the server has no key for stay configured and are usable only via BYOK. Keys live only in the request: never stored, logged or cached.

*Trade-offs:* the caller must trust the gateway operator with their key in transit (TLS, no storage). Cached answers are shared, so a BYOK call can benefit others, which is acceptable for public prompts. An enterprise version would encrypt per-tenant keys at rest (KMS) instead of per-request headers.

### 5.3 Caching
Phase 1 is exact match on the normalised conversation (lower-cased, whitespace-collapsed), keyed by tier. Only cached when temperature ≤ 0.3, because high temperature means the caller wants varied answers. TTL 10 min, Redis `allkeys-lru` caps memory.

*Phase 2 adds a semantic cache:* embed the prompt and run nearest-neighbour search (Redis vector index or Qdrant). It's a hit if cosine similarity is above ~0.95. **Trade-off:** higher hit rate, but there's a risk of returning an answer to a *similar but different* question ("capital of Austria" vs "Australia"). So the threshold is strict, it's per-tenant, and it's off for prompts containing numbers or code.

### 5.4 Rate limiting and budgets

| Algorithm | Pros | Cons |
|---|---|---|
| Fixed window counter | trivial | 2× burst at window edges |
| Sliding log | exact | stores every timestamp, memory heavy |
| Sliding window counter | cheap, smooth | approximate |
| **Token bucket (chosen)** | allows controlled bursts, smooth refill, 2 numbers per tenant | needs atomic read-modify-write |

Atomicity comes from a **Lua script** in Redis: the read, refill, spend and write run as one operation, so two replicas can never both take the last token. Budgets are a simple `INCRBY` on `budget:{tenant}:{date}` with a 48 h expiry.

**Fail-open:** if Redis is unreachable, the gateway skips rate limiting and logs a warning rather than rejecting everything. A few minutes without limits is cheaper than every team's AI features going down. (A bank might choose fail-closed. It's a business decision.)

### 5.5 Resilience
* **Timeouts** per provider (small: 3 s, large: 15 s). Without timeouts, one hung provider ties up every connection.
* **Retries** only on retryable errors (5xx, 429, network), max 2 attempts, **exponential backoff with jitter** so replicas don't retry in lockstep and cause a thundering herd.
* **Circuit breaker** per provider per replica: after N consecutive failures, open for a cooldown (fail fast, no waiting on a dead provider), then half-open with exactly one probe. Kept in memory on purpose: each pod judges health from its own network position with zero extra latency.
* **Failover order** = bandit ranking within the tier, then the other tier. Large to small degrades quality but keeps the product up. The response header `X-Gateway-Failover-Tier` makes that visible.
* **Graceful shutdown:** on SIGTERM, stop accepting requests and let in-flight calls finish (25 s), matching Kubernetes' termination grace period.

### 5.6 Guardrails
Regex PII redaction and phrase-based injection detection run in microseconds and are fully explainable. They catch the common cases, not clever attacks. Phase 3 adds an ML classifier (e.g. a small fine-tuned DeBERTa / Llama Guard) behind the same interface, run only when the cheap rules are uncertain. System messages are trusted and not scanned for injection.

### 5.7 Where state lives

| State | Where | Why |
|---|---|---|
| Rate-limit buckets, budgets | Redis | must be global across replicas |
| Response cache | Redis | shared hits across replicas |
| Bandit stats | Redis | learn from all traffic, survive restarts |
| Circuit breakers | memory | local health view, zero latency |
| Tenants, providers | JSON → ConfigMap/Secret | changes via GitOps PR |

The gateway pods are therefore **stateless** and scale horizontally.

## 6. Observability
Prometheus metrics (see `internal/metrics`) feed a provisioned Grafana dashboard:
cost per team ($/hour), tokens per team, cache hit rate, p50/p95/p99 by tier, router decisions, requests per provider, circuit-breaker state, errors and failovers, rejections by reason, guardrail events, feedback quality.
Structured JSON logs carry `request_id`, returned to clients as `X-Request-ID`.
*Phase 2:* OpenTelemetry traces with spans per stage (guardrail, cache, each provider attempt).

**Alerts to add:** circuit open > 2 min, p95 > SLO for 5 min, tenant at 80% of daily budget, cache hit rate drop.

## 7. Measured results (local docker-compose, laptop-class VM)

k6, 90 s, ~42 req/s mixed traffic from two tenants (70% easy, 30% hard prompts), with the primary large provider **killed for 30 s mid-test**:

| Metric | Result |
|---|---|
| Checks passed (200, or 429 for the over-limit tenant) | **100% (3,782 / 3,782)** |
| p95 latency, successful requests | **129 ms** (mostly cache + small tier) |
| Cache hit rate | ~80% |
| Router split | ~85% small / 15% large |
| Failed user requests during provider outage | **0**: circuit opened after 5 errors, 63 requests failed over to `large-b` |
| Low-priority tenant over its limit | throttled with 429 (132 times), high-priority tenant unaffected |

(Mock models simulate latency; numbers show gateway behaviour, not real model speed.)

## 8. Capacity estimate (back of envelope)
* 1 replica handles ~1k req/s of gateway logic. With p95 model latency ~2 s that's ~2k concurrent in-flight calls: fine for Go goroutines (~4 KB each).
* Redis: ~4 ops per request (bucket, budget, cache, bandit) → 4k ops/s per 1k req/s, ~5% of one small Redis node.
* Cache memory: 1M cached responses × ~2 KB ≈ 2 GB.

## 9. Failure modes

| Failure | Behaviour |
|---|---|
| One provider down | Circuit opens, bandit reward drops, traffic moves to the next provider. 0 user errors. |
| Whole tier down | Fails over to the other tier; header marks it. |
| All providers down | 503 `providers_unavailable` fast (circuits open), no hanging. |
| Redis down | Fail open on limits, cache misses, bandit treats all arms as new. Gateway keeps serving. `/readyz` reports it. |
| Gateway pod killed | Stateless: the load balancer routes elsewhere, graceful shutdown drains in-flight calls. |
| Tenant floods | Its own bucket empties; other tenants untouched. |

## 10. Deployment

**Phase 2 (done): public, free, no Docker needed for users**
* Real providers over their OpenAI-compatible APIs (Groq, Gemini, OpenRouter). A provider whose key env var is empty is skipped at startup, so one config works with 1 key or 5.
* Render free web service (HTTPS, Dockerfile, `render.yaml` blueprint) + Upstash free Redis over TLS (`REDIS_URL=rediss://…`). Cost $0. Trade-off: the free instance sleeps when idle (cold start ~1 min).
* Users need nothing installed: a built-in chat page (embedded in the binary), self-service keys via invite code, rate-limited per IP. Developers use any OpenAI SDK.
* Without any Redis configured, the gateway runs an **embedded in-process Redis** (miniredis). That makes a single downloadable binary work with zero setup. Trade-off: single instance only and state is lost on restart, so production always sets `REDIS_URL`.
* Release workflow builds Windows/macOS/Linux binaries on every `v*` tag.
* Free-quota protection: free-tier limits per signup, `max_tokens` cap, caching, failover on provider 429s.

**Phase 2.5: Kubernetes**
* Helm chart for gateway + mocks; local `kind`/`k3d` cluster.
* HPA on CPU, then **KEDA** scaling on request rate (Prometheus scaler) and, for self-hosted models, on queue depth.
* PodDisruptionBudget, readiness/liveness probes (`/readyz`, `/healthz`), resource requests/limits.
* Streaming (SSE) support, semantic cache, OpenTelemetry tracing.

**Phase 3: AWS with Terraform + GitOps**
* Terraform: VPC, EKS, managed node groups (on-demand for system pods, **spot** for gateway), optional **GPU node group (g4dn.xlarge) scaled to zero by KEDA** running vLLM for the small tier, ElastiCache Redis, ECR.
* **Argo CD** watches the Helm values in Git; a merged PR is a deploy. Rollback = git revert.
* GitHub Actions: test → build → push image to ECR → bump image tag in the GitOps repo.
* **Student budget:** EKS control plane alone is ~$0.10/hour, so the cluster is created for demos and destroyed with `terraform destroy` afterwards. A cheaper option is k3s on one spot instance. Local `kind` is free and shows the same manifests.

**Phase 4: showcase**
* Chaos experiments (Chaos Mesh / Litmus): kill provider pods, add network latency, kill Redis.
* k6 scenarios in CI with thresholds that fail the build on regression.
* Priority queues: high-priority tenants get reserved concurrency when providers are saturated.
* Trained difficulty classifier and router quality evaluation (cost saved vs quality lost).

## 11. Interview talking points

* *"Why a gateway at all?"* Centralises cross-cutting concerns (auth, limits, cost, safety, resilience) the same way an API gateway does for microservices. Teams get one URL.
* *"How do you save money without hurting quality?"* Two levers: route easy prompts to small models (classifier) and don't pay twice for the same answer (cache). The bandit and feedback loop catch quality regressions.
* *"How is rate limiting correct across replicas?"* Shared Redis plus an atomic Lua token bucket.
* *"What happens when OpenAI goes down?"* Timeouts, retries with jitter, circuit breaker, then failover by bandit rank, then cross-tier. Demonstrated: 0 failed requests while a provider was down.
* *"What if Redis dies?"* Fail open, explained as a business trade-off.
* *"Why Go?"* Cheap goroutines for thousands of concurrent slow upstream calls, a single static binary, ~10 MB distroless image, and it's the language of Kubernetes tooling.
* *"What would you do next?"* Semantic cache, trained classifier, streaming, OTel traces, and KEDA scale-to-zero GPU nodes.
