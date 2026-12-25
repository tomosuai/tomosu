# Work with Claude

Claude (Claude Code in your terminal, or the Claude app with access to your machine) can set up,
run and extend Tomosu for you, through the same CLI and console API you use.

The quickest way is the MCP server: `claude mcp add tomosu -- npx -y @tomosu/mcp` (once the first
release is published), or
`tomosu mcp install claude-code` if you have the binary. Every console and CLI feature becomes a tool
Claude can call, with the engine running inside the server; changes wait for your yes
([mcp.md](mcp.md)). The prompts below work either way.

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
| "Add the Tomosu GitHub Action: scan pull requests with comments and SARIF, index main." | writes the workflow from [`action/README.md`](../action/README.md) |
| "Set up Tomosu Agent with my Anthropic key, without committing the key." | `tomosu config init --env`, edits `.env`, `tomosu config check` |
| "Prepare air-gapped rule updates with a nightly job." | `tomosu rules pull --out <outbox>` on a timer, `rules.pro.source` inbox on the engine ([`docs/air-gapped.md`](air-gapped.md)) |
| "Contribute to the engine: add a check for X and make `make ci` pass." | reads [`docs/development.md`](development.md), writes the check with positive and negative tests, `make ci` |

An MCP server, so agents can call Tomosu directly, is planned.
