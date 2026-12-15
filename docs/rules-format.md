# Rules format

The rules matrix lives in `rules/`. Two YAML layouts are accepted, and both load into the same check model.

## Catalogue files (`rules/v1/*.yaml`)

These are compact descriptions drafted from the patterns and anti-patterns catalogue. Each file sets a top-level `kind` and `defaults` and lists its entries:

| File | Entries | Becomes |
|---|---|---|
| `runtime-signals.yaml` | `signals:` | runtime checks |
| `premerge-checks.yaml` | `checks:` | pre-merge checks (Python) |
| `error-codes.yaml` | `codes:` | two checks per row: `<id>.pre-merge` and `<id>.runtime`, with the pre-merge half paired to the runtime half and to any `related` signals |

Catalogue entries have no detection logic yet, so they load as `status: candidate` and are never scored.
An error-code row may set its own `status` (`deferred` for families outside v1); otherwise it takes the file's default.

**Entries that are not rules of their own** are recorded in `rules/v1/retired/*.yaml`, which overlay catalogue
entries by id with a `notes` line saying why, shown on the entry's page in the console:

- `status: retired` when the idea is covered by another rule (named in the note), would duplicate a Pro rule, is
  about a change (needs the diff), is a style check, or needs judgement left to Tomosu Agent. Retired entries are
  never shipped in rule bundles.
- No status (it stays a candidate) when the idea waits for an engine capability the note names, or is implemented
  under a language variant's id (`<id>.js`, `<id>.go`, `<id>.rs`).

These files are data: change a note or a status without touching code.

## Full check format

Implementation files add detection logic. A full-format entry whose `id` matches a catalogue entry is merged over it, so the catalogue never needs editing.

```yaml
checks:
  - id: 01.external-call-timeouts
    category: "01"
    kind: pre-merge            # pre-merge | runtime
    name: External call timeouts
    version: 1
    tier: community            # community | pro | unassigned (new contributions start unassigned; maintainers set it)
    pro_only: false            # true = never graduates to community
    status: active             # candidate | shadow | active | trusted | retired | deferred (new rules start in shadow; every implemented rule in rules/v1 is active)
    fallback: true             # runtime only, optional: a broad signal (any database error) that steps aside when a specific signal fires on the same subject
    pairs_with: [R11.calls-timing-out]
    scope: { languages: [python], frameworks: [requests, httpx] }
    detect:
      analyzer: cel            # cel | go:<analyzer-name>
      target: call             # pre-merge: call | except | loop | function | if_none | log | sql | regex | shared_write | spawn | model_call | tool_def; runtime: endpoint | call | log | service | metric
      condition: >-
        site.kind == "http_call" && site.client in params.clients && !("timeout" in site.kwargs)
      params: { clients: [requests, httpx] }
    risk: Outbound call without an explicit timeout can hang until worker capacity is exhausted.
    prevents: A slow dependency cascading into a full outage.
    remediation:
      summary: Pass an explicit timeout suited to the dependency's SLO.
      behavior_note: Calls slower than the timeout now fail with a timeout error.
      fix:                     # optional drop-in fix template (see below)
        steps:
          - action: add-kwarg
            kwarg: timeout
            values: [{when: '^requests\.', value: '(3.05, 10)'}]
    weight: 0.8
```

### Conditions

