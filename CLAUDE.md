# Working on Tomosu with Claude Code

Instructions for coding agents, and a quick start for contributors, working in this repository.

## What this is

Tomosu is an OpenTelemetry-native reliability engine written in Go. It scans code before merge,
watches production signals at runtime, links the two, and recommends drop-in fixes from a
deterministic rules matrix. See [README.md](README.md) and [docs/architecture.md](docs/architecture.md).

## Repository layout

| Path | What it holds |
|---|---|
| `engine/` | The Go engine: CLI (`engine/cmd`), indexers, rules evaluator, runtime, context graph, console (`engine/ui`) |
| `rules/v1/` | The rules matrix: `pre-merge/<language>/<id>/` and `runtime/<id>/`, each with `check.yaml` and tests |
| `bench/` | Evals: the pinned open-source corpus, incident replays and the model-assist benchmark |
| `demo/` | The demo stack: an instrumented shop, partner services, a load generator and a Collector |
| `action/` | The GitHub Action |
| `packaging/mcp/` | Install packages for the MCP server (npm launcher, Homebrew formula, Claude Desktop extension, MCP Registry entry), filled from `branding.yaml` by `scripts/mcp-packages.sh` |
| `scripts/` | Demo check and the one-step rename |
| `docs/` | User and contributor documentation, policies (`PRIVACY.md`, `SECURITY.md`, `GOVERNANCE.md`, `CODE_OF_CONDUCT.md`), try-it guides and end-to-end scenarios |

## Ground rules

- **Rules detect, models explain and fix.** Every check is deterministic (YAML + CEL, or a Go
  analyzer). A rule finding must never depend on a model. Model assist is optional, off by default,
  and uses only the provider the user chooses (see [docs/model-providers.md](docs/model-providers.md)).
- **Privacy is a hard constraint, enforced by tests.** Source code never leaves the user's
  environment. A change that adds a field to anything sent to Tomosu cloud must update
  [docs/PRIVACY.md](docs/PRIVACY.md) and the payload tests in `engine/signals`.
- **The engine must never slow down or break the user's telemetry pipeline.** Bounded buffers,
  drop when full, asynchronous evaluation.
- **No breaking changes.** Config keys, CLI flags, file formats and API answers stay compatible;
  add, don't rename.
- **No required external infrastructure.** The engine runs with no external database, queue or cache.
- **Fixes are proposals.** Nothing is applied to a user's code without an explicit Accept.
- **Names come from `branding.yaml`.** Do not hard-code the product name, hostnames or registries.

## Build and test

Needs Go 1.26+, a C compiler (tree-sitter) and GNU Make 3.81+ (the `make` that ships with macOS works).

```bash
make deps snapshot   # first time: modules, a dev signing key and the embedded rules
make build           # bin/tomosu
make test            # Go tests
make rules-test      # every rule against its examples, plus the facts contract
make rules-eval      # cross-rule precision, drop-in fixes, runtime examples (part of make ci)
make evals           # rules-eval plus every rule on pinned open-source repositories (bench/evals)
make ci              # everything CI runs
```

## Rules

Rules live in `rules/v1/pre-merge/<language>/<id>/` and `rules/v1/runtime/<id>/`, each with
`check.yaml` and examples in `tests/positive` and `tests/negative`. Format:
[docs/rules-format.md](docs/rules-format.md).

When you add or change a rule:

- **Read only facts that exist.** `tomosu rules facts --lang <language> --target <kind>` lists
  them. `rules test` fails if any branch of a condition reads a fact the rule's languages never
  give (the facts contract). If a rule needs a new fact, add it to that language's indexer with a
  test in the same change; never work around a missing fact in the rule.
- **Write it for every language it applies to**, each with its own examples, and set
  `pairs_with` to the runtime signal that confirms it in production (adding the runtime signal,
  with JSON examples, when there is none).
- **Pass the evals.** `make rules-eval` (no rule fires on another rule's clean examples; every
  drop-in fix applies, compiles and removes its finding) and `make evals` (every rule that fires
  on the corpus has labelled verdicts in `bench/evals/labels.yaml`, at least 80% real).
- **Fix false positives at their cause** (the rule or the indexer fact), and add the case to the
  rule's negative examples so it stays fixed.

## Contributing

- Small, tested changes; tests go alongside the code.
- Document every new CLI command and config option in `docs/` as it is added.
- Examples in rules and tests are written from scratch or copied only from MIT, BSD or Apache-2.0
  code, with the source named in the pull request.
- Every commit is signed off under the DCO (`git commit -s`); see [CONTRIBUTING.md](CONTRIBUTING.md).
