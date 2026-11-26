# Scenario: pre-merge and runtime end to end, on a sample full-stack app

This scenario follows one application from its first scan, through every pull request after it, to a production incident and back to a merged fix. It shows how Tomosu's two halves work together:

- **Pre-merge** looks at code before it ships and finds what *could* break.
- **Runtime** watches production through OpenTelemetry, finds what *is* breaking, and traces it back to a code fix.

Both run in the same engine. Two shared values join them: the **service name** and the **commit**.

This version uses the terminal and configuration files. For the same scenario in the console, with the terminal only where it is needed, see [pm-runtime-e2e-ui-workflow.md](pm-runtime-e2e-ui-workflow.md).

---

## The sample app

| Part | What it is |
|---|---|
| Repository | `acme/shop` on GitHub |
| Front end | React single-page app |
| API | Python (FastAPI), running in production as the service `shop-api` |
| Database | PostgreSQL |
| Dependency | An external payments service, called over HTTP |

---

## Part 1: one-time setup

🧑‍💻 **You do** all of Part 1, once per application: usually a platform or SRE engineer.

### 1. Connect GitHub

In the console, open **Connect** → **Sign in with GitHub**, create your GitHub App in one click and install it on `acme/shop`. From a terminal: `tomosu connect github --org acme`. People can then sign in with GitHub, and **Accept** on a finding opens a fix pull request in their name. See [docs/github.md](../../docs/github.md).

### 2. Add the GitHub Action

Two workflows: one on every pull request, one on every merge to main.

**Every pull request: check only the changed lines.**

```yaml
# .github/workflows/reliability.yml
name: reliability
on: pull_request
permissions:
  contents: read
  pull-requests: write     # the summary comment
  security-events: write   # SARIF upload
jobs:
  scan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0     # the scan compares with the base branch
      - uses: tomosuai/tomosu/action@main
        with:
          mode: scan
```

**Every merge to main: publish this commit's code index.**

```yaml
# .github/workflows/code-index.yml
name: code-index
on:
  push:
    branches: [main]
permissions:
  contents: read
  id-token: write          # only for cloud OIDC sign-in
jobs:
  index:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: aws-actions/configure-aws-credentials@v4
        with:
          role-to-assume: arn:aws:iam::123456789012:role/code-index-writer
          aws-region: us-east-1
      - uses: tomosuai/tomosu/action@main
        with:
          mode: index
          store: s3://acme-tomosu/shop
          service: shop-api        # must equal OTEL_SERVICE_NAME
```

Google Cloud Storage (`gs://`), Azure (`azblob://`) and a plain folder also work. All inputs are in [action/README.md](../../action/README.md).

**Is CI required?** No. Any CI (GitLab, Jenkins, CircleCI), a scheduled job or a person can run the same two commands the Action runs:

```bash
tomosu index . --pack --out dist/indexes --service shop-api
tomosu index push --to s3://acme-tomosu/shop dist/indexes
```

What the engine needs:

- **The index of the deployed commit.** This links production to the exact code.
- **The index of the previous deploy.** This lets the runtime investigation see which functions changed and rank them higher as likely causes (Step 7).

Indexing every merge to main gives you both, without anyone having to remember. An index holds code facts, not code: your source never leaves your environment.

### 3. Add OpenTelemetry to the app

Tomosu reads standard OpenTelemetry. There is no Tomosu SDK and no Tomosu-specific code. If the app already sends OpenTelemetry to a Collector, only the two `OTEL_*` variables in the checklist below matter.

**Python API (FastAPI, Flask, Django), with no code changes:**

```bash
pip install opentelemetry-distro opentelemetry-exporter-otlp
opentelemetry-bootstrap -a install      # instrumentation for the libraries you use: FastAPI, httpx, requests, psycopg…

export OTEL_SERVICE_NAME=shop-api
export OTEL_RESOURCE_ATTRIBUTES="service.version=$(git rev-parse HEAD),deployment.environment.name=prod"
export OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4317

opentelemetry-instrument uvicorn app.main:app --host 0.0.0.0
```