Conditions are [CEL](https://cel.dev) expressions that return a boolean. They see four read-only variables:

| Variable | Contents |
|---|---|
| `site` | the unit being checked (pre-merge: one call, function, loop and so on; runtime: the subject's identity, such as `service`, `caller`, `callee`) |
| `code` | surrounding code context (file or module facts) |
| `runtime` | the subject's numbers for the recent window, with `base_` versions for the window before (runtime signals) |
| `params` | the check's `detect.params` |

Evaluation is sandboxed: only CEL's standard library, no I/O, a cost limit and a time budget. A condition that refers to a fact that isn't present simply doesn't match. `params` are compiled in as constants, so regular expressions in params are compiled once. Keep patterns in `params` rather than inline in the condition.

### Saying what a rule is about: `detect.applies`

A score counts a rule only when the code has something the rule checks. Without that, a rule with no finding would count as passed even in a repository that never touches what it is about (a database rule in a project with no database).

`detect.applies` is an optional CEL expression: the half of the rule that recognises the thing, without the half that says it is done wrongly. It sees the same `site`, `code` and `params` as `condition`.

```yaml
detect:
  target: call
  applies: site.callee.matches(params.no_default_timeout)          # an outbound call that can take a timeout
  condition: site.callee.matches(params.no_default_timeout) && !("timeout" in site.kwargs)   # ...that has none
```

A rule applies to a repository when at least one site, in a file the rule's `scope` covers, makes `applies` true, whether that site is written correctly or not. Rules that apply but have no finding count as passed; rules that do not apply are left out of the totals and the score says how many apply ("27 of 54 rules").

**A rule without `applies` is not covered by the PRI.** Nothing says what the code would have to contain for the rule to be in play, so the score leaves the rule out altogether, its findings included (they are still reported everywhere else), and says how many rules are not covered. Add `applies` when a rule is ready to count.

Rule of thumb: if the rule fires on a site, `applies` must be true for that site. `tomosu rules test` checks this on every positive example.

`detect.target` picks the kind of site the condition runs against. The indexers produce the sites below. Names are resolved through imports and simple assignments: after `import requests as rq` and `s = rq.Session()`, the call `s.post(...)` has callee `requests.Session.post`. Python is dynamic, so resolution is best effort, and `resolved` says whether the base name was found. Relative imports resolve from the importing file's package (`from .http import fetch` in `shop/api/views.py` calls `shop.api.http.fetch`, which links to that function), and in JavaScript `require("pg").Pool` binds `pg.Pool` (`.default` binds the module). A third-party package imported through one of the repository's own modules resolves to the package: when `compat.py` does `import httpx` (or `try: import httpx2 as httpx` / `except ImportError: import httpx`) and another file does `from .compat import httpx`, its `httpx.Client().get(...)` has callee `httpx.Client.get`, the same as a direct import, and `httpx` is added to that file's `code.imports`. This is done when the repository is scanned as a whole (it needs both files); names that lead to another of the repository's own modules are left as written.

**`code` (every site):** `path`, `language`, `imports` (modules imported, top-level and dotted), `is_test`, `has_main`, `parse_errors`, `third_party` (`vendored` or `generated`; absent for the repository's own code).

**Project facts** (in `code` when the file belongs to a project with a dependency manifest: the nearest `requirements*.txt`, `pyproject.toml`, `package.json`, `go.mod` or `Cargo.toml` at or above it, for the file's language):

| Fact | Contents |
|---|---|
| `project` | The project's directory (`.` for the repository root). |
| `deps` | Library name → version. A locked version (`poetry.lock`, `package-lock.json`, `Cargo.lock`) when there is one, else the requirement as declared (`>=2,<3`, `^1.6.0`, `v0.7.0`). Python names are normalized (`Django` → `django`). Libraries only pulled in by others are not listed. |
| `runtime` | The declared runtime requirement as written: `requires-python`, Poetry's `python`, `.python-version`, `engines.node`, `.nvmrc`, go.mod's `go`, `rust-version` or `rust-toolchain.toml`. |
| `runtime_major`, `runtime_minor` | The lowest version `runtime` allows, as numbers: `>=3.10,<4` gives 3 and 10, go.mod's `go 1.22.1` gives 1 and 22. |

Project facts are absent for a file with no manifest, so guard with `has()`: `has(code.runtime_major) && code.runtime_major == 1 && code.runtime_minor >= 23`. Manifests under vendored folders are ignored. The index records each project once (`projects`), not per file.

| Target | Facts |
|---|---|
| `call` | `callee`, `resolved`, `name`, `receiver` (expression text), `receiver_type`, `kwargs` (names), `kwarg` (name → value text), `nargs`, `args` (argument texts), `arg_values` (position `"0"`, `"1"`… → value, literal arguments only), `kwarg_values` (name → value, literal arguments only), `arg_vars` and `kwarg_vars` (the variable a literal value came from), `has_kwargs_splat`, `has_args_splat`, `first_string`, `sql_verb`, `chain` (methods called on the result), `awaited`, `discarded`, `is_decorator`, `context_manager`, `in_async`, `loop_depth` (loop bodies only, not the iterable), `in_comprehension`, `in_try`, `in_except`, `in_function`, `in_route`, `function`, `receiver_kwargs` and `receiver_kwarg_values` (keyword arguments of the call that built the receiver: `c = OpenAI(timeout=30)` then `c.chat...`, or `self.llm = ChatOpenAI(...)` in any method of the class), `receiver_ctor_known` (that construction was seen; a client passed in as a parameter is not), `receiver_scope` (where the receiver was built: `module` for a name bound once at the top of the file, one object shared by every request the process serves; `function` for one built in an enclosing function; `instance` for an attribute on `self` in Python; `""` when unknown, such as a parameter or a name assigned more than once; Python, JavaScript, TypeScript), `loop_infinite` (inside a loop that is `while True`), `loop_retry` (inside the guarded block of a retry loop, `for attempt in range(3): try: ...; return`, where the call runs once per success rather than once per item; Python) |
| `except` | `types`, `bare`, `broad` (bare, `Exception` or `BaseException`), `alias`, `uses_alias`, `only_pass` (only `pass`/`...`/`continue`), `statements`, `raises`, `returns`, `return_kinds` (`none`, `empty_list`, `number`, `string`, `other`, ...), `continues`, `breaks`, `calls`, `comments` (lowercased), `names`, `try_calls` (calls in the guarded block), `try_effects` (what the guarded block does, directly or through local functions it calls: `http`, `db`, `cache`, `queue`, `model`, `file`, `subprocess`, ...), `try_line` and `try_end_line`, `loop_depth`, `in_async`, `in_function`, `in_route`, `function` |
| `loop` | `kind` (`for`/`while`), `async`, `infinite` (`while True`), `iter_call`, `calls`, `try_calls`, `handlers` (each with the `except` facts above), `try_exits` (a guarded block breaks or returns), `breaks`, `returns`, `strings` (lowercased literals), `names`, `fn_strings` and `fn_names` (the same for the enclosing function), `in_async`, `loop_depth`, `function` |
| `function` | `name`, `qualname`, `async`, `is_method`, `decorators` (each `name`, `kwargs`, `kwarg`, `nargs`), `params`, `calls`, `call_args` (each `callee` and `kwarg_values`, for calls in the function that pass literal keyword values; in JavaScript and TypeScript, literal option values; e.g. `site.call_args.exists(a, a.callee.matches('basic_consume$') && 'auto_ack' in a.kwarg_values && a.kwarg_values['auto_ack'] == true)`), `route` (`method`, `path` for web framework handlers) |
| `if_none` | `var`, `source` (facts of the call that produced it: `callee`, `name`, `receiver`, `receiver_type`, `awaited`), `body_calls`, `function_calls`, `in_async`, `loop_depth` |
| `sql` | `text` (whitespace collapsed, up to 300 chars), `verb`, `loop_depth`, `in_call`; Python adds `in_collection` (the string is an element of a list, set or dict literal, such as a table of examples, not a query); JavaScript and TypeScript add `interpolated` (a template string with `${…}`) and `select_star` |
| `regex` | `pattern` (up to 300 chars), `engine` (`backtracking`: Python `re`, JavaScript, `fancy_regex`; `linear`: Go `regexp`, Rust `regex`), `via` (the call, or `literal`), `star_height` (how deeply unbounded quantifiers nest: 2 or more means `(a+)+`-style catastrophic backtracking is possible), `ambiguous_repeat` (a repeated group whose parts can split the same text several ways, as in `(a+)+` or `(\w+\s?)*`; groups that must match a fixed character each time, like `(?:-[a-z0-9]+)*`, are safe), `length`, `flags` (JavaScript), `function`, `in_function`, `in_async`, `loop_depth` |

**More facts by language.**

| Language | Where | Facts |
|---|---|---|
| Python | `call` | `in_format`: the value goes into text (an f-string, `.format`, `%`, `print` or a logging call), so it is shown rather than stored or compared |
| Python | `function` | `mutable_defaults` (parameters whose default is a list, dict or set, shared by every call), `nested` (defined inside another function), `names` and `strings` (names and lowercased literals in the body) |
| Python | `tool_def` | `fn_calls`: the calls the tool's function makes |
| Go | `call` | `value_blank` (`_, err := f()` or `_ = f()`: the call's value is thrown away), `returned` (`return f(x)` or `return f(x), nil`), `assigned_methods` (methods later called on the variable the result is stored in), `scope_loop_depth` (loops between the call and its own function or func literal), `fn_defers` (what is deferred around the call, by its function and any enclosing func literal) |
| Go | `function` | `param_types`, `defers` (the callees deferred in the body) |
| Rust | `call` | `is_macro` (`println!(…)`), `propagates` (the call or its builder chain ends in `?`), `fn_defers` |
| JavaScript, TypeScript | file `code` | `directive` (`use client` / `use server`), `is_client`, `route_kind` (`app_route`, `pages_api`, `page`, `component`, `server_action`, `middleware`), `route_path`, `http_methods` (exported handlers), `edge_runtime`, `max_duration` (the route's `maxDuration`), `env_reads` and `public_env` (environment variables read, and those exposed to the browser: `NEXT_PUBLIC_`, `VITE_`, `REACT_APP_`…) |
| JavaScript, TypeScript | `call` | `arg_calls` (calls inside the arguments: `Promise.all(ids.map(id => axios.get(id)))` gives `ids.map` and `axios.get`), `client_kwargs` (options the receiver was created with: `axios.create({timeout})`), `in_catch` |
| JavaScript, TypeScript | `function` | `qualified`, `is_async`, `is_route`, `in_class` |
| JavaScript, TypeScript | `loop` | `depth`, `awaits`, `try_returns` |
| JavaScript, TypeScript | `except` | `has_finally` |
| SQL files | file `code` | `dialect`: the database the file is written for, from its path (`migrations/mysql/…`) or syntax only one database uses; `""` when unknown |

**Regions inside a function** (every language that has them). Every site except functions gets three booleans, and function sites get one:

| Fact | True when the site is |
|---|---|
| `in_span` | inside a trace span the code opens itself: `with tracer.start_as_current_span(...)`, a function decorated to be traced (`@tracer.start_as_current_span`, `@observe`, `@traceable`, `#[instrument]`), a callback given to `startActiveSpan`, or the rest of a Go function after `tracer.Start` |
| `in_lock` | inside `with lock:` (a thread lock, not `async with`) in Python, or between `mu.Lock()` and `mu.Unlock()` (or after a deferred unlock) in Go |
| `in_transaction` | inside `with transaction.atomic():`, `with conn.transaction():`, `with session.begin():` and the like (Python) |
| `traced` (`function`) | the whole function runs in a span it opens or is decorated with |

**Literal values.** `arg_values` and `kwarg_values` hold only arguments written as literals — numbers (`1_000`, `30u64`, `0x10`, `-2`), strings without interpolation, and booleans — as numbers, strings or booleans, so a check can compare them: `site.kwarg_values.timeout > 60`. An argument computed at run time is absent, so test with `has()` or `in` first. A variable counts as a literal when it holds one for certain: a name assigned once, to a literal, in the innermost scope that binds it. Examples are `TIMEOUT = 30` in Python, `const` in JavaScript, Go and Rust, `let n = 7` in Rust and `n := 7` in Go. Parameters, names assigned more than once, `let`/`var` in JavaScript, `mut` in Rust and package variables in Go stay unknown. `arg_vars` and `kwarg_vars` name the variable a value came from: `requests.get(u, timeout=TIMEOUT)` has `kwarg_values.timeout == 30` and `kwarg_vars.timeout == "TIMEOUT"`.

The indexer describes code neutrally. Deciding what is risky belongs in the check, not the indexer.

### Languages

Python, JavaScript, TypeScript, Go and Rust are indexed (plus SQL files, below), and every indexer emits the same field names, so
most conditions need no change to cover a new language: list it in `scope.languages`.

The JavaScript indexer (`.js`, `.jsx`, `.mjs`, `.cjs`, `.ts`, `.tsx`, `.mts`, `.cts`) maps the
language's own shapes onto those fields:

| Field | In JavaScript and TypeScript |
|---|---|
| `kwargs`, `kwarg` | The keys of the **options object** — the last object literal argument — because that is how JavaScript APIs take named settings. `fetch(url, { signal })` has `kwargs: ["signal"]`. A spread in that object sets `has_kwargs_splat`. |
| `callee` | Resolved through `import`, `require` and simple assignments: `ax.get(...)` after `import ax from "axios"` is `axios.get`; a method on `new Client()` is `pg.Client.query`. Names destructured from an imported binding resolve too: `import pg from "pg"; const { Client } = pg;` (or `const { Client } = require("pg")`) makes `new Client()` `pg.Client`. `resolved` says whether the base name was found. |
| `broad` (`except`) | Always true: a `catch` cannot select by type. `bare` means it does not bind the error (`catch { }`), and `empty` that its body is empty. |
| `only_pass` (`except`) | An empty body, or only `continue`/`break` — the equivalent of Python's `pass`. |
| `return_kinds` | The same vocabulary as Python: `null` and `undefined` are `none`, `[]` is `empty_list`, `{}` is `empty_dictionary`. |
| `infinite`, `counted`, `iterates` (`loop`) | `while (true)` and `for (;;)` are `infinite`; `for (let i = 0; i < n; i++)` is `counted`, an attempt counter; `for...of` and `for...in` are `iterates`, one pass per item. A retry check wants `infinite \|\| counted` — a pass over a collection retries nothing. |
| `is_new` (`call`) | True for `new Client(...)`. |
| `handled` (`call`) | True when a rejection is handled: the call is awaited inside `try`, or the chain includes `.catch(...)`. |
| `is_decorator`, `context_manager`, `in_comprehension` | Always false; the language has no equivalent. |

**Go and Rust** carry the same context as Python and JavaScript:

- Every site has `function`, `in_function`, `in_route` and `in_async` (Go is never `in_async`).
- A function is a request handler (`route`: `method`, `path`, `framework`) when:
  - Go: it takes an `http.ResponseWriter`, `*gin.Context`, `echo.Context` or `*fiber.Ctx`, or is registered by name (`http.HandleFunc("/p", h)`, `r.GET("/p", h)`).
  - Rust: it has a route attribute (`#[get("/p")]`), or is named in `.route("/p", get(h))` or `.to(h)`.
- `log` sites (`level`, `template`, `logger`, `in_except`) come from:
  - Go: `log`, `log/slog` and logger values (zap, logrus).
  - Rust: `info!`/`warn!`/`error!`/`debug!`/`trace!`, plain or from `log::`/`tracing::`; the template is the format string.
- `if_none` sites (`var`, `check`, `source`, `body_calls`) come from:
  - Go: `if x == nil` and `if !ok` (`check`: `nil`, `not_ok`). Err checks stay `except` sites.
- Go `function` sites add `result_types` (the declared results as written: `(*api.Issue, error)` gives `["*api.Issue", "error"]`, none gives `[]`) and `returns_error` (the last result is `error`).
- Go `except` sites (`if err != nil { … }`) add:
  - `fn_result_types` and `fn_returns_error`: the same for the enclosing function, or for the func literal the block sits in.
  - `return_kinds`: one entry per `return` in the block (nested blocks included, func literals not): `bare` (no values), `err` (the tested variable or another error value: a sentinel, `errors.New`, `fmt.Errorf`, another error variable), `nil_error` (the function returns `error` and the error slot is literally `nil`), `zero_value` (no error result, and every value is `nil`, `0`, `""`, `false`, `T{}` or `&T{}`) or `other`. A block with no `return` has `[]`.
  - `zero_values`: the distinct values the `zero_value` returns hand back, as written (`nil`, `0`, `""`, `&api.Issue{}`).
  - `assigns_outer`: the block assigns to a variable it did not declare (`n = -1`, `s.msg = …`, `count++`), recording the failure in state the function goes on to read.
  - `alias_used_after`: the tested variable is mentioned again after the `if` in the enclosing function (false when the `if` declares it: `if err := f(); err != nil`).
  - `has_goto`: the block jumps with `goto`.
  - `alias` is the tested expression as written, so an error kept on a struct reads `b.err`.
  - Rust: `if x.is_none()`, `if let None = x` and `let Some(v) = x else {...}` (`is_none`, `let_else`).
  - `source` is the call (or map lookup, or type assertion) the value came from.

Python, Go and Rust files also carry JavaScript's service file facts: `framework`, `is_server`, `has_tracing` (an OpenTelemetry, Datadog, Sentry or New Relic import), `has_rate_limit`, `has_shutdown_handler` (a signal handler or graceful shutdown), `listens` and `route_count`.

Where detection genuinely differs by language, the check ships as a **language variant**:
`<catalogue id>.js` keeps the category, risk and pairings of the catalogue row it varies, and
carries its own condition and params. `01.external-call-timeouts.js` is the JavaScript variant of
`01.external-call-timeouts`; a test asserts every variant varies a row that exists.

Build output is skipped rather than indexed: a file named `*.min.js` or `*.bundle.js`, or one
with a line over 2000 characters, is reported as "could not be indexed" instead of producing
findings in code nobody wrote. One minified bundle in a repository was good for 61 of them.

**SQL files** (`.sql`, language `sql`), usually schema migrations, are split into statements (strings, comments and `$$` function bodies are respected). Each statement is a `sql` site with `text`, `verb`, `has_where`, `has_limit`, `table`, `in_transaction` (between `BEGIN` and `COMMIT`) and `statement_kind`: `create_index` (with `concurrently`, `unique`), `drop_index`, `create_table`, `drop_table`, `alter_table` (with `actions`: `add_column`, `add_constraint`, `validate_constraint`, `set_not_null`, `change_type`, `drop_column`, `rename`, `set_default`; a new column has `not_null`, `has_default`, `volatile_default`; a constraint has `not_valid` and `constraint_type`), `update`, `delete`, `insert` (`from_select`), `set`, `lock` and `maintenance`. Every statement also has `table_created_in_file` (a `CREATE TABLE` earlier in the same file made its table, so it is still empty; schema and quoting are ignored when comparing names) and `kind_ordinal` (1 for the first statement of its `statement_kind` on a table that existed before the file, 2 for the next, and 0 on tables the file created), so a check can report a file-wide omission once. File facts add `is_migration`, `sets_lock_timeout`, `sets_statement_timeout` and `statements`. Python files carry `is_migration` too: a migrations folder, or importing `alembic` or `django.db.migrations`. Their operations (`op.create_index(...)`, `migrations.AddField(...)`) are ordinary `call` sites, and SQL passed to `op.execute(...)` is a `sql` site.

**Resources and exit paths.** A call that acquires something gets a `resource` fact saying whether it is released on every way out of the function. Acquisitions include:

- opening a file, socket or connection;
- `pool.connect()`, `pool.acquire()`;
- `http.Get` and `os.Open` in Go;
- starting a transaction;
- `lock.acquire()` and `mu.Lock()`.

| `resource` field | Meaning |
|---|---|
| `handle` | The variable holding it (`f`, `conn`, `resp`), the lock (`mu`), or `with`. |
| `released` | A release (`close`, `release`, `Unlock`, `Close`, `commit`…) on that handle exists in the function. |
| `release_via` | `with` (Python), `finally`, `defer` (Go), `drop` (Rust), `explicit` (a plain call) or `none`. |
| `released_on_all_paths` | True for `with`, `finally`, `defer` and `drop`. For a plain release it is true only if no `return`, `raise`/`throw` or `panic` comes between acquisition and release. In Python and JavaScript it also needs no other call in between, since any call can throw. |
| `exits_before_release`, `calls_between`, `release_lines` | The detail behind that verdict. |

In Go, an `if err != nil { return … }` right after the acquisition is not counted, because nothing was acquired on that path.

Function sites also carry `exits` (each `line` and `kind`: `return`, `raise`, `throw`, `panic`, `exit`, `propagate` for Rust `?`) and `finally` (line ranges). Call sites carry `assigned_to` (the variable the result is stored in), and `deferred` in Go.

Example, a connection not released when an early return happens:

```
has(site.resource) && site.resource.released && !site.resource.released_on_all_paths
```

**Across functions and files.** After indexing, calls are linked to the functions they reach within the repository:

- in the same file, including `self.`/`this.` methods;
- in the same Go package;
- through imports of the repository's own modules (Python absolute and relative imports, JavaScript relative imports, Go packages under the module in `go.mod`, Rust `mod`/`crate::` paths).

What each function does is then propagated along those calls, up to 6 hops.

| Where | Facts |
|---|---|
| `call` | `target` (`file`, `function`, `line`) when it calls a function in the repository; `target_effects` (what the target does, directly or through its own calls); `target_reaches` (external callees reached that way, up to 100). |
| `function` | `effects` (its own), `reaches_effects` (own plus through calls), `calls_local`, `callers`, `reachable_from_route` (a request handler reaches it). |
| every other site | `in_route_path`: inside a request handler, or inside a function a handler reaches. `in_threaded_route_path`: the same, but only through handlers that serve requests on several threads at once (every route in Go and Rust, plain `def` routes in Python, which frameworks run in a thread pool); JavaScript and async Python routes share one thread, so code reached only from them cannot race between requests. |

Effects: `http`, `db`, `cache`, `queue`, `model`, `sleep`, `lock`, `file`, `subprocess`.

Example: a retry loop around a helper that makes an HTTP call elsewhere:

```
site.loop_depth > 0 && has(site.target_effects) && "http" in site.target_effects
```

Resolution is by name and import path. Dynamic dispatch, callbacks and dependency injection are not followed, so a missing `target` means "not known", not "calls nothing". When a single file is re-indexed (for example to verify a fix), only links within that file are present.

**Shared state and concurrency.** Mutable state that every request or thread shares is reported per file. Writes to it from functions are reported per site.

| Where | Facts |
|---|---|
| file `shared_state` | Each entry has `name`, `kind`, `scope`, `line` and `written` (a function in the file changes it, so it is state every caller shares rather than configuration that is only read).<br>`kind`: `map`, `list`, `set`, `counter` or `object`.<br>`scope`: `module` (Python, JavaScript), `class` (Python class attributes), `package` (Go `var`) or `static` (Rust `static mut`).<br>Sync and atomic types, and Rust statics holding a `Mutex`, are not reported. |
| `shared_write` | `var`, `scope`, `op` (`subscript`, `method`, `assign`, `augmented`, `append`, `delete`), and `under_lock`. `under_lock` covers:<br>• inside `with lock:`<br>• between `acquire()` and `release()`<br>• between `mu.Lock()` and `mu.Unlock()`, or after a deferred unlock.<br>Also: Go `in_goroutine`, and the usual `function`, `in_route`, `in_async`, `in_route_path`. |
| `spawn` (Go) | A `go` statement: `func_literal`, `callee`, `in_loop`, `captures_loop_var` (a closure uses the loop variable without taking it as an argument; check `code.runtime_minor` — Go 1.22 made it per-iteration), `fn_has_waitgroup`, `fn_has_context`, `recovers`. |

A name the function declares itself (a parameter or local of the same name) is not shared. Python file facts add `spawns_threads`; Go adds `spawns_goroutines`.

Example, an unlocked write to a shared map from a request handler:

```
site.in_route_path && !site.under_lock && site.op in ["subscript", "method", "delete"]
```

**Agent constructs** are found in every language from the provider SDKs a file imports (OpenAI, Anthropic, Gemini/Vertex AI, LiteLLM, the Vercel AI SDK, and OpenAI-compatible SDKs such as Groq, Mistral and Ollama) and the frameworks that wrap them (LangChain, LlamaIndex, Haystack, DSPy, CrewAI, AutoGen, Semantic Kernel, Pydantic AI, Instructor). A framework method with a generic name (`predict`, `run`, `complete`, `query`) counts only when its callee resolves into the framework's module, for example `self.llm.predict` where `self.llm = ChatOpenAI(...)`. Without one of those imports no agent site is produced.

**Names on `self`.** In Python, `self.x = SomeClient(...)` anywhere in a class makes `self.x.method()` in every method of that class resolve like a local variable (`callee`, `receiver_type`, and the construction facts above). An attribute assigned from different calls is left unresolved rather than guessed, and a nested class has its own `self`.

| Target | Facts |
|---|---|
| `model_call` | `provider`, `operation` (`chat`, `responses`, `messages`, `generate`, `completion`, `embeddings`, `invoke`), `callee`, `model` (literal model name, or empty), `streaming`, `has_timeout`, `has_token_limit`, `has_tools`, `has_retry_config`, `max_retries` and `timeout_value` (when literal), `underlying_provider` (the provider a framework class talks to: `ChatOpenAI` → `openai`), `receiver_type`, `client_config_known` (the client's construction was seen, so a missing timeout is a fact; `has_timeout` and `has_retry_config` count settings made there too), `kwargs`, `kwarg_values`, `awaited`, `in_try`, `in_async`, `loop_depth`, `function`, `in_agent_loop` (inside a loop), and for that loop `loop_infinite`, `loop_breaks`, `loop_returns`, `loop_line` |
| `tool_def` | `name`, `via` (`decorator`: `@tool`, `@function_tool`, `@mcp.tool()`…; or `call`: `tool({...})`, `server.registerTool(...)`, `StructuredTool.from_function(...)`), `decorator` or `callee`, `params`, `function` |

`loop` and `function` sites gain `calls_model`. File facts add `model_sdks` (imported), `model_providers` (called), `model_calls`, `tool_defs` and `agent_loops` (loops that call a model). Example: an agent loop with no exit — `site.in_agent_loop && site.loop_infinite && !site.loop_breaks && !site.loop_returns`.

**Which errors the code tells apart** (Python, JavaScript/TypeScript, Go, Rust). Error-code rules need to know whether a call's failures are handled by kind (a 429 waited on, a serialization failure retried, `NOT_FOUND` not retried) or not at all. Each function records the error kinds it compares against, matches on or catches: comparisons, `switch`/`match` cases on a status, `except`/`catch` types, `instanceof`, `isinstance`, `errors.Is`/`errors.As`, `raise_for_status()`.

| Where | Facts |
|---|---|
| `function` | `error_checks`: the tokens checked in the function. |
| every other site | `fn_error_checks`: the tokens of the enclosing function (`[]` at module level). |

Tokens are `<kind>:<value>`:
- `http:429`, and `http:5xx` / `http:4xx` for range checks (`status >= 500`). Names count too: `http.StatusTooManyRequests`, `HTTPStatus.TOO_MANY_REQUESTS`, `status.HTTP_429_TOO_MANY_REQUESTS`, `requests.codes.too_many_requests`, `StatusCode::TOO_MANY_REQUESTS`.
- `http:raise_for_status`, for `raise_for_status()` or `error_for_status()`.
- `grpc:UNAVAILABLE`, from `StatusCode.UNAVAILABLE`, `codes.Unavailable`, `status.UNAVAILABLE` or `Code::Unavailable`.
- `errno:ECONNRESET`, from `errno.ECONNRESET`, `syscall.ECONNRESET` or `err.code === "ECONNRESET"`. Python exception classes and Rust `ErrorKind` variants map to their errno: `ConnectionResetError`, `ErrorKind::ConnectionReset`.
- `sqlstate:40001`, from a SQLSTATE literal, `errorcodes.SERIALIZATION_FAILURE`, `pgerrcode.SerializationFailure` or an exception class such as `SerializationFailure`.
- `redis:MOVED`, from Redis error replies compared as text.
- `type:RateLimitError`, the last part of a caught or compared error type (Go: `ErrNotFound`-style sentinel errors too).

A bare number counts only in a comparison that names a status (`resp.status_code == 429`), never on its own (`total = 500`).

Example: an HTTP call in a function that never looks at a 429:

```
site.callee.startsWith("requests.") && !("http:429" in site.fn_error_checks)
```

A new language implements `indexer.Language` and calls `indexer.Register`; the scanner, the rule
loader and the test harness pick it up by file extension with no further change.

### Runtime signal targets

Runtime signals see the same facts as `site` and `runtime`. Shares are fractions between 0 and 1; times are in milliseconds.

A call's `refused` count includes connection refused or reset, and a server's connection limit (`too many clients`, `too many connections`, `remaining connection slots`, Redis `max number of clients`).

Kubernetes events (OOM kills, crash loops) reach the engine as OpenTelemetry logs through the Collector's `k8s_events` or `k8sobjects` receiver, and container restarts as the `k8s_cluster` receiver's `k8s.container.restarts` metric. Set `service.name` from the workload name in the Collector so they join the right service.

Crash messages from the C library, the operating system and language runtimes (a segfault, `double free or corruption`, Go's `fatal error: concurrent map writes`, the JVM's fatal error report) are printed to the console, not through the application's logger. They reach the engine when the Collector collects container output (the `filelog` receiver on `/var/log/pods`), with `service.name` and `service.version` set from the workload; such lines carry no severity (`severity` 0).

| Target | Subject | Facts |
|---|---|---|
| `endpoint` | an operation a service serves | `count`, `errors`, `error_rate`, `avg_ms`, `p50_ms`, `p95_ms`, `p99_ms`, `max_ms`, `err_avg_ms`, `ok_avg_ms`, `timeouts`, `timeout_share`, `refused`, `refused_share`, `dns_failures`, `throttled`, `throttled_share`, `share_5xx`, `share_4xx`, `share_429`, `share_500` … `share_504`, `slow_share_500`, `slow_share_1000`, `slow_share_2000`, `second_mode_share`, `second_mode_slower_x`, and `base_` versions |
| `call` | one dependency as called while serving one endpoint | the latency facts above, plus `caller`, `in_request`, `callee`, `callee_kind` (the span kind of the call), `system` (the span's `db.system`, `messaging.system` or `rpc.system`), `peer` (the server it called), `provider`, `is_db`, `is_cache`, `is_genai`, `requests`, `calls`, `calls_per_request`, `base_calls_per_request`, `repeat_share` (requests that called it more than once), `fast_retries` (repeats starting under 1 s after a failure), `max_calls_per_request`, `permanent` and `permanent_share` (failures a retry cannot fix, see below), `retries_after_permanent` (calls made right after a permanent failure of the same dependency while serving the same request), `failed_share` (calls with a 5xx, timeout, refused connection, DNS failure or rate limit, each call counted once) |
| `log` | one log message template | `template`, `severity`, `is_error`, `is_warning`, `is_fatal`, `count`, `base_count`, `per_min`, `base_per_min`, `peak_per_min`, `trace_share`, `placeholders`, `exception_type` and `exception_message` (the most recent exception recorded with the template, its message redacted like a template; empty when none), and the release comparison: `new_version` (a version of the service that started logging in the recent window, logged nothing in the baseline, while another version did; `""` when none), `new_version_count` (this message's recent count from that version) and `old_version_count` (its recent count from every other version) |
| `service` | a whole service | `name`, `requests`, `spans`, `rate_per_min`, `error_rate`, `logs`, `log_rate_per_min`, `error_logs`, `error_log_share`, and `base_` versions |
| `code` (every target) | the service the subject belongs to | `service`, `env`, `cluster`, `versions` (versions seen running) |
| `endpoint`, deploy comparison | a version that started serving in the recent window, against the versions that served the baseline | `new_version` (`""` when nothing new is serving), `new_version_count`, `new_version_error_rate`, `new_version_avg_ms`, `old_version_error_rate`, `old_version_avg_ms`, `new_error_types` (error types the new version raised that no baseline version did) |
| `metric` | one series of a metric of a service instance, over the long window | `name`, `series`, `attrs`, `unit`, `kind`, `monotonic`, `instance`, `avg`, `last`, `max`, `first`, `growth`, `rising_share`, `minutes`, and for counters `delta_avg` and `delta_max` (the average and largest one-minute increase; a drop counts as a reset) and `burst_x` (`delta_max` / `delta_avg`) |

**Call errors.** `share_5xx`, `share_4xx` and `share_500` … `share_504` are shares of calls answered with that HTTP status; `share_429` also counts rate-limit errors named in the error text. A 504 is also a timeout, so `share_5xx + timeout_share` counts it twice; `failed_share` counts each failed call once. A call is a **permanent** failure when its status is 400, 401, 403, 404, 413 or 422, its gRPC code is INVALID_ARGUMENT, NOT_FOUND, PERMISSION_DENIED or UNAUTHENTICATED, or its error type, status message or exception names a bad or invalid request, authentication, permission, not found, unprocessable, `context_length_exceeded` or `invalid_api_key`; a failure already counted as a timeout, refused connection, DNS failure or rate limit never is. (Before engine schema 4, call subjects had `share_4xx` and `share_500` … `share_504` always 0.)

**Error breakdown** (`endpoint` and `call`). Beside the fixed shares above, every kind of error seen is counted, so a rule can ask about any status, code or type:

| Facts (and `base_` versions) | Keys |
|---|---|
| `status_counts`, `status_shares` | HTTP statuses from 400 up, as text: `"409"`. |
| `grpc_counts`, `grpc_shares` | gRPC codes by name: `"UNAVAILABLE"`, `"DEADLINE_EXCEEDED"`. |
| `db_codes`, `db_shares` | `db.response.status_code`: the SQLSTATE for PostgreSQL (`"40001"`), the error prefix for Redis. |
| `error_types`, `error_type_shares` | `error.type`, or the exception's type, last part of the name: `"SerializationFailure"`, `"RateLimitError"`. |

A key that is not there was not seen, so test it first: `"40001" in runtime.db_shares && runtime.db_shares["40001"] > 0.01`. Each operation minute keeps at most 64 keys; error types that are not plain names (free text, spaces) are not counted.

Endpoints also compare releases and instances in the recent window. Error spans are always kept, so the instance facts are exact.
- `versions_seen`, `version_error_rates` (version → error rate), `worst_version`, `worst_version_error_rate`, `best_version_error_rate`: one release failing while the others are fine.
- `service_instances` (instances the service ran), `error_instances` (instances with errors on this endpoint), `top_instance_error_share` (the share of its errors from the worst instance): one server failing behind healthy totals.

**Metric series.** A metric whose data points carry one of a short list of attributes is kept as one series per attribute value: `state`, `jvm.memory.pool.name`, `jvm.memory.type`, `v8js.heap.space.name`, `k8s.container.name`, `http.connection.state`, `messaging.destination.name`, `rabbitmq.queue.name`, `postgresql.database.name`, `replication_client`, `wal_operation_lag`, and `operation` on `postgresql.*` metrics. The Collector receivers' resource attributes `rabbitmq.queue.name` (on `rabbitmq.*`), `postgresql.database.name` (on `postgresql.*`) and `k8s.container.name` (on `k8s.container.*`) count the same way, so two queues, databases or containers never merge. Other attributes, including `cpu`, are dropped: the CPUs of one state are averaged into one series. For such a series `name` is still the metric's name (so `runtime.name.matches(...)` keeps working), `attrs` holds its attributes and `series` reads like `rabbitmq.message.current{rabbitmq.queue.name=orders,state=unacknowledged}`; a metric without them has `series` equal to `name` and an empty `attrs`, and its stored series is unchanged. Test an attribute with `has()`, as in `has(runtime.attrs.state) && runtime.attrs.state == "unacknowledged"`. Each metric of a service keeps at most 32 attributed series; points of further series are dropped and counted as cardinality overflow. `monotonic` is true for a cumulative counter (an OTLP monotonic sum), which only ever rises.

### Fix templates

A pre-merge check may carry `remediation.fix`: a short list of steps that only ever **add** text, so a fix can never delete or rewrite existing logic. A template is data, not code; bundles still cannot run anything.

| Action | Site | What it adds |
|---|---|---|
| `add-kwarg` | call, or loop (calls in its `try` blocks whose callee matches `calls`) | A keyword argument. `values` picks the value by callee (first `when` regex that matches). Refused when the argument is already passed or the call uses `**kwargs`. |
| `insert-in-handler` | except, or loop (its handlers that keep looping) | A statement in the error handler, before a final `pass`/`continue`/`return`/`raise`/`break`, otherwise at the end. Refused for one-line handlers. |
| `insert-before` | any statement site | A statement on its own line just before the site. |
| `add-option` | call (JavaScript, TypeScript) | A property in the call's options object: the object literal at argument position `arg` (set per value), created when the call does not pass one yet (skipped positions are filled with `undefined`). `values` picks the value by callee; a step whose values match no callee is skipped, so one template can carry a step per client library. Refused when the options are not written inline, spread another object, use computed keys, or already set the property. |
| `insert-after` | call (Go) | A statement on its own line after the statement holding the call and its `if err != nil` check, which must leave the function. Refused in loops and function literals, when the error is discarded, or when the result escapes: it is returned, stored or passed on whole, or the field the statement releases (`Body` in `{result}.Body.Close()`) is passed to a call that `calls` does not allow. |
| `append-call` | call (Rust) | A method call appended right after the site's call, such as `.timeout(...)` on `Client::builder()`. `values` picks the text by callee (each starts with `.`); a step whose values match no callee is skipped. |
| `insert-in-chain` | call (Rust) | A method call inserted in the chain just before the site's method, such as `.inspect_err(...)` before `.unwrap_or_default()`. `calls` names the methods the value must come straight from (optionally through `.await`), so the inserted method is known to exist on it. |

Which actions each language supports:

| Language | Actions |
|---|---|
| Python | `add-kwarg`, `insert-in-handler`, `insert-before` |
| JavaScript, TypeScript | `insert-in-handler`, `add-option` |
| Go | `insert-after` |
| Rust | `append-call`, `insert-in-chain` |

A language without a fixer, or an action its fixer does not support, leaves the finding with its written guidance.

Other fields:

- `statement`, and `async_statement` for code inside `async def` (without it, a `sleep(` template refuses async code).
- `imports` / `async_imports`: lines such as `import time`, added after the file's imports when missing. Refused when the name is already bound to something else.
- `requires_unused`: names the fix introduces, which must not already appear in the function.
- Placeholders: `{loop_var}` (the loop's variable; refused for `while` loops or `_`), `{logger}` (the module's `getLogger` variable, else `logging.getLogger(__name__)` plus the import; `console` in JavaScript) and `{function}` (the enclosing function's name). JavaScript and TypeScript add `{error}`: the catch clause's binding; a `catch {}` with no binding gets `(err)` added, unless the handler already uses that name. Go adds `{result}`: the variable the call's result is assigned to.
- `calls` (for `insert-after`): the only calls the released field may be passed to, as a regex over the call as written, e.g. `^(io\.ReadAll|json\.NewDecoder)$`. A wrapper such as `json.NewDecoder(...)` must be used in the same expression (`.Decode(...)`), not kept.
- Every added line ends with a marker comment naming the check (`# tomosu: <id>` in Python, `// tomosu: <id>` in JavaScript, TypeScript, Go and Rust), except where a comment would change the program (inside a string, template or JSX).

Every result is verified before it is shown: it only adds code, parses, keeps every function signature, and the check no longer matches. A template that cannot be applied safely to a particular piece of code is refused for that code, and the finding keeps its written guidance.

### Go analyzers

Analyses CEL can't express well (for example, "the lock is released on every exit path") are implemented as Go analyzers compiled into the engine and referenced as `analyzer: go:<name>`. Bundles can only refer to analyzers by name; they never carry code.

## Validation

Runtime **categories** may list `investigates`: the pre-merge categories whose checks can explain a signal of that category, for example `{id: R11, name: "Downstream Dependency Health", investigates: ["01", "17", "22", "11", "19", "30"]}`. When a signal fires, the runtime investigation takes code findings in those categories (or paired with the signal, in its own error-code family, or about the failing kind of dependency) as candidate causes. A finding in any other category is listed as "also in this code" and never takes the signal ([runtime.md](runtime.md#runtime-investigation-from-a-signal-to-a-code-fix)). Runtime categories may list error-code families too: R08 investigates E06 and R10 investigates E08, so a database or cache error caught by a general signal can be explained by the specific error-code rules. A single runtime signal may narrow its category's list with its own `investigates` (in `check.yaml`, or on an error-code row in `error-codes.yaml`): a duplicate key (`E06.pg-23505`) is explained by error handling and retry safety (`["21", "22"]`), not by every database rule. For an error-code signal only these lists count; a rule that merely touches the same kind of dependency does not take it. `rules validate` checks that every category named exists and that only runtime signals carry the field.

`tomosu rules validate [paths]` checks:

- ids are unique, kinds, tiers and statuses are valid, and categories exist
- every `pairs_with` id exists, and a pre-merge check pairs only with runtime signals (and vice versa)
- every category a runtime category lists under `investigates` exists
- active, trusted and shadow checks have detection logic, and every condition compiles within limits: at most 4096 characters, nested at most 64 levels deep, `params` at most 64 KB, and at most 10,000 checks in a set
- `pro_only` checks aren't tier `community`
- fix templates add nothing dangerous and import only from a short standard-library list (see [Fix templates](#fix-templates))
- a file changes another check only to describe or retire it (below)

A whole scan's rule evaluation stops after an hour and then gives no result, rather than part of one; each single evaluation already stops after 50 ms.

`tomosu rules coverage [paths]` shows how much of the pre-merge catalogue has detection logic. For each category it gives:

- checks in scope (not deferred or retired);
- how many are implemented, and how many of those are active or in shadow;
- how many cover each indexed language.

A language variant counts toward the check it varies. `--missing` lists the checks that are still catalogue entries only, and `--json` prints the same as data.

## Where checks live

The catalogue (`rules/v1/*.yaml`) names every check. Detection logic for one check lives in its own folder, named after the check's id, which overlays the catalogue entry with the same id. Shallower files load first, so an implementation always wins over the catalogue.

Only a check's own folder (`<id>/check.yaml`) may set its detection, fix, weight, inputs, pairings or kind, or raise its status. Any other file that names the same id (a list of retired checks, say) may change only its descriptions and notes, or lower its status; anything more fails with "may not change … of check". A file that really must replace another check's logic says `overrides: true`, which reviewers question.

Your own rules (the console's custom and proposed rules) never change a shipped or Pro rule with the same id unless they say `overrides: true`: then yours replaces it, and the rule's page says so under **Comes from**. That is also how to switch a shipped rule off on one engine: a copy with `overrides: true` and `status: retired`.

Folders are laid out by kind and language:

```
rules/v1/
├── premerge-checks.yaml, runtime-signals.yaml, error-codes.yaml   # the catalogue
├── pre-merge/<language>/<id>/    # checks on code: python, javascript (and TypeScript), go, rust
└── runtime/<id>/                 # runtime signals (no language), incl. the runtime half of error codes
```

A pre-merge check sits under its first language in `scope.languages` (Python when none is given). The folder name is always the check's id, so ids, findings and decisions never change when a folder moves.

## Tests

Each implemented check needs at least one positive and one negative example:

```
rules/v1/pre-merge/<language>/<id>/check.yaml        # or rules/v1/runtime/<id>/ for a runtime signal
rules/v1/pre-merge/<language>/<id>/tests/positive/*  # code the check must flag
rules/v1/pre-merge/<language>/<id>/tests/negative/*  # similar code it must not flag
```

Each example is indexed by the language registered for its extension, so a check that applies to
several languages carries one example per language (`example.py`, `example.js`, `example.ts`).

In a positive example, mark **every** line that must be flagged with a trailing `expect-finding` comment, in that language's comment syntax (`# expect-finding`, `// expect-finding`). The example passes only if the check flags exactly those lines: no misses, no extras. A negative example passes only if nothing is flagged. Put a first line `check: <id>` comment when `check.yaml` holds several checks. Runtime signals use `.json` facts files (`{"site": {...}, "runtime": {...}}`) in the same folders: `fires.json` must match, `quiet.json` must not.

A check with a fix template also needs fix examples:

```
rules/v1/pre-merge/<language>/<id>/tests/fixes/<name>.py         # code the check flags (any source extension)
rules/v1/pre-merge/<language>/<id>/tests/fixes/<name>.py.fixed   # exactly what the fix must produce
```

Without a `.fixed` file the template must **refuse** to change that code; use this for the cases where a drop-in change would not be safe.

Write examples from scratch. When a real-world false positive is found, add it to the negative examples so it stays fixed.

```bash
tomosu rules new 01.my-check --dir rules/checks   # scaffold
tomosu rules test rules/v1/pre-merge/python/01.my-check        # run its examples
```

### The facts contract

A condition that reads a fact its language never gives fails on every site; the engine counts that as an error and never reports the finding, so the rule is silently dead. `rules test` therefore also checks **every branch** of every condition (and `applies`) against the facts really produced:

- for pre-merge checks, per language and kind of site, learned by indexing every rule example and the samples in [`engine/indexer/factsamples/`](../engine/indexer/factsamples);
- for runtime signals, per target, from the context graph's declared list (kept equal to what the graph gives by a test).

A fact read without `has()` must exist for **every** language in `scope.languages`; a fact tested with `has()` must exist for at least one. Manifest facts (`project`, `runtime`, `runtime_major`, `runtime_minor`, `deps`, `browser_app`) exist only when the repository has a manifest, so they must be tested with `has()`.

`tomosu rules facts [--lang python] [--target call]` lists what you can use. If a language really gives a fact but no example shows it yet, add a sample file under `engine/indexer/factsamples/<language>/`. If the fact does not exist, add it to the indexer, with a test, in the same change.

### Evals

`tomosu rules eval` (`make rules-eval`, part of `make ci`) measures the rules as a whole:

- **Cross-rule precision.** Every negative example is scanned with every rule of its language. Another rule firing on clean code is a false positive no single rule's tests would see. When the code really has that other problem, say so on the example: `# allow-finding: <id>` (in the file's comment syntax).
- **Fixes.** Every drop-in fix is applied to its rule's positive examples; the result must parse, compile where a compiler is at hand (`python3`, `node`, `gofmt`), and no longer be flagged.
- **Runtime examples.** A runtime example may only give facts the graph really gives its target.

`make evals` (`tomosu rules eval --corpus`) adds the **corpus**: every rule, judged as active, on pinned open-source repositories ([`bench/evals`](../bench/evals)). It reports findings per thousand lines of the rule's languages, compares counts per rule and repository with a snapshot, and requires labelled verdicts on up to five findings of every rule that fires, with **at least 80% real**. A change that moves the counts is accepted with `--update` once it is intended.

The corpus run also measures **performance**: time to index, time to check the rules (both calibrated against a fixed workload, so different machines compare) and peak memory. Any of them more than 15% worse than [`bench/evals/performance.json`](../bench/evals/performance.json) fails; update the baseline with `--update` only when the slowdown is intended (for example, many new rules).
