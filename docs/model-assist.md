# Model assist (your own model)

Model assist lets a model **you** choose help with the findings. It is **off by default**. While it is off, no model is ever called and nothing is sent anywhere. The rules' findings and their template fixes are the same whether it is on or off: a model can add notes, rank a finding lower and offer drafted fixes, but it never changes or removes what a rule found (unless you turn on `llm.hide_doubted`).

Providers: your free Tomosu account, OpenAI, Anthropic, Google Gemini, hosts of cheaper and open models (DeepSeek, Mistral, Groq, xAI, Kimi, Qwen, GLM, OpenRouter, Together, Fireworks, Cerebras), your cloud account (Bedrock, Azure), a model on your own machine (Ollama, LM Studio), or any OpenAI- or Anthropic-compatible endpoint: see [model-providers.md](model-providers.md). Your code goes only to the provider you configure; only the Tomosu free account, if you choose it, goes to Tomosu cloud, which runs the model and keeps nothing.

## Turning it on

Put the settings in `config.yaml` (`llm:` block), in a `.env` file, or in environment variables. The order of precedence is flag, then environment variable, then `.env`, then `config.yaml`, then default. Example `.env`:

```
TOMOSU_LLM_ENABLED=true
TOMOSU_LLM_PROVIDER=openai
TOMOSU_LLM_MODEL=<a model your key can use>
TOMOSU_LLM_API_KEY=<your key>
```

`tomosu config init --env` writes a `.env.example` with every variable. `tomosu config check` shows each setting, its value and where it came from. Keys are always masked.

## What it does: one routing point, three cases

| The rules found… | The model is asked to… | What you see |
|---|---|---|
| **1.** A finding with a template fix | Check that the finding is real and that the template fix suits this code | A verdict: *confirmed*, *doubtful* (ranked lower, still shown) or *fix does not suit* (an alternative AI-drafted fix is offered next to the unchanged template fix) |
| **2.** A finding with no template fix | Give a verdict and draft a fix, in the same request | An *AI-drafted* fix, only if it passes the same checks as a template fix: the file still parses, no signature changes, and the rule stops matching. A draft that fails is sent back with the reason, up to `llm.repair_attempts` times. If none passes, the written guidance stays |
| **3.** Nothing, in some functions | Review the riskiest functions (chosen from the index: outbound calls, error handling, loops, concurrency). It must name one of the loaded rules' categories and the exact lines | *AI-suggested* findings, ranked below rule findings. Each claim is **grounded**: if the quoted code is not on the lines named, or the category needs a dependency the function does not use (for example a caching claim with no cache call), the claim is dropped. Kept claims get a drafted fix like case 2 |

Case 3 suggestions are **shown** next to rule findings, labelled AI-suggested and ranked below them (owner 2026-11-14: hiding them whenever any rule matched elsewhere hid exactly the weaknesses the rules miss). Set `llm.show_suggested: false` to keep them in shadow (counted and remembered, not shown) until `make eval-live` passes with your model; see `bench/llm/README.md`.

Every step is recorded on the finding and shown by `tomosu explain`, in the JSON and SARIF reports, in the pull request comment ("Why (agent steps)") and in the local UI.

## Budget and safety

- **One budget per run:** `llm.max_calls` requests, `llm.max_functions` functions reviewed, `llm.max_run_tokens` estimated tokens and `llm.max_run_time` (default 10 minutes). Requests of one kind go out `llm.concurrency` at a time (default 4). When time runs out, the work already finished is kept, counted and shown, and the rest is skipped.
- **Never blocking:** the model works on a copy of the findings. If the provider is missing, fails, is slow or runs out of time, you get exactly the rules' findings. This is enforced by tests.
- **What is sent:** the function involved (every line numbered, likely secrets replaced by placeholders and restored locally), the file's import lines, the check's public name, risk and guidance, and the template fix's diff (case 1). Never other files, runtime evidence, or any check's detection logic.
- **Visibility:** an opening notice says what is sent and to which provider, and a closing line counts what the model did, for example `model (openai gpt-x): 9 confirmed, 1 doubted, 3 fixes drafted, 0 new patterns, 5 of 30 requests used`.
- **Nothing is applied automatically.** Drafted fixes are shown as patches. You apply them only by choosing Accept (§6.4c).

## In the running engine

With `llm.runtime` on (the default when model assist is on), `tomosu run` does the same for the findings of repositories it has a source folder for (`--source repo=dir`), in the background. The findings list never waits for it. The local UI's **Agent** page shows the recent agent work and this week's digest. A finding's page shows the model's verdict and drafts, and a **Seen elsewhere** banner when the same check flags code in other repositories or services.

