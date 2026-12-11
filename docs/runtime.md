# Running the engine (runtime)

`tomosu run` receives a copy of your OpenTelemetry data, builds a picture of your services, and links what happens in production to the code that runs it. It works alongside your existing observability tools and never replaces them.

```bash
tomosu run --data-dir /var/lib/tomosu --index-dir /var/lib/tomosu/indexes
```

It listens on:

| Port | What |
|---|---|
| 4317 | OTLP over gRPC (traces, metrics, logs) |
| 4318 | OTLP over HTTP (`/v1/traces`, `/v1/metrics`, `/v1/logs`; protobuf or JSON; gzip) |
| 7600 | The local UI and its JSON API |

By default the ports bind to `127.0.0.1` only. In a container or Kubernetes, pass `--listen 0.0.0.0 --ui 0.0.0.0:7600`, and restrict who can reach the ports with a network policy or `--ingest-token-file`.

## Connect your own telemetry

Your repository supplies the code index; your OpenTelemetry pipeline supplies the traffic; the
engine matches them on `service.name` and `service.version`. Get that match right and every
endpoint resolves to a function.

```bash
# 1. index your checkout (--repo and --commit default to git origin and HEAD)
tomosu index . --service <your OTEL_SERVICE_NAME> --out ~/tomosu-indexes/svc.json

# 2. run the engine on the folder of indexes (re-read as CI drops new ones in;
#    to read them from a bucket instead, see code-indexes.md)
tomosu run --index-dir ~/tomosu-indexes --data-dir ~/tomosu-data

# 3. report a version the engine can match
OTEL_SERVICE_NAME=<your-service>
OTEL_RESOURCE_ATTRIBUTES=service.version=$(git rev-parse HEAD),deployment.environment.name=dev
```

Then add the engine as **one extra exporter** in the Collector you already run, in each pipeline,
**alongside** your current backend — never instead of it. The bounded queue and short retries are
deliberate: a stopped or overloaded engine must never back up your pipeline.
[`demo/collector/config.yaml`](../demo/collector/config.yaml) is a complete working copy.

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
list are below.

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

**1. GitHub (code facts).** Add the bundled action ([`action/README.md`](../action/README.md)) with two jobs:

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

To see it working end to end, follow [`docs/try-it/`](try-it/README.md) (guide 3 for labels
and fixes, guide 4 for index delivery).

## What it does with the data