Every incoming request, outgoing HTTP call (each retry included) and database query becomes a span.

**Node.js API (Express, Fastify, NestJS):**

```bash
npm install @opentelemetry/api @opentelemetry/auto-instrumentations-node

export OTEL_SERVICE_NAME=shop-api
export OTEL_RESOURCE_ATTRIBUTES="service.version=$(git rev-parse HEAD),deployment.environment.name=prod"
export OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4318
export OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
node --require @opentelemetry/auto-instrumentations-node/register server.js
```

**Java API (Spring Boot):**

```bash
java -javaagent:opentelemetry-javaagent.jar \
     -Dotel.service.name=shop-api \
     -Dotel.resource.attributes=service.version=$GIT_COMMIT,deployment.environment.name=prod \
     -Dotel.exporter.otlp.endpoint=http://otel-collector:4317 \
     -jar shop-api.jar
```

**Your own retry loops (optional).** Automatic instrumentation already records each HTTP call. If you wrote a retry loop yourself, you can also mark which attempt each call is, using the standard OpenTelemetry attribute `http.request.resend_count`:

```python
from opentelemetry import trace
tracer = trace.get_tracer("shop.payments")

for attempt in range(max_attempts):
    with tracer.start_as_current_span("payments.charge") as span:
        span.set_attribute("http.request.resend_count", attempt)
        resp = client.post(PAYMENTS_URL, json=payload)
        if resp.status_code < 500:
            break
```

**React front end (optional).** Browser instrumentation (`@opentelemetry/sdk-trace-web` with the fetch instrumentation) passes the trace context to the API, so one click shows as one trace across the front end and the API. Tomosu's runtime signals come mainly from back-end services, so start there.

**Checklist**

| Setting | Why Tomosu needs it |
|---|---|
| `OTEL_SERVICE_NAME` | Must match the `--service` name used in `tomosu index` |
| `service.version=<git commit>` | Links production to the exact code index (Step 4 of Part 2) |
| `deployment.environment.name` | Keeps prod separate from staging |
| Export to your Collector | The Collector sends a copy to Tomosu next to your current backend. The app never talks to Tomosu directly |

### 4. Send a copy to Tomosu from the Collector

Add the engine as one extra exporter in the Collector you already run, next to your current backend. Use the safe settings below so a slow or stopped engine can never back up your pipeline:

```yaml
exporters:
  otlp/tomosu:
    endpoint: tomosu-engine:4317
    tls: { insecure: true }          # or your TLS settings
    compression: gzip
    timeout: 2s
    sending_queue:   { enabled: true, num_consumers: 2, queue_size: 100 }
    retry_on_failure: { enabled: true, initial_interval: 1s, max_interval: 2s, max_elapsed_time: 5s }

service:
  pipelines:
    traces:  { exporters: [your-backend, otlp/tomosu] }
    metrics: { exporters: [your-backend, otlp/tomosu] }
    logs:    { exporters: [your-backend, otlp/tomosu] }
```

The demo uses exactly these settings: [demo/collector/config.yaml](../../demo/collector/config.yaml). **Setup health** in the console shows whether data is arriving.

### 5. Start the engine

```bash
tomosu run --listen 0.0.0.0 \
  --index-source s3://acme-tomosu/shop \
  --data-dir /var/lib/tomosu \
  --source acme/shop=/srv/checkouts/shop      # optional, see below
```

That one process receives telemetry on 4317/4318, pulls new code indexes from the bucket every minute, runs the pre-merge checks on the deployed code and the runtime signals on live traffic, and joins them. The console is on port 7600.

`--source` is optional: a folder holding the repository's code **at the deployed commit**. With it, runtime findings come with drop-in fixes, and Tomosu Agent can draft fixes. Without it, runtime findings carry written guidance, and developers get the change from their own checkout with `tomosu fix accept <id>`.

---