## On a branch scan

**Pre-Merge** in the console uses **Tomosu Intelligence** on every scan whenever the agent is on in Settings (owner, 2026-11-18; there is no tick box). It runs the same three cases over that branch's findings, under the same budget, while the downloaded code is still on the engine's machine; the code is deleted when the scan ends, as it is for a scan without the model. Public repositories get it only when the person may make changes in the console. With the agent off or not set up, the Scan page shows what rules-only scans miss and links to Settings, and turning it off in Settings asks first. Scripts can still ask for a rules-only scan with `assist=0`. From the terminal, `tomosu scan --github owner/name --branch x` has had model assist all along, since it runs the ordinary scan over the downloaded branch.

## Memory and digest

Verdicts, drafts and suggestions are kept locally in the engine's state database (`<data-dir>/state/state.db`, readable by you only) for `llm.memory_days` (default 180). Nothing in it leaves the machine.

- A finding that already has a verdict is not asked about again (the summary counts it as *reused*).
- Earlier verdicts on the same check are shown to the model as examples.
- `tomosu memory show` lists what is remembered. `tomosu memory reset --yes` deletes it.
- `tomosu digest --since 7d [--json]` summarises the work: runs and requests, verdicts, drafts that passed or failed, new patterns, accept and reject counts with reasons, and the patterns most often seen.

## From suggestions to rules

**In the console:** accept a finding from Tomosu Agent and it appears under **Contributions → New rule discovered by Tomosu Agent → By pattern → your rules**. **Make a rule** writes it to `<data-dir>/proposed-rules/<category>.proposed-<name>/` (its `check.yaml` plus `tests/positive` with the accepted code and `tests/negative` with the checked fix) and opens it on **Rules**, where its examples are shown and it can be edited, tested, made active or contributed.

**Rejected findings:** under **Contributions → Rejected findings → your rules**, **Correct the rule** copies the finding's rule into your rules (`<data-dir>/custom-rules/<rule>.custom/`) with the rejected code as a negative example, and opens it to edit and test. It stays in shadow until you make it active. **Contribute** prepares the same as a contribution to the shared rules.

**Sending a contribution:** on its review page, **Open a pull request on GitHub** opens GitHub in a new tab with a proposal for the rules repository (`contrib.github_repo`, default `tomosuai/tomosu` for now) filled in, and brings you back to Contributions: one file directly in the `contributions/` folder (`<rule folder>-<kind>-<id>.md`) holding the description, your sign-off and each file. When you are signed in with GitHub, the credit and sign-off are filled in with your name and GitHub no-reply address. Press **Propose new file** and **Create pull request**; GitHub forks the repository and opens it from your own account, with no token. **Sent and saved** then follows it, by the contribution id the pull request carries: *Proposed on GitHub* (with a **Create PR** button) until you create the pull request, then its number: *PR #42 open*, and *PR #42 merged* or *PR #42 closed without merging*. It reads GitHub as you, else with the GitHub App when it is installed on the rules repository. **Other ways to send** keeps the previous options: a private rules repository you have a token for, or a file saved in `<data-dir>/contributions/`.

**From the terminal:** when people accept the same pattern at least twice, `tomosu rules propose` does the same for every such pattern:

1. It writes a rule folder with the flagged code as positive examples and the verified AI drafts as negative examples (all taken from local memory).
2. With model assist on, your model writes the rule's condition from the index facts of those examples. The engine runs `rules test`, sends failures back, and tries again (`--attempts`, default 3).
3. A rule that passes is written with `status: shadow`: it is evaluated but never shown. One that does not pass is written as a `candidate` for a person to finish. Its tier stays `unassigned`.

Making a proposed rule active is always a person's decision.

**Severity.** Tomosu Agent rates each finding critical, high or low (outage or data loss; fails under real load or a dependency failure; rare or minor). Without a rating, the finding is weighted like the rules of its category. It sits one step lower until a fix is drafted and checked, and only its own critical rating with a checked fix, or production evidence, makes it Critical.

## Settings

Each provider keeps its own key, so switching provider in Settings needs no new key: the chosen provider's key is used, and `llm.api_key` only when that provider has none.

Model settings are read when the engine starts. After saving one, every page shows **Settings changed. Restart the engine to apply them.** with a **Restart now** button for admins: the engine shuts down cleanly and starts again in place, with the same command and environment, and nobody is signed out. Where the engine runs under a supervisor that you prefer to use, restart it there instead.

