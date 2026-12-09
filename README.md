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
<a href="https://github.com/tomosuai/tomosu/blob/main/LICENSE" target="_blank">
    <img src="https://img.shields.io/github/license/tomosuai/tomosu" alt="License">
</a>
<a href="https://github.com/tomosuai/tomosu/stargazers" target="_blank">
    <img src="https://img.shields.io/github/stars/tomosuai/tomosu" alt="GitHub Stars">
</a>
<a href="https://github.com/tomosuai/tomosu/graphs/contributors" target="_blank">
    <img src="https://img.shields.io/github/contributors/tomosuai/tomosu" alt="Contributors">
</a>
<a href="https://github.com/tomosuai/tomosu/issues" target="_blank">
    <img src="https://img.shields.io/github/issues/tomosuai/tomosu" alt="GitHub Issues">
</a>
<a href="https://github.com/tomosuai/tomosu/commits/main" target="_blank">
    <img src="https://img.shields.io/github/last-commit/tomosuai/tomosu" alt="Last Commit">
</a>
<a href="engine/go.mod" target="_blank">
    <img src="https://img.shields.io/badge/go-1.26%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.26+">
</a>
<a href="https://opentelemetry.io/" target="_blank">
    <img src="https://img.shields.io/badge/OpenTelemetry-native-425CC7?logo=opentelemetry&logoColor=white" alt="OpenTelemetry native">