## Part 2: what happens, step by step

Every step says who does what:

| Label | Who |
|---|---|
| 🧑‍💻 **You do** | A person: the developer, or the platform or SRE engineer who set Tomosu up |
| ⚙️ **Tomosu does** | The engine, the GitHub Action or the CLI, on its own |
| 👀 **You see** | What appears in the console, the terminal or the pull request |

The steps come in three phases. The first runs once, on the code you already have. The second repeats for every change. The third starts whenever production shows a problem.

### Phase A: start with the code you already have

#### Step 1. Scan your existing code

🧑‍💻 **You do:** scan the whole repository once, as it is today, before anything else. Either way works:

- **Terminal**, in your checkout of `acme/shop`:
  ```bash
  tomosu scan .                  # every check, on the whole repository
  tomosu scan . --pdf report.pdf # the same, as a PDF report
  ```
- **Console**: **Pre-Merge** → choose `acme/shop` and its main branch → **Scan this branch**.

⚙️ **Tomosu does:** reads the code into facts (functions, calls, clients, loops, error handlers) and runs every pre-merge check on all of it. It ranks each finding by severity and works out how it can be fixed. Branch scans in the console download the code to the engine's machine and delete it after the scan.

👀 **You see:** every reliability weakness already in the code, each labelled **Pre-merge review**, with its severity (Critical, High, Low), its risk and how it would be fixed. For the sample app, that includes:
- an outbound call to payments with no timeout (`01.external-call-timeouts`, with a rule fix);
- an N+1 query on the orders page (`13.n-plus-one`, guidance only);
- a refund worker retrying with no limit or deadline (`22.retry-no-cap-or-deadline`, guidance only).

#### Step 2. Accept the fixes you want, reject the rest

🧑‍💻 **You do:** go through the findings and decide on each:
- **Accept**:
  - **Console:** **Findings** → **Accept** on the finding.
  - **Terminal:** `tomosu fix accept --pr <finding-id>` opens the pull request, or `tomosu fix accept <finding-id>` writes the change into your working tree for you to commit.
- **Reject**: say why, for example *not applicable* or *handled elsewhere*, and the finding stays away for that code. The terminal equivalent is `tomosu fix reject <finding-id> --reason handled-elsewhere`.

You can also leave a finding open for later. Say you accept the timeout fix now and leave the refund worker for another sprint.

⚙️ **Tomosu does:**
1. Recomputes the fix on the current default branch. If the problem is already gone, nothing is opened.
2. Opens a fix pull request **as you**. Later Accepts on the same repository and branch are added to it.
3. Turns on GitHub auto-merge, so the pull request merges only once your required checks and reviews pass.

Tomosu **never pushes to your main branch** and never bypasses branch protection.

| Repository setting | Result |
|---|---|
| Auto-merge allowed, and required checks set | The pull request merges by itself once your checks and reviews pass |
| Auto-merge off, or no required checks | The pull request stays open until someone merges it; the console says why |
| Not signed in with GitHub (machine key only) | No pull request: you get the patch to apply yourself |

👀 **You see:** the fix pull request on GitHub and on the finding, and its status under **Dashboard → Fix pull requests**.

#### Step 3. Merge, and the index is built

🧑‍💻 **You do:** nothing new. The fix pull request merges, by auto-merge or by a reviewer.

⚙️ **Tomosu does:**
1. The Action's `code-index` workflow builds the code index for the merge commit and pushes it to your bucket.
2. Within a minute, the engine downloads it, verifies it and starts using it, with no restart.

👀 **You see:** **Indexes & storage** lists `shop-api` at the new commit.

The engine keeps older indexes too (the newest 20 per repository by default). Keeping the **previous deploy's** index matters: runtime investigation compares the two to see which functions changed (Step 7).

#### Step 4. Deploy, and production is matched to code

🧑‍💻 **You do:** deploy as usual, passing the commit as `service.version`.

⚙️ **Tomosu does:** matches the running service and version to the index for that commit.

