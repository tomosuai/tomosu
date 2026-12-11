# Model providers

Tomosu Agent (model assist) is optional and off by default. When you turn it on you choose **who runs
the model**: your free Tomosu account, any model provider with your own key, or a model on your own
machine. Choose in **Settings → Tomosu Agent**, or set `llm.provider`, `llm.model`, `llm.api_key`
and `llm.base_url` in `config.yaml`, `.env` or `TOMOSU_LLM_*` variables.

## How it works

Almost every model provider speaks one of three request formats: **OpenAI chat completions**,
**Anthropic messages** or **Google Gemini**. The engine speaks all three, so a provider is only
an entry in a list: its endpoint, its usual key variable and a few suggested models
(`engine/models/providers.go`). That is why cheaper and open models work the same way as the big
ones: DeepSeek, Kimi, Qwen, GLM and Grok, Groq and Cerebras for speed, OpenRouter, Together and
Fireworks for many open models behind one key, Bedrock and Azure for your cloud account, and Ollama
or LM Studio on your own computer.

- **Model names change often.** The list in Settings is a suggestion. Type any name the provider
  accepts, or press **Load models** to ask the provider for its current list (only your key is sent,
  never code).
- **Anything not listed** still works: choose **Other OpenAI-compatible endpoint** (vLLM, LiteLLM, a
  company gateway, any other host) or **Other Anthropic-compatible endpoint**, and give its address
  in `llm.base_url`.
- **Keys:** Anthropic and OpenAI each keep their own key (`llm.anthropic_api_key`,
  `llm.openai_api_key`); every other provider uses `llm.api_key`, or the provider's usual variable
  (for example `DEEPSEEK_API_KEY`) when it is unset. Servers on your machine need no key.
- **Endpoint:** leave `llm.base_url` empty for the provider's usual address. Set it for a region, a
  gateway or your own server. Switching provider in Settings clears it.

## Providers

| Choice in Settings | `llm.provider` | Key | Usual endpoint | Suggested models |
|---|---|---|---|---|
| Tomosu free account | `tomosu` | none: your Tomosu cloud sign-in | Tomosu cloud | where it runs: `bedrock` (Amazon Bedrock) or `azure-ai-foundry` (Azure AI Foundry) |
| Anthropic (Claude) | `anthropic` | `ANTHROPIC_API_KEY` | api.anthropic.com | `claude-opus-5-5`, `claude-sonnet-5-5`, `claude-haiku-5-5` |
| OpenAI | `openai` | `OPENAI_API_KEY` | api.openai.com | `gpt-5.6-sol`, `gpt-5.2`, `gpt-5.1` |
| Google Gemini | `gemini` | `GEMINI_API_KEY` | generativelanguage.googleapis.com | `gemini-3.8-flash`, `gemini-3.5-flash-lite` |
| DeepSeek | `deepseek` | `DEEPSEEK_API_KEY` | api.deepseek.com | `deepseek-flash`, `deepseek-v4-pro` |
| Mistral | `mistral` | `MISTRAL_API_KEY` | api.mistral.ai | `mistral-medium-latest`, `codestral-latest` |
| Groq | `groq` | `GROQ_API_KEY` | api.groq.com/openai/v1 | `openai/gpt-oss-120b`, `qwen/qwen3.6-27b` |
| xAI (Grok) | `xai` | `XAI_API_KEY` | api.x.ai | `grok-4.7` |
| Moonshot (Kimi) | `moonshot` | `MOONSHOT_API_KEY` | api.moonshot.ai | `kimi-k2.7-code`, `kimi-k3` |
| Alibaba Qwen | `qwen` | `DASHSCOPE_API_KEY` | dashscope-intl.aliyuncs.com | `qwen3-coder-plus`, `qwen3-coder-next` |
| Z.ai (GLM) | `zai` | `ZAI_API_KEY` | api.z.ai | `glm-5.2` |
| OpenRouter | `openrouter` | `OPENROUTER_API_KEY` | openrouter.ai/api/v1 | `openrouter/auto`, any model it lists |
| Together AI | `together` | `TOGETHER_API_KEY` | api.together.xyz | `openai/gpt-oss-120b` |
| Fireworks AI | `fireworks` | `FIREWORKS_API_KEY` | api.fireworks.ai | `accounts/fireworks/models/gpt-oss-120b` |
| Cerebras | `cerebras` | `CEREBRAS_API_KEY` | api.cerebras.ai | `gpt-oss-120b` |
| Azure OpenAI / AI Foundry | `azure-openai` | `AZURE_OPENAI_API_KEY` | **yours**: `https://<resource>.openai.azure.com/openai/v1` | your deployment name |
| Amazon Bedrock | `bedrock` | `AWS_BEARER_TOKEN_BEDROCK` (a Bedrock API key) | bedrock-mantle.us-east-1.api.aws/v1 (change the region) | `openai.gpt-oss-120b` |
| Ollama | `ollama` | none | http://localhost:11434/v1 | `qwen3-coder`, `gpt-oss:20b` |
| LM Studio | `lmstudio` | none | http://localhost:1234/v1 | whatever is loaded |
| Other OpenAI-compatible endpoint | `openai-compatible` | optional | **yours** | any |
| Other Anthropic-compatible endpoint | `anthropic-compatible` | optional | **yours** | any |

