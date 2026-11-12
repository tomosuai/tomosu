# Tomosu AI

One OpenTelemetry-native reliability engine, in a single binary. It applies a deterministic rules
matrix to your code before merge and to your live production signals, links what happens in
production back to the function that caused it, and produces evidence-backed fixes. Source code
never leaves your machine, and nothing needs an account. **Private during development.**

## What this is

Reliability problems are usually found twice: once by a reviewer who notices a risky pattern in a
pull request but can't tell whether it matters, and once by an on-call engineer at 3am when it
does. Nothing connects the two. Observability tools know your service is slow; they don't know
which line causes it. Linters know a retry has no backoff; they don't know that retry melts your
payment provider every Monday.

Tomosu closes that loop. It is **one engine** that:

1. **indexes your code** (Python, JavaScript and TypeScript, via tree-sitter) into facts — which function calls
   `requests.post`, with which keyword arguments, which query runs in which loop, which log line
   is written where;
2. **receives a copy of your OpenTelemetry data** — traces, metrics and logs, through your
   existing Collector, alongside your existing backends;
3. **links the two** in a context graph, at the exact version that is running;
4. **applies one deterministic rules matrix** to both sides — the same category IDs pre-merge and
   at runtime — and
5. **tells you which risks are real**, because it can see the production evidence behind them,
   with a drop-in fix for each.

Two principles shape everything:

- **Rules detect, models explain and fix.** Detection is deterministic and auditable — YAML plus
  sandboxed CEL, or a Go analyzer for harder analyses. Generic best-practice advice is a
  commodity that models already have; continuous production context linked to your code is not.
  A model, if you configure one, only writes a friendlier summary on top of facts that stand on
  their own.
- **The engine is never in your way.** It gets a copy of your telemetry and may drop some of it
  under load, but it must never slow down or break your Collector or your existing backends. The
  same applies internally: scoring (PRI) is optional and off the critical path, so findings are
  identical whether it is enabled, disabled, missing, crashing or slow.

### The rules matrix

The matrix is the product's core: evidence-backed reliability patterns and anti-patterns, each
with the production failure it prevents, a weight, positive and negative test cases, and a fix
template that must satisfy four guarantees — **no logic changes**, **compilable**, **atomic and
drop-in**, **no breaking changes** to signatures or public contracts. Fixes are always proposals,
applied through your own review.

`rules/v1/` currently holds **427 checks (238 pre-merge, 189 runtime)**, of which **52 have
detection logic implemented**; `tomosu rules stats` prints the current count. V1 covers a
deliberately narrow slice so correlation works end to end: runtime categories R02, R03, R05, R06,
R08–R11, R16, R17 plus agentic basics, their matching pre-merge categories in Python, and error
families E01–E03, E05, E06, E08, E13, E18.

Every check carries a `pairs_with` link wherever a runtime signal exists for the failure a
pre-merge check prevents. That pairing is what produces the origin label on every recommendation:

| Label | Meaning |
|---|---|
| **Pre-merge review** | A check matched your code; no matching runtime signal was observed |
| **Runtime** | A runtime signal fired and was traced to this code; no pre-merge check matched |
| **Pre-merge + Runtime** | A check matched code where its paired runtime signal fired — **seen in production**, ranked highest |

Every finding stores a deterministic reasoning trail — what matched, which runtime signal fired
and how strongly, how code and production were linked and with what confidence, why it matters,
why that fix, the check's track record, and how it was ranked. `tomosu explain <finding-id>`
prints it in full (milestone 5).

### How production gets linked to code

The graph joins runtime events to the code of the deployed version, trying the strongest
strategy first and labelling how sure it is:

| Strategy | Confidence |
|---|---|
| Trace spans, `code.*` attributes, `http.route` → function | highest |
| Stack-trace frames → function at the deployed commit | high |
| Log template matching → the log statement in code | medium |
| Service + version + time window | lowest, always labelled |

Versions are tracked **per instance**, never per service, so canary and rolling deploys stay
honest. The engine never needs repository credentials: CI builds a code index per commit and
publishes it, and the engine reads indexes from a folder or bucket. When no index matches, the
engine says so rather than guessing.

### Architecture

