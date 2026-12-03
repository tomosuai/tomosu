# Try it: LiteLLM traces turned into a code fix

**What you'll see:** a small support bot that summarises customer tickets with an AI model. It reaches the model through a **LiteLLM Proxy**, the open-source AI gateway many teams use. The model provider is overloaded and often answers "too many requests". LiteLLM's own OpenTelemetry traces and the bot's traces flow into the engine, which points at **the function whose retries make it worse**, explains why, and suggests the fix.

**Time:** about 15 minutes. The first start takes 5–10 minutes while Docker downloads and builds everything.

**You don't need to know how to program.** You'll copy and paste a few commands.

---

## 1. One-time setup

If you followed [guide 1](01-live-linking.md), you already have Docker Desktop and the code; skip to step 2. Otherwise do its section 1: install Docker Desktop, download the code and open a terminal in the `tomosu-main` folder.

If the main demo is running, stop it first so the two don't compete for the same addresses:

```
docker compose -f demo/docker-compose.yml down -v
```

## 2. Start everything

```
docker compose -f demo/docker-compose.litellm.yml up -d --build
```

It's done when you see lines ending in `Started` and get your prompt back. This starts six small programs:

| Program | Plays the part of |
|---|---|
| **support-bot** | your service: summarises and classifies support tickets. One part has a reliability problem planted in it; the other part does the same job correctly |
| **litellm** | the **LiteLLM Proxy**, your AI gateway. It retries each call itself and sends OpenTelemetry traces |
| **ai-provider** | the AI provider behind it. It's overloaded: half of all calls get "429 too many requests, try again in 2 seconds" |
| **loadgen** | customers sending tickets |
| **collector** | the standard OpenTelemetry Collector. It sends a copy of everything to the engine |
| **engine** | tomosu |

What the demo adds to LiteLLM is three settings, all in `demo/docker-compose.litellm.yml` and `demo/litellm/config.yaml`: `callbacks: ["otel"]`, `LITELLM_OTEL_V2=true` and the Collector's address. Nothing in LiteLLM itself changes.

## 3. Look at it

Open <http://localhost:7600>. Give it about **three minutes**: the engine compares the last few minutes with what came before, and the page refreshes by itself.

**On Services you should see two services:**

- **demo / support-bot** with its endpoints linked to code (`POST /tickets/summarize`, `POST /tickets/classify`).
- **litellm-proxy**, your gateway. Its traces arrive in the **same trace** as the bot's, because LiteLLM continues the trace the bot started. Its code index column says **LiteLLM Proxy · third-party software, no index needed**: the engine recognises LiteLLM from its traces, and since the proxy is someone else's software there is nothing of yours to index.

**Open Findings.** At the top:

> **Critical · Pre-merge + Runtime** — OpenAI rate limit: retry ignores server delay
> `app.py:46 summarize_ticket`

Click it. **Why** walks through the chain:

1. **What matched:** the loop in `summarize_ticket` catches the rate-limit error and tries again at once, without waiting for the "try again in 2 seconds" the provider sent.
2. **What production shows:** around one call in six to the model is rate limited (it varies), the bot retries within a second of a failure, and each failed call took several seconds because the LiteLLM Proxy had already retried it twice before giving up.
3. **How code and production were linked:** the request's route (`POST /tickets/summarize`) to the function that serves it, then down to `summarize_ticket`, which makes the failing calls.

Put together: one ticket can become **up to twelve calls** to a provider that is asking everyone to slow down (4 tries in the bot × 3 in the proxy). The finding says that, in your own numbers.

**Look for what is not there.** `classify_ticket` makes the same call to the same overloaded provider, but leaves retries to the proxy and reports the error. It has **no code finding**. You'll still see production findings that the provider is throttling and that `classify` sometimes answers "busy": that's the provider's problem, and the engine says so instead of blaming code that is fine.

## 4. The fix

On the `summarize_ticket` finding:

- **Retry policy with backoff** offers a ready code change: wait between attempts, with a little randomness, before trying again.
- **OpenAI rate limit: retry ignores server delay** gives the guidance: let one layer own retries (here, the proxy already does) or wait for the delay the provider asks for, and cap attempts.

**Accept** turns the change into a pull request when GitHub is connected ([guide 8](08-accept-opens-a-pull-request.md)); without GitHub it gives you the change to apply yourself.

## 5. See it from the terminal (optional)

The same pre-merge check runs on the code alone, with no production data:

```
docker compose -f demo/docker-compose.litellm.yml run --rm --entrypoint tomosu engine scan /src/support
```

You should see the retry finding on `summarize_ticket` (line 44, the loop) and nothing on `classify_ticket`.

## 6. Use it with your own LiteLLM

Point LiteLLM at your own OpenTelemetry Collector and add the engine as one more destination; your existing tools keep receiving everything. The steps are in [LiteLLM → Tomosu](../litellm.md).

## 7. Stop and clean up

```
docker compose -f demo/docker-compose.litellm.yml down -v
```

This removes the demo's programs and its data. Your computer is left as it was.
