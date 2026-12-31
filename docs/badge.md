# PRI badge

Show your repository's Production Reliability Index (PRI) in its README, as a badge that links to a
public report. The score comes from a full scan of your code that runs on your own computer or CI
runner, like every scan: **your code never leaves it**.

```bash
cd my-repo                       # a clean checkout of your repository's default branch
tomosu scan . --publish-badge    # scan, sign in with GitHub, publish, print the README line
```

The command prints one line of Markdown to paste into your README:

```markdown
[![PRI](https://…/badge/OWNER/REPO.svg)](https://…/report/OWNER/REPO)
```

The badge shows the score and its colour, `code` (it covers code until production data is connected)
and how the score was computed: `verified` or `self-reported` ([below](#verified-and-self-reported)).
It turns grey and says `stale` when there has been no new scan for 30 days, and `not scanned` when the
badge was removed.

| Colour | PRI |
|---|---|
| green | 75 and above |
| amber | 50 to 74 |
| red | below 50 |
| grey | stale (no scan in 30 days) or not scanned |

PRI runs from 0 to 100. The report page explains the scale and shows the parts of the PRI that have
data (fragility, guardrails, code volatility, and agent reliability for agentic code), the score's
trend, the scan date and the engine version. It never shows findings.

## Who can publish, and what is checked

- **Public GitHub repositories only.** Private repositories are refused.
- **Maintainers only.** The GitHub sign-in checks that you have **admin** or **maintain** rights on the
  repository. Tomosu cloud uses your GitHub token for that one check, revokes it, and stores nothing about
  you: not your GitHub name, not your email.
- **A full scan of a commit on the default branch, with the signed rules.** `--publish-badge` refuses
  `--diff`, `--index`, `--github`, `--report-shadow`, `--exclude` (including `exclude:` in `config.yaml`),
  `--exclude-third-party` and rules from a folder (`--rules`, `TOMOSU_RULES_DIR`): the score must cover
  the whole repository, scored with the rules everyone has. It also refuses a folder inside the
  repository and a checkout with uncommitted or untracked changes. The commit must be on the repository's
  default branch on GitHub (push it first).
- **Every finding counts.** Findings you rejected on this computer are still counted: a rejection hides a
  finding here, it does not fix it. Pro rules are left out, so a repository scores the same for anyone.
- The first publish of a repository shows what will be sent, with the exact request body, and asks
  before sending; pass `--badge-yes` to skip the question once you have read this page.

## Verified and self-reported

| Label | When |
|---|---|
| `verified` | The newest score was published by the **official workflow** (`tomosuai/tomosu/.github/workflows/app.yml`, the one the [GitHub App](github-app.md) sets up) called at a **release tag** (such as `@v0` or `@v0.4.0`), on a **GitHub-hosted runner**. GitHub's signed token for the run says all three, and the release binary was checked (checksum and build provenance) before it ran |
| `self-reported` | Anything else: a terminal, your own workflow, a self-hosted runner, the official workflow at a branch or commit |

The label follows the newest score, so a later publish from a terminal makes a verified badge
`self-reported` again until the next run of the official workflow.

## Publish from the GitHub App's workflow

With the [GitHub App](github-app.md) installed, set `publish-badge: true` in
`.github/workflows/tomosu.yml` (the file its setup pull request adds; it is `false` unless you change
it):

```yaml
jobs:
  tomosu:
    uses: tomosuai/tomosu/.github/workflows/app.yml@v0
    with:
      publish-badge: true
```

Every push to the default branch then refreshes the badge, labelled `verified`. The official workflow
may also publish a badge **the first time**, with no terminal sign-in, when all of these hold: the run
is verified (above); the repository is public; it has never had a badge (one you removed with
`badge remove` stays removed: only a publish from a terminal brings it back); and the run is a push,
schedule or manual run of the default branch. Add the README line yourself: the run's log prints it (`README line:`).
The app never changes your README.

## Keep it fresh from your own GitHub Actions workflow

Without the app, after the first publish from a terminal, your own CI can refresh the badge on every
push to the default branch. GitHub vouches for the run with a signed token, so no secret is needed:

```yaml
on:
  push:
    branches: [main]
permissions:
  contents: read
  id-token: write   # lets GitHub sign a token naming this repository and run
jobs:
  pri:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: tomosu scan . --publish-badge   # with a release build of tomosu installed
```

A refresh is accepted only for a badge that is already published (or, from the official workflow,
a first publish as above), of a public repository, from a `push`, `schedule` or `workflow_dispatch`
run of the default branch at the checked-out commit. Pull requests (and forks, which never get the
signed token) cannot change the badge. A pull request's own score, "PRI if merged", is shown in its
comment by the GitHub App and is never published. If a refresh is
refused, the scan prints a warning and its own result and exit code stand.

## Take it down

```bash
tomosu badge remove            # in the checkout, or: tomosu badge remove --repo OWNER/REPO
```

You sign in with GitHub again (admin or maintain). The badge then shows `not scanned`, the report and
its history are deleted, and CI cannot bring it back: only a new publish from a terminal can. Remove
the line from your README too. A repository that becomes private or is deleted loses its badge within
about a day.

## What is sent

Only after you agree, and only to Tomosu cloud:

| Sent | Not sent |
|---|---|
| The repository's owner/name, the commit, the branch | Code, file names, function names |
| The engine and rules versions, the scan time | Findings, their titles or locations |
| The same nameless PRI facts as the PRI channel: rules passed and failed by category (rule ids replaced by numbers), how many open findings and files, under a handle made with a fresh random salt | Anything about you or your computer: badge requests carry no install id, unlike other calls to Tomosu cloud |

The score is linked to the repository's name and shown publicly; that is the point of a badge. See
[PRIVACY.md](PRIVACY.md).

**It depends on the build.** A binary built with `go build` or the current GitHub Action has no
Tomosu cloud address and cannot publish; use a release download or `make build`.
