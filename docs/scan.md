# Scanning code (pre-merge)

`tomosu scan` reads your code and reports reliability risks before they reach production.
Python, JavaScript and TypeScript are indexed (`.py`, `.js`, `.jsx`, `.mjs`, `.cjs`, `.ts`,
`.tsx`, `.mts`, `.cts`); files in other languages are skipped. Examples: an outbound call that can hang forever, a payment retried without an idempotency key, a query run once per row, an error swallowed in silence. It needs no account and no network, and source code never leaves the machine.

```bash
tomosu scan .                          # the current directory
tomosu scan services/payments          # one folder
tomosu scan . --diff origin/main       # only what this branch changes
tomosu scan . --format sarif --out tomosu.sarif   # for GitHub code scanning or an IDE
```

Each finding says what the code does, why it matters in production, and how to fix it:

```
1. [Pre-merge review] Retry repeats payments or other one-time actions (22.retry-repeats-one-time-action)
   app.py:9  in pay
   │     for attempt in range(3):
   Risk: A POST or PATCH is retried without an idempotency key, so if the first attempt succeeded but its reply was lost, the action happens twice.
   Fix:  Generate one idempotency key before the loop and send it on every attempt ...
   id f-b3101c4812bd · weight 0.90
```

Findings are ranked by origin label, then by the check's weight. Every finding from `scan` carries the **Pre-merge review** label. **Runtime** and **Pre-merge + Runtime** findings come from the running engine (`tomosu run`, milestone 3 onward), which links production signals to the same code.

## Options

| Flag | Default | What it does |
|---|---|---|
| `--format text\|json\|sarif` | `text` | Output format. SARIF 2.1.0 is accepted by GitHub code scanning and most IDEs. |
| `--out <file>` | stdout | Write the report to a file. |
| `--diff <ref>` | off | Report only findings on lines added or changed since the merge base with `<ref>`. Includes uncommitted and untracked files. |
| `--include-tests` | off | Also scan test files: `test_*.py`, `*_test.py`, `conftest.py`, and anything under `tests/`, `test/` or `testing/`. Test files are not even parsed by default. |
| `--exclude <dir>` | — | Directory names to skip. Repeatable or comma-separated. `.git`, virtualenvs, `node_modules`, `build`, `dist`, caches and hidden folders are always skipped. |
| `--exit-code` | off | Exit with `1` when there are findings, for CI gates you choose to add. |
| `--rules <dir\|bundle>` | see below | Use these rules instead of the default source. |
| `--index <file>` | — | Evaluate a prebuilt code index from `tomosu index` instead of reading source. |
| `--workers <n>` | CPU count | Parallel indexing workers. |
| `--data-dir`, `--trust`, `--license-id` | — | Where installed bundles live, which keys to trust and which license to use (see [air-gapped.md](air-gapped.md)). |

Flags may come before or after the path.

### Exit codes

| Code | Meaning |
|---|---|
| 0 | Scan completed (with `--exit-code`: no findings) |
| 1 | Findings reported and `--exit-code` given |
| 2 | The scan could not run (bad rules, unreadable path, bad flags) |

## Which rules are used

The first of these that exists wins:

1. `--rules <dir|bundle.json>`, or the `TOMOSU_RULES_DIR` environment variable. A bundle file must sit next to its `.sig` and verify against `--trust`.
2. The bundle installed in the data directory (`rules import`, `rules watch`, the UI upload). It is verified again on every use.
3. The **signed snapshot embedded in the binary**. It works offline with no setup.
4. A `rules/` folder in the current directory (development checkouts).

The report footer names the rules version, for example `rules dev/dev-a252b46`. Every finding records it too, so a CI result and a production result can be compared.

Only checks with detection logic and status `active` or `trusted` are reported. Checks in `shadow` run and are counted, but are never shown. Candidates without detection logic never run.

## Code index

```bash
tomosu index . --out code-index.json
```

This writes the facts the checks run against, tagged with the repository and commit. It is what CI publishes for the running engine to link production signals to code (§5.2). The index holds facts, such as which function calls `requests.post` and with which keyword arguments, plus short fragments like a SQL string. It does not hold source files. `scan --index code-index.json` evaluates an index without the source.

## Precision

Each check ships with examples written from scratch: code it must flag, with the exact lines marked, and similar code it must not flag. The examples run in CI.

Before release, checks are also run against large open-source Python projects (Django, FastAPI and asyncio code bases). Patterns that turn out to be noisy are tightened or moved to shadow. For example:
- Lazy Django querysets are not counted as queries.
- Data migrations are excluded from N+1 and `SELECT *`.
- aiohttp server loops are not treated as retries.
- Unbounded `@cache` decorators are shadowed, because most cache a small fixed set of inputs.

## Privacy

`scan` runs entirely locally. Reports contain file paths, line numbers, the flagged lines and each check's name, risk and fix. **They never contain a check's detection logic**, which keeps Pro rules protected (§23). A test fails if any condition or parameter text appears in text, JSON or SARIF output.
