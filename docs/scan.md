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

Each finding says what the code does, why it matters in production, and how to fix it. Where the check has a fix template, the fix is a ready, drop-in change to your code:

```
1. [Pre-merge review] Retry policy with backoff (01.retry-backoff)
   app.py:67  in checkout
   Risk: This loop retries a remote call immediately after a failure, with no wait between attempts.
   Fix (drop-in, unverified until your tests run):
     @@ -71,7 +72,8 @@
                  return {"status": "paid", "attempts": attempt + 1}
              except requests.RequestException:
                  log.warning("payment attempt %d failed", attempt + 1)
     +            time.sleep(min(30.0, 0.5 * 2 ** attempt) * random.random())  # tomosu: 01.retry-backoff
                  continue
   Note: Retries are spaced out, so a failing request takes longer to give up.
   id f-f69dd0cd993d · weight 0.70
```

Findings are ranked by origin label, then by the check's weight. A scan on its own labels everything **Pre-merge review**. Point it at a running engine with `--engine` and findings the engine sees in production become **Pre-merge + Runtime** and move to the top (see [runtime.md](runtime.md)).

## Drop-in fixes

Some checks carry a fix template (see [rules-format.md](rules-format.md#fix-templates)). For those, the scan writes the exact change for your code, without any AI. Before a fix is shown, it is checked automatically:

- it only adds code: nothing is removed or rewritten;
- the file still parses, with any imports the change needs;
- function names, parameters and decorators are unchanged;
- the check no longer matches the changed code.

Every fix is labeled **unverified** until your own build and tests have run with it. Every changed line carries a marker comment (`# tomosu: <check-id>`) so applied fixes can be traced later. When a template does not fit the code safely (for example the argument is already passed, or `**kwargs` might already carry it), the finding keeps its written guidance and says why there is no drop-in change. Checks whose safe fix would change logic (such as N+1 queries or cache stampedes) have guidance only.

In SARIF output, drop-in fixes are included as standard `fixes` (insertions), which editors can apply.

## Accept, reject, explain

```bash
tomosu explain f-f69dd0cd993d           # the full reasoning behind a finding
tomosu fix accept f-f69dd0cd993d        # write its drop-in fix into your checkout
tomosu fix accept f-f69dd0cd993d --dry-run   # show the change, write nothing
tomosu fix reject f-8d5091fb78a8 --reason handled-elsewhere
```

- `explain <id> [path]` prints the reasoning trail: what matched, the production evidence (if any), how code and production were linked and how confidently, why it matters, why this fix and which safety checks passed, the check's track record, and how it was ranked. `--json` prints it as JSON. `--engine <url>` asks a running engine instead of scanning.
- `fix accept <id> [path]` re-scans the checkout, writes the fix into the file (atomically) and prints the change. Review it, run your tests and commit as usual. Findings with guidance only are recorded as accepted and their guidance printed.
- `fix reject <id> [path] --reason <reason>` dismisses a finding. Reasons: `not-applicable`, `handled-elsewhere`, `fix-wrong`, `false-positive`, `other`. `--note` adds a note that stays with you. Later scans hide it until the code it points at changes (its id then changes).
- Decisions are recorded in `<data-dir>/reactions.jsonl`. With `--engine <url> --token <ui token>` they are also recorded in the running engine, so its Findings page reflects them. Nothing is applied without your explicit accept.

Finding ids depend on the repository name. To use ids from a running engine in a local checkout, `fix` takes the engine's repository name automatically; `scan` and `explain` take `--repo <name>` (for example `--repo demo/shop`).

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
| `--engine <url>` | — | A running engine (for example `http://localhost:7600`). Code findings it has seen in production are labeled **Pre-merge + Runtime**, with the evidence. |
| `--repo <name>` | git origin | Repository name to record. Use the name the engine knows the code by, so ids and links match. |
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