👀 **You see:** `shop-api` on **Runtime**, with its code index and how it matched.

**Tagging the deployed commit.** Most deploy pipelines already have the commit, so pass it through:

*Docker*
```bash
docker run \
  -e OTEL_SERVICE_NAME=shop-api \
  -e OTEL_RESOURCE_ATTRIBUTES="service.version=$(git rev-parse HEAD),deployment.environment.name=prod" \
  acme/shop-api:$(git rev-parse --short HEAD)
```

*Kubernetes*
```yaml
env:
  - name: OTEL_SERVICE_NAME
    value: shop-api
  - name: OTEL_RESOURCE_ATTRIBUTES
    value: service.version=4f2a9c1e7b...,deployment.environment.name=prod
```
Your deploy tool fills in the commit, for example a Helm value (`--set commit=$GITHUB_SHA`) or a Kustomize image tag.

*GitHub Actions deploy job*
```yaml
- name: Deploy
  env:
    OTEL_RESOURCE_ATTRIBUTES: service.version=${{ github.sha }},deployment.environment.name=prod
  run: ./deploy.sh
```

**Checking the match.** Open `http://<engine>:7600/api/runtime/services`, or run `tomosu runtime`. Each service has a `code` block:

```json
{
  "name": "shop-api",
  "env": "prod",
  "versions": ["4f2a9c1e7b..."],
  "code": {
    "indexed": true,
    "repo": "acme/shop",
    "commit": "4f2a9c1e7b...",
    "match": "commit",
    "reason": "service.version matches indexed commit"
  }
}
```

| `match` | Meaning | What to do |
|---|---|---|
| `commit` | `service.version` is the indexed commit | Nothing: full confidence |
| `version` | `service.version` matches the index's version label (the Action's `version` input) | Fine, if the label is unique per build |
| `latest` | No index for this version; the engine uses the newest one, with lower confidence | Check the CI index job, or set `service.version` to the full git commit (not `latest` or an image tag) |
| `indexed: false` | No index for this service at all | Check that `--service` in `tomosu index` matches `OTEL_SERVICE_NAME` |

If the service is missing from the list entirely, telemetry is not reaching the engine: check the Collector exporter on **Setup health**.

### Phase B: every change after that, through a pull request

From now on, each change is checked on its own, before it merges. This is the same check as Step 1, limited to the lines the pull request changes.

#### Step 5. A pull request

🧑‍💻 **You do:** a developer opens a pull request that adds a retry loop around the payments call in `checkout()`, with no wait between attempts.

⚙️ **Tomosu does:** the Action's `reliability` workflow runs `tomosu scan --diff origin/main`. It checks only the changed lines, posts one summary comment and uploads SARIF to GitHub code scanning.

👀 **You see:** one pull request comment with the finding `01.retry-backoff`, labelled **Pre-merge review**, with its risk and a ready-to-apply fix.

🧑‍💻 **You do:** take the fix in one of three ways:
- **Your checkout of the branch:** run `tomosu fix accept <finding-id>`, which writes the change into your working tree, then commit it to the same pull request.
- **The console:** scan the branch on **Pre-Merge** and **Accept** there. Tomosu opens a small pull request *into your branch*, which you merge into it.
- **By hand:** change the code yourself, following the comment.

⚙️ **Tomosu does:** checks the pull request again on its next push and updates the same comment, so a fixed finding drops off. After the merge, Steps 3 and 4 repeat: the merge is indexed and the deploy is matched.

To check a branch before a pull request even exists, use **Pre-Merge** on that branch, or `tomosu scan --github acme/shop --branch feature/x`.

### Phase C: production shows a problem

#### Step 6. A production incident: a retry storm

🧑‍💻 **You do:** nothing. Production does this on its own.

⚙️ **Tomosu does:** weeks later, the payments service slows down. The refund worker from Step 1, the finding you left open, retries failed calls with no limit and no deadline. Every slow response turns into several more calls, and payments cannot recover. The runtime signal **`R11.retry-amplification`** ("Retries multiplying load on a struggling service") fires over its time window, from the traces.

