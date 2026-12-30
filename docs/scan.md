# Scanning code (pre-merge)

`tomosu scan` reads your code and reports reliability risks before they reach production.
Python, JavaScript and TypeScript are indexed (`.py`, `.js`, `.jsx`, `.mjs`, `.cjs`, `.ts`,
`.tsx`, `.mts`, `.cts`); files in other languages are skipped. Examples: an outbound call that can hang forever, a payment retried without an idempotency key, a query run once per row, an error swallowed in silence. It needs no account and no network, and source code never leaves the machine. When it ends, it tries once, for at most two seconds, to send the learning signals: usage statistics and, with identity on (the default), the logins and names of the people involved and the names of public repositories, never code ([PRIVACY.md](PRIVACY.md) lists it all). `DO_NOT_TRACK=1` or `TOMOSU_SIGNALS_ON_EXIT=0` turns that off, and a failed send never changes the result.

```bash
tomosu scan .                          # the current directory
tomosu scan services/payments          # one folder
tomosu scan . --diff origin/main       # only what this branch changes
tomosu scan . --format sarif --out tomosu.sarif   # for GitHub code scanning or an IDE
tomosu scan . --pdf report.pdf         # also a PDF report with charts, for people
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
- `fix accept <id> [path]` re-scans the checkout, writes the fix into the file (atomically) and prints the change. Review it, run your tests and commit as usual. Findings with guidance only are recorded as accepted and their guidance printed. If you have configured your own model (see [AI-drafted fixes](#ai-drafted-fixes-with-your-own-model)), `fix accept` on a finding with no drop-in fix instead asks that model for a fix, verifies it like a template fix, shows the patch and writes it **only after you confirm** (`y` at the prompt, or `--yes` once you have reviewed it; `--dry-run` shows it without writing). It is labeled AI-drafted and unverified, and it refuses to write over a file that changed in the meantime. Use `--no-model` to skip the model for one run.
- `fix reject <id> [path] --reason <reason>` dismisses a finding. Reasons: `not-applicable`, `handled-elsewhere`, `fix-wrong`, `false-positive`, `other`. `--note` adds a note that stays with you. Later scans hide it until the code it points at changes (its id then changes).
- Decisions are recorded in the engine's state database (`<data-dir>/state/state.db`, table `cli_reactions`). With `--engine <url> --token <ui token>` they are also recorded in the running engine, so its Findings page reflects them. Nothing is applied without your explicit accept.

- `fix draft <id> [path]` asks **your own** model provider for a fix to a finding that has only guidance. It is **off by default**: with no provider configured, nothing is sent anywhere. See [AI-drafted fixes](#ai-drafted-fixes-with-your-own-model).

Finding ids depend on the repository name. To use ids from a running engine in a local checkout, `fix` takes the engine's repository name automatically; `scan` and `explain` take `--repo <name>` (for example `--repo demo/shop`).

## AI-drafted fixes with your own model

For findings a template cannot fix safely, `fix draft` asks a model **you** configure. Your code goes only to that provider, straight from where the command runs; nothing passes through tomosu.

| Setting | Environment variable | Flag |
|---|---|---|
| Provider: `openai`, `anthropic`, `gemini`, `deepseek`, `ollama`, `openai-compatible` and the others in [model-providers.md](model-providers.md) | `TOMOSU_MODELS_PROVIDER` | `--provider` |
| Model name | `TOMOSU_MODELS_MODEL` | `--model` |
| Endpoint (required for `openai-compatible`, `anthropic-compatible` and `azure-openai`; optional otherwise, e.g. a regional or private endpoint) | `TOMOSU_MODELS_BASE_URL` | `--base-url` |
| API key (or the provider's usual `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY`) | `TOMOSU_MODELS_API_KEY` | — |

```bash
export TOMOSU_MODELS_PROVIDER=openai-compatible TOMOSU_MODELS_BASE_URL=http://llm.internal:8000/v1 TOMOSU_MODELS_MODEL=qwen2.5-coder
tomosu fix draft f-3c1a90be7d21 --out draft.patch
git apply draft.patch     # only after you have reviewed it
```

What is sent: the function that contains the finding, the file's import lines, and the check's name, risk and written guidance. Literals that look like credentials (keys, tokens, passwords, connection strings with passwords) are replaced with numbered placeholders (`<redacted:1>`) first, and the real values are put back into the model's answer before anything is shown or written; an answer that still contains a placeholder is discarded, so a hidden value can never end up replaced in your file. Never sent: other functions or files, runtime evidence, and a check's detection logic (conditions, parameters, weights); the request type has no place for them.

Every draft is verified like a template fix: the file must still parse, every function keeps its name and parameters, and the check must no longer match. A draft that fails any of these is rejected and nothing changes. A draft that rewrites existing lines (not only adds code) is shown as a **proposal** that says so. Drafts are always labeled AI-drafted and unverified, and are never applied: `fix draft` prints the change and, with `--out`, writes a patch file for you to apply. The model call is time-boxed (`--timeout`, default 60s). Scans never call a model, so a missing, slow or failing provider cannot change findings or template fixes. A finding that already has a drop-in template is pointed to `fix accept` instead (`--force` drafts anyway).

## Running from a config file

Instead of passing flags every time, put the settings in a `config.yaml` and run `tomosu scan` with no path:

```bash
tomosu config init          # writes an example config.yaml (readable by you only) in the current folder
# edit it: set `path:` to the folder to scan
tomosu config check         # confirms the file is usable
tomosu scan                 # scans the configured path
```

`scan`, `index`, `run`, `explain` and `fix` read `./config.yaml`, or the file named by `--config` or `TOMOSU_CONFIG`. `explain` and `fix` take the repository name, rules and data folder from it so that the finding ids `scan` printed are found again, and `fix draft` uses its `llm:` settings. A flag or a path given on the command line always wins over the file. The example the command writes is in [`engine/config/config.example.yaml`](../engine/config/config.example.yaml): `version`, `path` and the `llm:` block. Everything else is optional and takes its default when left out. Add one of these keys only when you need it:

| Key | Used by | Default |
|---|---|---|
| `repo` | scan, index, explain, fix | the git remote's name |
| `exclude` (list of folder names) | scan, index | none beyond the always-skipped ones |
| `include_tests` | scan | `false` |
| `format` (`text`, `json`, `sarif`) | scan | `text` |
| `rules` | scan, run, explain, fix | the installed bundle, then the embedded rules |
| `data_dir` | scan, run, explain, fix | `~/.tomosu/data` |
| `index.out`, `index.services` | index | `code-index.json`, none |
| `run.listen`, `run.ui`, `run.otlp_grpc_port`, `run.otlp_http_port`, `run.index_dir`, `run.sources` | run | the flag defaults in [runtime.md](runtime.md#options) |
| `run.otlp_address`, `run.docker_network` | run | empty; only shown in the console's *How to receive your data* (the address and Docker network apps and collectors use to reach the engine) |

### Environment variables and `.env`

Every key can also be set as an environment variable, named after its path in upper case with `TOMOSU_` in front: `path` is `TOMOSU_PATH`, `llm.max_calls` is `TOMOSU_LLM_MAX_CALLS`, `run.listen` is `TOMOSU_RUN_LISTEN`. Every command flag can be set the same way as `TOMOSU_<COMMAND>_<FLAG>` (`TOMOSU_SCAN_FORMAT`, `TOMOSU_INDEX_PUSH_STORE`); `repo`, `rules`, `data-dir`, `exclude`, `include-tests` and `workers` also accept the short form without the command (`TOMOSU_DATA_DIR`). The engine also reads a `.env` file in the current folder (or the file named by `TOMOSU_ENV_FILE`) for any variable not already set, so you can keep everything, including the model key, in one file that git ignores. With no `config.yaml` at all, the variables alone are enough.

Which value wins, highest first: a command-line flag, a variable set in the shell, CI or Kubernetes, the same variable in `.env`, `config.yaml`, the built-in default. A `.env` file never replaces a variable that is already set.

```bash
tomosu config init --env    # writes .env.example listing every variable, all commented out
cp .env.example .env        # uncomment what you need
tomosu config check         # shows each setting, its value and where it came from (keys masked)
tomosu config check --all   # also lists the settings left at their default
```

The earlier names `TOMOSU_MODELS_PROVIDER`, `TOMOSU_MODELS_MODEL`, `TOMOSU_MODELS_BASE_URL` and `TOMOSU_MODELS_API_KEY` still work; `TOMOSU_LLM_*` wins when both are set. `config check` warns if your `.env` is tracked by git.

If there is no path and no config, `scan` stops with a message saying how to create one. A config the engine cannot use (unknown key, missing or old `version`, a `path` that is not a folder, `llm.enabled` without a model or key) is reported with the file and the field, and exits with code 2. A config you did not name that is stale only produces a warning when you gave a path anyway, and never stops `index` or `run`.

### Model fallback (`llm:`)

The full description of model assist (the three cases, budget, memory, digest, `rules propose` and every setting) is in [model-assist.md](model-assist.md). In short:

Off by default. With `llm.enabled: false`, no model is ever called and nothing is sent anywhere, whatever else the file says. With `llm.enabled: true`, a model **you** configure (any provider in [model-providers.md](model-providers.md)) helps in two cases only:

| The rules found | What the model is asked |
|---|---|
| nothing at all | To review up to `llm.max_functions` of your functions (the longest first) and report reliability risks. Each risk must be filed under one of the categories of the rules you are running (the same ones your findings use), but it does not have to match any existing check. |
| a finding with no drop-in fix | To draft a fix for the function around it, like `fix draft`. Findings in the same function are sent together, once, with all their problems listed, and the model returns one corrected function. Each finding is then verified on its own. |

Findings that already have a drop-in fix are sent only to be checked (`llm.validate`): the model's verdict is a note and a ranking change, and the drop-in fix never changes. Next to rule findings, the model also reviews the riskiest functions no rule matched; what it finds there is shown as AI-suggested, ranked below the rule findings (`llm.show_suggested: false` keeps it in shadow).

**Many functions go in one request.** Functions are packed, in order, into requests of at most `llm.max_batch_tokens` estimated tokens (default 6000; the engine estimates about one token per three characters of code, and counts a function twice when a fix is asked for, because the reply repeats it). When the next function would not fit, a new request is started, and so on until every selected function has been sent. The fixed instructions every request carries count against the budget too (about 2,000 tokens for a review with the full rule set, because they list the categories), so keep it well above that. A function too large to fit even alone is skipped, and the scan says so. `llm.max_calls` is the most requests made per scan, each with `llm.timeout`; if it is reached, the functions not yet sent are reported. Raise `llm.max_batch_tokens` for a model with a large context window; lower it for a small one. A line printed before the first request gives the number of requests and functions.

If the model leaves out a function in its answer, or its answer for one function is unusable, only that function keeps its written guidance; the other functions in the request are unaffected.

What you see: risks the model suggests have the id `ai.<category>` (for example `ai.13`), a short title, and the label *AI-suggested, unverified*. A drafted fix is shown as a patch labeled *AI-drafted*. Nothing a model returns is ever written to your files; apply a patch yourself, after review, with `git apply`.

What is sent: for each function, its text (every line numbered, likely secrets replaced by `<redacted:N>` placeholders), the file's import lines, the file name, and the names and descriptions of the categories. Never other files, and never any check's detection logic. The functions of one request are sent together, each in its own numbered block. The key is read from `llm.api_key` (write `${OPENAI_API_KEY}` to use an environment variable) and is never printed or written to a report.

If the provider fails, times out or answers badly, the scan warns once, stops asking, and prints the rules' findings exactly as if the model were off. The exit code depends only on the findings. Scanning an index file (`--index`) has no source to send, so the fallback is skipped.

## Options

| Flag | Default | What it does |
|---|---|---|
| `--config <file>` | `./config.yaml` | Read settings from this file (env `TOMOSU_CONFIG`). See [Running from a config file](#running-from-a-config-file). |
| `--format text\|json\|sarif` | `text` | Output format. SARIF 2.1.0 is accepted by GitHub code scanning and most IDEs. |
| `--out <file>` | stdout | Write the report to a file. |
| `--pdf <file>` | off | Also write a PDF report for people: a summary with charts (severity, how findings were found and fixed, problem categories), what the findings mean for your architecture (their effect on scalability and reliability, with a diagram of the scanned code today and one with the fixes), the problem categories and the files with most findings, each pattern detector that fired (what it looks for, what kind of detector it is, what it prevents, an example match, its fix), the findings, most urgent first (the first 80; the rest are counted), the recommended fixes grouped as rule fix, fix drafted by Tomosu Agent, guidance only and found by Tomosu Agent (each detector once, with one example change and where else it applies), and an appendix on how the rules decide. Pro detectors are named with their risk and fix; how they decide is never included. Works with `--github` too; the console's Pre-Merge page offers the same report per scanned branch. |
| `--diff <ref>` | off | Report only findings on lines added or changed since the merge base with `<ref>`. Includes uncommitted and untracked files. |
| `--include-tests` | off | Also scan test files: `test_*.py`, `*_test.py`, `conftest.py`, and anything under `tests/`, `test/` or `testing/`. Test files are not even parsed by default. |
| `--exclude-third-party` | off | Leave vendored and generated files out. By default they are scanned and their findings are labeled **third-party** (`vendored` or `generated`) so they can be told apart from your own code; they never get a drop-in edit (fix the generator or upstream instead). Vendored: files under `vendor/`, `third_party/`, `Godeps/` and similar. Generated: names such as `*.pb.go`, `*_pb2.py`, `zz_generated.*`, or a generator marker such as `Code generated ... DO NOT EDIT` or `@generated` near the top. |
| `--exclude <dir>` | — | Directory names to skip. Repeatable or comma-separated. `.git`, virtualenvs, `node_modules`, `build`, `dist`, caches and hidden folders are always skipped. |
| `--exit-code` | off | Exit with `1` when there are findings, for CI gates you choose to add. |
| `--report-shadow` | off | Also report rules in `shadow` for this run (`rules try` uses it, so a new rule shows what it finds before you make it active). |
| `--rules <dir\|bundle>` | see below | Use these rules instead of the default source. |
| `--index <file>` | — | Evaluate a prebuilt code index from `tomosu index` instead of reading source. |
| `--workers <n>` | CPU count | Parallel indexing workers. |
| `--engine <url>` | — | A running engine (for example `http://localhost:7600`). Code findings it has seen in production are labeled **Pre-merge + Runtime**, with the evidence. |
| `--publish-badge` | off | After the scan, publish the repository's PRI as a public README badge (a GitHub sign-in checks you maintain it), or in GitHub Actions refresh one already published. Needs a full scan of a clean checkout of a public GitHub repository's default branch, with the signed rules (no `--rules`, `--exclude`, `--exclude-third-party`, `--diff` or `--index`). See [badge.md](badge.md). |
| `--badge-yes` | off | With `--publish-badge`: publish without asking first (you have read what is sent, [badge.md](badge.md)). |
| `--repo <name>` | git origin | Repository name to record. Use the name the engine knows the code by, so ids and links match. |
| `--data-dir`, `--trust`, `--license-id` | — | Where installed bundles live, which keys to trust and which license to use (see [air-gapped.md](air-gapped.md)). |

Flags may come before or after the path.

### Exit codes

| Code | Meaning |
|---|---|
| 0 | Scan completed (with `--exit-code`: no findings) |
| 1 | Findings reported and `--exit-code` given |
| 2 | The scan could not run (bad rules, unreadable path, bad flags, a missing or unusable config) |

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

This writes the facts the checks run against, tagged with the repository and commit. It is what CI publishes for the running engine to link production signals to code. The index holds facts, such as which function calls `requests.post` and with which keyword arguments, plus short fragments like a SQL string. It does not hold source files. `scan --index code-index.json` evaluates an index without the source.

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

`scan` runs entirely locally. Reports contain file paths, line numbers, the flagged lines and each check's name, risk and fix. **They never contain a check's detection logic**, which keeps Pro rules protected. A test fails if any condition or parameter text appears in text, JSON or SARIF output.
