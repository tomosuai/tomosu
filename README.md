<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-dark.svg">
    <img src="docs/images/logo-light.svg" alt="Tomosu" width="120">
  </picture>
</p>

<h1 align="center">Tomosu</h1>

<p align="center">
    <em><strong>Continuous reliability intelligence for software factories and agents.</strong></em>
</p>

<p align="center">
<a href="https://github.com/tomosuai/tomosu/releases/latest"><img src="https://img.shields.io/github/v/release/tomosuai/tomosu" alt="Latest release"></a>
<a href="https://www.npmjs.com/package/@tomosu/mcp"><img src="https://img.shields.io/npm/v/@tomosu/mcp?label=npm%20%40tomosu%2Fmcp" alt="npm"></a>
<a href="https://github.com/tomosuai/tomosu/actions/workflows/ci.yml?query=branch%3Amain"><img src="https://github.com/tomosuai/tomosu/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
<a href="https://github.com/tomosuai/tomosu/blob/main/LICENSE"><img src="https://img.shields.io/github/license/tomosuai/tomosu" alt="License"></a>
<a href="https://opentelemetry.io/"><img src="https://img.shields.io/badge/OpenTelemetry-native-425CC7?logo=opentelemetry&logoColor=white" alt="OpenTelemetry native"></a>
</p>

<p align="center">
  <a href="https://tomosu.ai/docs">Documentation</a> ·
  <a href="#quick-start">Quickstart</a> ·
  <a href="docs/try-it/README.md">Try it</a> ·
  <a href="#work-with-claude">Work with Claude</a> ·
  <a href="CONTRIBUTING.md">Contributing</a>
</p>

---