| Step | What happens |
|---|---|
| **Accept** | Each request is decoded and handed to a bounded queue. The sender always gets an immediate success, even when the engine is shedding load, so the collector never retries or backs up because of the engine. |
| **Shed under load** | Errors, slow spans and warnings travel in their own queue and are dropped last. As the ordinary queue fills, the engine moves from *normal* to *reduced* (keeps 1 in 4 ordinary traces, whole traces at a time) to *protective* (keeps only errors, slow spans and warnings). It also turns protective near the Go memory limit (`GOMEMLIMIT`). Every drop is counted and shown in the UI. |
| **Redact** | Only an allowlist of attributes is kept. URLs lose their query strings. SQL loses its literal values. Log messages and exception messages become templates (`payment failed for <email> after <num> attempts`). Raw log lines, request payloads, headers, user ids and GenAI prompt or response content are never stored. |
| **Reduce** | Every span is counted in per-minute aggregates per service, version and operation (count, errors, latency histogram, status codes). Errors, slow spans and the rest of their traces are kept in detail, along with 1 in 20 ordinary traces (`--sample`). Spans exported twice, for example by two collectors, are counted once. |
| **Link** | Endpoints, exceptions and log messages are linked to functions in the code index (see below). |
| **Store** | Embedded SQLite in `<data-dir>/graph/`. Detail is kept for 24 hours (`--retain-detail`) and aggregates for 7 days (`--retain-aggregates`). After a restart everything resumes from disk. To delete it sooner, see [Deleting stored data](#deleting-stored-data). |

Services are identified by environment (`deployment.environment.name`), cluster (`k8s.cluster.name`), namespace and name. So two services called `checkout` in staging and production stay separate. The version is tracked **per instance**, so canary and rolling deploys are seen as they happen.

## Deleting stored data

Stored data ages out on its own: runtime detail after 24 hours, aggregates after 7 days, Tomosu Agent memory after 30 days (`llm.memory_days`) and the operations log after a year (`events_days`). The running engine deletes what has aged out every 10 minutes.

- **Versions that stopped running.** An instance not seen for the aggregates window (`--retain-aggregates`, 7 days) is forgotten, and so are the code links of every version no instance has run for that long. A version still running on any instance keeps all its links, so production stays linked to code. If a forgotten version runs again (a rollback), it is linked again as its traffic arrives. Services, endpoints and log messages are kept; they are capped per service.
- **Disk space comes back.** Deleted rows give their space back to the disk: the database files and their write-ahead logs shrink after each cleanup. The first start of this version rewrites each existing database once to turn this on, which can take a minute on a large one and needs as much free disk as the file's size. If that fails, for example on a full disk, everything works as before and it is tried again at the next start.

To delete it sooner, use `purge` or **Indexes & storage → Delete stored data** in the console (admins only).

```bash
tomosu purge --runtime                          # show what would be deleted: nothing is deleted
tomosu purge --runtime --service shop --yes     # delete one service's telemetry, every environment
tomosu purge --all --before 7d --yes            # delete everything older than 7 days
```

| Flag | What it deletes |
|---|---|
| `--runtime` | Spans, per-minute aggregates (operations, dependencies, metrics, logs), exception and log templates. Services, code links, findings and Accept/Reject decisions are kept. |
| `--memory` | Tomosu Agent memory (verdicts, suggestions, examples). |
| `--events` | The operations log behind the dashboard and the audit history. |
| `--all` | All three. |
| `--service NAME` | With `--runtime`: only that service, in every environment. |
| `--before 7d\|24h\|DATE` | Only data older than that. Without it, everything named. |
| `--yes` | Delete. Without it, `purge` only counts. |
| `--json` | Print the counts as JSON. |

Each deletion is recorded in the operations log (who, which stores, how many rows). Code indexes are kept; `--index-keep` decides how many stay per repository. In the console, **Count** shows the numbers first, and **Delete** asks you to type `delete`.

When a fix pull request merges, Tomosu Agent memory also drops the code it kept for that finding (the flagged function and the verified draft): the code is in the repository by then, so only the verdict, reason and pattern stay.

## Code indexes

The engine links production to code using code indexes, never your repository. Build one per commit, in CI or locally:

```bash
tomosu index services/shop --service shop --out indexes/shop-$(git rev-parse --short HEAD).json
```

Put index files in the index folder (`--index-dir`, default `<data-dir>/indexes`). New or changed files are picked up every 15 seconds without a restart. The folder can hold packaged indexes (`tomosu index --pack`: a `.manifest.json` and its `.json.gz`) and plain `.json` indexes. A package whose data does not match its manifest is refused and listed with the reason.

To read indexes straight from your bucket, add `--index-source s3://…` (or `gs://`, `azblob://`): the engine pulls new packages into the index folder every minute (`--index-pull-interval`) and keeps 20 per repository (`--index-keep`). See [code-indexes.md](code-indexes.md) for CI publishing, storage and credentials.

To accept only indexes your CI signed, give the engine the public key: `--index-key ci-index-key.pub.json --index-require-signed` (`--index-key` can be repeated during a key rotation). Unsigned packages and plain `.json` files are then refused.

**Which index applies to a service:**
1. The index lists the service with `--service <name>`, or `--map service=repo` assigns it, or the repository name equals the service name.
2. The running `service.version` matches the index's commit (prefix), or its `--version` label. That's an exact match.
3. Otherwise the newest index for that service is used, and every link's confidence is lowered and says why.

If no index covers a service, nothing is linked. The UI says so instead of guessing.

**Third-party services.** Some services in your traces are someone else's software, such as an AI gateway. The engine recognises them from the instrumentation that made their spans (today: the [LiteLLM Proxy](litellm.md), whose spans come from the `litellm` instrumentation scope) and shows them as third-party software that needs no index, instead of asking you to build one. Their traces still count: they are linked to code through the services that call them. If you index such a service anyway, the index is used.

## How production is linked to code

| Method | Uses | Confidence |
|---|---|---|
| `code-attributes` | `code.function`, `code.filepath`, `code.lineno` on a span | 95% |
| `log-attributes` | the same attributes on a log record (Python's OpenTelemetry logging adds them) | 95% |
| `http-route` | `http.route` and method of a server span, matched to the handler that declares that route | 90% |
| `stack-trace` | the innermost application frame of a recorded exception (library frames are skipped) | 85% |
| `log-template` | a log message's text matched to a log statement in the code | 60%, or 40% if several match |
| `time-window` | service and version only; no function | 20% |

| `trace-parent` | a call to a dependency (HTTP, database, cache, AI provider) linked to the function serving the request that made it, by walking the trace | the request's link × 0.85 |

**Pointing an error at its function.** An error that passes through one shared place (an error handler, a logger) loses where it began, and a database driver raises its errors from its own callback, so the stack may hold no frame in your code. Wrap the function in a span that names its code and the engine links the failure to that exact function, at 95%:

```js
const span = tracer.startSpan("listOrders", { attributes: { "code.filepath": "src/orders/orderDao.js", "code.function": "listOrders" } });
// ... run the function; on an error:
span.recordException(err); span.setStatus({ code: SpanStatusCode.ERROR });
span.end();
```

An exception recorded on a span with `code.*` attributes is linked to that code even when its stack has no frame in your code. The investigation then reads that function, and not the whole repository. The error's type and message (values removed at ingest, so `Unrecognized pipeline stage name: <str>`) go to the model with it.

Confidence is multiplied by 0.7 when the running version could not be matched to an indexed commit. Ambiguous matches are refused rather than guessed, for example two files named `app.py`, or the same route in two places.

## Runtime signals

The engine evaluates the **runtime signals of the rules matrix** (`kind: runtime` checks) on live data, by default every minute. Each signal compares the last 5 minutes with the hour before (memory and CPU trends look at the last 30 minutes), and judges one kind of subject:

| Target | Subject | Example signals |
|---|---|---|
| `endpoint` | an operation a service serves | R02 tail latency, slow share, failures slower than successes, two-speed latency; R03 load shedding; E02 HTTP 500s; R09 a queue consumer failing messages; R12 a new version failing more, slower, or raising new error types (deploy regressions) |
| `call` | one dependency, as called while serving one endpoint (`POST /checkout → POST → payments`) | R11 dependency errors, timeouts, retry amplification, throttling, refused connections, DNS failures, any other failures; R08 any database error, repeated query per request (N+1), slow queries rising; R10 any cache error, cache refused; E01/E18 429 rate limits; AR04 retry storms |
| `log` | one log message template | R16 crashes, retries exhausted, a known error getting worse, tight error loops, fallback floods; R17 errors without a request id, secrets or personal data in logs |
| `service` | a whole service | R03 traffic drops and surges; R17 log volume spikes, error share doubling, logging stopped |
| `metric` | a service metric | R05 memory climbing, CPU saturated |

**Nothing goes unseen.** Besides the specific signals (a duplicate-key error retried, a deadlock, a Redis cluster redirect…), a few **fallback** signals catch any failure of their kind at low traffic: `R08.database-errors` (any database error), `R10.cache-errors`, `R11.dependency-failing` (any outbound call failing for a reason other than a client error) and `R09.consumer-failing`. A fallback steps aside when a specific signal fires on the same subject, so each problem is listed once, with the most specific explanation. The error-code signals that judge a share of calls (a duplicate key, a constraint, a deadlock, a lock wait, a cancelled query, a Redis redirect) also fire on a quiet service: below their minimum number of calls, five errors of that code are enough. **How often the right cause is named** is measured on labelled incidents (`bench/incidents/`): small apps, each with a production signal and the cause a person marked as right (or "none", when only Tomosu Agent can find it), run through the real rules and investigation by `TestLabelledIncidents` in `make ci`, which fails below 80% right in any family (database, HTTP, cache, queue, AI provider, gRPC). A signal that cannot be tied to code says exactly what is missing: no code index for the service, no index for the release it runs (with the `index --version` command to add one), no `service.version`, or nothing in the data pointing at a function. **Deploy regressions** (R12) need no deploy events: a version that started serving in the recent window is compared with the versions that served the hour before (error rate, average duration, and error types never seen before), so `service.version` on the telemetry is all it takes.

Retries are detected from the traces themselves: the engine groups each request's calls to the same dependency, counts repeats, and counts repeats that start less than a second after a failure.

When a signal's condition holds, it becomes an **active finding** with origin **Runtime**, traced to code through the links above. It shows the evidence numbers (requests, error share, latency, calls per request and so on), never raw payloads. When the condition stops holding for 3 evaluations in a row it becomes **resolved**. Signals removed from the rules, or switched off in a bundle's disabled list, resolve at the next evaluation; new bundles apply without a restart. Signals with `status: shadow` are evaluated and counted, never shown.

Runtime findings on their own are at `/api/runtime/findings?status=active|resolved` (add `&service=<id>` to filter).

## Code and production together

The engine also runs the **pre-merge checks** on the latest code index of each repository, and re-runs them when a new index arrives or the rules change. It then joins the two kinds of finding and gives each recommendation exactly one label:

| Label | Meaning |
|---|---|
| **Pre-merge + Runtime** | A code check matched code where its paired production signal is firing, or code the runtime investigation names as a likely cause of a signal. Ranked first. |
| **Runtime** | A production signal is firing, and no code check matched the code it points at. It lists the likely causes and the written guidance, or carries a fix drafted by Tomosu Agent. |
| **Pre-merge review** | A code check matched; no production signal points at it. |

A code finding and a production finding are joined directly when **both** hold:

1. **The checks are paired** in the rules matrix: either lists the other in `pairs_with`, or they are the two halves of one error-code row (`E18.x.pre-merge` and `E18.x.runtime`). Pairings are data in the rules, so they change without code changes.
2. **They point at the same code:** the same file and function in the same repository. When both sides know the kind of dependency (HTTP, database, cache, AI provider…), it must agree; the HTTP view of an AI provider's calls counts as the same calls. When one side does not know, the join is made by function and the link confidence is lowered (×0.8). The finding says which.

A joined finding keeps the code finding's location and fix and carries the production evidence. A production signal that joins a code finding is not listed again on its own.

### Runtime investigation: from a signal to a code fix

Pre-merge looks for what could break; runtime starts from what is breaking, and the cause can be anywhere in the code. So every production signal the direct join does not explain is **investigated**, and the cause goes through the same rules and fix routes as pre-merge:

1. **Evidence.** When a signal fires, the engine records where the production data points in code: the subject's own link, exceptions raised on the operations involved (by stack frame), and the outbound calls that account for most failed calls or waiting time. For a service-wide or metric signal it uses the service's worst endpoints and its most frequent warning and error logs.
2. **Changes.** If the index folder holds the index of the previous deploy of the same repository, the engine compares the two and notes which functions changed.
3. **Suspects.** Functions anywhere in the repository are scored by the evidence pointing at them. The score follows the call graph from each function the evidence names (halving per hop, up to three hops), is raised for code changed since the previous deploy (doubled for post-deploy signals, R12), and is raised (×2.5) for a function that itself calls the kind of dependency production shows failing: for a database error, the function running the query ranks above the handler that calls it.
4. **Rules.** A code finding in a suspect function can be the cause only when it is **related** to the signal: its check is paired with the signal in the rules; its category is one the signal's category or error-code family lists under `investigates` (`runtime-signals.yaml`, `error-codes.yaml`); it is in the signal's own error-code family; or it flags calls to the kind of dependency that is failing (database, cache, HTTP, RPC, messaging, model provider; the family says which when the evidence does not). Up to three related candidates above the threshold take the signal's evidence and become **Pre-merge + Runtime**, each keeping its own route: **Rule Passed with Code Fix**, **Rule updated by Tomosu Agent** or **Rule Passed with Guidance**. An unrelated finding in the same code (say, a logging rule next to a database error) never takes the signal: it is listed under **Also in this code, not the cause**.
5. **No related rule matched.** The signal stays **Runtime**, with its suspects and the signal's written guidance (**Rule Passed with Guidance**). With model assist on and a source folder for the repository, **Tomosu Agent** reads the top three suspects with a redacted summary of the evidence, names the cause under a rule category and drafts a fix that is checked like any draft. It is listed as **New rule discovered by Tomosu Agent**. Causes it names for different signals in the same function and category are listed once, with every signal's evidence.
6. **A related rule with no drop-in fix.** When the cause is a rule finding with only written guidance, Tomosu Agent is asked first to draft a fix for it, with the same redacted production summary, so the fix addresses what production shows. A draft that passes the same checks as a rule's fix is attached (**Rule updated by Tomosu Agent**); otherwise the guidance stays.

**Why Tomosu Agent did or did not look.** Every runtime finding no rule explains, and every cause waiting for a draft, says what the agent is doing ("Queued for Tomosu Agent", "is investigating", "named no cause it could confirm") or exactly what keeps it from looking: model assist or `llm.runtime` / `llm.draft` / `llm.review` off, no source folder for the repository, or no code index for it. Setup health has the same as one line, **Runtime fixes from Tomosu Agent**. The agent takes database, cache, queue and other error-code problems first, two at a time, and asks again when the evidence changes.

Each finding's page has a **What production points at** section (the evidence, the likely causes with their scores and reasons, and what changed), and `tomosu explain` prints the same. Runtime findings that carry a change can be accepted and opened as pull requests like any other. Signals no code index covers stay **Runtime signal** and say which index is missing.

**Drop-in fixes need the code.** The engine never needs repository credentials, so by default its findings carry written guidance only. Give it a folder holding the same commit with `--source repo=dir` and it writes drop-in fixes too (the file's checksum must match the index, so stale code is never patched). Without that, developers get the change from their own checkout with `tomosu fix accept <id>` ([scan.md](scan.md#accept-reject-explain)).

**Accept and Reject** work on every recommendation, on the Findings page (small ✓ / ✗ buttons on each finding) or through the API. In the console the browser is unlocked once (see [console.md](console.md)); the API takes the UI token as `Authorization: Bearer`. Accept records the decision and hands over the change (a patch to download, or `tomosu fix accept` in a checkout); opening a pull request for you comes with the GitHub App. Reject takes a reason (`not-applicable`, `handled-elsewhere`, `fix-wrong`, `false-positive`, `other`) and an optional note that stays in the engine; the finding leaves the open list and comes back only if the code changes. Decisions are stored in the engine's database.

## The local UI

Open `http://localhost:7600`: it opens on **Runtime** (`/runtime`). A menu on the left (icons only, opens when you point at it; **Keep open** pins it) leads to every page: Dashboard, Pre-Merge, Runtime, Findings, Rules, Contributions, Agent, Memory, Audit reports, Connect, Indexes & storage, Settings and Setup health. The console pages (dashboard, settings, rules editor, integrations, contributions) are described in [console.md](console.md).

- **Runtime (services):** every service, its instances and versions, requests, error rate and p95 over the last 15 minutes. It also shows how many endpoints are linked to code and which code index applies. It warns when `service.version` or the environment is missing, or when logs carry no trace ids.
- **Runtime (services)** also has a **To fix** column: how many production signals are on each service and how many of them carry a code change.
- **Report**, after To fix: one button opens the service's runtime report as a PDF (download it from the browser's viewer), the same layout as a Pre-Merge scan report: a summary of what production shows (traffic, versions, the code index), the problem categories and detectors, every recommendation carrying the service's evidence, the recommended fixes, and how runtime findings are decided. The button is marked **New**, with a soft pulse, when what to fix on the service changed since this browser last opened or downloaded its report. From a terminal: `tomosu runtime --pdf report.pdf --service shop-api`.
- **A service:** first **What to fix**, every signal on the service after the runtime investigation, as finding cards with the rule's fix, the fix drafted by Tomosu Agent, or the guidance and likely causes, with Accept / Reject. Then endpoints, dependencies it calls, exceptions, log message templates, instances and metrics. Each item shows its linked code, the method used and the confidence.
- **Findings:** every open recommendation, seen-in-production first, with tabs per label and for accepted, rejected and resolved ones. Each card shows the code location, the production evidence, and the drop-in change or the written guidance. Each finding's own page shows the full reasoning (the same as `tomosu explain`), a patch download, and Accept / Reject.
- **Engine health,** on every page: load mode, items received, accepted and dropped, when data last arrived, code indexes, uptime.

The same data is available as JSON:

| Endpoint | What |
|---|---|
| `GET /api/runtime/status`, `/api/runtime/services`, `/api/runtime/services/{id}` | Engine health and services |
| `GET /runtime/report?service=<id>[&download=1]` | One service's runtime report as a PDF |
| `GET /api/runtime/findings?status=active\|resolved` | Runtime findings only |
| `GET /api/findings?view=open\|seen\|runtime\|pre-merge\|accepted\|rejected\|resolved` | Recommendations, labeled and ranked |
| `GET /api/findings/{id}` | One recommendation with its reasoning trail |
| `GET /api/findings/{id}/patch` | Its drop-in change as a unified diff |
| `POST /api/findings/{id}/accept`, `/reject` (`reason`, `note`) | Record a decision; needs `Authorization: Bearer <UI token>` |
| `GET /api/dashboard?range=7d\|30d\|90d\|365d&repo=&service=&env=` | The dashboard's figures, from the operations log |
| `GET /api/settings`, `POST /api/settings` | Every setting with its source; change settings (token) |
| `GET /api/rules/catalog`, `POST /api/rules/catalog/{id}/customize\|test\|save\|rollback` | Rules catalogue and the custom-rule editor (changes need the token) |
| `POST /api/integrations/{github\|gitlab\|bitbucket}/test` | Test a code-host connection (token) |
| `GET /api/contributions`, `POST /api/contributions` | Contributions and their status; send one (token, DCO sign-off) |
| `GET /api/health`, `GET /api/agent` | Setup checks; model assist's recent work and digest |

The UI token is printed when the engine starts, or set with `--ui-token-file` or `TOMOSU_UI_TOKEN` (at least 16 characters).

## The Production Context Graph

The **Context graph** page (`/graph`) starts from what the system does: a **system map** of business areas (worked out from endpoint paths, folder and module names and who calls what; Platform folds health, metrics and shared code; `<data-dir>/areas.yaml` renames, merges or splits them), the services that serve them and what they depend on. Its first column, **Needs you**, ranks what needs a person (fix now, prevent, in flight, unblock, rules, contribute), each card drawn to the area, service or function it affects; `GET /api/graph/actions[?area=]` and `graph --engine URL --actions` list the same. Click an area for its endpoints, functions, what they reach and that area's own actions; click a function for the code view. The code view draws how code and production connect, from what the engine already holds: repositories, files and functions from the code indexes; services, endpoints and dependencies from production, with each endpoint's link to its function (method and confidence); open findings on the functions and services they concern; and the fix pull requests opened from them. Findings from branch scans are never joined with production.

- **Free:** code and production, for up to **5 repositories** (those production runs first). Scanning, findings and linking are not limited; only this view is.
- **Paid** (Tomosu cloud, shown locked): every repository, history, infrastructure (Kubernetes, AWS, Terraform), community knowledge and learning signals (what fixes held at other organisations).
- **Also on:** each finding ("How this connects") and each service page ("Map").
- **API:** `GET /api/graph[?view=system | view=area&area=<name> | focus=<node>&depth=<1..4>][&format=json|graphml|cypher]`. Node ids look like `svc:7`, `repo:acme/shop`, `fn:acme/shop:app.py:charge`, `find:<finding-id>`.
- **Export:** GraphML opens in Gephi; Cypher loads into your own Neo4j.
- **CLI:** `tomosu graph --engine URL [--view system | --view area --area NAME] [--focus id] [--depth n] [--format json|graphml|cypher] [--out file]`, or `--index-dir D` (or index files) for the code alone without an engine.

## Model assist in the running engine

With model assist on (your own model; off by default, see [model-assist.md](model-assist.md)) and `llm.runtime` left on, the engine asks your model about the findings of every repository it has a source folder for (`--source repo=dir`). It works in the background: the findings list shows the rules' findings at once, and the model's verdicts and drafts are added when they are ready. If the model is slow or failing, nothing changes. The UI's **Agent** page (`/agent`, or `/api/agent` as JSON) shows the recent agent work and the week's digest. A finding's page shows the model's verdict and any Change drafted by Tomosu Agent, and a **Seen elsewhere** banner when the same check flags code in other repositories or services.

When the agent works is up to you (`llm.runtime_schedule`: continuously, every hour, every day, only on matching signals, or only when someone asks on a finding), and `llm.max_daily_calls` (default 200) caps the model requests it sends in a day. Both apply at once; see [model-assist.md](model-assist.md#when-the-agent-works-the-running-engine). The data the engine takes in and its runtime signals are not affected: they keep running whatever the schedule.

## Pausing what the engine takes in

`run.ingest: paused` (in the OpenTelemetry section of Settings, or `tomosu ingest pause`) makes the engine drop OpenTelemetry data as it arrives, for a maintenance window or a noisy environment. It applies within seconds, with no restart. Senders still get an immediate success, so your collector's queue never fills and nothing upstream slows down; what was dropped is counted on **Setup health** (`tomosu health`). `tomosu ingest resume` (or `run.ingest: on`) takes data in again. While paused, runtime signals see no new data, so they stop firing and later resolve.

To send the engine less data rather than none, sample or filter in your collector: that is where your telemetry pipeline is controlled.

## Collector settings

Send the engine a copy of what your collector already exports, with these **safe settings**: a small bounded queue, short retries and a short timeout. Then a stopped or overloaded engine can never back up your pipeline.

```yaml
exporters:
  otlp/engine:
    endpoint: tomosu-engine:4317
    tls: { insecure: true }
    compression: gzip
    timeout: 2s
    sending_queue: { enabled: true, num_consumers: 2, queue_size: 100 }
    retry_on_failure: { enabled: true, initial_interval: 1s, max_interval: 2s, max_elapsed_time: 5s }
service:
  pipelines:
    traces:  { receivers: [otlp], processors: [batch], exporters: [your-backend, otlp/engine] }
    metrics: { receivers: [otlp], processors: [batch], exporters: [your-backend, otlp/engine] }
    logs:    { receivers: [otlp], processors: [batch], exporters: [your-backend, otlp/engine] }
```

[`demo/collector/config.yaml`](../demo/collector/config.yaml) is a complete working example. `doctor` will check these settings once it is available.

## Options

| Flag | Default | What it does |
|---|---|---|
| `--config` | `./config.yaml` | Read settings from a config file (env `TOMOSU_CONFIG`); a flag always wins. A stale file found by default only warns. See [scan.md](scan.md#running-from-a-config-file) |
| `--data-dir` | `~/.tomosu/data` | Where the graph, installed rules and indexes live |
| `--index-dir` | `<data-dir>/indexes` | Folder of code indexes |
| `--map service=repo` | — | Assign a service to a repository (repeatable) |
| `--source repo=dir` | — | A folder with a repository's code at the indexed commit, so drop-in fixes can be written (repeatable) |
| `--listen` | `127.0.0.1` | Address the OTLP ports listen on |
| `--otlp-grpc-port`, `--otlp-http-port` | `4317`, `4318` | Ports; empty disables |
| `--ui` | `127.0.0.1:7600` | UI address; empty disables |
| `--ingest-token-file` | — | Require collectors to send `Authorization: Bearer <token>` (also `TOMOSU_INGEST_TOKEN`) |
| `--source-limit` | `0` | Max ordinary items per second per source; 0 means no limit |
| `--queue` | `2048` | Ingest queue size, in batches |
| `--sample` | `20` | Keep 1 in N ordinary traces in detail |
| `--retain-detail`, `--retain-aggregates` | `24h`, `168h` | Retention |
| `--window` | `15m` | Window the UI summarizes |
| `--rules` | installed bundle, then the embedded snapshot | Rules directory or signed bundle to evaluate |
| `--eval-interval` | `1m` | How often runtime signals are evaluated (also `run.eval_interval` in Settings, 10s to 1h; needs a restart) |
| `--eval-window`, `--eval-baseline` | `5m`, `1h` | The recent window signals judge, and the window before it used for comparison |
| `--ui-token-file` | one-time token | Fixed UI token for Accept / Reject and rule uploads |
| `--trust`, `--license-id` | — | Rule bundle management in the UI (see [air-gapped.md](air-gapped.md)) |

## Not yet

- Deploy and Kubernetes events, `doctor`, the engine's own telemetry, the Helm chart.