Model names were checked on the providers' pages on 2026-11-22.

## Examples

```bash
# A cheap hosted model
TOMOSU_LLM_ENABLED=true TOMOSU_LLM_PROVIDER=deepseek TOMOSU_LLM_MODEL=deepseek-flash DEEPSEEK_API_KEY=sk-...

# A model on your own computer (nothing leaves it)
TOMOSU_LLM_ENABLED=true TOMOSU_LLM_PROVIDER=ollama TOMOSU_LLM_MODEL=qwen3-coder

# Any other host that speaks OpenAI's format
TOMOSU_LLM_ENABLED=true TOMOSU_LLM_PROVIDER=openai-compatible TOMOSU_LLM_BASE_URL=https://llm.internal/v1 TOMOSU_LLM_MODEL=my-model
```

From Docker, a model on the host computer is at `http://host.docker.internal:11434/v1` (Ollama).

## The Tomosu free account

Free model credit for a limited time. Sign up or sign in to Tomosu cloud on **Profile**, then
choose **Tomosu free account** and where the requests run: **Amazon Bedrock** or **Azure AI
Foundry** (`llm.model: bedrock` or `azure-ai-foundry`). No key and no other account; Tomosu cloud
picks the model on that platform. The engine sends the same requests it
would send to any provider (the functions involved, the file's imports and the rule's public text,
credential-looking values hidden first) to Tomosu cloud with your sign-in. Tomosu cloud runs the
model on Tomosu's own Amazon Bedrock and Azure AI Foundry accounts, answers, and keeps neither; the
engine never talks to those accounts directly. When the credit is used up or the free period ends,
the engine says so, the rules' findings are unchanged, and you can switch to your own key (including
your own Bedrock or Azure account, listed separately) or a model on your machine. Setup health shows when
the account is chosen but nobody is signed in.

## What never changes

Whatever the provider: the rules' findings and template fixes are identical with the model on, off,
slow or failing; nothing is sent until you turn model assist on; only the functions involved are
sent, never other files, runtime evidence beyond a redacted summary, or Pro detection logic. See
[PRIVACY.md](PRIVACY.md) and [model-assist.md](model-assist.md).

Your key and the code only go to the address you configured. If the provider (or a proxy in front
of it) answers with a redirect to a different host, the engine refuses it and reports the error,
so nothing is sent to the new address; a redirect on the same address (a trailing slash, say) is
still followed. If you see "refused a redirect", set `llm.base_url` to the final address. Code-host,
registry, storage and alert requests may follow a redirect to another host (a repository archive
download, say), but they drop tokens and keys first, never re-send a request body there, and never
switch from https to http.