```
your environment                                           tomosu cloud (not built yet)
┌──────────────────────────────────────────────┐           ┌───────────────────────────────┐
│ apps (OpenTelemetry SDKs)                    │           │ Rule registry                 │
│   │                                          │  signed   │  community channel (monthly)  │
│   ▼                                          │  bundles  │  pro channel (live, licensed) │
│ OTel Collector ─┬─► your existing backends   │◄──────────┤                               │
│                 └─► tomosu engine (run)      │           │ Signal intake (anonymized)    │
│                      ingest → context graph  │──signals─►│                               │
│                      runtime evaluator       │           │ PRI service (closed, optional)│
│                      pre-merge evaluator     │           │                               │
│                      correlator              │           │ Org workspace + dashboard     │
│                      feedback, fingerprints  │──org data►│  (isolated per organization)  │
│ CI (scan + index) ──────────────────────────►│           └───────────────────────────────┘
│ IDE / coding agents → serve --lsp / mcp      │
└──────────────────────────────────────────────┘
```

Everything on the left is this repository: open source, self-hosted, and able to run fully
offline with the rules snapshot embedded in the binary. The engine is also meant to be a
production-context layer that coding agents call over MCP and an IDE backend over LSP — both
arrive in milestone 10. Everything on the right is the minimal proprietary part, which
distributes rule bundles and collects anonymized learning signals; **none of it exists yet**, and
v1 is built and run entirely locally.

Inside the engine:

| Component | What it does | Package |
|---|---|---|
| Ingest | OTLP gRPC/HTTP receivers, bounded queues, load modes, per-source limits | `engine/ingest` |
| Indexer | tree-sitter parsing into services, routes, functions, calls, clients, log statements, agent constructs | `engine/indexer` |
| Context graph | SQLite (WAL) store of services, instances, versions, aggregates, kept spans, logs, links | `engine/graph`, `engine/link` |
| Pre-merge evaluator | Runs applicable checks over indexed code, and over diffs in CI | `engine/premerge` |
| Runtime evaluator | Runs runtime signals over rolling windows, traced back to code | `engine/runtime` |
| Correlator | Joins both sides by shared category ID, dedupes, assigns the origin label | milestone 5 |
| Rules | Check model, loader, validator, sandboxed CEL, Go analyzers, shadow mode | `engine/rules`, `engine/bundle` |
| Findings | Recommendation model: origin labels, evidence, reasoning, fix templates | `engine/finding` |
| Rule delivery | Signed bundles, the single install path, inbox watcher, air-gap transfers, registry client | `engine/install`, `engine/transfer`, `engine/registry` |
| Reporting | Text, JSON, SARIF 2.1.0, the local UI | `engine/report`, `engine/ui` |
| Privacy | Attribute allowlists, value-free templates for text, SQL and URLs | `engine/telemetry`, `engine/redact` |

Storage is embedded SQLite plus in-memory ring buffers behind an interface — no external
database, queue or cache is required, ever. Scaling is vertical first, then sharding by service
with the Collector's load-balancing exporter.

### Your data

| | Your organization's data | Learning signals |
|---|---|---|
| Contains | Findings with file, function and service names, redacted evidence, code index, score history | Check id and version, coarse context (language, framework, service type), reaction, author type, time to fix, impact bucket, structural fingerprints, hashed org id |
| Never contains | Source code | Code, names, paths, raw telemetry, payloads, secrets, personal data |
| Who sees it | You only | Aggregated across organizations |
| Default | **Isolated, always** | **Shared by default**, printable in full with `tomosu signals show` (milestone 7), one-line opt-out |

Source code never leaves your environment. Evidence is redacted by default — log templates, not
raw log lines — GenAI prompt and response content is dropped or hashed, and runtime evidence is
never posted to a public repository. These are hard constraints with tests that fail if a
forbidden field ever appears in a payload.

### Free and Pro

The engine is free and open source in every mode, with no limit on repositories or services, and
cross-service linking included. Pro adds more checks, immediate rule updates, historical
org-wide context and organization-calibrated scoring. Community rules are permanently open under
a permissive license and never relicensed; Pro rules ship only as encrypted, license-bound,
expiring bundles that are decrypted in memory and never appear in any output. A lapsed license
falls back to community rules without breaking. Air-gapped installs get the same updates through
a fully scriptable outbox → transfer → inbox pipeline ([`docs/air-gapped.md`](docs/air-gapped.md)).

