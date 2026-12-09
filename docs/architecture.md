# Architecture and design

The long version of what the README summarises: how the engine is put together, how production
gets linked to code, what the rules matrix is, what leaves your environment, and what the free
and paid editions are meant to be. Every decision behind this, and the acceptance criteria, are
in [`CLAUDE.md`](../CLAUDE.md).

## Two principles

- **Rules detect, models explain and fix.** Detection is deterministic and auditable — YAML plus
  sandboxed CEL, or a Go analyzer for harder analyses. Generic best-practice advice is a
  commodity that models already have; continuous production context linked to your code is not.
  A model, if you configure one, only suggests: it drafts fixes and, when no rule matched, points
  out risks, always labeled AI-suggested and unverified, on top of findings that stand on their own.
- **The engine is never in your way.** It gets a copy of your telemetry and may drop some of it
  under load, but it must never slow down or break your Collector or your existing backends. The
  same applies internally: scoring (PRI) is optional and off the critical path, so findings are
  identical whether it is enabled, disabled, missing, crashing or slow.

## The rules matrix

The matrix is the product's core: evidence-backed reliability patterns and anti-patterns, each
with the production failure it prevents, a weight, positive and negative test cases, and a fix
template that must satisfy four guarantees — **only adds code** (nothing existing is removed or
rewritten; added code can still change behaviour, so templates are reviewed as code), **compilable**,
**atomic and drop-in**, **no breaking changes** to signatures or public contracts. Fixes are always
proposals: a person reviews and merges every fix pull request, and nothing is merged automatically.

`tomosu rules stats` prints the current size of `rules/v1/`. V1 covers a deliberately narrow
slice so correlation works end to end: runtime categories R02, R03, R05, R06, R08–R11, R16, R17
plus agentic basics, their matching pre-merge categories, and error families E01–E03, E05, E06,
E08, E13, E18.

Every check carries a `pairs_with` link wherever a runtime signal exists for the failure a
pre-merge check prevents. That pairing is what produces the origin label on every
recommendation:

| Label | Meaning |
|---|---|
| **Pre-merge review** | A check matched your code; no matching runtime signal was observed |
| **Runtime** | A runtime signal fired and was traced to this code; no check matched the code its investigation points at |
| **Pre-merge + Runtime** | A check matched code where its paired runtime signal fired, or code a runtime signal's investigation names as a likely cause — **seen in production**, ranked highest |

Every finding stores a deterministic reasoning trail — what matched, which runtime signal fired
and how strongly, how code and production were linked and with what confidence, why it matters,
why that fix, the check's track record, and how it was ranked. `tomosu explain <finding-id>`
prints it in full.

## How production gets linked to code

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

## The shape of it