👀 **You see:** the service's error rate and p95 rise on **Runtime**, and its **To fix** count goes up.

#### Step 7. The engine finds the code behind it

🧑‍💻 **You do:** nothing yet.

⚙️ **Tomosu does:** first, the **direct join**. If a code check paired with the signal flags the very function the signal points at, the two are joined at once. Otherwise the signal is **investigated**, so the cause can be anywhere in the code:

1. **Evidence.** Where production points in code: the signal's own code link, exceptions on the operations involved, and the outbound calls behind most of the failed calls or waiting time.
2. **Changes.** If the previous deploy's index is in the index folder, the engine notes which functions changed since then.
3. **Suspects.** Functions anywhere in the repository are scored by that evidence, following the call graph (up to three hops) and raised for recently changed code.
4. **Rules.** Every code finding in a suspect function, from any check, is a candidate cause. Here `22.retry-no-cap-or-deadline` matches the refund worker. A pairing in the rules ranks a candidate highest. Up to three candidates take the signal's evidence.

👀 **You see:** the refund worker finding from Step 1, now labelled **Pre-merge + Runtime** and ranked first. It has a **What production points at** section: the evidence, the likely causes with their scores, and what changed. You'll find it on the service's page under **What to fix**, on **Findings**, in the service's **Report** on **Runtime**, and with `tomosu explain <id>`. If no rule had matched, the finding would stay **Runtime**, with its suspects and written guidance.

#### Step 8. The fix

🧑‍💻 **You do:** nothing, unless you want a model involved. Then model assist must be on, with your own key (Settings).

⚙️ **Tomosu does:** routes the cause through the same fix routes as pre-merge:

| Situation | Fix |
|---|---|
| The rule matched and has a template fix | **Rule Passed with Code Fix**: a deterministic drop-in change |
| The rule matched, but has no safe template (as for `22.retry-no-cap-or-deadline`, because adding a cap or deadline restructures code) | **Rule updated by Tomosu Agent** with your own model, checked before it is shown: it parses, compiles, keeps the signature and resolves the finding. A failing draft is sent back with the errors for up to 2 more tries. If none passes: **Rule Passed with Guidance** |
| No rule matched | With model assist on, Tomosu Agent reads the top suspects with a redacted summary of the evidence, names the cause and drafts a checked fix: **New rule discovered by Tomosu Agent**, ranked below rule findings |

Without a model, the rules and guidance still work. Drop-in fixes and drafts need `--source` (Part 1, step 5).

👀 **You see:** the fix, or the guidance, on the finding.

#### Step 9. Accept, and the fix ships

🧑‍💻 **You do:** **Accept**, as in Step 2.

⚙️ **Tomosu does:** opens the fix pull request as you. It carries the production evidence (never on public repositories) and merges only once your checks pass. Then Steps 3 and 4 repeat.

Without `--source`, the finding carries guidance rather than a ready change. A developer gets the change from their own checkout with `tomosu fix accept <finding-id>`, then opens the pull request as usual.

#### Step 10. Measure

🧑‍💻 **You do:** nothing.

⚙️ **Tomosu does:** after the fixed version is deployed and indexed, the engine checks whether `R11.retry-amplification` calmed down, and whether the fix was kept or reverted. Only an anonymous learning signal (check, outcome, impact bucket; never code, names or paths) goes to Tomosu cloud. `tomosu signals show` prints exactly what would be sent.

👀 **You see:** the impact on the finding, and the pull request under **Dashboard → Fix pull requests**.

---

## The three labels

| Label | Meaning |
|---|---|
| **Pre-merge review** | A check found a weakness in the code; nothing in production points at it |
| **Pre-merge + Runtime** | A weakness in the code that production shows is hurting now. The strongest signal, ranked first |
| **Runtime** | Production shows a problem and no check matched the code behind it. It lists the likely causes and guidance, or a fix drafted by Tomosu Agent |

