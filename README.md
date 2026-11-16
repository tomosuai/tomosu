# Tomosu

**One OpenTelemetry-native reliability engine, in a single binary.** It checks your code before
merge, watches your live production signals, links what happens in production back to the function
that caused it, and proposes a drop-in fix with the evidence behind it.

Source code never leaves your machine. No account, no SaaS dependency, works offline.

> **Status: private, pre-release.** Milestone 5 of 11 is done and the engine does real work today
> (see [Project status](#project-status)). The name is a placeholder. This repository will be
> open-sourced; nothing here is published yet.

## Why

Reliability problems get found twice: once by a reviewer who notices a risky pattern in a pull
request but can't tell whether it matters, and once by an on-call engineer at 3am when it does.
Nothing connects the two. Observability tools know your service is slow; they don't know which
line causes it. Linters know a retry has no backoff; they don't know that retry melts your payment
provider every Monday.

Tomosu closes that loop with **one engine** that:

1. **indexes your code** into facts — which function calls `requests.post` with which arguments,
   which query runs in a loop, where each log line is written;
2. **receives a copy of your OpenTelemetry data** through the Collector you already run, alongside
   your existing backends;
3. **links the two** at the exact version that is running;
4. **applies one rules matrix to both sides** — the same category IDs pre-merge and at runtime;
5. **tells you which risks are real**, because it can see the production evidence, with a fix for
   each.

Detection is deterministic and auditable — no model is required. If you want one, you can bring
your own (OpenAI, Anthropic, Gemini or any OpenAI-compatible endpoint) to draft fixes for findings
the rules cannot fix with a template; it is off by default. Full design:
[`docs/architecture.md`](docs/architecture.md).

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

## Quick start

### Try the demo (no Go toolchain needed)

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

### The console

`http://localhost:7600/dashboard` is the engine's web console. A menu on the left (icons only; it
opens on hover and **Keep open** pins it) leads to every page:

| Page | What you do there |
|---|---|
| Dashboard | Recommended actions until setup is done, then charts, fix pull requests and contributions |
| Pre-Merge | Scan any branch of a public repository, or of your own after connecting GitHub, GitLab or Bitbucket (optionally with Tomosu Agent) |
| Runtime | Services and endpoints linked to code, what to fix per service, a PDF report, **Auto Fix** per service and a PRI column |
| Findings | One card per rule with every place it matched, each with a **confidence score**; Accept / Reject in place, **Auto Fix** for a repository, **Reset filters**, and the reasoning as **Why** cards. Accepted fixes go into **one pull or merge request per repository and branch** |
| Rules | The catalogue with each rule's track record and a report card; customize, edit, test, roll back |
| Contributions | Make rules from accepted Tomosu Agent findings, correct a rule from a rejected finding, and propose them on GitHub |
| Agent, Memory | What Tomosu Agent did this week (as cards) and what it remembers |
| Audit reports | Repositories, files, decisions and the reliability weakness rate |
| Connect | GitHub (organisation or personal account), GitLab and Bitbucket; OpenTelemetry lives on Setup health |
| Indexes & storage | Code indexes, and what each branch scan indexed |
| Settings | Every setting with its source; **Restart now** applies changes from the console |
| Setup health | What is set up and what is missing, with the fix |
| Docs | tomosu.ai/docs |

Viewing needs nothing. The first time, on the computer that runs the engine, **Set up** needs no key at all. After that, people sign in with GitHub; scripts, CI and installs use named access keys made in Settings → Access keys or with `tomosu keys create` (the start-up key and the one-click link the engine prints still work too). The dashboard's data is a local operations
log in the data folder that never leaves the machine. Details: [`docs/console.md`](docs/console.md).
Walkthrough: [`docs/try-it/06-console.md`](docs/try-it/06-console.md).

**Sign in with GitHub.** On *Connect*, **Sign in with GitHub** asks one question: an organisation or your personal account. The first time, it creates **your own private GitHub App** for that account (contents and pull requests write, no webhook, only the repositories you pick); connecting the same account again reuses it. People stay signed in across restarts. From a terminal: `tomosu connect github`, `tomosu login github`. Details: [`docs/github.md`](docs/github.md).

**GitLab and Bitbucket.** On *Connect*, an admin registers your own OAuth application on gitlab.com, your self-managed GitLab or a Bitbucket Cloud workspace (the page shows the callback address and scopes to paste), and pastes its id and secret once. People then **Sign in with GitLab / Bitbucket**: they see the repositories they can open there, scan their branches on Pre-Merge, and Accept opens a **merge request** (GitLab, set to merge when the pipeline succeeds) or a **pull request** (Bitbucket, left open for review) as them. Details: [`docs/integrations.md`](docs/integrations.md).

**Accept opens a fix pull request.** Signed in with GitHub, Accept puts the fix into the repository and branch's pull request **as you**, opening it if there is none, with auto-merge on: it merges once the repository's own checks pass. Fixes drafted by Tomosu Agent go in too. From a terminal: `tomosu fix accept --pr <id>`. Walkthrough: [`docs/try-it/08-accept-opens-a-pull-request.md`](docs/try-it/08-accept-opens-a-pull-request.md).

**Auto Fix and confidence.** Every open finding shows a confidence score (point at it for the reasons: rule match, fix kind, production evidence, Tomosu Agent's verdict, your team's past decisions). **Auto Fix** on the Findings page (one repository) or on a service's *What to fix* has Tomosu Agent decide each finding — accept, reject with a reason, or leave for you — within guardrails. Nothing changes until you click **Apply plan**; accepted fixes then go into one pull or merge request per repository, merging only after its checks pass. Walkthrough: [`docs/try-it/14-auto-fix.md`](docs/try-it/14-auto-fix.md).

**PRI (preview).** The Production Reliability Index (Fragile, Good, Reliable) shows as a locked card on Findings (naming the repository when one is chosen, and its Back button returns to the view you came from), on each service page and as a Runtime column. It unlocks by signing up for Tomosu cloud with Google or GitHub (paid plans; `cloud_url` in `branding.yaml`, or `TOMOSU_CLOUD_URL`).

**Contributions.** Accepted Tomosu Agent findings become rules of your own with **Make a rule**; a rejected finding corrects its rule with **Correct the rule** (with Tomosu Agent on, it rewrites and tests the condition). New and corrected rules start in shadow. **Open a pull request on GitHub** proposes a rule from your own GitHub account, in the rules folder layout (`<category>.<rule-name>`), to `contrib.github_repo`. Every feature also works from the terminal: [`docs/parity.md`](docs/parity.md).

### Build from source

Needs **Go 1.24+**, a **C compiler** (tree-sitter is C) and **GNU Make 4.3+** (macOS ships 3.81 —
`brew install make` and use `gmake`).

```bash
make deps snapshot          # resolve modules, build bin/tomosu with its rules embedded
export PATH="$PWD/bin:$PATH"   # so `tomosu` is found; or run ./bin/tomosu
tomosu scan demo/shop       # 11 findings
```

`make snapshot` is not optional on a fresh checkout: it generates a throwaway dev signing key,
signs a rule bundle and embeds it. Without it, `scan` exits with `no rules found`.

Build once. Rebuild only when the code changes (`make build`) or the rules change (`make snapshot`);
running the binary, changing `config.yaml` or scanning another project needs no rebuild.

### Scan your own code

```bash
./bin/tomosu scan ~/src/your-service                      # a local checkout
./bin/tomosu scan . --diff origin/main                    # only what your branch changes
./bin/tomosu scan . --format sarif --out tomosu.sarif     # GitHub code scanning, IDEs
./bin/tomosu scan . --exit-code                           # exit 1 when there are findings
```

Nothing else required — no telemetry, no engine running, no network. Every finding names the file,
line and function, the production failure it prevents, the fix, and the rules version it came from.

### Keep your settings in a config file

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

### Apply fixes

```bash
tomosu scan                              # every finding has an id like f-3cc5af783824
tomosu fix accept <id> --dry-run         # show the change, write nothing
tomosu fix accept <id>                   # write it, then review with `git diff` and run your tests
```

A finding has a **drop-in fix** when its rule has a fix template that fits your code. The engine
writes it and checks it (adds code only, still parses, signatures unchanged, rule no longer
matches). Findings without one show guidance only — N+1 queries, `SELECT *` and similar fixes change
logic, so no template can promise to be safe.

### Optional: Tomosu Agent (your own model)

Off by default; nothing is sent anywhere while it is off. In the console: **Settings → Tomosu Agent**, choose **anthropic** or **openai** (the model list follows), paste that provider's key, save, and press **Restart now**. Each provider keeps its own key. Or in `.env` (see [`engine/.env.example`](engine/.env.example), every setting with instructions):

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

One budget per run (requests, functions, tokens, time); a missing, slow or failing provider leaves
the rules' findings exactly as they are. An opening note says what is sent where, and a closing line
counts what the model did, in the terminal, JSON, SARIF, the PR comment and the UI. Every step is in
`tomosu explain`. Verdicts are remembered locally (180 days; `tomosu memory show|reset`), so they are
not asked again; `tomosu digest` summarises the week; and `tomosu rules propose` turns accepted Tomosu Agent
patterns people accepted repeatedly into candidate rules that start in shadow. Drafts are never
applied without your Accept. `make eval` measures all of this on known code (`make eval-live` with
your own model). Details: [`docs/model-assist.md`](docs/model-assist.md). Try it without a key:
[`docs/try-it/05-model-assist.md`](docs/try-it/05-model-assist.md).

## Commands

```
tomosu config init|check         write an example config.yaml (or .env.example with --env), or check one
tomosu scan .                    pre-merge analysis (text, JSON, SARIF, GitLab Code Quality); bare `scan` uses config.yaml
tomosu publish --to github|gitlab|bitbucket --report results.json
                                 post or update the PR/MR comment (and Bitbucket Code Insights) from CI
tomosu index . --out index.json  build a code index (CI publishes these)
tomosu index push|pull           send index packages to your storage, or fetch them
tomosu explain <finding-id>      the full reasoning trail behind a finding
tomosu fix accept|reject <id>    write a fix into your checkout (a drop-in, or with a model configured a
                                 confirmed one drafted by Tomosu Agent), or dismiss the finding
tomosu fix draft <id>            ask your own model for a fix as a patch file (never applied for you)
tomosu fix accept --pr <id>      open the fix as a pull request on GitHub as you, with auto-merge
tomosu fix prs                   fix pull requests opened from Accept, and their status
tomosu fix timeline [<id>]       each accepted fix on its way to production: merged, in the code, deployed, kept
tomosu graph                     the Production Context Graph: code and production connected (JSON, GraphML, Cypher)
tomosu contrib queue             rejected findings ready to contribute
tomosu memory stats              what the agent memory stores, why, and how much
tomosu audit [--since 30d]       audit report (text, JSON or CSV): repos, files, agents, weakness rate
tomosu health | runtime          a running engine's setup health, and the services it sees
tomosu run                       OTLP receiver, context graph, runtime signals, local UI
tomosu memory show|reset         what Tomosu Agent remembers locally
tomosu digest [--since 7d]       summary of the model's work: verdicts, drafts, patterns, reactions
tomosu ui                        the local UI on its own
tomosu connect github            create your own GitHub App in one click (sign-in, fix pull requests)
tomosu login github | logout     sign in with GitHub on this machine (--device for a code)
tomosu auth status               the GitHub connection and who is signed in
tomosu rules ...                 validate, test, new, propose, contribute, bundle, pull, import, watch, status, rollback
```

Details: [`docs/scan.md`](docs/scan.md), [`docs/runtime.md`](docs/runtime.md),
[`docs/console.md`](docs/console.md), [`docs/integrations.md`](docs/integrations.md),
[`docs/github.md`](docs/github.md), [`docs/air-gapped.md`](docs/air-gapped.md).

### Pull and merge requests on GitHub, GitLab and Bitbucket

From CI, every run updates one comment on the pull or merge request; it never adds a second one. Each host
also gets its native report: SARIF in GitHub code scanning, the Code Quality report in GitLab
(`scan --format gitlab`), and a Code Insights report with annotations in Bitbucket. A public
repository never receives runtime evidence. The console's Connect page shows the CI file for
each host. In the console, GitLab and Bitbucket also connect like GitHub (sign-in, branch scans, Accept opening the merge or pull request; see *The console* above). Details: [`docs/integrations.md`](docs/integrations.md).

## Work with Claude

Claude (Claude Code in your terminal, or the Claude app with access to your machine) can run Tomosu for you through the same CLI and console API you use. Give it an access key so it acts under its own name in the audit log: `tomosu keys create --name claude` (send it as `Authorization: Bearer <key>`). The rules still hold: a person's Accept or **Apply plan** is what changes code, and nothing merges without your checks.

| Ask Claude | What it runs |
|---|---|
| "Scan this repo with Tomosu and fix the critical findings." | `tomosu scan . --format json`, `tomosu explain <id>`, `tomosu fix accept <id> --dry-run`, then `fix accept` and your tests |
| "Why is R11.retry-amplification firing on shop?" | `tomosu runtime --json`, `tomosu explain <id> --json`; summarises the signal → code → rule chain |
| "Make Tomosu link my service to its code." | Reads Setup health, sets `OTEL_SERVICE_NAME` and `service.version`, adds the Collector exporter, runs `tomosu index` |
| "Write a rule for retries without backoff and test it on our code." | `tomosu rules new`, edits the YAML and examples, `tomosu rules test`, `tomosu rules try <dir> .` |
| "Plan Auto Fix for acme/shop and show me what it would do." | `POST /api/findings/autofix` with `repo=acme/shop`; you apply the plan in the console |
| "Give me the runtime report for shop." | `tomosu runtime --pdf shop.pdf --service shop` |
| "Open the fix for f-3cc5af783824 as a pull request." | `tomosu fix accept --pr f-3cc5af783824` (as the signed-in person) |

An MCP server, so agents can call Tomosu directly, is milestone 10.

## Connect your own telemetry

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

There is no configuration file. Every flag has a `TOMOSU_*` environment variable, so Kubernetes and
CI secrets work without a file on disk. Sampling, retention, evaluation windows and the full flag
list are in [`docs/runtime.md`](docs/runtime.md).

## Pre-merge and runtime together: connect GitHub and OpenTelemetry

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
  summary comment and uploads SARIF. This needs no telemetry.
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
| GitHub Action: scan on PRs, index on main | Helm chart (milestone 9); use Docker or the binary for now |
| Index push / pull through your own bucket | `tomosu doctor` to check the whole setup (milestone 9) |
| `tomosu run` with telemetry and indexes together | GitHub App so Accept opens a fix PR; today Accept gives a patch |
| Service + commit matching, correlation, labels, local UI, `explain`, Accept / Reject | A guided first-run setup |

To see it working end to end, follow [`docs/try-it/`](docs/try-it/README.md) (guide 3 for labels
and fixes, guide 4 for index delivery).

## Where code indexes are stored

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

## How the GitHub connection works (and keeps your code yours)

Connecting GitHub lets your team sign in with their GitHub accounts, and lets **Accept** open a pull request with the fix. GitLab and Bitbucket work the same way with your own OAuth application: its secret stays in the engine's data folder, people act as themselves, and only findings are kept.

- **It is your app, not ours.** *Connect GitHub* sends you to GitHub to create a small, private app in your own account or organisation. Its keys go straight to your engine and are kept in one file only the engine can read; we never see them. You choose which repositories it may use, and can change that or delete the app at any time.
- **Your code stays on your machine.** Accept fetches the one file it is fixing; **Pre-Merge** (scan a branch) downloads that branch to a temporary folder and deletes it when the scan ends. Only findings and a pull request number are kept. Nothing reaches Tomosu's servers — not your code, not the keys, not your sign-ins.
- **People make the changes.** A pull request is opened as whoever clicked Accept, only if they have write access, never straight to your main branch, and it merges only after your own checks and reviews pass. Fix pull requests on public repositories never mention what was seen in production.
- **Easy to undo.** *Disconnect* (or `tomosu disconnect github`) deletes the keys; deleting the app on GitHub removes its access entirely.

More detail: [`docs/github.md`](docs/github.md).

## Privacy

Source code never leaves your environment, and code indexes stay in storage you own. The one
exception is the optional model: if you turn it on (`llm.enabled`), only the functions involved,
the file's imports, the rule's public text and (for checking a template fix) its diff go to the
provider **you** configure, with credential-looking values hidden first. The model's local memory
stays on your machine. Evidence is redacted by default — log templates, not
raw log lines. GenAI prompt and response content is dropped or hashed. Runtime evidence is never
posted to a public repository. These are hard constraints with tests that fail if a forbidden field
appears in a payload. Details: [`docs/architecture.md#your-data`](docs/architecture.md#your-data).

## Project status

**Milestone 5 of 11.** Working today: `scan` and `index` across all five languages (text, JSON,
SARIF), `run` (OTLP ingest, context graph, linking, runtime signals), pre-merge ↔ runtime
correlation with origin labels, verified drop-in fixes with `explain` and accept/reject, the local
UI, and the whole rule-delivery path including air-gapped transfers. Also working: a `config.yaml`
for `scan`, `index`, `run`, `explain` and `fix` (also as `.env` and environment variables), and
optional Tomosu Agent with your own model: verdicts on rule findings, checked fixes it drafts, with
repair, grounded findings from Tomosu Agent, local memory, a digest, rule proposals and a benchmark. The
web console has a dashboard, settings, a rules editor, GitHub/GitLab/Bitbucket sign-in with branch
scans and fix requests, runtime investigation, Auto Fix with confidence scores, and contributions
from the product.

| Still to come | Milestone |
|---|---|
| Full end-to-end demo with a fix applied and its impact measured | 6 |
| Feedback tracking, fingerprints, shadow mode, `signals show`, consent | 7 |
| Cloud: rule registry, licensing, signal intake, org workspace, dashboard, optional PRI | 8 |
| GitHub Action, Helm chart, published image and binaries, `doctor` | 9 |
| LSP and MCP servers | 10 |
| Load and chaos tests, capacity guide | 11 |

## Contributing

The rules matrix is the point of the project, and rules are the easiest place to help. Run
`./bin/tomosu rules stats` for its current size and shape.

- **A rule** — `tomosu rules new <id>` scaffolds a check with test folders;
  `tomosu rules test <dir>` runs it against its positive and negative examples; `make rules-test`
  runs the whole matrix. Format and the code facts a check can see:
  [`docs/rules-format.md`](docs/rules-format.md).
- **A rule idea, no code needed** — the failure you hit, a code example, and the fix.
- **From the product** — reject a false positive, or write a custom rule in the console, then
  choose **Contribute**. You review and edit exactly what is sent, and sign off. It goes as a pull
  request to the rules repository or into a bundle. Terminal equivalent:
  `tomosu rules contribute <id> --signoff "Name <email>" --yes`.
- **Engine work** — `make ci` is what CI runs. Layout and conventions:
  [`docs/development.md`](docs/development.md).

Every check needs the production failure it prevents, public sources for it, and a fix that makes
no logic change. Contributions will be taken under DCO sign-off; community rules stay permanently
open under a permissive license.

**The product name is a placeholder.** It lives only in [`branding.yaml`](branding.yaml) and
reaches the binary through `-ldflags`; `scripts/rename.sh <new-name>` renames everything in one
step, and CI fails if any occurrence survives. Never write the name in code — read it from
`internal/brand` or configuration.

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
| `... is public: while rule tiers are unassigned ...` | Contributions go only to the private rules repository, or choose `bundle` |
| `.env ... is tracked by git` | Your `.env` may hold a key: `git rm --cached .env` (it is already in `.gitignore`) |
| Build fails in a tree-sitter package | No C compiler. macOS: `xcode-select --install`. Debian: `apt install build-essential` |
| ``make: *** unterminated call to function `shell'`` | `make` older than 4.3. `brew install make`, use `gmake` |
| `port is already allocated` | Something else holds 7600, 8000, 4317 or 4318 |
| localhost:7600 doesn't load | Wait a minute, then check `docker compose -f demo/docker-compose.yml ps` lists **engine** as running |
| Services appear but nothing links to code | Give it another minute of traffic; confirm `service.version` matches an index |

## Documentation

| | |
|---|---|
| [`docs/try-it/`](docs/try-it/README.md) | Try it yourself, no programming needed |
| [`docs/scan.md`](docs/scan.md) | Scanning code, the config file and environment variables, drop-in fixes, `explain`, `fix accept\|reject\|draft` |
| [`docs/console.md`](docs/console.md) | The web console: dashboard, settings, rules editor, contributions, setup health |
| [`docs/github.md`](docs/github.md) | Connect GitHub: your own GitHub App, sign-in, who may do what, fix pull requests |
| [`docs/parity.md`](docs/parity.md) | Every feature with its terminal command and console page |
| [`docs/integrations.md`](docs/integrations.md) | GitHub, GitLab and Bitbucket: comments, native reports, `publish`, CI files |
| [`docs/model-assist.md`](docs/model-assist.md) | Model assist with your own model: the three cases, budget, memory, digest, rule proposals, settings |
| [`docs/runtime.md`](docs/runtime.md) | Running on live OpenTelemetry data, runtime signals, flags |
| [`docs/code-indexes.md`](docs/code-indexes.md) | Building code indexes in CI, where they are stored, how the engine pulls them |
| [`docs/rules-format.md`](docs/rules-format.md) | Check format, code facts, fix templates |
| [`docs/architecture.md`](docs/architecture.md) | How it all fits together, privacy, free vs Pro |
| [`docs/air-gapped.md`](docs/air-gapped.md) | Rule updates, including air-gapped installs |
| [`docs/development.md`](docs/development.md) | Layout, signing keys, channels, conventions |
| [`CLAUDE.md`](CLAUDE.md) | The full build brief, every decision and the acceptance criteria |