```
your environment                                           tomosu cloud (not built yet)
┌──────────────────────────────────────────────┐           ┌───────────────────────────────┐
│ apps (OpenTelemetry SDKs)                    │           │ Rule registry                 │
│   │                                          │  signed   │  community channel (monthly)  │
│   ▼                                          │  bundles  │  pro channel (live, licensed) │
│ OTel Collector ─┬─► your existing backends   │◄──────────┤                               │
│                 └─► tomosu engine (run)      │           │ Learning signal intake        │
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
are planned. Everything on the right is the minimal proprietary part, which
distributes rule bundles and collects learning signals: usage and rule-outcome counts and, with
identity on (the default), the logins and names of people who use the engine (see
[PRIVACY.md](PRIVACY.md)).

Inside the engine:

| Component | What it does | Package |
|---|---|---|
| Ingest | OTLP gRPC/HTTP receivers, bounded queues, load modes, per-source limits | `engine/ingest` |
| Indexer | tree-sitter parsing into services, routes, functions, calls, clients, log statements, agent constructs | `engine/indexer` |
| Context graph | SQLite (WAL) store of services, instances, versions, aggregates, kept spans, logs, links | `engine/graph`, `engine/link` |
| Pre-merge evaluator | Runs applicable checks over indexed code, and over diffs in CI | `engine/premerge` |
| Runtime evaluator | Runs runtime signals over rolling windows, traced back to code | `engine/runtime` |
| Correlator | Joins both sides by shared category ID, dedupes, assigns the origin label | `engine/correlate` |
| Runtime investigation | Traces each runtime signal to its likely cause (evidence, changes, call graph) and routes it through the rules and fix logic | `engine/investigate`, `engine/graph/clues.go` |
| Rules | Check model, loader, validator, sandboxed CEL, Go analyzers, shadow mode | `engine/rules`, `engine/bundle` |
| Findings | Recommendation model: origin labels, evidence, reasoning, fix templates | `engine/finding` |
| Fixes | Verified drop-in fixes from check templates, accept/reject | `engine/fixes` |
| Rule delivery | Signed bundles, the single install path, inbox watcher, air-gap transfers, registry client | `engine/install`, `engine/transfer`, `engine/registry` |
| Reporting | Text, JSON, SARIF 2.1.0, the local UI | `engine/report`, `engine/ui` |
| Privacy | Attribute allowlists, value-free templates for text, SQL and URLs | `engine/telemetry`, `engine/redact` |

Storage is embedded SQLite plus in-memory ring buffers behind an interface — no external
database, queue or cache is required, ever. Scaling is vertical first, then sharding by service
with the Collector's load-balancing exporter.

## Your data

| | Your organization's data | Learning signals |
|---|---|---|
| Contains | Findings with file, function and service names, redacted evidence, code index, score history | Rule outcomes, scans and findings as counts, product use, runtime counts, repositories and people under look-alike keys; while `cloud.channels.identity` is on, the logins and names of people who use the engine, their organizations and public repository names |
| Never contains | Source code | Code, file paths, function or service names, private repository names, e-mail addresses, raw telemetry, payloads, secrets, setting values, free text |
| Who sees it | You only | Tomosu |
| Default | **Isolated, always** | **Shared by default**, printable in full with `tomosu signals show` or on **Shared data**, one-line opt-out |

The full list, with every setting: [`PRIVACY.md`](PRIVACY.md).

The engine runs in your environment. Evidence is redacted by default — log templates, not
raw log lines — GenAI prompt and response content is dropped or hashed, and runtime evidence is
never posted to a public repository. These are hard constraints with tests that fail if a
forbidden field ever appears in a payload.

### Where the engine keeps it

Everything the engine remembers is in its data folder (`--data-dir`), in SQLite files (no database server, nothing else to run):

| File | Holds |
|---|---|
| `state/state.db` | What the engine itself remembers: fix pull requests, branch scans, the Agent's memory, fix timelines, contributions, Accept/Reject made from the terminal, the sign-ins and credentials you gave it (GitHub app and sign-in, GitLab and Bitbucket applications, access keys as hashes, the Tomosu cloud sign-in), browser sessions, and the cached PRI scores. |
| `events/events.db` | The operations log behind the dashboard and the audit log (kept `events_days`, 365 by default). |
| `graph/graph.db` | The runtime context graph filled from your OpenTelemetry data. It can be rebuilt. |

Not in a database, on purpose: code indexes (`indexes/`, signed and moved between machines), rules, `config.yaml`, and `rules/status.json` (read by monitoring tools). The folder is private to the engine's user (`0700`; the databases `0600`).

**Back up** by copying `state/state.db` while the engine is stopped, or with `sqlite3 state.db ".backup state.bak"` while it runs.

**Upgrading from a version that kept JSON files:** on first start the engine imports each old file (`github/fix-prs.json`, `github/branch-scans.json`, `agent/memory.jsonl`, `outcomes.json`, `reactions.jsonl`, `contributions/index.jsonl`, `access-keys.json`, `forges/*.json`, `github/app.json`, `github/user.json`, `github/apps/*.json`, `github/sessions.json`, `cloud/*.json`, `agent/runtime-causes.json`) once, and renames it to `<name>.migrated`. Nothing is deleted; a file that cannot be read is left in place and the engine starts without it. The `.migrated` files hold the same credentials as before, so delete them once you are satisfied (to go back to the older engine, rename them back).

## Free and Pro

The engine is free and open source in every mode, with no limit on repositories or services, and
cross-service linking included. Pro adds more checks, immediate rule updates, historical org-wide
context and organization-calibrated scoring. Community rules are permanently open under a
permissive license and never relicensed; Pro rules ship only as encrypted, license-bound,
expiring bundles that are decrypted in memory and never appear in any output. A lapsed license
falls back to community rules without breaking. Air-gapped installs get the same updates through
a fully scriptable outbox → transfer → inbox pipeline ([`air-gapped.md`](air-gapped.md)).

## Models

**A model is optional and off by default.** Detection never uses one. If you turn on
`llm.enabled` in `config.yaml`, a model **you** choose (any provider in
[model-providers.md](model-providers.md), including one on your own machine) is asked for help in two cases only: to review some functions when the
rules found nothing, and to draft a fix when a finding has no drop-in fix. The key comes from your
environment or secret store, the call goes straight from where the command runs to your provider,
and nothing passes through us (unless you choose the Tomosu free account, which runs the model in
Tomosu cloud and keeps nothing). Many functions go in one request, packed in order up to a configured
token budget (`llm.max_batch_tokens`, estimated; no tokenizer is needed), with a new request started
when the next function would not fit. Only the function around a finding, the file's imports and the
rule's public name and text are sent, with credential-looking values replaced by placeholders that
are restored locally; a rule's detection logic is never sent (the request has no field for it).

What comes back is never trusted: replies are parsed strictly and every field is validated and
capped. A draft is verified like a template fix (it parses, signatures are unchanged, the rule no
longer matches), labeled AI-drafted and unverified, and written to your checkout only when you
confirm it with `fix accept`. A provider that is missing, slow or wrong never changes the rules'
findings or the exit code, and never makes a scan wait beyond its timeout. See
[`scan.md`](scan.md#model-fallback-llm).

Separately, prompt and response content in your own applications' telemetry (for example calls your
services make to an AI provider) is dropped or hashed before storage.