</a>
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
- [Work with Claude](#work-with-claude)
- [Architecture](#architecture)
  - [Connect your own telemetry](#connect-your-own-telemetry)
  - [Pre-merge and runtime together](#pre-merge-and-runtime-together-connect-github-and-opentelemetry)
  - [Where code indexes are stored](#where-code-indexes-are-stored)
  - [How the GitHub connection works](#how-the-github-connection-works-and-keeps-your-code-yours)
- [Privacy](#privacy)
- [Contributing](#contributing)
- [Troubleshooting](#troubleshooting)
- [FAQ](#faq)
- [Documentation](#documentation)
- [License](#license)

## Why Tomosu?

Software is now written faster than anyone can judge it, and much of it by AI agents. Review is the
bottleneck and on-call pays the difference. Every stage of delivery has a gate except the one that
matters most: **will this change stay reliable in production?** Code review asks whether code is
correct; observability tells you what broke, after it broke. Nothing in between decides, and
nothing learns.

| | |
| --- | --- |
| 🛡️ **Prevent** | One rules matrix checks code before merge, ranked by whether production has already felt that kind of failure. |
| 🔍 **Investigate** | Every runtime signal is followed through spans, stack frames, recent changes and the call graph to the code causing it, then fixed through the same rules. |
| ✅ **Prove** | Each accepted fix becomes a pull request through your own CI, and is followed to production until it is kept or reverted. |
| 📏 **Deterministic** | Rules detect, models explain and fix, evidence decides. |
| 🔒 **Private** | The engine runs in your environment; no account needed; works offline; usage sharing can be turned off. |
| 📡 **OpenTelemetry native** | The runtime side ingests any OTLP, alongside the backend you already run. |

Generic best practice is already inside every model. What no model has is **your production linked
to your code**, and evidence of **which fixes actually held**. Tomosu builds both:

1. **Prevent.** One rules matrix checks code before merge, ranked by whether production has already
   felt that kind of failure.
2. **Investigate.** Every runtime signal is followed through spans, stack frames, recent changes and
   the call graph to the code causing it, then fixed through the same rules.
3. **Prove.** Each accepted fix becomes a pull request through your own CI, and is followed to
   production until it is kept or reverted.

**Rules detect, models explain and fix, evidence decides.**

- **Deterministic and auditable:** the same code gives the same answer, and every finding shows the
  facts that matched.
- **A model is optional:** it runs on your free Tomosu account or your own key (OpenAI, Anthropic,
  Gemini, DeepSeek, Mistral, Groq, OpenRouter, Bedrock, Azure, a model on your machine or any
  OpenAI- or Anthropic-compatible endpoint; see [model providers](docs/model-providers.md)).
- **Grounded:** every claim a model makes is checked against your code.

**The rules matrix is the heart of the project:** a growing, evidence-backed catalogue of
reliability patterns and anti-patterns, with the same category IDs before merge and at runtime.

- **Open:** community rules are open and stay open (DCO sign-off, no contributor agreement).
- **Learning:** the checks get sharper from what people contribute back — rules made from accepted
  fixes and corrections from false positives, each sent as a pull request you review first
  (see [Contributing](#contributing)).
- **Private:** the engine runs in your environment; how it handles code and data is described in
  [Privacy](#privacy).

Full design: [`docs/architecture.md`](docs/architecture.md).

## Supported languages

| Language | Code analysis (pre-merge, code↔production linking) | Extensions |
|---|---|---|
| Python | ✅ | `.py` |
| JavaScript | ✅ | `.js` `.jsx` `.mjs` `.cjs` |
| TypeScript | ✅ | `.ts` `.tsx` `.mts` `.cts` |
| Go | ✅ | `.go` |
| Rust | ✅ | `.rs` |

The **runtime side ingests any OTLP**, whatever your services are written in — services,
endpoints, latency, errors, dependency health and runtime signals work for all of them. What needs
an indexed language is the code index: in another language you get no pre-merge findings and no
link from a runtime signal to a function.

## Quick Start

### ⚡ One step: `./setup.sh`

```bash
./setup.sh           # asks what you want: the demo, a scan of your code, or the engine for your services
```

It checks what you have, builds the CLI (or a Docker image when Go is not installed), and for the
engine asks for your repository, service name and how your telemetry arrives, then writes the
Collector and SDK settings to paste. Every question has an option for running it unattended. See
[`docs/setup.md`](docs/setup.md).

### 🐳 Try the demo (no Go toolchain needed)

Five containers: an instrumented FastAPI shop with reliability problems planted in it, flaky partner
services, a load generator, a real OpenTelemetry Collector, and the engine. You need
[Docker](https://www.docker.com/products/docker-desktop/) and ports 7600, 8000, 4317, 4318 free.

```bash
docker compose -f demo/docker-compose.yml up -d --build   # first run: 5-10 min
open http://localhost:7600                                # give it a minute of traffic
```

You should see both services with request counts, error rates and p95, every endpoint linked to the
file, line and function behind it with a confidence score, outbound dependency calls (including
`429`s from the AI provider), and log messages with their values redacted. Then scan the same code
for the pre-merge side of those same problems:

```bash
docker compose -f demo/docker-compose.yml run --rm --entrypoint tomosu engine scan /src/shop
scripts/check-demo.sh                                     # automated check, prints OK
docker compose -f demo/docker-compose.yml down -v         # stop and delete its data
```

Plain-language walkthroughs of the same stack: [`docs/try-it/`](docs/try-it/README.md).

### 🔨 Build from source

Needs **Go 1.26+**, a **C compiler** (tree-sitter is C) and **GNU Make** (3.81 or later; the
`make` that ships with macOS works).

```bash
make deps snapshot          # download the pinned modules, build bin/tomosu with its rules embedded
export PATH="$PWD/bin:$PATH"   # so `tomosu` is found; or run ./bin/tomosu
tomosu scan demo/shop       # 17 findings
```

`make snapshot` is not optional on a fresh checkout: it generates a throwaway dev signing key,
signs a rule bundle and embeds it. Without it, `scan` exits with `no rules found`.

Build once. Rebuild only when the code changes (`make build`) or the rules change (`make snapshot`);
running the binary, changing `config.yaml` or scanning another project needs no rebuild.

To build the engine image instead, pass the version and commit, since `.git` is not in the build
context: `docker build --build-arg VERSION="$(git describe --tags --always)" --build-arg COMMIT="$(git rev-parse --short HEAD)" .`
(see [docs/development.md](docs/development.md#the-engine-image)).

### 🔎 Scan your own code

```bash
./bin/tomosu scan ~/src/your-service                      # a local checkout
./bin/tomosu scan . --diff origin/main                    # only what your branch changes
./bin/tomosu scan . --format sarif --out tomosu.sarif     # GitHub code scanning, IDEs
./bin/tomosu scan . --exit-code                           # exit 1 when there are findings
```

Nothing else required — no production telemetry, no engine running, no account, and it works
offline. When the computer is online, `scan` sends its usage statistics to Tomosu cloud when it ends
(for up to 2 seconds); `TOMOSU_SIGNALS_ON_EXIT=0` stops that ([Privacy](#privacy)). Every finding names the file,
line and function, the production failure it prevents, the fix, and the rules version it came from.

### ⚙️ Keep your settings in a config file

```bash
tomosu config init      # writes config.yaml (private to you): version, path and an llm: block
# edit it: set `path:` to the folder to scan
tomosu config check     # says "OK", or what is missing or out of date
tomosu scan             # scans the configured path
```

`scan`, `index`, `run`, `explain` and `fix` read `./config.yaml` (or `--config <file>`, or
`TOMOSU_CONFIG`). A flag or a path on the command line always wins. With no path and no config,
`scan` stops and tells you how to create one. Only `version` and `path` are required; every other
key is optional and listed in [`docs/scan.md`](docs/scan.md#running-from-a-config-file).

**Or use environment variables and a `.env` file.** Every key is also a variable named after its
path (`llm.max_calls` is `TOMOSU_LLM_MAX_CALLS`), and every command flag is
`TOMOSU_<COMMAND>_<FLAG>` (`TOMOSU_SCAN_FORMAT`). A `.env` in the current folder is read for
anything not already set, so the model key can live there, out of git. Precedence: flag >
environment variable > `.env` > `config.yaml` > default.

```bash
tomosu config init --env    # writes .env.example listing every variable
tomosu config check         # each setting, its value and where it came from (keys masked)
```

### 🩹 Apply fixes

```bash
tomosu scan                              # every finding has an id like f-3cc5af783824
tomosu fix accept <id> --dry-run         # show the change, write nothing
tomosu fix accept <id>                   # write it, then review with `git diff` and run your tests
```

A finding has a **drop-in fix** when its rule has a fix template that fits your code. The engine
writes it and checks it (adds code only, still parses, signatures unchanged, rule no longer
matches). Findings without one show guidance only — N+1 queries, `SELECT *` and similar fixes change
logic, so no template can promise to be safe.

## Product Tour

### 🖥️ The console

`http://localhost:7600/dashboard` is the engine's web console. A menu on the left (icons only; it
opens on hover and **Keep open** pins it) leads to every page:

![The Tomosu console dashboard](docs/images/dashboard.png)

| Page | What you do there |
|---|---|
| Dashboard | Recommended actions until setup is done, then the PRI charts (second row), charts, fix pull requests, **Fixes in flight** and contributions |
| Pre-Merge | Scan any branch of your own repositories after connecting GitHub, GitLab or Bitbucket, or any public repository (with **Tomosu Intelligence** whenever the agent is on in Settings; when it is off, a card shows what rules-only scans miss) |
| Runtime | Services and endpoints linked to code, what to fix per service, a PDF report, **Auto Fix** per service and a PRI column |
| Context graph | One repository at a time: a system map of its business areas, services and dependencies; click into an area, then into its code; live, with zoom, full screen and exports (JSON, GraphML, Cypher) |
| Findings | One card per rule with every place it matched, each with a **confidence score**; Accept / Reject in place, **Auto Fix**, **Accept all** and **Reject all** for a repository, the reasoning as **Why** cards, **How this connects** to production and the **Fix safety** timeline. Accepted fixes go into **one pull or merge request per repository and branch** (Accept all too). On the free plan a one-line label under the PRI card shows the community rules applied and the Pro rule areas that fit your code |
| Community Rules | The catalogue with each rule's track record and a report card; customize, edit, test, roll back |
| Pro Rules | For a Pro account: the Pro rules in use (names and what they protect against; how they detect stays encrypted), with search, a category filter, sort and pages; their version and expiry, **Update now** |
| Contributions | Make rules from accepted Tomosu Agent findings, correct a rule from a rejected finding, and propose them on GitHub (**Create PR**; the status then shows the PR number). **Auto Contribute** plans everything not yet sent (send, merge duplicates, leave out with a reason), then **Apply plan** opens one pull request as you |
| Agent, Memory | What Tomosu Agent did this week (as cards) and what it remembers |
| Audit reports | Repositories, files, decisions and the reliability weakness rate |
| Connect | GitHub (organisation or personal account), GitLab and Bitbucket; OpenTelemetry lives on Setup health |
| Indexes & storage | Code indexes, and what each branch scan indexed |
| Settings | Every setting with its source; **Restart now** applies changes from the console |
| Profile | Your plan (Pro or Community), your Tomosu cloud account and who you are on this engine |
| Setup health | What is set up and what is missing, with the fix |
| Docs | tomosu.ai/docs |

**Who can do what**

- **Viewing** needs nothing.
- **First-time setup:** on the computer that runs the engine, **Set up** needs no key at all.
- **After that:** people sign in with GitHub; scripts, CI and installs use named access keys made in
  Settings → Access keys or with `tomosu keys create` (the start-up key and the one-click link the
  engine prints still work too).
- **The dashboard's data** is a local operations log in the data folder. The log stays on the machine;
  the learning signals sent to Tomosu cloud are built from it: usage counts, what each person did
  under a look-alike key and, with identity on (the default), the logins and names of the people who
  use the engine ([Privacy](#privacy)).

Details: [`docs/console.md`](docs/console.md). Walkthrough: [`docs/try-it/06-console.md`](docs/try-it/06-console.md).

### 📊 Runtime: production linked to code

Services and endpoints linked to code, what to fix per service, a PDF report, **Auto Fix** per service and a PRI column.

![Runtime services and endpoints linked to code](docs/images/runtime.png)

### 🧩 Findings

One card per rule with every place it matched, each with a **confidence score**; Accept / Reject in place, **Auto Fix**, **Accept all** and **Reject all** for a repository, the reasoning as **Why** cards, **How this connects** to production and the **Fix safety** timeline.

![Findings with confidence scores and Accept / Reject](docs/images/findings.png)

### 🔐 Sign in with GitHub, GitLab or Bitbucket

| Host | How it connects | What Accept opens |
|---|---|---|
| **GitHub** | On *Connect*, **Sign in with GitHub** asks one question: an organisation or your personal account. The first time, it creates **your own private GitHub App** for that account (contents and pull requests write, no webhook, only the repositories you pick); connecting the same account again reuses it. | A **pull request**, as you |
| **GitLab** | An admin registers your own OAuth application on gitlab.com or your self-managed GitLab (the page shows the callback address and scopes to paste), and pastes its id and secret once. | A **merge request**, left open for review |
| **Bitbucket** | The same, for a Bitbucket Cloud workspace. | A **pull request**, left open for review |

- People then **Sign in with GitHub / GitLab / Bitbucket**, see the repositories they can open
  there, and scan their branches on Pre-Merge.
- People stay signed in across restarts.
- From a terminal: `tomosu connect github` or `tomosu connect gitlab|bitbucket --client-id ID`, then
  `tomosu login github|gitlab|bitbucket --engine URL` to act as yourself from the terminal.

Details: [`docs/github.md`](docs/github.md), [`docs/integrations.md`](docs/integrations.md).

![Connect GitHub, GitLab and Bitbucket](docs/images/connect.png)

### ✅ Accept opens a fix pull request

- Signed in with GitHub, **Accept** puts the fix into the repository and branch's pull request
  **as you**, opening it if there is none.
- It waits for a person to review and merge it: Tomosu never merges anything by itself.
- Fixes drafted by Tomosu Agent go in too.
- From a terminal: `tomosu fix accept --pr <id>`.

![A finding with Accept and open pull request](docs/images/accept.png)

Walkthrough: [`docs/try-it/08-accept-opens-a-pull-request.md`](docs/try-it/08-accept-opens-a-pull-request.md).

### ⚡ Auto Fix and confidence

**Confidence.** Every open finding shows how sure the engine is that the problem is real:

- It starts from 70% for a rule match, or 60% for a checked Tomosu Agent finding.
- Point at it for the reasons: rule match, fix kind, production evidence, Tomosu Agent's verdict,
  your team's past decisions.
- The fix's readiness sits beside it: **Ready to apply** or **Guidance only**.

![The confidence score and the reasons behind it](docs/images/confidence.png)

**Auto Fix.** On the Findings page (one repository) or on a service's *What to fix*, Tomosu Agent
decides each finding — accept, reject with a reason, or leave for you — within guardrails:

- It ticks every finding with a code change at 50% or more.
- Nothing changes until you click **Apply plan**.
- Accepted fixes then go into one pull or merge request per repository, merging only after its
  checks pass.

![Auto Fix, Accept all and Reject all on the Findings page](docs/images/autofix.png)

Walkthrough: [`docs/try-it/14-auto-fix.md`](docs/try-it/14-auto-fix.md).

### 📈 PRI: Production Reliability Index

A score from 0 to 100 (**Fragile**, **Good**, **Reliable**) with its eight indices, shown as a banner
on Findings, each service page and the Dashboard (per repository), and as a Runtime column.

![The PRI banner for a repository](docs/images/pri-banner.png)

| | |
|---|---|
| **Needs** | A free Tomosu cloud account: sign up with Google or GitHub (`cloud_url` in `branding.yaml`, or `TOMOSU_CLOUD_URL`). Until then it is locked. |
| **Live** | Updates a few seconds after every Accept, Reject, scan or fix PR change; an accepted fix counts at once (the banner says how many are not merged yet). |
| **Details** | The PRI page shows the score, a score-over-time chart, what it is based on and each index as a card with its own trend line. |
| **Dashboard** | Its second row draws PRI over time, service PRI trends, the PRI now per repository and service (lowest first) and what the score is made of. The engine keeps this history itself, from the scores the cloud returns. |
| **Older repositories** | "PRI unavailable" offers **Rescan**, or **Score past scans** (saved scans scored with their dates, marked as calculated later). |
| **Private** | Only opaque handles and numbers leave the engine; see them at `/api/pri/preview`. |

Auto Fix plans say how many fixes the PRI will count once applied.

![PRI over time and what the score is made of](docs/images/pri-charts.png)

### 🛡️ Fix safety

Every accepted fix is followed after its pull request. What is free and what needs Tomosu cloud:

| Stage | Free, in the engine | With Tomosu cloud |
|---|---|---|
| **Merged** | ✅ | ✅ |
| **In the code** at a later commit (its fix marker is recorded in each code index) | ✅ | ✅ |
| **Deployed** (a running service reports that commit) | ✅ | ✅ |
| **Kept 14 days**, or **reverted** | ✅ | ✅ |
| Following the pull request's **checks** | 🔒 locked | ✅ |
| **Checking production after the deploy** (early access): a fix that made things worse reopens its finding, alerts you on Slack or by email, and offers a revert pull request | 🔒 locked | ✅ |

The timeline is on the finding, in **Fixes in flight** on the Dashboard and from `tomosu fix timeline`.
More: [docs/github.md](docs/github.md). Walkthrough: [`docs/try-it/17-fix-safety.md`](docs/try-it/17-fix-safety.md).

![Fixes in flight on the Dashboard (repository names blurred)](docs/images/fix-safety.png)

### 🕸️ Context graph

Starts from what your system does, then drills down to the code:

1. **Business areas**, worked out from endpoint paths, folders and call relationships (rename them
   with `areas.yaml`), the services that serve them and what they depend on.
2. A **Needs you** column of ranked actions (fix now, prevent, in flight, unblock, rules, contribute),
   drawn to what each affects.
3. Click an area for its endpoints and code, then any function for the detailed view of how code and
   production connect, with cards for services, endpoints, dependencies, findings and code below it.

- Covers up to five repositories (scanning and linking stay unlimited).
- Drag, zoom or go full screen; export it for Gephi or your own Neo4j; or `tomosu graph`.
- Code and production are open; infrastructure, history, community knowledge and learnings from
  other customers are layers of Tomosu cloud behind one **Unlock Pro** link.

Walkthrough: [`docs/try-it/18-context-graph.md`](docs/try-it/18-context-graph.md).

![The Production Context Graph](docs/images/context-graph.png)

### 📚 Community Rules and Pro Rules

- **Profile** shows your plan: a Tomosu cloud account is **Pro**; the engine's own GitHub, GitLab or
  Bitbucket sign-in alone is Community.
- **Pro Rules** (under Rules, next to **Community Rules**) lists a Pro account's rules by name and
  what they protect against.
- They arrive from Tomosu cloud as one encrypted package for this engine (no extra program to
  install), are opened in memory only, update daily and work offline until they expire, and how they
  detect is never shown.

![The Community Rules catalogue](docs/images/rules.png)

### 🤝 Contributions

| From | Becomes |
|---|---|
| An accepted Tomosu Agent finding | A rule of your own, with **Make a rule** |
| A rejected finding | A correction to its rule, with **Correct the rule** (with Tomosu Agent on, it rewrites and tests the condition) |

- New and corrected rules start in shadow.
- **Open a pull request on GitHub** (then **Create PR** under *Sent and saved*) proposes a rule from
  your own GitHub account, in the rules folder layout (`<category>.<rule-name>`), to `contrib.github_repo`.
- Every feature also works from the terminal: [`docs/parity.md`](docs/parity.md).

### 📄 Long pages

Long text folds to a few lines with **See more**, and long lists show their first rows with **Show more**, on every page.

### 🤖 Optional: Tomosu Agent (your own model)

Off by default; nothing is sent anywhere while it is off.

- **In the console:** **Settings → Tomosu Agent**, choose **anthropic** or **openai** (the model list
  follows), paste that provider's key, save, and press **Restart now**. Each provider keeps its own key.
- **Or in `.env`** (see [`engine/.env.example`](engine/.env.example), every setting with instructions):

```bash
TOMOSU_LLM_ENABLED=true
TOMOSU_LLM_PROVIDER=anthropic                 # or openai
TOMOSU_LLM_MODEL=claude-opus-5-5              # a model of that provider
TOMOSU_LLM_ANTHROPIC_API_KEY=<your key>       # never printed or stored in reports
```

One routing point decides what the model is asked, in `scan` and in `run`:

| The rules found… | What the model does | What never changes |
|---|---|---|
| A finding with a template fix | Checks it: *confirmed*, *doubtful* (ranked lower, still shown) or *fix does not suit* (an alternative fix is offered) | The finding and its template fix |
| A finding with no template fix | Gives a verdict and drafts a fix in one request; the draft must pass the same checks as a template fix, failures are sent back up to `repair_attempts` times | The finding; without a passing draft the written guidance stays |
| Nothing, in some functions | Reviews the riskiest functions (chosen from the index); each claim must name a category and exact lines and is **grounded** against the index, wrong claims are dropped. Shown as **New rule discovered by Tomosu Agent**, with its own severity rating; `show_suggested: false` keeps them in shadow next to rule findings | The rules' findings |

| | |
|---|---|
| **Budget** | One budget per run (requests, functions, tokens, time), and a daily budget: at most `llm.max_daily_calls` model requests a day (default 200, `0` = no cap). A missing, slow or failing provider, or a used-up budget, leaves the rules' findings exactly as they are. |
| **Schedule** | In `tomosu run` the agent works continuously by default; `llm.runtime_schedule` makes it work every hour, every day, only on matching signals (`on-signal`, by severity and signal) or only when someone asks on a finding (`manual`). Any waiting finding has **Ask Tomosu Agent now**. Schedule and budget apply at once: `tomosu agent schedule\|budget\|status\|ask`. |
| **Transparency** | An opening note says what is sent where, and a closing line counts what the model did, in the terminal, JSON, SARIF, the PR comment and the UI. Every step is in `tomosu explain`. |
| **Memory** | Verdicts are remembered locally (30 days; `tomosu memory show\|reset`), so they are not asked again; `tomosu digest` summarises the week. |
| **New rules** | `tomosu rules propose` turns accepted Tomosu Agent patterns people accepted repeatedly into candidate rules that start in shadow. |
| **Safety** | Drafts are never applied without your Accept. |
| **Evals** | `make eval` measures all of this on known code (`make eval-live` with your own model). |

Details: [`docs/model-assist.md`](docs/model-assist.md). Try it without a key:
[`docs/try-it/05-model-assist.md`](docs/try-it/05-model-assist.md).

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
tomosu agent schedule hourly     continuous, hourly, daily, every 6h, on-signal or manual (agent budget N: requests a day)
tomosu ingest pause|resume       stop or restart taking in OpenTelemetry data (dropped and counted; senders never slowed)
tomosu publish --to github|gitlab|bitbucket --report results.json   post or update the PR/MR comment from CI
tomosu connect github | disconnect github   create your own GitHub App in one click, or forget its keys
tomosu login github | logout | auth status  sign in with GitHub on this machine, and who is signed in
tomosu keys create --name NAME   an access key for scripts, CI and agents (keys list, keys revoke ID)
tomosu unlock-link               a one-time link that opens the console ready to make changes
tomosu cloud status | logout     what is sent to Tomosu cloud and why, and the sign-in; or sign out
tomosu cloud off | on            stop or allow everything sent to Tomosu cloud, for your user account on this computer (all folders)
tomosu memory show|stats|reset   what Tomosu Agent remembers locally
tomosu digest [--since 7d]       summary of the agent's work
tomosu audit [--since 30d]       audit report (text, JSON or CSV)
tomosu contrib queue             rejected findings ready to contribute
tomosu rules contribute --all --engine URL   Auto Contribute: plan and send everything not yet sent
tomosu rules ...                 validate, test, new, try, propose, contribute, bundle, pull, import, watch, status, rollback
tomosu ui                        the local UI on its own
```

### Everything the console does, from the terminal

Every button in the console has a command; a test fails if one ever lacks it. They talk to a running
engine (`--engine URL`, or `TOMOSU_ENGINE`) and act either as you or as a key:

- **As you:** sign the terminal in once with `tomosu login github|gitlab|bitbucket --engine URL`. It
  opens the engine's page in a browser; you check the code your terminal shows and sign in with the
  host. The terminal gets a sign-in of its own, so pull and merge requests are opened as you and branch
  scans read what you can read. `tomosu logout --engine URL` ends it.
- **As a key:** `--token` with an access key, for scripts and CI.

```
tomosu login github|gitlab|bitbucket --engine URL   sign this terminal in to the engine (acts as you)
tomosu connect gitlab|bitbucket --client-id ID      connect your own GitLab or Bitbucket application (secret from stdin)
tomosu integrations test github|gitlab|bitbucket    check a code host's connection
tomosu findings [--repo R] [--view V]               the Findings page
tomosu fix accept --pr <id> --engine URL            Accept: a pull or merge request as you, on GitHub, GitLab or Bitbucket
tomosu fix accept-all|reject-all --repo R           Accept all / Reject all
tomosu fix pr --repo R | fix revert <id>            one PR for accepted fixes; a revert PR for one fix
tomosu autofix plan --repo R [--apply]              Auto Fix (autofix show|apply <plan-id>)
tomosu scans start --gitlab group/app [--branch B]  Pre-Merge: scan a branch on the engine (--github, --bitbucket too)
tomosu scans list | scans forget ...                scanned branches
tomosu settings list|get|set KEY=VALUE              Settings (settings models, settings restart)
tomosu agent schedule|budget|status|ask <id>        when the agent works, its daily budget, Ask Tomosu Agent now
tomosu ingest pause|resume|status                   pause or resume taking in OpenTelemetry data
tomosu rules catalog list|customize|test|save <id>  Community Rules
tomosu contrib list|correct|propose|apply           Contributions
tomosu cloud login|sync|backfill                    Tomosu cloud and the PRI
tomosu prorules [update] | profile | dashboard | tasks   Pro Rules, Profile, Dashboard, background work
```

Every feature with its command and console page: [`docs/parity.md`](docs/parity.md).

Details: [`docs/scan.md`](docs/scan.md), [`docs/runtime.md`](docs/runtime.md),
[`docs/console.md`](docs/console.md), [`docs/integrations.md`](docs/integrations.md),
[`docs/github.md`](docs/github.md), [`docs/air-gapped.md`](docs/air-gapped.md).

### Pull and merge requests on GitHub, GitLab and Bitbucket

From CI, every run updates one comment on the pull or merge request; it never adds a second one.
Each host also gets its native report:

| Host | Native report |
|---|---|
| GitHub | SARIF in GitHub code scanning |
| GitLab | The Code Quality report (`scan --format gitlab`) |
| Bitbucket | A Code Insights report with annotations |

- A public repository never receives runtime evidence.
- The console's Connect page shows the CI file for each host.
- In the console, GitLab and Bitbucket also connect like GitHub (sign-in, branch scans, Accept
  opening the merge or pull request; see [Sign in with GitHub, GitLab or Bitbucket](#-sign-in-with-github-gitlab-or-bitbucket)).

Details: [`docs/integrations.md`](docs/integrations.md).

## Work with Claude

Claude (Claude Code in your terminal, or the Claude app with access to your machine) can set up,
run and extend Tomosu for you, through the same CLI and console API you use.

- **Give it an access key** so its actions carry its own name in the audit log:
  `tomosu keys create --name claude` (sent as `Authorization: Bearer <key>`).
- **The rules still hold:** a person's **Accept** or **Apply plan** is what changes code, and nothing
  merges without your own checks.

Copy any prompt below.

### 📡 Instrument your service with OpenTelemetry, the way Tomosu reads it

Tomosu links production to code through standard OpenTelemetry. These prompts get your traces,
metrics and logs into a shape the engine consumes fully.

> **"Add OpenTelemetry to this codebase so the Tomosu engine can consume it: traces, metrics and
> logs exported over OTLP. Set `service.name`, `service.version` to the git commit at build time,
> `deployment.environment.name` and, on Kubernetes, `k8s.cluster.name`. Make server spans carry
> `http.route` and the handler's `code.function.name`, `code.file.path` and `code.line.number`;
> record exceptions on spans with stack traces; instrument outbound HTTP, database (`db.system.name`,
> `db.query.text`), cache, queue (`messaging.*`) and AI-provider (`gen_ai.*`) calls; put trace and
> span ids on every log line. Use the official SDK and auto-instrumentation where it exists, add the
> configuration and environment variables, and don't change behaviour."**

> **"Add Tomosu as a second exporter to our OpenTelemetry Collector config, next to our current
> backend: OTLP to `<engine>:4317` with a small bounded sending queue, short retries and drop when
> full, so it can never slow the pipeline. Add tail sampling that keeps every error and slow trace."**

> **"Make our CI build a Tomosu code index on every merge to main with `--service` matching our
> `OTEL_SERVICE_NAME`, push it to `s3://<bucket>/<service>`, and pass the same commit to the app as
> `service.version`."**

> **"Our services show up in Tomosu but nothing links to code. Read `tomosu health --engine
> http://localhost:7600` and `tomosu runtime --json`, find what's missing (version, environment,
> code attributes, index) and fix it in this repository."**

> **"Set up the Collector to send Kubernetes events, container restarts and OOM kills to Tomosu
> (k8s events and cluster receivers), and give it `k8s.cluster.name`."**

> **"Instrument our agent's model and tool calls with the OpenTelemetry GenAI conventions, without
> recording prompt or response text, so Tomosu's agent checks (tracing, retries, cost budgets) see
> them."**

### 🩹 Findings and fixes

| Ask Claude | What it runs |
|---|---|
| "Scan this repo with Tomosu and fix the critical findings." | `tomosu scan . --format json`, `tomosu explain <id>`, `tomosu fix accept <id> --dry-run`, then `fix accept` and your tests |
| "Scan only what my branch changes and explain each finding in plain words." | `tomosu scan . --diff origin/main --format json`, `tomosu explain <id>` |
| "Open the fix for f-3cc5af783824 as a pull request." | `tomosu fix accept --pr f-3cc5af783824` (as the signed-in person) |
| "Plan Auto Fix for acme/shop and show me what it would do." | `POST /api/findings/autofix` with `repo=acme/shop`; you apply the plan in the console |
| "Draft a fix for the N+1 finding with my model, then run our tests on it." | `tomosu fix draft <id>`, applies the patch to a branch, runs your test command |
| "Scan the public repo owner/name and give me a PDF report." | `tomosu scan --github owner/name --public --pdf report.pdf` |
| "Which of our accepted fixes reached production, and were any reverted?" | `tomosu fix timeline --engine http://localhost:7600 --json` |

### 🕸️ Production and the context graph

| Ask Claude | What it runs |
|---|---|
| "Why is R11.retry-amplification firing on shop, and which code causes it?" | `tomosu runtime --json`, `tomosu explain <id> --json`; summarises the signal → evidence → code → rule chain |
| "Give me the runtime report for shop." | `tomosu runtime --pdf shop.pdf --service shop` |
| "Show me everything that calls the payments service and which findings sit on that path." | `tomosu graph --engine http://localhost:7600 --focus svc:<id> --format json` |
| "Export our context graph and load it into my local Neo4j." | `tomosu graph --engine … --format cypher --out g.cypher`, then `cypher-shell -f g.cypher` |
| "Which services are not linked to code yet, and why?" | `/api/graph`, `tomosu health`; proposes the missing attributes or indexes |

### 📚 Rules and contributing

| Ask Claude | What it runs |
|---|---|
| "Write a rule for retries without backoff and test it on our code." | `tomosu rules new`, edits the YAML and examples, `tomosu rules test`, `tomosu rules try <dir> .` |
| "This finding is a false positive; turn it into a correction for the rule." | `tomosu fix reject <id> --reason false-positive`, `tomosu rules contribute finding:<id>` (shows what is sent first) |
| "Which of our custom rules have the best track record? Propose the best one upstream." | `tomosu rules stats`, `tomosu rules contribute <id> --signoff "Name <email>"` |
| "Add a negative example to this rule for the case that fooled it." | edits the rule's `tests/negative/`, `tomosu rules test <dir>` |

### ⚙️ Setup and automation

| Ask Claude | What it runs |
|---|---|
| "Run Tomosu on this machine with our indexes and open the console." | `tomosu run --index-dir … --data-dir …`, `tomosu unlock-link --open` |
| "Add the Tomosu GitHub Action: scan pull requests with comments and SARIF, index main." | writes the workflow from [`action/README.md`](action/README.md) |
| "Set up Tomosu Agent with my Anthropic key, without committing the key." | `tomosu config init --env`, edits `.env`, `tomosu config check` |
| "Prepare air-gapped rule updates with a nightly job." | `tomosu rules pull --out <outbox>` on a timer, `rules.pro.source` inbox on the engine ([`docs/air-gapped.md`](docs/air-gapped.md)) |
| "Contribute to the engine: add a check for X and make `make ci` pass." | reads [`docs/development.md`](docs/development.md), writes the check with positive and negative tests, `make ci` |

An MCP server, so agents can call Tomosu directly, is planned.

## Architecture

One engine, one binary: pre-merge checks, OTLP ingest, the context graph, runtime signals and the
console all run in your environment. Full design: [`docs/architecture.md`](docs/architecture.md).

### Connect your own telemetry

Your repository supplies the code index; your OpenTelemetry pipeline supplies the traffic; the
engine matches them on `service.name` and `service.version`. Get that match right and every
endpoint resolves to a function.

```bash
# 1. index your checkout (--repo and --commit default to git origin and HEAD)
tomosu index . --service <your OTEL_SERVICE_NAME> --out ~/tomosu-indexes/svc.json

# 2. run the engine on the folder of indexes (re-read as CI drops new ones in;
#    to read them from a bucket instead, see "Where code indexes are stored" below)
tomosu run --index-dir ~/tomosu-indexes --data-dir ~/tomosu-data

# 3. report a version the engine can match
OTEL_SERVICE_NAME=<your-service>
OTEL_RESOURCE_ATTRIBUTES=service.version=$(git rev-parse HEAD),deployment.environment.name=dev
```

Then add the engine as **one extra exporter** in the Collector you already run, in each pipeline,
**alongside** your current backend — never instead of it. The bounded queue and short retries are
deliberate: a stopped or overloaded engine must never back up your pipeline.
[`demo/collector/config.yaml`](demo/collector/config.yaml) is a complete working copy.

```yaml
exporters:
  otlp/engine:
    endpoint: engine:4317
    tls: { insecure: true }
    timeout: 2s
    sending_queue: { enabled: true, num_consumers: 2, queue_size: 100 }
    retry_on_failure: { enabled: true, initial_interval: 1s, max_elapsed_time: 5s }
```

With no Collector at all, point the SDK straight at the engine
(`OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318`). Ports: **4317** OTLP/gRPC, **4318**
OTLP/HTTP, **7600** local UI and its JSON API; everything binds to `127.0.0.1` by default. In a
container or Kubernetes pass `--listen 0.0.0.0 --ui 0.0.0.0:7600` and restrict the ports with a
network policy or `--ingest-token-file`.

Check it took:

```bash
curl -s localhost:7600/api/runtime/services | python3 -m json.tool   # look for "match": "commit"
```

Every flag also has a `TOMOSU_*` environment variable and a key in `config.yaml`, so Kubernetes and
CI secrets work without a file on disk. Sampling, retention, evaluation windows and the full flag
list are in [`docs/runtime.md`](docs/runtime.md).

### Pre-merge and runtime together: connect GitHub and OpenTelemetry

Two shared names tie your repository and your telemetry together: the **service name** and the
**commit**. CI stamps every code index with the repository, commit and services built from it;
your running apps report `service.name` and `service.version` (the deployed commit). When they
match, one engine runs both the pre-merge checks and the runtime signals, and joins them.

```
GitHub                                  your storage           engine (tomosu run)            your apps
PR    → scan --diff → comment + SARIF                          ◄── OTLP copy from Collector ◄── OTel SDK
main  → index --pack → index push ────► S3 / GCS / Azure ────► matches service + commit       service.name
                                                               pre-merge checks + runtime     service.version=<commit>
                                                               signals → Pre-merge + Runtime
```

**1. GitHub (code facts).** Add the bundled action ([`action/README.md`](action/README.md)) with two jobs:

- **Every pull request:** `tomosu scan --diff origin/main` checks the changed lines, posts one
  summary comment and uploads SARIF. This needs no production telemetry. The Action builds the
  engine with plain `go build`, which has no cloud address, so its scans send nothing to Tomosu
  cloud; nothing needs turning off.
- **Every merge to main:** `tomosu index . --pack --service shop`, then
  `tomosu index push --to s3://your-bucket/shop`, publishes that commit's index.

**2. OpenTelemetry (production facts).** In each app, set:

```bash
OTEL_SERVICE_NAME=shop
OTEL_RESOURCE_ATTRIBUTES=service.version=<git commit>,deployment.environment.name=prod
```

Your deploy pipeline usually has the commit already. Then add the engine as one extra exporter in
the Collector you already run, beside your current backend, with the safe settings shown under
[Connect your own telemetry](#connect-your-own-telemetry).

**3. Start the engine.**

```bash
tomosu run --listen 0.0.0.0 --index-source s3://your-bucket/shop --data-dir /var/lib/tomosu
```

That one process:

- receives telemetry on 4317/4318;
- pulls new indexes from the bucket every minute;
- matches each running service and version to its index (`"match": "commit"` in
  `/api/runtime/services`);
- runs pre-merge checks on the deployed code and runtime signals on live traffic;
- joins them by category and code location.

A weakness in the code whose matching symptom is showing in production is labelled
**Pre-merge + Runtime** and ranked first. Review in the local UI on port 7600 or with
`tomosu explain`, then Accept or Reject.

**Bring production into PR reviews too.** Point the scan at the running engine:
`tomosu scan --diff origin/main --engine http://engine:7600`. A PR finding on code that is
already misbehaving in production then shows as **Pre-merge + Runtime**.

| Works today | Still to come |
|---|---|
| GitHub Action: scan on PRs, index on main | Helm chart (planned); use Docker or the binary for now |
| Index push / pull through your own bucket | `tomosu doctor` for the whole setup (planned); `tomosu health` and Setup health cover most of it today |
| `tomosu run` with telemetry and indexes together; runtime investigation | MCP server for agents (planned) |
| Service + commit matching, origin labels, `explain`, Accept opening a fix PR on GitHub, GitLab or Bitbucket, fix safety timeline, context graph | Tomosu cloud: PRI, fix safety in production, the enterprise graph |

To see it working end to end, follow [`docs/try-it/`](docs/try-it/README.md) (guide 3 for labels
and fixes, guide 4 for index delivery).

### Where code indexes are stored

A code index is what the engine knows about your code at one commit:
- functions, calls, argument values, log lines and SQL statements;
- what each function reaches (HTTP, database, locks and so on).

It holds facts and short fragments, never whole source files. Indexes are built in your CI and
stored in **your own storage**. The engine reads them from there, so it never needs access to your
repository, and nothing goes to a tomosu service.

```
CI, on every commit                  your storage                     the engine
tomosu index . --pack --out dist ──► S3, GCS, Azure Blob or a folder ──► picks up new indexes by itself
tomosu index push --to <store> dist                                     (about every minute, no restart)
```

**What is stored.** Two files per repository and commit, for example
`acme-shop@0123456789ab.json.gz` and `acme-shop@0123456789ab.manifest.json`:
- The `.json.gz` file is the index, compressed about 10×.
- The manifest records the repository, commit, services and the file's SHA-256 fingerprint.
- With `--sign-key` the manifest also carries a signature made with **your own** key.

The engine checks every index against its manifest, and its signature if you require one, before
using it. A cut-off, corrupted or swapped upload is refused, and the engine keeps working with
the indexes it already has.

**Where you can store them:**

| Storage | Location you pass | Credentials (environment variables) |
|---|---|---|
| A folder, NFS share or Kubernetes volume | `/var/lib/tomosu/indexes` | none |
| Amazon S3 | `s3://bucket/prefix` | `AWS_ACCESS_KEY_ID` + `AWS_SECRET_ACCESS_KEY`, or workload identity (EKS IRSA) |
| S3-compatible: MinIO, Ceph, Cloudflare R2, Wasabi | `s3://bucket/prefix?endpoint=https://host:9000` | as for S3 |
| Google Cloud Storage | `gs://bucket/prefix` | HMAC key: `GCS_HMAC_ACCESS_ID` + `GCS_HMAC_SECRET` |
| Azure Blob Storage | `azblob://account/container/prefix` | `AZURE_STORAGE_SAS_TOKEN` or `AZURE_STORAGE_KEY` |

Credentials are never part of the location, so it is safe to log. The engine needs only list and
read access; CI needs list, read and write.

**CI side:**

```bash
tomosu index . --pack --out dist/indexes --service shop     # add --sign-key key.json to sign
tomosu index push --to s3://acme-code-indexes/shop dist/indexes
```

`index push` is safe to run on every commit and to re-run: an index already stored is skipped.
Uploads are retried, and each index file is uploaded before its manifest, so the engine never
reads a half-written index. On GitHub the bundled action does both steps in one:
[`action/README.md`](action/README.md). GitLab CI and Jenkins examples are in [`docs/ci/`](docs/ci/).

**Engine side:**

```bash
tomosu run --index-source s3://acme-code-indexes/shop \
  --index-key ci-key.pub.json --index-require-signed            # optional: only signed indexes
```

The engine copies new indexes into its index folder (`--index-dir`) and keeps the 20 newest per
repository (`--index-keep`). Without a network path to the storage, run
`tomosu index pull --from <store> --to <folder>` on a schedule instead.

**Expiring old indexes in the bucket.** Use the storage's own lifecycle rules, for example
"delete after 90 days".

Full details: [`docs/code-indexes.md`](docs/code-indexes.md). To try the whole flow locally:
[`docs/try-it/04-code-indexes.md`](docs/try-it/04-code-indexes.md).

### How the GitHub connection works (and keeps your code yours)

Connecting GitHub lets your team sign in with their GitHub accounts, and lets **Accept** open a pull request with the fix. GitLab and Bitbucket work the same way with your own OAuth application: its secret stays in the engine's data folder, people act as themselves, and only findings are kept.

- **It is your app, not ours.** *Connect GitHub* sends you to GitHub to create a small, private app in your own account or organisation. Its keys go straight to your engine and are kept in one file only the engine can read; we never see them. You choose which repositories it may use, and can change that or delete the app at any time.
- **It works from your engine.** Accept fetches the one file it is fixing; **Pre-Merge** (scan a branch) downloads that branch to a temporary folder and deletes it when the scan ends. Only findings and a pull request number are kept. How code and data are handled is described in [Privacy](#privacy).
- **People make the changes.** A pull request is opened as whoever clicked Accept, only if they have write access, never straight to your main branch, and it merges only after your own checks and reviews pass. Fix pull requests on public repositories never mention what was seen in production.
- **Easy to undo.** *Disconnect* (or `tomosu disconnect github`) deletes the keys; deleting the app on GitHub removes its access entirely.

More detail: [`docs/github.md`](docs/github.md).

## Privacy

**Your code stays with you.** The engine runs in your environment, and code indexes live in
storage you own. Scanning works offline with no account. Code goes out only through features you
turn on (model assist sends the functions involved to the model provider you choose, and the Pro
CI/CD check sends the fix's diff to Tomosu cloud) and through fixes and contributions a person sends
to your code host. Details: [`docs/PRIVACY.md`](docs/PRIVACY.md).

**What the engine shares.** To improve the rules for everyone, the engine sends Tomosu cloud usage
and rule-outcome statistics. With identity on, it also sends the logins, user ids and names of
people who use it and the names of public repositories. It sends what each person did under a
look-alike key, and a one-way key of the computer (from its machine id) and of the folder the engine
runs in. This is on by default, with no sign-in, in builds made with `make build`, the Docker images,
`setup.sh` and the demo (a plain `go build` or `go install` has no cloud address and sends nothing).
These statistics never include code, file paths, private repository names or secrets.

**Turn it off.** Any of these wins:

| To stop | Do this |
|---|---|
| Everything sent to Tomosu cloud, for your user account on this computer (all folders) | `tomosu cloud off` (`tomosu cloud on` undoes it) |
| Everything sent to Tomosu cloud, for this engine | **Settings → Tomosu cloud** → `cloud.enabled`: Off, or `TOMOSU_CLOUD_ENABLED=false` |
| What is sent without a sign-in (learning signals and identity) | `DO_NOT_TRACK=1` |
| Only the learning signals, or only the names | `tomosu settings set cloud.channels.signals=false` (or `cloud.channels.identity=false`) |

`tomosu cloud status` shows what is on and why. Nothing recorded while sharing is off is sent later.
[`docs/PRIVACY.md`](docs/PRIVACY.md) lists everything that leaves the engine.

## Contributing

The rules matrix is the point of the project, and rules are the easiest place to help. Run
`./bin/tomosu rules stats` for its current size and shape.

- **A rule** — `tomosu rules new <id>` scaffolds a check with test folders;
  `tomosu rules test <dir>` runs it against its positive and negative examples; `make rules-test`
  runs the whole matrix. Rules live in `rules/v1/pre-merge/<language>/<id>/` (python, javascript
  with TypeScript, go, rust) and `rules/v1/runtime/<id>/`. Format and the code facts a check can see:
  [`docs/rules-format.md`](docs/rules-format.md).
- **A rule idea, no code needed** — the failure you hit, a code example, and the fix.
- **From the product** — reject a false positive, or write a custom rule in the console, then
  choose **Contribute**. You review and edit exactly what is sent, and sign off. It goes as a pull
  request to the rules repository or into a bundle. Terminal equivalent:
  `tomosu rules contribute <id> --signoff "Name <email>" --yes`. Your credit and sign-off are filled
  in from your last contribution (or your GitHub sign-in) and stay editable.
- **Everything at once** — **Auto Contribute** on the Contributions page gathers every item not yet sent
  (rejected findings, rules Tomosu Agent updated or discovered, rules from patterns, contributions
  saved as files), cleans the examples (names, values, paths and secrets removed) and tests each
  rule. A plan appears in the progress window: what to send, what to merge into a duplicate (Tomosu
  Agent spots them when it is on) and what to leave out, with the reason. **Apply plan** opens one
  pull request to `contributions/` as you, with your GitHub sign-in; without one you get GitHub
  links short enough for GitHub. Maintainers review and merge. Terminal: `tomosu rules contribute --all --engine URL`.
- **Engine code** — [not open to outside contributions yet](CONTRIBUTING.md#engine-contributions-are-not-open-yet);
  open an issue instead. `make ci` is what CI runs. Layout and conventions:
  [`docs/development.md`](docs/development.md).

Every check needs the production failure it prevents, public sources for it, and a fix that only
adds code (it never removes or rewrites existing lines). A maintainer reviews every fix template as
code before it ships. Every commit is signed off under the DCO (`git commit -s`); community rules stay
open under the Apache License 2.0 permanently.

**Names come from [`branding.yaml`](branding.yaml).** The product name, hostnames and registries
reach the binary through `-ldflags`, and `scripts/rename.sh <new-name>` changes the name in one
step (CI checks that nothing is left behind). Never write the name in code — read it from
`internal/brand` or configuration.

Before you start, read the [Contributing Guide](CONTRIBUTING.md), the [governance
commitments](docs/GOVERNANCE.md), the [Code of Conduct](docs/CODE_OF_CONDUCT.md) and how to report a
vulnerability in [SECURITY.md](docs/SECURITY.md).

## Troubleshooting

| What you see | What to do |
|---|---|
| `no rules found: pass --rules ...` | Run `make snapshot` — a fresh checkout has no embedded bundle |
| `No path given and no config.yaml found` | Run `tomosu config init` and set `path:`, or give a path: `tomosu scan <path>` |
| `config file ...: ... out of date` | The file's `version` is missing or old, or it has a key this engine does not know. Compare it with the output of `tomosu config init` |
| `no finding f-... in ...` | Ids depend on the code, the repository name and the rules. Run `scan` again for current ids, from the folder whose `config.yaml` you use (or pass `--repo`) |
| `model provider answered 401 Unauthorized` | The API key is wrong, expired or not set in this terminal: `echo ${#OPENAI_API_KEY}`, then export it again |
| `no drop-in change for this one` | The rule has no template, or it does not fit this file. Use the model (`llm.enabled: true`) or apply the guidance by hand |
| `model assist took longer than llm.max_run_time` | The provider is slow; the rules' findings are shown unchanged. The work finished by then is kept. Raise `TOMOSU_LLM_MAX_RUN_TIME` (default 10m), raise `TOMOSU_LLM_CONCURRENCY` or lower `TOMOSU_LLM_MAX_FUNCTIONS` |
| Settings page: `... is set by the environment variable ...` | That value comes from where the engine is started (shell, Docker, Kubernetes); change it there |
| `.env ... is tracked by git` | Your `.env` may hold a key: `git rm --cached .env` (it is already in `.gitignore`) |
| Build fails in a tree-sitter package | No C compiler. macOS: `xcode-select --install`. Debian: `apt install build-essential` |
| `port is already allocated` | Something else holds 7600, 8000, 4317 or 4318 |
| localhost:7600 doesn't load | Wait a minute, then check `docker compose -f demo/docker-compose.yml ps` lists **engine** as running |
| Services appear but nothing links to code | Give it another minute of traffic; confirm `service.version` matches an index |

## FAQ

### Does my source code leave my machine?

The engine runs in your environment, and code indexes stay in storage you own. See
[Privacy](#privacy) for how code and data are handled, and the settings you control.

### What does the engine share with Tomosu cloud?

Usage and rule-outcome statistics and, with identity on, the logins, user ids and names of people
who use it and the names of public repositories, to improve the rules for everyone. It is on by
default, including at the end of each `scan`. Never code, file paths, private repository names or
secrets. `tomosu cloud off` stops everything sent to Tomosu cloud for your user account on this computer (all folders);
`DO_NOT_TRACK=1` stops what is sent without a sign-in; Settings → Tomosu cloud has each part, and
`TOMOSU_SIGNALS_ON_EXIT=0` stops only the send at the end of `scan`. See [Privacy](#privacy).

### Do I need a model or an account?

No. Detection is deterministic and needs no model, no account and no network. Tomosu Agent is off
by default and runs on your free Tomosu account or your own key; see
[Optional: Tomosu Agent](#-optional-tomosu-agent-your-own-model).

### Which languages are supported?

Python, JavaScript, TypeScript, Go and Rust for code analysis. The runtime side ingests any OTLP,
whatever your services are written in; see [Supported languages](#supported-languages).

### Does Tomosu replace my observability backend?

No. Add the engine as one extra exporter in the Collector you already run, alongside your current
backend, never instead of it; see [Connect your own telemetry](#connect-your-own-telemetry).

### Can a fix be merged without me?

No. A person's **Accept** or **Apply plan** is what changes code, and a fix pull request merges only
after your own checks and reviews pass.

## Documentation

| | |
|---|---|
| [`docs/try-it/`](docs/try-it/README.md) | Try it yourself, no programming needed |
| [`docs/scan.md`](docs/scan.md) | Scanning code, the config file and environment variables, drop-in fixes, `explain`, `fix accept\|reject\|draft` |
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
| **The community rules** (`rules/`) | [Apache-2.0](rules/LICENSE), permanently |
| **The GitHub Action** (`action/`), **the demo** (`demo/`), **the documentation** (`docs/`), `setup.sh` and `scripts/` | Apache-2.0 |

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
