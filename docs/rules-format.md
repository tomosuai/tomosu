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

## Full check format

Implementation files add detection logic. A full-format entry whose `id` matches a catalogue entry is merged over it, so the catalogue never needs editing.

```yaml
checks:
  - id: 01.external-call-timeouts
    category: "01"
    kind: pre-merge            # pre-merge | runtime
    name: External call timeouts
    version: 1
    tier: unassigned           # unassigned | community | pro (stays unassigned until the owner decides)
    pro_only: false            # true = never graduates to community
    status: active             # candidate | shadow | active | trusted | retired | deferred
    pairs_with: [R11.calls-timing-out]
    scope: { languages: [python], frameworks: [requests, httpx] }
    detect:
      analyzer: cel            # cel | go:<analyzer-name>
      target: call             # fact unit: call | function | file (pre-merge), window (runtime)
      condition: >-
        site.kind == "http_call" && site.client in params.clients && !("timeout" in site.kwargs)
      params: { clients: [requests, httpx] }
    risk: Outbound call without an explicit timeout can hang until worker capacity is exhausted.
    prevents: A slow dependency cascading into a full outage.
    remediation:
      summary: Pass an explicit timeout suited to the dependency's SLO.
      template: ""
      behavior_note: ""
    weight: 0.8
```

### Conditions

Conditions are [CEL](https://cel.dev) expressions that return a boolean. They see four read-only variables:

| Variable | Contents |
|---|---|
| `site` | the unit being checked (one call, function or file; one time window for runtime signals) |
| `code` | surrounding code context (file or module facts) |
| `runtime` | aggregates for the current window (runtime signals) |
| `params` | the check's `detect.params` |

Evaluation is sandboxed: only CEL's standard library, no I/O, a cost limit and a per-evaluation timeout. A condition that refers to a fact that isn't present simply doesn't match. The fact schema produced by the code indexer is defined in milestone 2.

### Go analyzers

Analyses CEL can't express well (for example, "the lock is released on every exit path") are implemented as Go analyzers compiled into the engine and referenced as `analyzer: go:<name>`. Bundles can only refer to analyzers by name; they never carry code.

## Validation

`tomosu rules validate [paths]` checks:

- ids are unique, kinds, tiers and statuses are valid, and categories exist
- every `pairs_with` id exists, and a pre-merge check pairs only with runtime signals (and vice versa)
- active, trusted and shadow checks have detection logic, and every condition compiles within limits
- `pro_only` checks aren't tier `community`

## Tests

Each implemented check needs at least one positive and one negative example:

```
<dir>/check.yaml
<dir>/tests/positive/*.json   # facts that must match
<dir>/tests/negative/*.json   # facts that must not match
```

A test file is a facts object such as `{"site": {...}, "code": {...}}`, with an optional `"check": "<id>"` when `check.yaml` holds several checks. Python source examples are added with the code indexer.

```bash
tomosu rules new 01.my-check --dir rules/checks   # scaffold
tomosu rules test rules/checks/01.my-check        # run its examples
```