That is the product as designed. [Where the build has got to](#where-the-build-has-got-to) says
which parts of it run today.

---

## Pick a starting point

| You want to… | Go to |
|---|---|
| See the whole product working, without installing a compiler | [Run the demo](#run-the-demo-no-programming-needed) |
| Scan your own code (Python, JavaScript, TypeScript) | [Build from source](#build-from-source), then [Scan code](#1-scan-code-before-merge) |
| Point the engine at your own repository and OpenTelemetry data | [Use it on your own code and telemetry](#use-it-on-your-own-code-and-telemetry) |
| Work on the engine or the rules | [`docs/development.md`](docs/development.md) |
| Follow a plain-language walkthrough | [`docs/try-it/`](docs/try-it/README.md) |
| Wire up your own telemetry, or find where secrets go | [Configuration](#configuration) |
| Know what is built and what isn't | [Where the build has got to](#where-the-build-has-got-to) |

---

## Requirements

| For | You need |
|---|---|
| The demo | [Docker Desktop](https://www.docker.com/products/docker-desktop/) (free for personal use and small companies), running. Nothing else. |
| Building from source | Go 1.24+, a **C compiler** (the language parsers, tree-sitter, are C — macOS: Xcode command line tools; Debian/Ubuntu: `build-essential`), and **GNU Make 4.3 or newer**. macOS ships Make 3.81, which cannot parse this Makefile: `brew install make`, then use `gmake` wherever this README says `make`. |
| Ports | **7600** (local UI), **4317**/**4318** (OTLP in), and for the demo also **8000** (the demo shop). |

Everything binds to `127.0.0.1` by default.

---

## Run the demo (no programming needed)

Six containers: an instrumented FastAPI shop with six reliability problems planted in it, fake
partner services that are sometimes slow or rate-limited, a load generator playing customers, a
real OpenTelemetry Collector, and the engine.

```bash
docker compose -f demo/docker-compose.yml up -d --build
```

The first run takes 5–10 minutes: it compiles the engine inside the image. Later starts take
under a minute. Then open **<http://localhost:7600>** and give it about a minute of traffic; the
page refreshes itself every 15 seconds.

You should see both services with request counts, error rates and p95, every endpoint linked to
the file, line and function behind it with a confidence score, the shop's calls to its
dependencies (including `429` responses from the AI provider), and log messages with their values
redacted.

Scan the same code for pre-merge findings — the problems you just saw in the live numbers:

```bash
docker compose -f demo/docker-compose.yml run --rm --entrypoint tomosu engine scan /src/shop
```

Check it automatically (macOS and Linux), printing a summary that ends in `OK`:

```bash
scripts/check-demo.sh
```

Stop everything and delete the demo's data:

```bash
docker compose -f demo/docker-compose.yml down -v
```

Guided walkthroughs of the same stack, written for non-developers:
[production data linked to code](docs/try-it/01-live-linking.md) and
[problems spotted in production](docs/try-it/02-runtime-findings.md).

---

## Build from source

```bash
make deps snapshot     # resolve modules, then build bin/tomosu with its rules embedded
./bin/tomosu --help
./bin/tomosu scan demo/shop     # 9 findings in the demo shop
```

`make snapshot` is not optional for a fresh checkout: it generates a throwaway development
signing key, builds and signs a rule bundle, and embeds it in the binary. Without it the binary
has no rules to run and `scan` exits with `no rules found`. It implies `make build`, so one
command gets you a working binary.

The binary is named from `branding.yaml`, so after a rename it is `./bin/<new-name>`.

**On macOS, use `gmake` (`brew install make`).** The Makefile reads `branding.yaml` with a
`$(shell awk ...)` call that contains a `#`, which Apple's bundled GNU Make 3.81 treats as the
start of a comment; it fails with ``unterminated call to function `shell'``. GNU Make 4.3 and
newer, including the version CI uses, parse it correctly.

Without a modern `make`, the same result by hand:

```bash
cd engine && go mod tidy && go build -trimpath -o ../bin/tomosu ./cmd/engine && cd ..
./bin/tomosu keys generate --out .dev-keys
./bin/tomosu rules bundle --channel dev --version dev-local --key .dev-keys/signing.json
cp dist/rules-dev-dev-local.json     engine/internal/snapshot/data/bundle.json
cp dist/rules-dev-dev-local.json.sig engine/internal/snapshot/data/bundle.json.sig
cp .dev-keys/signing.pub.json        engine/internal/snapshot/data/trust.pub.json
cd engine && go build -trimpath -o ../bin/tomosu ./cmd/engine && cd ..
```

(That binary reports its version as `dev (unknown)`, because the version and branding strings
come from the Makefile's `-ldflags`. Everything else behaves identically.)

### As a container

```bash
docker build -t tomosu .
docker run --rm -p 7600:7600 -p 4317:4317 -p 4318:4318 -v tomosu-data:/data tomosu
```

The image's default command is `run --listen 0.0.0.0 --ui 0.0.0.0:7600 --data-dir /data`.

---

## The ways to launch it

```
tomosu scan .                       # pre-merge: laptop, pre-commit
tomosu scan . --diff origin/main    # pre-merge: CI, only what this branch changes
tomosu index . --out index.json     # build a code index (CI publishes these)
tomosu run                          # runtime: OTLP receiver, context graph, signals, UI
tomosu ui                           # the local UI on its own
tomosu rules …                      # validate, test, bundle, pull, import, watch, status, rollback
tomosu dev registry                 # serve a folder of bundles as a local registry
tomosu version
```

### 1. Scan code (before merge)

```bash
./bin/tomosu scan .                                   # the current directory
./bin/tomosu scan demo/shop                           # one folder
./bin/tomosu scan . --diff origin/main                # only this branch's changes
./bin/tomosu scan . --format sarif --out tomosu.sarif  # for GitHub code scanning or an IDE
./bin/tomosu scan . --exit-code                       # exit 1 when there are findings
```

Python, JavaScript and TypeScript (`.py`, `.js`, `.jsx`, `.mjs`, `.cjs`, `.ts`, `.tsx`, `.mts`,
`.cts`). No account, no network, no code leaves the machine. Every finding names the
file, line and function, the production failure it prevents, the fix, and the rules version it
came from. Full flag list, exit codes and the rules-source precedence:
[`docs/scan.md`](docs/scan.md).

### 2. Run the engine (on live data)

```bash
./bin/tomosu run --data-dir /var/lib/tomosu --index-dir /var/lib/tomosu/indexes
```

| Port | Carries |
|---|---|
| 4317 | OTLP over gRPC (traces, metrics, logs) |
| 4318 | OTLP over HTTP |
| 7600 | The local UI and its JSON API |

In a container or Kubernetes, pass `--listen 0.0.0.0 --ui 0.0.0.0:7600`, and restrict who can
reach the ports with a network policy or `--ingest-token-file`.

To link production to code, the engine needs a **code index** per running version. Build it where
the code is (CI, or locally) and put it in `--index-dir`:

```bash
./bin/tomosu index ./shop --repo demo/shop --commit "$GIT_SHA" \
  --service shop --version "$GIT_SHA" --out indexes/shop.json
```

Then add the engine as a second exporter in your existing OpenTelemetry Collector — it receives a
**copy** of your telemetry and never replaces your current backend:

```yaml
exporters:
  otlp/engine:
    endpoint: tomosu-engine:4317
    tls: { insecure: true }
    sending_queue: { enabled: true, queue_size: 256 }
    retry_on_failure: { enabled: true, max_elapsed_time: 30s }
```

Those bounded-queue settings are deliberate: the engine may drop data under load, but it must
never slow down or break your collector. [`demo/collector/config.yaml`](demo/collector/config.yaml)
is a complete working example. Every flag — sampling, retention, evaluation windows, ingest
tokens, service-to-repo mapping — is in [`docs/runtime.md`](docs/runtime.md).

### 3. The local UI

Served by `tomosu run`, or on its own with `tomosu ui`. Open <http://localhost:7600>. It is
read-only apart from rule uploads, needs no account and no cloud connection, and binds to
localhost by default. Rule uploads require a one-time token printed at startup.

### 4. Rules

```bash
make rules-validate      # validate the rules matrix
make rules-test          # run every check against its positive and negative examples
./bin/tomosu rules stats # summarize the matrix
./bin/tomosu rules new 22.my-check --kind pre-merge   # scaffold a check with test folders
./bin/tomosu rules status --json                      # which bundle is installed
```

Rule bundles are signed; the engine verifies them on every use and can swap or roll one back
without restarting. Downloading, importing, watching an inbox and running fully air-gapped are
documented in [`docs/air-gapped.md`](docs/air-gapped.md). The check format and the code facts
checks can see are in [`docs/rules-format.md`](docs/rules-format.md).

---

## Use it on your own code and telemetry

Two separate inputs, joined by one thing. Your **repository** supplies the code index; your
**OpenTelemetry pipeline** supplies the traffic; the engine matches them on `service.name` and
`service.version`. Get that match right and every endpoint resolves to a function. Get it wrong
and you see traffic with nothing linked to code — which is the one failure worth knowing about in
advance.

**Code indexing covers Python, JavaScript and TypeScript.** The runtime side ingests any OTLP,
whatever your services are written in, so services, endpoints, latency, errors, dependency health
and the runtime signals work for all of them. What needs an indexed language is the code index:
in another language there are no pre-merge findings and no link from a runtime signal to a
function.

### Scan a repository

There is no GitHub URL argument, and no GitHub App or Action yet (milestone 9), so point the
scanner at a local checkout:

```bash
git clone https://github.com/<you>/<your-service>.git ~/src/your-service
./bin/tomosu scan ~/src/your-service
./bin/tomosu scan ~/src/your-service --diff origin/main    # only what your branch changes
```

That needs nothing else — no telemetry, no engine running, no account.

### Then connect your own telemetry

**1. Build a code index from your checkout.** `--repo` and `--commit` default to your git origin
URL and `HEAD`, so you rarely pass them. `--service` must be exactly the `service.name` your app
reports, and is repeatable when several services are built from one repository:

```bash
cd ~/src/your-service
tomosu index . --service <your OTEL_SERVICE_NAME> --out ~/tomosu-indexes/your-service.json
```

**2. Start the engine on the folder of indexes.** It re-reads the folder as indexes appear, so CI
can keep dropping new ones in:

```bash
tomosu run --index-dir ~/tomosu-indexes --data-dir ~/tomosu-data
```

Add `--map <service>=<repo>` only when the service name and the repository name differ and the
index doesn't already name the service.

**3. Send the engine a copy of your telemetry.** One exporter in the Collector you already run,
in each pipeline, next to your existing backend (see [Configuration](#configuration) for the
full block). With no Collector at all, point the SDK straight at the engine:
`OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318`.

**4. Report a version the engine can match.** This is the step that decides whether anything
links:

```bash
OTEL_SERVICE_NAME=<your-service>
OTEL_RESOURCE_ATTRIBUTES=service.version=$(git rev-parse HEAD),deployment.environment.name=dev
```

| What the app reports as `service.version` | What the UI shows |
|---|---|
| The indexed commit SHA (a prefix is enough) | `commit` — full confidence |
| A label you passed to `index --version v1.4.2` | `version` — full confidence |
| Anything else, or nothing | `latest` — the newest index is used, confidence reduced, and the reason is shown |

The demo works because it indexes with `--version demo-1` and its services report
`service.version=demo-1`.

**5. Check that it took.** The Services page should show your service with endpoints linked to
code, or in JSON:

```bash
curl -s localhost:7600/api/runtime/services | python3 -m json.tool
```

Look for `"match": "commit"` and `linked_endpoints` climbing. Runtime signals need a few minutes
of traffic before they fire: each one compares a recent window against the window before it
(`--eval-interval`, `--eval-window`, `--eval-baseline`).

---

## Configuration

There is no configuration file. Everything is a command-line flag, and every flag that carries a
secret or a path also has a `TOMOSU_*` environment variable, so Kubernetes Secrets and CI secrets
work without a file on disk.

### Where the OpenTelemetry details go

The engine **receives** telemetry; it never sends any out. So you don't give it an endpoint — you
give your pipeline the engine's address. Three places, in the direction the data flows:

**1. Your apps → your Collector.** Standard OpenTelemetry environment variables, nothing specific
to this product ([`demo/docker-compose.yml`](demo/docker-compose.yml) sets them in its `x-otel`
block):

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=http://collector:4318
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_SERVICE_NAME=shop
OTEL_RESOURCE_ATTRIBUTES=service.version=<git-sha>,deployment.environment.name=prod
```

These resource attributes are what makes linking work, so they are worth getting right:

| Attribute | Why the engine needs it |
|---|---|
| `service.name` | Identifies the service, and which repository it maps to |
| `service.version` | Picks the code index for the version actually running. Set it to the commit SHA. Without it, linking falls back to the lowest-confidence time-window strategy |
| `deployment.environment.name` | Keeps staging and production apart when they share a service name |
| `k8s.cluster.name` | Same, across clusters |

**2. Your Collector → the engine.** One extra exporter in the collector config you already run,
added to each pipeline **alongside** your current backend, never instead of it. The bounded queue
and short retries are deliberate: a stopped, slow or overloaded engine must never back up your
pipeline. [`demo/collector/config.yaml`](demo/collector/config.yaml) is a complete working copy.

```yaml
exporters:
  otlp/engine:
    endpoint: engine:4317          # host:port where `tomosu run` listens
    tls: { insecure: true }
    compression: gzip
    timeout: 2s
    sending_queue: { enabled: true, num_consumers: 2, queue_size: 100 }
    retry_on_failure: { enabled: true, initial_interval: 1s, max_elapsed_time: 5s }

service:
  pipelines:
    traces:  { receivers: [otlp], processors: [batch], exporters: [your-backend, otlp/engine] }
    metrics: { receivers: [otlp], processors: [batch], exporters: [your-backend, otlp/engine] }
    logs:    { receivers: [otlp], processors: [batch], exporters: [your-backend, otlp/engine] }
```

**3. The engine itself** only needs to know where to listen, where its data lives, where the code
indexes are, and which service belongs to which repository:

```bash
tomosu run \
  --listen 0.0.0.0 --otlp-grpc-port 4317 --otlp-http-port 4318 --ui 0.0.0.0:7600 \
  --data-dir /var/lib/tomosu --index-dir /var/lib/tomosu/indexes \
  --map shop=github.com/acme/shop --map billing=github.com/acme/billing \
  --ingest-token-file /etc/tomosu/ingest.token
```

Sampling, retention and evaluation windows (`--sample`, `--retain-detail`,
`--retain-aggregates`, `--window`, `--eval-interval`, `--eval-window`, `--eval-baseline`,
`--queue`, `--source-limit`) are all in [`docs/runtime.md`](docs/runtime.md) with their defaults.

### Model API keys

**None are used today.** There is no model integration in the engine yet: nothing reads a
provider key, and the only place `api_key` appears in the Go code is the redactor that strips
such values *out* of telemetry. The `openai` import in the demo shop is a prop — it points at the
fake `ai-provider` container with a literal `demo-key`, so a rules check has some `429`s to fire
on, and GenAI message capture is switched off.

When it lands, models are **bring your own provider** and strictly optional: your key, your
account or a local model, supplied by environment variable or secret. A model only writes a
friendlier summary on top of a finding that already stands on its own deterministic facts, so
findings never change and never wait because of one. Prompt and response content is dropped or
hashed before it is ever stored.

### Environment variables and flags

| What | Environment variable | Flag |
|---|---|---|
| Engine data directory (graph, installed rules, indexes) | `TOMOSU_DATA_DIR` | `--data-dir` |
| Rules directory or signed bundle to evaluate | `TOMOSU_RULES_DIR` | `--rules` |
| Trusted signing public keys (comma-separated) | `TOMOSU_TRUST` | `--trust` |
| Pro license id, needed to accept Pro bundles | `TOMOSU_LICENSE_ID` | `--license-id` |
| Pro license token for `rules pull` | `TOMOSU_LICENSE_TOKEN` | `--license-file` |
| Rule registry URL | `TOMOSU_REGISTRY_URL` | `--registry` |
| Local UI upload token | `TOMOSU_UI_TOKEN` | `--token-file`, `--ui-token-file` |
| Token collectors must present to send data | `TOMOSU_INGEST_TOKEN` | `--ingest-token-file` |

Defaults: `~/.tomosu/data` for data, `<data-dir>/indexes` for code indexes, and for rules the
first of `--rules`, the installed bundle, the embedded snapshot, then a local `rules/` folder.
The UI prints a fresh one-time upload token at startup unless you set one. In Kubernetes, the
license, ingest and UI tokens come from Secrets, and the install's own private key is written
with `0600` permissions.

---

## Where the build has got to

**Milestone 4 of 11.** Working today: `scan` and `index` (pre-merge analysis of Python,
JavaScript and TypeScript, with text, JSON
and SARIF output), `run` (OTLP ingest, the context graph, linking, runtime signals), the local
UI, and the whole rule-delivery path including air-gapped transfers.

| Still to come | Milestone |
|---|---|
| Pre-merge + Runtime correlation, origin labels on runtime findings, generated fixes, `explain` | 5 |
| The full end-to-end demo with a fix applied and its impact measured | 6 |
| Feedback tracking, fingerprints, shadow mode, `signals show`, consent | 7 |
| Cloud: rule registry, licensing, signal intake, org workspace, dashboard, optional PRI | 8 |
| GitHub Action, Helm chart, published image and binaries, `doctor` | 9 |
| LSP and MCP servers | 10 |
| Load and chaos tests, capacity guide, docs | 11 |

Deploy and Kubernetes events, and the engine's own telemetry, come with those later milestones.
The full plan, every decision behind it and the acceptance criteria are in [`CLAUDE.md`](CLAUDE.md).

---

## Development

```bash
make build            # bin/<binary_name>
make test             # unit tests
make snapshot         # embed a signed dev bundle so scan works with no setup
make scan-smoke       # the binary flags the planted lines in every check example
make rename-test      # prove the product can be renamed in one step
make ci               # everything CI runs
```

Repository layout, signing keys, channels and conventions: [`docs/development.md`](docs/development.md).

**The product name is a placeholder.** It lives in one place, [`branding.yaml`](branding.yaml),
and reaches the binary through `-ldflags`, so renaming the whole product is one step:
`scripts/rename.sh <new-name> ["Display Name"]`. Never write the name in code — read it from
`internal/brand` or configuration. CI runs the rename on a scratch copy and fails if any
occurrence of the old name survives.

---

## If something goes wrong

| What you see | What to do |
|---|---|
| `docker: command not found`, `Cannot connect to the Docker daemon` | Docker Desktop isn't running. Open it, wait until it's ready, try again. |
| `port is already allocated` | Something else is using 7600, 8000, 4317 or 4318. Quit it, or change the port flags. |
| The demo build fails partway | Run the start command again; a slow network sometimes interrupts downloads. |
| localhost:7600 doesn't load | Wait a minute after starting, then check `docker compose -f demo/docker-compose.yml ps` lists **engine** as running. |
| Services appear but nothing is linked to code | Give it another minute of traffic, then check `docker compose -f demo/docker-compose.yml logs engine`. |
| `no rules found: pass --rules …` | Run `make snapshot` — a fresh checkout has no embedded bundle until you do. |
| Build fails in a tree-sitter package | No C compiler. macOS: `xcode-select --install`. Debian/Ubuntu: `apt install build-essential`. |
| ``make: *** unterminated call to function `shell'`` | Your `make` is older than 4.3 (the macOS default is 3.81). `brew install make` and use `gmake`, or build by hand as shown in [Build from source](#build-from-source). |

---

## Documentation

- Build brief and decisions: [`CLAUDE.md`](CLAUDE.md)
- Development guide: [`docs/development.md`](docs/development.md)
- **Try it yourself (no programming needed):** [`docs/try-it/`](docs/try-it/README.md)
- Scanning code, drop-in fixes, `explain` and `fix accept|reject`: [`docs/scan.md`](docs/scan.md)
- Running the engine on live OpenTelemetry data, its runtime signals, and code and production together: [`docs/runtime.md`](docs/runtime.md)
- Rules format, the code facts checks see, and fix templates: [`docs/rules-format.md`](docs/rules-format.md)
- Rule updates, including air-gapped installs: [`docs/air-gapped.md`](docs/air-gapped.md)
