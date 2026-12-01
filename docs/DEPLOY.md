# Deploy it so anyone can use it (free)

You'll end up with a public HTTPS URL like `https://smart-llm-gateway.onrender.com`. People open it in a browser, get an API key with your invite code, and start chatting. Developers can also point any OpenAI SDK at it.

**Total cost: $0.** Every service below has a free tier and none needs a credit card at the time of writing. Free tiers come with limits, which are listed in the last section.

## 1. Get model API keys (5 minutes)

You need **at least one**. More keys means more specialists and more failover options.

| Provider | Where | Unlocks |
|---|---|---|
| **Groq** (recommended first) | https://console.groq.com/keys | Fast Llama 8B (teaching), gpt-oss-20b (coding), gpt-oss-120b (coding + research), Llama 70B (teaching) |
| **Google Gemini** | https://aistudio.google.com/apikey | Gemini Flash (research + teaching, long context) |
| **OpenRouter** | https://openrouter.ai/keys | A free fallback router that picks among OpenRouter's current free models |

Keep them private. They go into Render's secret settings, never into Git.

## 2. Create a free Redis on Upstash (3 minutes)

Redis stores API keys, rate limits, budgets, the cache and what the router has learned. Without it, everything resets whenever the free server sleeps.

1. Sign up at https://upstash.com and choose **Create database**, then **Redis**. Pick the region closest to your Render region.
2. On the database page, copy the **`rediss://…` URL** (the TLS one, starting with `rediss`). This is your `REDIS_URL`.

## 3. Deploy on Render (5 minutes)

1. Sign up at https://render.com with GitHub.
2. Choose **New**, then **Blueprint**, and select the `Smart-LLM-gateway` repo. Render reads `render.yaml`.
3. It asks for the secret values:
   - `GROQ_API_KEY`, `GEMINI_API_KEY`, `OPENROUTER_API_KEY`: whichever you have. Leave the others empty.
   - `REDIS_URL`: the Upstash `rediss://` URL.
   - `SIGNUP_INVITE_CODE`: a word you share with friends so only they can make keys, e.g. `arnav2026`.
   - `ADMIN_TOKEN` is generated for you. You'll find it under the service's **Environment** tab.
4. Click **Apply**. The first build takes about 3 to 5 minutes. When it says **Live**, open the URL.

## 4. Use it

**In the browser:** open your URL, click **API key**, enter a name and the invite code, then **Create key**. Copy the key and press **Save**. Then chat. Each answer shows which task it detected, which tier and model answered, and the latency. 👍/👎 teaches the router.

**From code** (any OpenAI SDK):
```python
from openai import OpenAI
client = OpenAI(base_url="https://YOUR-APP.onrender.com/v1", api_key="sk-...")
r = client.chat.completions.create(model="auto", messages=[{"role": "user", "content": "Explain DNS simply"}])
print(r.choices[0].message.content)
```
`model` can be `auto`, `coding`, `research`, `teaching`, `general`, `small` or `large`.

**Bring your own key (for tech-savvy friends):** in the API key box, paste your own Groq / Gemini / OpenRouter keys under "Use your own provider keys". Those requests then run on *your* provider quota, don't count against the shared daily budget, and keep working after it runs out. Keys stay in the browser and travel only with each request. The gateway never stores or logs them. From code, send them as headers:
```python
client = OpenAI(base_url="https://YOUR-APP.onrender.com/v1", api_key="sk-...",
                default_headers={"X-Provider-Key-Groq": "gsk_...", "X-Provider-Key-Gemini": "AIza..."})
```
The response header `X-Gateway-Key: own` confirms your key was used. A provider the server has no key for is still usable by people who bring their own.

**Admin** (replace `$ADMIN` with your ADMIN_TOKEN):
```bash
# create a key with custom limits
curl -X POST https://YOUR-APP.onrender.com/admin/tenants -H "Authorization: Bearer $ADMIN" \
  -d '{"name":"team-placement","requests_per_minute":60,"burst":10,"daily_token_budget":200000}'
# list keys (names and limits only, never the keys)
curl https://YOUR-APP.onrender.com/admin/tenants -H "Authorization: Bearer $ADMIN"
# revoke
curl -X DELETE https://YOUR-APP.onrender.com/admin/tenants/team-placement -H "Authorization: Bearer $ADMIN"
```

## 5. Ship downloadable binaries (optional)

Create a release tag and GitHub Actions builds Windows, macOS and Linux downloads:
```bash
git tag v0.2.0 && git push origin v0.2.0
```
They appear under **Releases** on GitHub. Anyone can then run the gateway on their own laptop with only a Groq key (see `docs/QUICKSTART-BINARY.md`).

## Free-tier limits to know

| Service | Limit (check the provider's page, these change) | What happens |
|---|---|---|
| Render free | sleeps after ~15 min idle, 750 instance-hours/month | First request after sleeping takes ~1 min |
| Upstash free | daily command and storage caps | Over the cap, Redis calls fail. The gateway fails open, so chat keeps working but limits and cache pause |
| Groq / Gemini / OpenRouter free | requests-per-minute and per-day caps per model | Provider returns 429. The gateway retries, then fails over to another model |

The gateway protects these quotas itself: every signup gets the free-tier limits (`FREE_TIER_RPM`, `FREE_TIER_DAILY_TOKENS`), answers are capped at `MAX_OUTPUT_TOKENS`, and the cache avoids paying twice for repeated questions.

**If you outgrow free:** Render's paid instance (no sleeping) is about $7/month. Groq and Gemini pay-as-you-go cost cents per million tokens for the small models. Nothing in the code changes.

## Alternatives

- **Fly.io / Railway:** both run the same Dockerfile, set the same env vars. Pay-as-you-go, a few dollars a month.
- **Your own VM:** run the binary with `REDIS_ADDR` pointing at a local Redis, behind Caddy for automatic HTTPS.
- **Kubernetes (phase 3):** Helm chart + KEDA autoscaling.
