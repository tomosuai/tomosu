# Contributing to Tomosu

Thank you for helping. The rules matrix is the heart of the project, and rules are the easiest
place to start.

## Engine contributions are not open yet

We are not accepting code contributions to the engine (`engine/`), or to the other paths under
the AGPL (see [License](#license)), from outside the Tomosu team yet. They will open once our
contributor agreement is in place, and this page will say so.

Until then:

- **Found a bug, or want a new language or integration?** Open an issue and we'll take it from
  there.
- **Everything under the Apache License** (see [License](#license)) is open for contributions now:
  rules, including those the product sends to `contributions/`, the GitHub Action, the demo, the
  docs, the install packages and the scripts (see below).

Pull requests from outside the team that change `engine/` or another AGPL path will be closed with
a pointer to this section.

For questions and other help, see [SUPPORT.md](docs/SUPPORT.md).

## Ways to contribute

- **A rule idea, no code needed.** Open a *Rule idea* issue: the failure you saw in production,
  a short code example, and the fix.
- **A rule.** `tomosu rules new <id>` scaffolds a check with test folders;
  `tomosu rules test <dir>` runs it against its examples; `tomosu rules try <dir> <path>` runs it
  on your own code. Format: [docs/rules-format.md](docs/rules-format.md).
- **From the product.** Reject a false positive or write a custom rule in the console, then choose
  **Contribute**. You review exactly what is sent, and nothing is sent without your click.
  Terminal: `tomosu rules contribute <id> --signoff "Name <email>" --yes`. Your credit and sign-off
  are filled in from your last contribution (or your GitHub sign-in) and stay editable.
- **Everything at once.** **Auto Contribute** on the Contributions page gathers every item not yet
  sent (rejected findings, rules Tomosu Agent updated or discovered, rules from patterns,
  contributions saved as files), cleans the examples (names, values, paths and secrets removed) and
  tests each rule. A plan appears in the progress window: what to send, what to merge into a
  duplicate (Tomosu Agent spots them when it is on) and what to leave out, with the reason.
  **Apply plan** opens one pull request to `contributions/` as you, with your GitHub sign-in;
  without one you get GitHub links short enough for GitHub. Maintainers review and merge.
  Terminal: `tomosu rules contribute --all --engine URL`.
- **Code.** Engine code isn't open to outside contributions yet (see
  [above](#engine-contributions-are-not-open-yet)); open an issue instead. Fixes to the GitHub
  Action, the demo and the docs are welcome now.

## What a rule needs

1. A `check.yaml` with `id`, `category`, `kind`, `name`, `risk`, `prevents` and a deterministic
   `detect` condition (CEL, or a Go analyzer for complex cases; Go analyzers are accepted from
   maintainers only).
2. Positive examples in `tests/positive/` (code the rule must flag, each line marked
   `# expect-finding`) and negative examples in `tests/negative/` (safe code it must not flag).
   Write them from scratch, or copy them only from code under a permissive license (MIT, BSD or
   Apache-2.0) and name the source in the pull request. Never copy from code under the GPL, AGPL
   or another copyleft license, or from proprietary sources: rules are Apache-2.0, and such code
   can't be shared under it.
3. The production failure it prevents, with public sources (post-mortems, issues, docs).
4. `pairs_with` when a runtime signal exists for the same failure, so findings can be confirmed by
   production data.
5. A fix (`remediation.template`) only if it is safe: additive, compiles with its imports, no
   change to signatures or behaviour beyond what the rule states. A fix is reviewed as code: a
   maintainer must approve every new or changed fix template, separately from the detection.
   `rules validate` refuses imports outside a short standard-library list and dangerous
   constructs (turning off certificate checks, running commands or code, unsafe
   deserialisation, file or network access, reading the environment). Fix pull requests are
   never merged automatically: a person reviews and merges each one.
6. Facts the indexer really gives your rule's languages: `tomosu rules facts --lang <language>`
   lists them, and `rules test` fails if any branch reads one that is never there. Need a new
   fact? Open an issue describing it, and maintainers will add it to the indexer.

New rules start as `tier: unassigned` and `status: candidate`. Maintainers review them, run them
in shadow mode, and set the tier when they merge.

## Names come from `branding.yaml`

The product name, hostnames and registries reach the binary through `-ldflags`, and
`scripts/rename.sh <new-name>` changes the name in one step (CI checks that nothing is left
behind). Never write the name in code: read it from `internal/brand` or configuration.

## Pull requests

```bash
make ci      # go.mod/go.sum tidy, formatting, vet, tests, every rule's examples, the facts contract, rule evals, bundle and smoke scan
make evals   # also every rule on pinned open-source repositories (downloads about 2 GB the first time)
```

Tests and `make` targets never send anything to Tomosu cloud: the Makefile sets `DO_NOT_TRACK=1`
and `TOMOSU_SIGNALS_ON_EXIT=0` for every command it runs (so does CI, for every job and the demo
engine), and the Go tests use a temporary home folder and a local stand-in for the cloud. A test
fails if anything lands in your own `~/.tomosu`.

For a rule, `make evals` must pass too: its findings on the corpus are labelled real or false
(`bench/evals/labels.yaml`, with a reason) and at least 80% must be real. Maintainers can help
with the labels.

- Keep changes small and tested; add tests next to the code.
- Changing a Go dependency: run `cd engine && go mod tidy` and commit `go.mod` and `go.sum`
  together. CI fails if they are not tidy.
- **No breaking changes**: config keys, flags, file formats and API answers stay compatible.
- If your change adds anything the engine sends outside the user's environment, update
  [PRIVACY.md](docs/PRIVACY.md) and the payload tests in `engine/signals`.
- Document every new command and setting.

## Sign-off (DCO)

Every commit must be signed off under the [Developer Certificate of Origin](https://developercertificate.org/):

```bash
git commit -s -m "your message"
```

This adds `Signed-off-by: Your Name <you@example.com>` and certifies that you wrote the change or
have the right to submit it under the project's license. For rules, the GitHub Action, the demo
and the docs, the sign-off is all that is needed. Contributions to `engine/` will also need our
contributor agreement once they open (see
["Engine contributions are not open yet"](#engine-contributions-are-not-open-yet) above). To keep your e-mail
private, use your GitHub no-reply address.

A check on every pull request (`.github/workflows/dco.yml`) fails if a commit has no
`Signed-off-by:` line with its author's e-mail. To fix it, sign off the last commit with
`git commit --amend --no-edit -s`, or every commit on your branch with
`git rebase --signoff <base branch>`, then `git push --force-with-lease`. Commits made before the
public launch predate the check.

## License

By contributing, you agree that your contribution is licensed under the license of the folder it
changes:

- `rules/`, `contributions/`, `action/`, `demo/`, `docs/`, `packaging/`, `scripts/` and `setup.sh`: the
  [Apache License 2.0](rules/LICENSE). Contributed rules stay under that license permanently (see [GOVERNANCE.md](docs/GOVERNANCE.md)).
- `engine/` and everything else: the [GNU Affero General Public License, version 3 only](LICENSE),
  with the additional terms in [ADDITIONAL-TERMS.md](ADDITIONAL-TERMS.md).

## Conduct

Everyone taking part follows the [Code of Conduct](docs/CODE_OF_CONDUCT.md).
