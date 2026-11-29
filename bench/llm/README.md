# Model-assist benchmark

This folder measures how model assist (your own model, [docs/model-assist.md](../../docs/model-assist.md)) behaves
on known code, so changes to prompts, grounding or verification can be judged by
numbers instead of impressions.

What is scanned: the demo shop (`demo/shop/app.py`, with its planted problems)
and `fixtures/inventory.py`, which plants two problems no rule detects
(an unbounded in-memory map and a file handle that leaks on error) next to
clean functions that must not be flagged. `fixtures/inventory.py` also holds a
secret-looking token, to prove it never reaches a model.

## Two ways to run it

| Command | Model | When |
|---|---|---|
| `make eval` | Replays `recorded.json`: answers keyed by request kind and function name | Every CI run (part of `make test`) |
| `make eval-live` | Your own model, from `.env` or `TOMOSU_LLM_*` | When you change prompts or want real numbers |

`make eval-live` needs `TOMOSU_LLM_ENABLED=true`, a provider, a model and a key
(see `tomosu config init --env`). It prints the same scorecard from a real scan.

## Pass bars (checked by `make eval`)

| Case | Bar |
|---|---|
| 1. Rule matched, template fix exists | At least 75% of template-fix findings confirmed; every rule finding and its template fix unchanged |
| 2. Rule matched, no template fix | At least 66% of guidance-only findings get a draft that passes verification (the stampede fix cannot be written inside one function without a lock that is not imported, so the recorded draft is rejected and repaired, as a real model's would be) |
| 3. No rule matched | Every planted problem found, no clean function flagged, the hallucinated claim dropped by grounding |
| Always | Model off, failing or slow: findings identical to the rules' own (separate tests in `llm_test.go`) |
| Always | No secret and no check's detection logic in any request |
| Always | The closing summary and `digest --json` match what the findings show |

The scorecard also counts findings by fix source (template, ai-draft,
alternative ai-draft); `tomosu digest --json` keeps the same counts over time
from real use.

## Case 3 and your model

AI-suggested findings next to rule findings are shown by default, labelled
AI-suggested and ranked below rule findings. If `make eval-live` does not pass
case 3 with your model, set `llm.show_suggested: false` to keep them in shadow
(counted, not shown) until it does.