Tomosu is an open-source, OpenTelemetry-native engine in a single binary. It checks every change
before merge, watches your production signals, links what production feels back to the function
that causes it, and proposes a fix with the evidence behind it — whether a person or a coding agent
wrote the code. It runs in your environment: source code stays in it unless you turn on model
assist, no account is needed, and it works offline. When it is online it shares usage statistics
with Tomosu cloud by default; you can turn that off in the console's Settings or from the terminal
([Privacy](#privacy)).

## Table of Contents

- [Why Tomosu?](#why-tomosu)
- [Supported languages](#supported-languages)
- [Quick Start](#quick-start)
- [Product Tour](#product-tour)
- [Commands](#commands)
- [Use Tomosu in your AI assistant (MCP)](#use-tomosu-in-your-ai-assistant-mcp)
- [Work with Claude](#work-with-claude)
- [Architecture](#architecture)
- [Privacy](#privacy)
- [Contributing](#contributing)
- [Troubleshooting](#troubleshooting)
- [FAQ](#faq)
- [Documentation](#documentation)
- [License](#license)

## Why Tomosu?

Software is now written faster than anyone can judge it, and much of it by AI agents. Review is the
bottleneck and on-call pays the difference. Code review asks whether code is correct; observability
tells you what broke, after it broke. Nothing in between asks: **will this change stay reliable in
production?** Generic best practice is already inside every model. What no model has is **your
production linked to your code**, and evidence of **which fixes actually held**. Tomosu builds both.

| | |
| --- | --- |
| 🛡️ **Prevent** | One rules matrix checks code before merge, ranked by whether production has already felt that kind of failure. |
| 🔍 **Investigate** | Every runtime signal is followed through spans, stack frames, recent changes and the call graph to the code causing it, then fixed through the same rules. |
| ✅ **Prove** | Each accepted fix becomes a pull request through your own CI, and is followed to production until it is kept or reverted. |
| 📏 **Deterministic** | Rules detect, models explain and fix, evidence decides: the same code gives the same answer, every finding shows the facts that matched, and every claim a model makes is checked against your code. |
| 🤖 **Model optional** | Your free Tomosu account or your own key (OpenAI, Anthropic, Gemini, DeepSeek, Mistral, Groq, OpenRouter, Bedrock, Azure, a local model or any compatible endpoint; see [model providers](docs/model-providers.md)). |
| 🔒 **Private** | The engine runs in your environment; no account needed; works offline; usage sharing can be turned off. |
| 📡 **OpenTelemetry native** | The runtime side ingests any OTLP, alongside the backend you already run. |

**The rules matrix is the heart of the project:** a growing, evidence-backed catalogue of
reliability patterns and anti-patterns, with the same category IDs before merge and at runtime.
Community rules are open and stay open (DCO sign-off, no contributor agreement), and they get
sharper from what people contribute back: rules made from accepted fixes and corrections from false
positives, each sent as a pull request you review first. Full design:
[`docs/architecture.md`](docs/architecture.md).

## Supported languages

| Language | Code analysis (pre-merge, code↔production linking) | Extensions |
|---|---|---|
| Python | ✅ | `.py` |
| JavaScript | ✅ | `.js` `.jsx` `.mjs` `.cjs` |
| TypeScript | ✅ | `.ts` `.tsx` `.mts` `.cts` |
| Go | ✅ | `.go` |
| Rust | ✅ | `.rs` |

The **runtime side ingests any OTLP**, whatever your services are written in. What needs an indexed
language is the code index: in another language you get no pre-merge findings and no link from a
runtime signal to a function.

## Quick Start

### 📦 Install a release

For macOS 13 or later and Linux with glibc 2.34 or later (RHEL 9, Ubuntu 22.04, Debian 12 and newer),
Intel and ARM. On Windows, use WSL or Docker.

```bash
brew install tomosuai/tap/tomosu                  # Homebrew (macOS, Linux); answer y to trust the tap
curl -fsSL https://raw.githubusercontent.com/tomosuai/tomosu/main/scripts/install.sh | sh   # or: checks the download, installs to ~/.local/bin
tomosu scan ~/src/your-service                    # rules are built in: no setup, no account
```

Each finding names the place, the production failure it prevents and, where it can, a drop-in fix
(shortened; from the demo shop in this repository):

```
1. Critical · [Pre-merge review] Retry repeats payments or other one-time actions (22.retry-repeats-one-time-action)
   app.py:72  in checkout
   Risk: A POST or PATCH is retried without an idempotency key, so if the first attempt succeeded but its reply was lost, the action happens twice.
   Fix (drop-in, unverified until your tests run):
     +    idempotency_key = str(uuid.uuid4())  # tomosu: 22.retry-repeats-one-time-action
          for attempt in range(3):
              try:
     -            resp = requests.post(PAYMENTS + "/charge", json=order)
     +            resp = requests.post(PAYMENTS + "/charge", json=order, headers={"Idempotency-Key": idempotency_key})
...
17 findings in 1 file · 218 checks · rules community/v0.1.0
```

The image is `ghcr.io/tomosuai/tomosu`; for your assistant, `npx -y @tomosu/mcp` (see
[below](#use-tomosu-in-your-ai-assistant-mcp)). Every release has checksums, build provenance and a
signed image: [Releases](https://github.com/tomosuai/tomosu/releases).

### 🐳 Try the demo (no Go toolchain needed)

Five containers: an instrumented shop with reliability problems planted in it, flaky partner
services, a load generator, a real OpenTelemetry Collector, and the engine. You need
[Docker](https://www.docker.com/products/docker-desktop/) and ports 7600, 8000, 4317 and 4318 free.

```bash
docker compose -f demo/docker-compose.yml up -d --build   # first run: 5-10 min
open http://localhost:7600                                # give it a minute of traffic
docker compose -f demo/docker-compose.yml run --rm --entrypoint tomosu engine scan /src/shop   # the pre-merge side
docker compose -f demo/docker-compose.yml down -v         # stop and delete its data
```

You should see both services with request counts, error rates and p95, every endpoint linked to the
file, line and function behind it, outbound dependency calls and redacted log messages.
Plain-language walkthroughs: [`docs/try-it/`](docs/try-it/README.md).

### 🔨 Build from source and scan your code

Needs **Go 1.26+**, a **C compiler** (tree-sitter is C) and **GNU Make** 3.81+ (macOS's `make` works).
Or run `./setup.sh`: it asks what you want (the demo, a scan of your code, or the engine for your
services), builds what is needed and writes the Collector and SDK settings to paste
([`docs/setup.md`](docs/setup.md)).

```bash
make deps snapshot                                # modules, plus bin/tomosu with its rules embedded
export PATH="$PWD/bin:$PATH"
tomosu scan ~/src/your-service                    # a local checkout
tomosu scan . --diff origin/main                  # only what your branch changes
tomosu scan . --format sarif --out tomosu.sarif   # GitHub code scanning, IDEs
tomosu fix accept <id> --dry-run                  # show a drop-in fix; drop --dry-run to write it
```

`make snapshot` is required on a fresh checkout (it signs and embeds the rules; without it `scan`
says `no rules found`). Scanning needs no telemetry, no running engine and no account, and works
offline. Every finding names the file, line and function, the production failure it prevents, the
fix and the rules version. A **drop-in fix** only adds code and is checked before it is shown;
findings whose safe fix would change logic (N+1 queries, for example) get guidance only. Settings
can live in `config.yaml` (`tomosu config init`), environment variables or a `.env` file. Details:
[`docs/scan.md`](docs/scan.md), images and versions: [`docs/development.md`](docs/development.md).

## Product Tour

`http://localhost:7600/dashboard` is the engine's web console.

![The Tomosu console dashboard](docs/images/dashboard.png)

| Page | What you do there |
|---|---|
| Dashboard | Recommended actions until setup is done, then PRI charts, fix pull requests and **Fixes in flight** |
| Pre-Merge | Scan any branch of your own repositories (GitHub, GitLab, Bitbucket) or any public repository |
| Runtime | Services and endpoints linked to code, what to fix per service, a PDF report and **Auto Fix** |
| Context graph | A system map per repository: business areas, services and dependencies, down to the code; export to JSON, GraphML or Cypher |
| Findings | One card per rule, each place with a **confidence score**; Accept / Reject, **Auto Fix**, **Accept all**, the reasoning as **Why** cards, **How this connects** to production and the **Fix safety** timeline |
| Community Rules, Pro Rules | The catalogue with each rule's track record; customize, test, roll back. Pro rules arrive encrypted and never show how they detect |
| Contributions | Rules from accepted Tomosu Agent findings and corrections from rejected ones, proposed as a pull request; **Auto Contribute** plans everything not yet sent |
| Agent, Memory, Audit reports | What Tomosu Agent did and remembers; decisions and the reliability weakness rate |
| Connect, Indexes & storage, Settings, Profile, Setup health | Code hosts, code indexes, every setting with its source, your plan, and what is missing with the fix |

![Findings with confidence scores and Accept / Reject](docs/images/findings.png)

- **Accept** puts the fix into one pull or merge request per repository and branch, **as you**. A
  person reviews and merges it: Tomosu never merges anything by itself. **Auto Fix** lets Tomosu
  Agent plan accept / reject / leave for you; nothing changes until you click **Apply plan**.
- **Sign in** with GitHub (your own private GitHub App, made in one click), GitLab or Bitbucket
  (your own OAuth application): [`docs/github.md`](docs/github.md),
  [`docs/integrations.md`](docs/integrations.md).
- **PRI** (Production Reliability Index): a 0–100 score with eight indices, live after every
  Accept, Reject or scan, with a free Tomosu cloud account. Only opaque handles and numbers leave
  the engine.
- **Fix safety** follows each accepted fix: merged, in the code, deployed, kept 14 days or
  reverted (free); checks and production after the deploy with Tomosu cloud.
- **Tomosu Agent** (optional, off by default, nothing sent while off) validates rule findings,
  drafts fixes where no template fits and finds problems no rule matched, all checked against your
  code and within a daily budget: [`docs/model-assist.md`](docs/model-assist.md).

**Who can do what.** Viewing needs nothing. First-time setup on the engine's own computer needs no
key; in Docker you open the one-time unlock link the engine prints. After that people sign in with
GitHub, GitLab or Bitbucket, and scripts, CI and agents use named access keys
(`tomosu keys create`). Details, PRI and fix safety: [`docs/console.md`](docs/console.md).

## Commands

```
tomosu config init|check         write an example config.yaml (or .env.example with --env), or check one
tomosu scan .                    pre-merge analysis (text, JSON, SARIF, GitLab Code Quality, --pdf report); bare `scan` uses config.yaml
tomosu scan . --diff origin/main only what your branch changes
tomosu scan --github owner/name [--branch b] [--public]   scan a branch through your app, or any public repository
tomosu index . --out index.json  build a code index (CI publishes these); index push|pull to your storage
tomosu explain <finding-id>      the full reasoning trail behind a finding
tomosu fix accept|reject <id>    write a fix into your checkout, or dismiss the finding
tomosu fix accept --pr <id>      open the fix as a pull request as you, for review
tomosu fix draft <id>            ask your own model for a fix as a patch file (never applied for you)
tomosu fix prs | fix timeline    fix pull requests from Accept, and each fix on its way to production
tomosu run                       OTLP receiver, context graph, runtime signals, console on :7600
tomosu runtime [--pdf f --service s]   the services a running engine sees, or one service's PDF report
tomosu graph                     the Production Context Graph (summary, or --format json|graphml|cypher)
tomosu health                    a running engine's setup health, with fixes
tomosu agent status|ask <id>     when the agent works, today's model budget; ask it about one finding now
tomosu ingest pause|resume       stop or restart taking in OpenTelemetry data (dropped and counted; senders never slowed)
tomosu publish --to github|gitlab|bitbucket --report results.json   post or update the PR/MR comment from CI
tomosu connect github | login github | logout | auth status   your own GitHub App, and who is signed in
tomosu keys create --name NAME   an access key for scripts, CI and agents (keys list, keys revoke ID)
tomosu unlock-link               a one-time link that opens the console ready to make changes
tomosu cloud status | off | on   what is sent to Tomosu cloud and why; stop or allow all of it
tomosu memory show|stats|reset   what Tomosu Agent remembers locally
tomosu audit [--since 30d]       audit report (text, JSON or CSV)
tomosu rules ...                 validate, test, new, try, propose, contribute, bundle, pull, import, watch, status, rollback
tomosu mcp                       every feature as MCP tools for Claude, Cursor or VS Code (the engine runs inside it)
tomosu mcp install claude-code   add it to an assistant (claude-desktop, cursor, vscode too)
```

Every button in the console also has a command (a test fails if one ever lacks it), acting as you
(`tomosu login … --engine URL`) or as a key (`--token`). From CI, each run updates one comment on the
pull or merge request and uploads the host's native report (SARIF, GitLab Code Quality, Bitbucket
Code Insights); public repositories never receive runtime evidence. Every feature with its command:
[`docs/parity.md`](docs/parity.md); CI: [`docs/integrations.md`](docs/integrations.md).

## Use Tomosu in your AI assistant (MCP)

`tomosu mcp` lets Claude Code, Claude Desktop, Cursor, VS Code or any other MCP client use Tomosu for
you: scan code, read findings and production signals, and apply fixes. The engine runs inside it, on
your computer, so there is nothing else to start and no account is needed.

**1. Install Tomosu.** [Install a release](#-install-a-release) or
[build it from source](#-build-from-source-and-scan-your-code) (macOS or Linux; on Windows, use WSL).
With Node.js you can skip this step: `claude mcp add tomosu -- npx -y @tomosu/mcp` does both.

**2. Add it to your assistant.** Run this in your project's folder, then restart the assistant:

```bash
tomosu mcp install claude-code      # or claude-desktop, cursor, vscode
```

For any other MCP client, set the command to `tomosu` with the argument `mcp`.

**3. Ask.** For example:

- *"Scan this folder with Tomosu. What should I fix first?"*
- *"Review my change against origin/main before I merge."*
- *"Show me the evidence for that finding, then apply the fix."*
- *"Set up OpenTelemetry for this service."* or *"Read my production data from Datadog."*

**You stay in control.** Tomosu asks before it changes your code, data or settings. To offer only the
tools that look, add `--scope read` after `mcp` in the assistant's settings. What a tool answers,
including code snippets, goes to the assistant you use and its provider ([Privacy](docs/PRIVACY.md)).

**For a team,** point each person's assistant at a shared engine, with an access key made on that
engine (`tomosu keys create --name <who> --scope read`):

```bash
tomosu mcp install claude-code --engine https://engine.example.com --token <access key>
```

This offers only the tools that look. For scans and fixes too, make the key with `--scope write` and
add `--write` to the command. It writes the key into the assistant's settings file (`.mcp.json` for
Claude Code): keep it out of version control.

Claude Desktop also installs it in one click: download `tomosu.mcpb` from the
[latest release](https://github.com/tomosuai/tomosu/releases/latest) and open it. All tools, Datadog
setup, MCP over HTTP and troubleshooting: [`docs/mcp.md`](docs/mcp.md).

## Work with Claude

Claude (Claude Code in your terminal, or the Claude app with access to your machine) can set up,
run and extend Tomosu through the same CLI and console API you use.

**The quickest way is [MCP](#use-tomosu-in-your-ai-assistant-mcp):** it gives Claude every feature of
the console and the CLI as tools, and asks you before changing anything.

- **Give it an access key** so its actions carry its own name in the audit log:
  `tomosu keys create --name claude` (sent as `Authorization: Bearer <key>`).
- **The rules still hold:** a person's **Accept** or **Apply plan** is what changes code, and nothing
  merges without your own checks.

> **"Scan this repo with Tomosu and fix the critical findings."**

> **"Our services show up in Tomosu but nothing links to code. Read `tomosu health --engine
> http://localhost:7600` and `tomosu runtime --json`, find what's missing (version, environment,
> code attributes, index) and fix it in this repository."**

More prompts, for instrumenting OpenTelemetry, fixes, the context graph, rules and setup:
[`docs/claude.md`](docs/claude.md).

## Architecture

One engine, one binary: pre-merge checks, OTLP ingest, the context graph, runtime signals and the
console all run in your environment. Your repository supplies the **code index**, your
OpenTelemetry pipeline supplies the **traffic**, and the engine joins them on `service.name` and
`service.version` (the deployed commit).

```
GitHub                                  your storage           engine (tomosu run)            your apps
PR    → scan --diff → comment + SARIF                          ◄── OTLP copy from Collector ◄── OTel SDK
main  → index --pack → index push ────► S3 / GCS / Azure ────► matches service + commit       service.name
                                                               pre-merge checks + runtime     service.version=<commit>
                                                               signals → Pre-merge + Runtime
```

- **Add the engine as one extra exporter** in the Collector you already run, alongside your current
  backend, never instead of it, with a small bounded queue and short retries so it can never back up
  your pipeline. Ports: 4317 (OTLP/gRPC), 4318 (OTLP/HTTP), 7600 (console); `127.0.0.1` by default.
- **Code indexes** hold facts and short fragments, never whole source files. They are built in your
  CI and kept in your own storage (a folder, S3 or compatible, GCS, Azure Blob), so the engine never
  needs access to your repository.
- **A weakness in code whose symptom shows in production** is labelled **Pre-merge + Runtime** and
  ranked first.
- **Connecting GitHub** creates your own private app; its keys stay in your engine, people act as
  themselves, and branch scans are deleted when they end.

Set it up: [`docs/runtime.md`](docs/runtime.md) (telemetry, flags, Collector settings),
[`docs/code-indexes.md`](docs/code-indexes.md) (storage and CI), [`docs/github.md`](docs/github.md)
(the GitHub connection). Planned: a Helm chart and `tomosu doctor`.

## Privacy

**Your code stays with you.** The engine runs in your environment, and code indexes live in
storage you own. Scanning works offline with no account. Code goes out only through features you
turn on (model assist sends the functions involved to the model provider you choose, and the Pro
CI/CD check sends the fix's diff to Tomosu cloud) and through fixes and contributions a person sends
to your code host.

**What the engine shares.** To improve the rules for everyone, the engine sends Tomosu cloud usage
and rule-outcome statistics and, with identity on, the logins, user ids and names of people who use
it and the names of public repositories. It is on by default in builds made with `make build`, the
Docker images, `setup.sh` and the demo (a plain `go build` has no cloud address and sends nothing).
It never includes code, file paths, private repository names or secrets.

**Turn it off:** `tomosu cloud off` (everything, for your user account on this computer),
**Settings → Tomosu cloud** or `TOMOSU_CLOUD_ENABLED=false` (this engine), or `DO_NOT_TRACK=1`
(what is sent without a sign-in). `tomosu cloud status` shows what is on and why.
[`docs/PRIVACY.md`](docs/PRIVACY.md) lists everything that leaves the engine.

## Contributing

The rules matrix is the point of the project, and rules are the easiest place to help:

- **A rule:** `tomosu rules new <id>`, then `tomosu rules test <dir>`. Rules live in
  `rules/v1/pre-merge/<language>/<id>/` and `rules/v1/runtime/<id>/`; format:
  [`docs/rules-format.md`](docs/rules-format.md).
- **A rule idea, no code needed:** the failure you hit, a code example and the fix.
- **From the product:** reject a false positive or write a custom rule, then **Contribute** (or
  **Auto Contribute** for everything at once). You review exactly what is sent.
- **Engine code** is [not open to outside contributions yet](CONTRIBUTING.md#engine-contributions-are-not-open-yet);
  open an issue instead.

Every check needs the production failure it prevents and a fix that only adds code; every commit is
signed off under the DCO (`git commit -s`). Read the [Contributing Guide](CONTRIBUTING.md), the
[governance commitments](docs/GOVERNANCE.md), the [Code of Conduct](docs/CODE_OF_CONDUCT.md) and
[SECURITY.md](docs/SECURITY.md).

## Troubleshooting

| What you see | What to do |
|---|---|
| `no rules found: pass --rules ...` | Run `make snapshot`: a fresh checkout has no embedded bundle |
| Build fails in a tree-sitter package | No C compiler. macOS: `xcode-select --install`. Debian: `apt install build-essential` |
| `port is already allocated` | Something else holds 7600, 8000, 4317 or 4318 |
| Services appear but nothing links to code | Give it another minute of traffic; confirm `service.version` matches an index |

More: [`docs/troubleshooting.md`](docs/troubleshooting.md).

## FAQ

**Does my source code leave my machine?** No. The engine runs in your environment and code indexes
stay in storage you own; code goes out only through features you turn on ([Privacy](#privacy)).

**What does the engine share with Tomosu cloud?** Usage and rule-outcome statistics and, with
identity on, the names of people who use it and of public repositories; never code, file paths,
private repository names or secrets. It is on by default and `tomosu cloud off` stops it.

**Do I need a model or an account?** No. Detection is deterministic and needs no model, no account
and no network. Tomosu Agent is optional and off by default.

**Does Tomosu replace my observability backend?** No. It is one extra exporter in the Collector you
already run, alongside your current backend.

**Can a fix be merged without me?** No. A person's **Accept** or **Apply plan** is what changes
code, and a person reviews and merges every fix pull request.

## Documentation

| | |
|---|---|
| [`docs/try-it/`](docs/try-it/README.md) | Try it yourself, no programming needed |
| [`docs/scan.md`](docs/scan.md) | Scanning code, the config file and environment variables, drop-in fixes, `explain`, `fix accept\|reject\|draft` |
| [`docs/badge.md`](docs/badge.md) | The PRI badge: publish your repository's score in its README, keep it fresh from GitHub Actions, take it down |
| [`docs/console.md`](docs/console.md) | The web console: dashboard, settings, rules editor, contributions, setup health |
| [`docs/github.md`](docs/github.md) | Connect GitHub: your own GitHub App, sign-in, who may do what, fix pull requests |
| [`docs/parity.md`](docs/parity.md) | Every feature and console action with its terminal command |
| [`docs/integrations.md`](docs/integrations.md) | GitHub, GitLab and Bitbucket: sign-in, comments, native reports, `publish`, CI files |
| [`docs/model-assist.md`](docs/model-assist.md) | Model assist with your own model: the three cases, budget, memory, digest, rule proposals, settings |
| [`docs/runtime.md`](docs/runtime.md) | Running on live OpenTelemetry data, runtime signals, flags |
| [`docs/litellm.md`](docs/litellm.md) | Sending a LiteLLM Proxy's OpenTelemetry traces to Tomosu, and what it looks for |
| [`docs/code-indexes.md`](docs/code-indexes.md) | Building code indexes in CI, where they are stored, how the engine pulls them |
| [`docs/rules-format.md`](docs/rules-format.md) | Check format, code facts, fix templates |
| [`docs/architecture.md`](docs/architecture.md) | How it all fits together, privacy, free vs Pro |
| [`docs/air-gapped.md`](docs/air-gapped.md) | Rule updates, including air-gapped installs |
| [`docs/scenarios/`](docs/scenarios/e2e-pm-runtime.md) | One application end to end, from its first scan to a production incident and a merged fix |
| [`docs/development.md`](docs/development.md) | Layout, signing keys, channels, conventions |
| [`docs/mcp.md`](docs/mcp.md) | Tomosu in your AI assistant: install the MCP server, connect code, OpenTelemetry or Datadog, the 39 tools, safety, HTTP for teams |
| [`docs/claude.md`](docs/claude.md) | Prompts for Claude: instrument OpenTelemetry, fix findings, explore the context graph, write rules, set up |
| [`docs/troubleshooting.md`](docs/troubleshooting.md) | Error messages and what to do about them |
| [`CLAUDE.md`](CLAUDE.md) | Ground rules and commands for coding agents working in this repository |
| [`docs/PRIVACY.md`](docs/PRIVACY.md) | What the engine sends to Tomosu cloud, what it never sends, and how to turn it off |
| [`CONTRIBUTING.md`](CONTRIBUTING.md) | How to contribute (DCO sign-off), and what is open to contributions now |
| [`ADDITIONAL-TERMS.md`](ADDITIONAL-TERMS.md) | Additional terms on the engine's license (AGPL section 7) |
| [`TRADEMARKS.md`](TRADEMARKS.md) | Using the Tomosu name and logo |
| [`docs/license-faq.md`](docs/license-faq.md) | What the licenses mean for you: answers for your legal team |

## License

| Part | License |
|---|---|
| **The engine** (`engine/`) and everything not listed below | [AGPL-3.0-only](LICENSE), with [additional terms](ADDITIONAL-TERMS.md) under section 7 |
| **The community rules** (`rules/`, and `contributions/` for rules sent from the product) | [Apache-2.0](rules/LICENSE), permanently |
| **The GitHub Action** (`action/`), **the demo** (`demo/`), **the documentation** (`docs/`), **the MCP install packages** (`packaging/`), `setup.sh` and `scripts/` | Apache-2.0 |

- **Using Tomosu is free.** Running the engine in your own environment, unchanged or changed, for
  your own teams, needs nothing from you. If you change the engine and let others use it over
  a network, the AGPL asks you to offer them the source of your changes. The
  [additional terms](ADDITIONAL-TERMS.md) cover attribution, naming, trademarks, publicity and
  indemnification.
- **The rules are yours to reuse** in any tool or product, under Apache-2.0, and they stay that way.
- **Commercial license.** If your organisation cannot use AGPL software, a commercial license for
  the engine is available from Tomosu AI Inc.
- Contributions to the rules, the Action, the demo and the docs are taken under DCO sign-off; engine
  contributions [are not open yet](CONTRIBUTING.md#engine-contributions-are-not-open-yet). See [`docs/GOVERNANCE.md`](docs/GOVERNANCE.md) and
  [`NOTICE`](NOTICE).
