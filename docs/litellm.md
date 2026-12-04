# LiteLLM → Tomosu

Send the traces your [LiteLLM](https://github.com/BerriAI/litellm) Proxy already produces to Tomosu, and see **which function in your code** is behind rate limits, retries and slow fallbacks, with a fix.

LiteLLM sees every call to every model provider. Tomosu reads those traces, follows them back into the service that made the request, and checks that service's code with its reliability rules. For example: a 429 spike at the provider, plus a loop in `summarize_ticket()` that retries at once and ignores `Retry-After`, becomes one finding with the evidence and the change to make.

Everything runs in your environment. Your code and your traces never leave it.

Try it first on your computer with the demo: [guide 20](try-it/20-litellm.md).

## What you need

- A LiteLLM Proxy recent enough for its OpenTelemetry v2 integration (`LITELLM_OTEL_V2`).
- The Tomosu engine running where your proxy can reach it ([setup](setup.md)).
- The services that call LiteLLM sending their own OpenTelemetry traces, and indexed by Tomosu ([code indexes](code-indexes.md)). That is how a trace leads to a function. Supported languages: [README](../README.md).

## 1. Turn on LiteLLM's traces

In the proxy's `config.yaml`:

```yaml
litellm_settings:
  callbacks: ["otel"]
```

In the proxy's environment:

```bash
LITELLM_OTEL_V2=true
OTEL_EXPORTER=otlp_http
OTEL_ENDPOINT=http://<your-collector>:4318   # or the engine's OTLP/HTTP address, see below
OTEL_SERVICE_NAME=litellm-proxy
OTEL_RESOURCE_ATTRIBUTES=service.version=<litellm version>,deployment.environment.name=<prod, staging…>
```

With v2, each proxy request is one trace that **continues the caller's trace** (from the `traceparent` header), with one span per call to the provider, including each retry. Those spans carry the standard GenAI attributes (`gen_ai.provider.name`, `gen_ai.request.model`) and the error type, such as `RateLimitError`.

## 2. Send a copy to Tomosu

**Recommended: through your OpenTelemetry Collector.** Keep `OTEL_ENDPOINT` pointing at your Collector and add Tomosu as one more exporter. Your existing backends keep receiving everything:

```yaml
exporters:
  otlp/tomosu:
    endpoint: <engine-host>:4317
    tls:
      insecure: true          # inside your network; see setup.md for TLS and tokens
    compression: gzip
    timeout: 2s
    sending_queue:            # small and bounded: a slow or stopped engine never
      enabled: true           # backs up your pipeline
      num_consumers: 2
      queue_size: 100
    retry_on_failure:
      enabled: true
      initial_interval: 1s
      max_interval: 2s
      max_elapsed_time: 5s

service:
  pipelines:
    traces:
      exporters: [<your existing exporters>, otlp/tomosu]
```

**Without a Collector:** point `OTEL_ENDPOINT` straight at the engine's OTLP/HTTP port, `http://<engine-host>:4318`. Then the engine is LiteLLM's only trace destination.

Do the same for the services that call LiteLLM, so their traces reach Tomosu too.

## 3. Check it

- In the console, **Services** lists `litellm-proxy` next to your own services, marked **LiteLLM Proxy · third-party software, no index needed**. The engine recognises LiteLLM from its traces; it is LiteLLM's code, not yours, so there is nothing to index. Your services show their endpoints linked to functions.
- **Setup health** lists anything missing, such as a service without `service.version` or without a code index, with the exact fix.
- Within a few minutes of real traffic, **Findings** shows anything the rules match, labelled **Pre-merge + Runtime** when production confirms it.

## What Tomosu looks for in LiteLLM traffic

- Retries that ignore the provider's `Retry-After`, or retry immediately.
- Retries stacking across layers: your code, the provider SDK and the proxy each retrying the same call.
- Rate limits (429), provider overload and errors that will never succeed (such as quota or billing limits) being retried.
- Model calls with no timeout.

The rules are deterministic and open: [rules/v1](../rules/v1/). A model is never needed to find these.

## Using the LiteLLM Python SDK instead of the proxy

LiteLLM's v2 traces are produced by the proxy. In an application that calls `litellm.completion()` directly, Tomosu still checks the code before merge (for example, retry loops around `litellm.completion`). For production evidence, instrument the application with the standard OpenTelemetry instrumentation for its HTTP client or the provider's SDK.
