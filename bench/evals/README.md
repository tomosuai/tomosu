# Rule evals

`tomosu rules eval` measures the rules beyond each rule's own examples. See
[docs/rules-format.md](../../docs/rules-format.md#evals).

| File | What it is |
|---|---|
| `corpus.yaml` | The open-source repositories every rule runs on, pinned to a commit. |
| `fetch.sh` | Fetches them into `.cache/evals/corpus` (not committed; about 2 GB for the 25 repositories). |
| `demo-e2e.sh`, `demo-expected.yaml` | Runtime end to end: the demo services send real OpenTelemetry to the engine and every planted problem must come back as Pre-merge + Runtime, with no telemetry dropped (`make demo-e2e`). |
| `performance.json` | Speed and memory baseline: indexing and rule-checking time per thousand lines (divided by a fixed calibration workload timed in the same run, so different machines compare) and peak heap. More than 15% worse fails; accept an intended change with `--update`. |
| `corpus.snapshot.json` | Findings per rule and repository. A change that moves a count fails until it is accepted with `rules eval --corpus --update`. |
| `labels.yaml` | A verdict (`real` or `false`, with why) on up to five findings of every rule that fires. At least 80% must be real. |

```bash
make evals                       # fetch the corpus, run every layer
./bin/tomosu rules eval --corpus --json evals.json   # the full report as data
```

When `rules eval --corpus` prints `LABEL` lines, open each finding, decide whether it is a real
problem, and add a line to `labels.yaml`. When a rule falls under the bar, fix the rule (or the
indexer fact it relies on) and add the false positive to the rule's negative examples so it stays
fixed.