## Good to know

- **Indexes:** the deployed commit's index links production to code, and the previous deploy's index shows what changed. Indexing every merge to main keeps both current; the engine keeps the newest 20 per repository.
- **Your code stays with you.** Indexes hold code facts, telemetry stays in your engine, and only your own model provider (if you turn model assist on) ever sees code.
- **Nothing reaches your repository without a person's Accept**, and every fix goes through a pull request that your own checks must pass.
- **Tomosu can't slow your app or pipeline.** It receives a copy of the telemetry; with the safe exporter settings, a stopped engine changes nothing for your app or your current backend.

## Further reading

- [docs/runtime.md](../../docs/runtime.md): labels, the direct join and runtime investigation in detail
- [docs/code-indexes.md](../../docs/code-indexes.md): building, pushing and pulling indexes
- [docs/github.md](../../docs/github.md): the GitHub App, sign-in and fix pull requests
- [docs/model-assist.md](../../docs/model-assist.md): Tomosu Agent and your own model
- [docs/try-it/](../../docs/try-it/README.md): hands-on guides with the demo

---

## How it works: from telemetry to the exact code

The engine links production to code in three steps.

### 1. Which code version is running

Every span, log record and metric carries `service.name` and `service.version`. The engine looks up the code index for that service at that version:

| Match | Meaning | Effect on link confidence |
|---|---|---|
| `commit` or `version` | An index exists for exactly this version | Full confidence |
| `latest` | No index for this version; the newest one is used | Multiplied by 0.7 |
| No index | Nothing covers the service | Nothing is linked; the engine says which index is missing rather than guess |

### 2. Which function

The engine tries these methods in order, most confident first:

| Method | What it compares | Confidence |
|---|---|---|
| Code attributes | `code.function` / `code.filepath` / `code.lineno` on a span or log record → the function in the index | 0.95 |
| HTTP route | A server span's `http.request.method` + `http.route` → the handler that declares that route | 0.9 |
| Stack trace | `exception.stacktrace` on an exception event → the innermost frame in your own code (library frames are skipped) | 0.85 |
| Log template | A log message with its variable values removed, matched against the log statements in the code | 0.6 (0.4 when several statements match) |
| Trace parent | An outbound call (HTTP, database, cache) → the handler of the request that made it, through the trace's parent chain | That handler's link |
| Time window | Service and version only, no function | 0.2 |

File paths are matched by their longest common ending (`/app/shop/app.py` → `shop/app.py`), and only when the match is unambiguous.

**What the engine reads from each kind of telemetry**

- **Traces (the main source):**
  - route, method and status code;
  - who was called (`server.address`, `peer.service`), and database, RPC, messaging and AI-provider attributes;
  - `error.type` and exceptions;
  - `http.request.resend_count`;
  - durations and trace and parent IDs.

  Any other attribute is dropped when it arrives. SQL and URLs are reduced to redacted templates.
- **Logs:** the message as a redacted template, the severity, trace IDs, and code attributes when the logger adds them.
- **Metrics:** gauges, sums and histograms by name, per service and version. Metrics carry no function, so service-wide signals rely on the investigation (step 3) to find the code.

### 3. Signals and investigation

Runtime signals fire on per-minute aggregates over time windows: error rate, p95 latency, calls per request, repeated calls to a struggling dependency. When one fires, the runtime investigation (Step 7 above) takes over:

- starts from the linked function, the exceptions and the slowest or failing outbound calls;
- follows the call graph up to three hops, with less weight per hop;
- ranks code changed since the previous deploy higher;
- applies the rules to the top suspects.

Every finding shows which method made the link and how confident it is, so a 0.95 code-attribute link is easy to tell apart from a 0.2 time-window guess.

**For the best links:** use automatic instrumentation (it records routes and outbound calls) and record exceptions on spans. Adding `code.*` attributes, or trace IDs in logs, raises confidence further.
