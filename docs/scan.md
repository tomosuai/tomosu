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

Every fix is labeled **unverified** until your own build and tests have run with it. Every changed line carries a marker comment (`# tomosu: <check-id>` in Python, `// tomosu: <check-id>` in JavaScript, TypeScript, Go and Rust) so applied fixes can be traced later. When a template does not fit the code safely (for example the argument is already passed, or `**kwargs` might already carry it), the finding keeps its written guidance and says why there is no drop-in change. Checks whose safe fix would change logic (such as N+1 queries or cache stampedes) have guidance only; for those, your own model can draft a fix (below). Drop-in templates exist for Python, JavaScript/TypeScript, Go and Rust; see [rules-format.md](rules-format.md#fix-templates) for which actions each language supports.

In SARIF output, drop-in fixes are included as standard `fixes` (insertions), which editors can apply.

## Accept, reject, explain

```bash
tomosu explain f-f69dd0cd993d           # the full reasoning behind a finding
tomosu fix accept f-f69dd0cd993d        # write its drop-in fix into your checkout
tomosu fix accept f-f69dd0cd993d --dry-run   # show the change, write nothing
tomosu fix reject f-8d5091fb78a8 --reason handled-elsewhere
tomosu fix draft f-3c1a90be7d21 --out draft.patch   # ask your own model, where no template exists
```

- `explain <id> [path]` prints the reasoning trail: what matched, the production evidence (if any), how code and production were linked and how confidently, why it matters, why this fix and which safety checks passed, the check's track record, and how it was ranked. `--json` prints it as JSON. `--engine <url>` asks a running engine instead of scanning.
- `fix accept <id> [path]` re-scans the checkout, writes the fix into the file (atomically) and prints the change. Review it, run your tests and commit as usual. Findings with guidance only are recorded as accepted and their guidance printed.
- `fix reject <id> [path] --reason <reason>` dismisses a finding. Reasons: `not-applicable`, `handled-elsewhere`, `fix-wrong`, `false-positive`, `other`. `--note` adds a note that stays with you. Later scans hide it until the code it points at changes (its id then changes).
- Decisions are recorded in `<data-dir>/reactions.jsonl`. With `--engine <url> --token <ui token>` they are also recorded in the running engine, so its Findings page reflects them. Nothing is applied without your explicit accept.

- `fix draft <id> [path]` asks **your own** model provider for a fix to a finding that has only guidance. It is **off by default**: with no provider configured, nothing is sent anywhere. See [AI-drafted fixes](#ai-drafted-fixes-with-your-own-model).

Finding ids depend on the repository name. To use ids from a running engine in a local checkout, `fix` takes the engine's repository name automatically; `scan` and `explain` take `--repo <name>` (for example `--repo demo/shop`).

## AI-drafted fixes with your own model

For findings a template cannot fix safely, `fix draft` asks a model **you** configure. Your code goes only to that provider, straight from where the command runs; nothing passes through tomosu.

| Setting | Environment variable | Flag |
|---|---|---|
| Provider: `openai`, `anthropic`, `gemini`, or `openai-compatible` (self-hosted models and gateways in your network) | `TOMOSU_MODELS_PROVIDER` | `--provider` |
| Model name | `TOMOSU_MODELS_MODEL` | `--model` |
| Endpoint (required for `openai-compatible`; optional otherwise, e.g. a regional or private endpoint) | `TOMOSU_MODELS_BASE_URL` | `--base-url` |
| API key (or the provider's usual `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY`) | `TOMOSU_MODELS_API_KEY` | — |

```bash
export TOMOSU_MODELS_PROVIDER=openai-compatible TOMOSU_MODELS_BASE_URL=http://llm.internal:8000/v1 TOMOSU_MODELS_MODEL=qwen2.5-coder
tomosu fix draft f-3c1a90be7d21 --out draft.patch
git apply draft.patch     # only after you have reviewed it
```

What is sent: the function that contains the finding, the file's import lines, and the check's name, risk and written guidance. Literals that look like credentials (keys, tokens, passwords, connection strings with passwords) are replaced with `<redacted>` first. Never sent: other functions or files, runtime evidence, and a check's detection logic (conditions, parameters, weights); the request type has no place for them.

Every draft is verified like a template fix: the file must still parse, every function keeps its name and parameters, and the check must no longer match. A draft that fails any of these is rejected and nothing changes. A draft that rewrites existing lines (not only adds code) is shown as a **proposal** that says so. Drafts are always labeled AI-drafted and unverified, and are never applied: `fix draft` prints the change and, with `--out`, writes a patch file for you to apply. The model call is time-boxed (`--timeout`, default 60s). Scans never call a model, so a missing, slow or failing provider cannot change findings or template fixes. A finding that already has a drop-in template is pointed to `fix accept` instead (`--force` drafts anyway).

## Options

| Flag | Default | What it does |
|---|---|---|
| `--format text\|json\|sarif` | `text` | Output format. SARIF 2.1.0 is accepted by GitHub code scanning and most IDEs. |
| `--out <file>` | stdout | Write the report to a file. |
| `--diff <ref>` | off | Report only findings on lines added or changed since the merge base with `<ref>`. Includes uncommitted and untracked files. |
| `--include-tests` | off | Also scan test files: `test_*.py`, `*_test.py`, `conftest.py`, and anything under `tests/`, `test/` or `testing/`. Test files are not even parsed by default. |
| `--exclude-third-party` | off | Leave vendored and generated files out. By default they are scanned and their findings are labeled **third-party** (`vendored` or `generated`) so they can be told apart from your own code; they never get a drop-in edit (fix the generator or upstream instead). Vendored: files under `vendor/`, `third_party/`, `Godeps/` and similar. Generated: names such as `*.pb.go`, `*_pb2.py`, `zz_generated.*`, or a generator marker such as `Code generated ... DO NOT EDIT` or `@generated` near the top. |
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

**Packaged indexes** are what CI should publish:

```bash
tomosu index . --pack --out dist/indexes                          # compressed package
tomosu index . --sign-key ci-index-key.json --out dist/indexes    # also signed with your own key
```

This writes two files named after the repository and short commit, for example `acme-shop@0123456789ab.json.gz` and `acme-shop@0123456789ab.manifest.json`:

- The `.json.gz` file is the index, gzip-compressed (typically about 10× smaller). The same commit always produces the same bytes, so re-publishing a commit overwrites rather than duplicates.
- The manifest records the repository, commit, version, services, languages, file and site counts, and the size and SHA-256 of the compressed file. With `--sign-key` it also carries a detached ed25519 signature made with your own key; generate one with `tomosu keys generate`.

`scan --index` and the running engine accept a manifest, a `.json.gz` file or a plain `.json` index. Before anything is used, a package is checked against its manifest: a truncated, corrupted or swapped file is refused.

| Option (`index`) | Default | Meaning |
|---|---|---|
| `--out <path>` | `code-index.json`, or `code-index/` with `--pack` | Where to write the index. With `--pack` this is a folder. |
| `--pack` | off | Write a compressed package with a manifest. |
| `--sign-key <file>` | — | Sign the package with this private key file. Implies `--pack`. |

To publish packages from CI to your bucket and have the engine pull them, see [code-indexes.md](code-indexes.md) (`index push`, `index pull`) and the [GitHub Action](../action/README.md).

## Precision

Each check ships with examples written from scratch: code it must flag, with the exact lines marked, and similar code it must not flag. The examples run in CI.

Before release, checks are also run against large open-source Python projects (Django, FastAPI and asyncio code bases). Patterns that turn out to be noisy are tightened or moved to shadow. For example:
- Lazy Django querysets are not counted as queries.
- Data migrations are excluded from N+1 and `SELECT *`.
- aiohttp server loops are not treated as retries.
- Unbounded `@cache` decorators are shadowed, because most cache a small fixed set of inputs.

## Privacy

`scan` runs entirely locally. Reports contain file paths, line numbers, the flagged lines and each check's name, risk and fix. **They never contain a check's detection logic**, which keeps Pro rules protected (§23). A test fails if any condition or parameter text appears in text, JSON or SARIF output.
