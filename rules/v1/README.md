# v1 rules

The community rules matrix: reliability patterns and anti-patterns, with the same category IDs
before merge and at runtime. Licensed under Apache-2.0 and open for good (see `GOVERNANCE.md`).

| File | Contents |
|---|---|
| `runtime-signals.yaml` | 102 runtime signals (R02, R03, R05, R06, R08–R11, R16, R17, AR01, AR04, AR21) |
| `premerge-checks.yaml` | 151 Python pre-merge checks (01, 02, 10–13, 17, 18, 21–24, 27, A01, A04, A21); 9 `deferred` |
| `error-codes.yaml` | 87 error-code rows (E01–E03, E05, E06 PostgreSQL, E08 Redis, E13, E18); each yields a pre-merge check and a runtime signal |

- Every entry is `tier: community`. Entries start as `status: candidate` and become `active` once their detection passes its examples.
- `pairs_with` / `related` links connect a pre-merge check to the runtime signal it prevents. They are data and can change without code changes.
- Detection logic for each implemented check lives in its own folder, named after its id, with `check.yaml` and positive and negative examples in `tests/`:

| Folder | Contents |
|---|---|
| `pre-merge/python/` | Python checks on code |
| `pre-merge/javascript/` | JavaScript and TypeScript checks |
| `pre-merge/go/` | Go checks |
| `pre-merge/rust/` | Rust checks |
| `runtime/` | runtime signals from production (no language), including the runtime half of each error code |

  A new language is a new `pre-merge/<language>/` folder. See `docs/rules-format.md` "Where checks live".