Every setting can also be an environment variable; `engine/.env.example` lists them all with a comment each (copy it to `.env`, which git ignores).

| Key (`config.yaml`) | Variable | Default | What it does |
|---|---|---|---|
| `llm.enabled` | `TOMOSU_LLM_ENABLED` | `false` | Turns model assist on |
| `llm.provider` | `TOMOSU_LLM_PROVIDER` | `openai` | `tomosu` (free account), `anthropic`, `openai`, `gemini`, `deepseek`, `mistral`, `groq`, `xai`, `moonshot`, `qwen`, `zai`, `openrouter`, `together`, `fireworks`, `cerebras`, `azure-openai`, `bedrock`, `ollama`, `lmstudio`, `openai-compatible` or `anthropic-compatible` ([model-providers.md](model-providers.md)) |
| `llm.model` | `TOMOSU_LLM_MODEL` | (required) | Model name. Settings offers every provider: choosing one suggests its models and fills in the recommended one; the field also takes any name, and **Load models** asks the provider for its current list (only the key is sent). A model that clearly belongs to another provider (a Claude model with `openai`) is refused when saving. |
| `llm.anthropic_api_key` | `TOMOSU_LLM_ANTHROPIC_API_KEY` | | Anthropic's key, used when the provider is `anthropic` |
| `llm.openai_api_key` | `TOMOSU_LLM_OPENAI_API_KEY` | | OpenAI's key, used when the provider is `openai` |
| `llm.api_key` | `TOMOSU_LLM_API_KEY` | the provider's usual variable (for example `DEEPSEEK_API_KEY`) | The key for every provider other than Anthropic and OpenAI (write `${VAR}` in `config.yaml`); not needed for the Tomosu free account or a model on your machine |
| `llm.base_url` | `TOMOSU_LLM_BASE_URL` | the provider's | The provider's endpoint when it is not the usual one: a region, a gateway, your own server. Required for `azure-openai` and the `*-compatible` providers. Switching provider in Settings clears it |
| `llm.validate` | `TOMOSU_LLM_VALIDATE` | `true` | Case 1 |
| `llm.draft` | `TOMOSU_LLM_DRAFT` | `true` | Drafted fixes (cases 2 and 3) |
| `llm.review` | `TOMOSU_LLM_REVIEW` | `true` | Case 3 |
| `llm.runtime` | `TOMOSU_LLM_RUNTIME` | `true` | Model assist inside `tomosu run` |
| `llm.digest` | `TOMOSU_LLM_DIGEST` | `true` | Weekly digest |
| `llm.repair_attempts` | `TOMOSU_LLM_REPAIR_ATTEMPTS` | `2` | Retries after a draft fails verification |
| `llm.hide_doubted` | `TOMOSU_LLM_HIDE_DOUBTED` | `false` | Hide rule findings the model doubts |
| `llm.show_suggested` | `TOMOSU_LLM_SHOW_SUGGESTED` | `true` | Show AI-suggested findings next to rule findings (`false` keeps them in shadow) |
| `llm.memory_days` | `TOMOSU_LLM_MEMORY_DAYS` | `180` | How long memory is kept |
| `llm.timeout` | `TOMOSU_LLM_TIMEOUT` | `60s` | Per request |
| `llm.max_calls` | `TOMOSU_LLM_MAX_CALLS` | `30` | Requests per run |
| `llm.max_functions` | `TOMOSU_LLM_MAX_FUNCTIONS` | `20` | Functions reviewed per run (case 3) |
| `llm.max_batch_tokens` | `TOMOSU_LLM_MAX_BATCH_TOKENS` | `6000` | Estimated tokens per request |
| `llm.max_run_tokens` | `TOMOSU_LLM_MAX_RUN_TOKENS` | max_calls × max_batch_tokens | Estimated tokens per run |
| `llm.max_run_time` | `TOMOSU_LLM_MAX_RUN_TIME` | `10m` | Time per run |
| `llm.concurrency` | `TOMOSU_LLM_CONCURRENCY` | `4` | Requests in flight at once (1 sends them one by one) |

The earlier variable names `TOMOSU_MODELS_PROVIDER`, `TOMOSU_MODELS_MODEL`, `TOMOSU_MODELS_BASE_URL` and `TOMOSU_MODELS_API_KEY` still work.

## Trying it without a key

`tomosu dev practice-model` is a stand-in provider that answers from recorded answers (`bench/llm/recorded.json`). It is not a real model. It knows only the demo's functions. It is used by the benchmark and by [the try-it guide](try-it/05-model-assist.md).
