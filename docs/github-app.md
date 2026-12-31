# The Tomosu GitHub App

The Tomosu GitHub App checks every pull request for reliability problems, shows only the problems a
pull request **adds or fixes**, and turns drop-in fixes into a pull request for you to review. All of
it runs in **your own GitHub Actions runner**: your code is checked out, scanned and fixed there, and
never sent to Tomosu.

- [Install](#install)
- [The setup pull request](#the-setup-pull-request)
- [What a pull request gets](#what-a-pull-request-gets)
- [Fix all, and commands in pull requests](#fix-all-and-commands-in-pull-requests)
- [Pushes to the default branch](#pushes-to-the-default-branch)
- [Pull requests from forks, and plain mode](#pull-requests-from-forks-and-plain-mode)
- [Permissions, and why](#permissions-and-why)
- [Privacy](#privacy)
- [`tomosu app run` reference](#tomosu-app-run-reference)

## Install

Install the app on your account or organisation from its GitHub page and choose the repositories.
That is all: the app then opens one **setup pull request** in each repository. Installing the app
publishes nothing and changes nothing until you merge that pull request.

## The setup pull request

The setup pull request, titled **Add Tomosu reliability checks**, adds one file,
`.github/workflows/tomosu.yml`:

```yaml
# .github/workflows/tomosu.yml — added by the Tomosu GitHub App
name: Tomosu
on:
  pull_request:
  push:
    branches: [main]          # your default branch (glob characters such as + escaped with \)
  workflow_dispatch:
    inputs:
      command: { description: "rescan | fix | explain", type: string, default: rescan }
      pr: { description: "pull request number", type: string, default: "" }
      finding: { description: "finding id, or all", type: string, default: "" }
      requested_by: { description: "who asked", type: string, default: "" }
permissions:
  contents: read
  id-token: write        # GitHub vouches for this run to the app service (by default not given to forks' pull requests)
jobs:
  tomosu:
    uses: tomosuai/tomosu/.github/workflows/app.yml@v0
    with:
      publish-badge: false   # set true to publish your PRI badge (docs/badge.md)
```

Review it like any other pull request, then merge it. To show your PRI badge, set
`publish-badge: true` before merging and add the README line from [badge.md](badge.md); merged as it
is, the workflow publishes nothing.

The workflow takes two inputs under `with:`: `publish-badge` (default `false`) and `cloud` (default
`true`; `false` sends nothing to Tomosu cloud, see [Turning Tomosu cloud off](#turning-tomosu-cloud-off)).

The app skips archived and empty repositories, repositories that already have the file, and opens at
most a limited number of setup pull requests per installation event (20 by default). For any other
repository, add the file above yourself.

`tomosuai/tomosu/.github/workflows/app.yml` is the **official workflow**. It:

1. checks out your repository (whole history: a pull request is compared with its merge base);
2. downloads the `tomosu` release for the runner from this repository's GitHub Releases, the one
   the ref after `@` names (see [Pinning the workflow](#pinning-the-workflow)). Called at a branch
   or a commit instead, it builds a development binary from that source and scans with its rules;
   a development build never publishes or refreshes a badge;
3. checks it before running it: its SHA-256 against the release's `checksums.txt`, and its build
   provenance with `gh attestation verify <file> --repo tomosuai/tomosu`, signed by this repository's
   release workflow;
4. restores the default branch's baseline from your repository's Actions cache;
5. runs `tomosu app run` ([below](#tomosu-app-run-reference));
6. on pushes to the default branch, saves the new baseline to the cache.

### Pinning the workflow

What follows `@` in `uses:` decides which `tomosu` runs:

| Pin | What runs |
|---|---|
| A major tag, `@v0` (the setup pull request's) | The newest `v0.x.y` release that is neither a draft nor a prerelease, by version. New releases of that major version reach you without a change on your side. With no such release yet, the job fails with `No v0 release yet; pin a release tag, or a branch for a development build` |
| A release tag, `@v0.4.0` | That release, and no other. If it does not exist, the job fails; it never falls back to another release |
| A branch, `@main` | A development build from that branch's source, with its rules. Not verified (no release checksum or provenance), and never publishes or refreshes a badge |
| A commit, `@<full 40-character SHA>` | A development build from that commit's source, like a branch. The commit pins the workflow file itself, but the binary is built in your runner from source, not a verified release |

Pin a release tag if you want every change to the workflow and the binary to come through a pull
request of yours. A run with no OIDC token (by default, one for a pull request from a fork) cannot
tell which ref it was called at, and runs the latest release.

## What a pull request gets

The workflow scans the pull request's head and its **merge base**, and compares them by finding id.
An id does not depend on line numbers, so a problem that only moved is neither new nor fixed. The
merge base comes from the baseline saved by the last push to the default branch when it is that
commit, and is scanned in a temporary worktree otherwise.

- **A check run**, named Tomosu, on the head commit: `success` when the pull request adds no problem,
  `neutral` otherwise (it never blocks a merge by itself). Each new problem on a changed line is an
  annotation at its line. When any new problem has a drop-in fix, the check run has a
  **Fix all** button.
- **One comment**, updated in place on every push, that starts like this:

  > **Tomosu: 2 new problems, 1 fixed · PRI if merged: 71 → 69**
  >
  > | Severity | Finding | Rule | Where | Risk |
  > |---|---|---|---|---|
  > | High | `f-3a9c01d2e4b7` (fix ready) | HTTP call without a timeout | `svc/client.py:42` | Calls can hang and tie up workers. |

  It lists up to 20 new problems, then how to fix them. A pull request that adds and fixes nothing
  gets no comment (an earlier comment is still updated).
- **PRI if merged**: the [Production Reliability Index](badge.md) of the merge base and of the head,
  scored by Tomosu cloud from the same nameless facts a badge sends ([Privacy](#privacy)). It works
  for public and private repositories, stores nothing, and when it is unavailable the comment simply
  leaves it out.

## Fix all, and commands in pull requests

**Fix all** on the check run opens one pull request with the drop-in fix of every new problem that
has one. Comments do the rest. Only people with write access to the repository can use them (bots
are ignored):

| Comment | What happens |
|---|---|
| `/tomosu fix <finding>` | A pull request with that finding's drop-in fix |
| `/tomosu fix all` | The same as Fix all |
| `/tomosu explain <finding>` | A reply with the finding's full reasoning (the text of `tomosu explain <finding>`) |
| `/tomosu rescan` | Scan the pull request again, at its current head |

The app service answers the button and the comments by starting the workflow (`workflow_dispatch`)
on your default branch; see [github-app-service.md](github-app-service.md#commands-in-pull-requests).
The run then:

- checks out the pull request's head commit, scans it and applies the fixes with the same code as
  `tomosu fix accept <finding>`;
- makes **one commit**, through GitHub's Git Data API, so its author is the app;
- puts it on a **new branch**, `tomosu/fix-<pull request>-<commit>`, and opens a pull request into
  your pull request's branch, titled `Tomosu fix: <rule> in <file>` (or `Tomosu fixes for #<n>`),
  listing each finding and fix, and who asked for it;
- replies on your pull request with the link.

Fixes are proposals. The app **never merges** anything, **never pushes to an existing branch**
(yours included), **never changes a file under `.github/workflows/`**, and only makes fix pull
requests for pull requests from the same repository. Fixes are unverified until your tests pass on
the fix pull request.

## Pushes to the default branch

On a push to the default branch the workflow scans the whole repository and:

- writes the **baseline** (the commit, the engine and rules versions, every finding's id, rule, file,
  line, severity and name, and the commit's nameless PRI facts) and saves it to your repository's
  Actions cache, for pull requests to compare with;
- posts a Tomosu check run on the commit with the count and the first problems (no annotations);
- with `publish-badge: true`, refreshes your [PRI badge](badge.md), or publishes it the first time
  for a public repository (a badge published from the official workflow is labelled `verified`).

You can also run the workflow by hand from the Actions tab: with no pull request number it scans the
branch like a push.

## Pull requests from forks, and plain mode

By default GitHub gives no OIDC token to pull requests from forks, so the app cannot vouch for them
and gives them no token. A private repository can send tokens to fork pull requests ("Send write
tokens to workflows from pull requests" in its Actions settings); the app service then reads the
pull request and still refuses a run whose pull request comes from a fork. Their runs are in **plain mode**: the result is in the job summary, and new problems
are annotations in the run (workflow commands, which need no token). Nothing is posted to the pull
request and the job passes. Fix pull requests are never made for forks; `/tomosu explain` and
`/tomosu rescan` still work on them, run from your default branch.

The same plain mode applies whenever the app cannot give the run a token: the app is not installed on
the repository (or its installation is suspended), the job lacks `id-token: write`, or the binary was
built without the app's address (`go build`). The scan's own result stands; the app being
unavailable never fails the job.

## Permissions, and why

**The app's permissions** (what you grant when you install it):

| Permission | Access | Why |
|---|---|---|
| Metadata | Read | Required by GitHub for every app |
| Checks | Read and write | The Tomosu check run, its annotations and its Fix all button |
| Pull requests | Read and write | The pull request comment, replies to commands, and fix pull requests |
| Contents | Read and write | Read: the runner reads code, in your runner only. Write: the branch of a fix pull request. Nothing is ever pushed to an existing branch, or merged |
| Actions | Read and write | Start the workflow when someone presses Fix all or comments a command |
| Workflows | Read and write | The one setup pull request that adds `.github/workflows/tomosu.yml`. Fix pull requests never change workflow files |
| Issues | Read | Receiving `/tomosu` comments (GitHub sends the **Issue comment** event only to apps that can read issues). Nothing is ever written to issues |

**The workflow's permissions** are `contents: read` and `id-token: write`. The job's own
`GITHUB_TOKEN` only reads. Each run gets a **separate installation token from the app service**, for
its own repository only, valid for an hour at most, with only what its step needs:

| Step | Token permissions | Runs from |
|---|---|---|
| scan (pull requests, pushes, rescan, explain) | contents: read, checks: write, pull requests: write | any event but `pull_request_target` and `workflow_run` |
| fix | contents: write, pull requests: write | only `workflow_dispatch`, the run the app starts |

`tomosu app run` never prints a token, and does not read `.env` files or `config.yaml` from the
checkout (a pull request could otherwise change where it sends things).

## Privacy

Your code never leaves the runner. What leaves it:

| To | What |
|---|---|
| GitHub | The findings, in the check run, the comment and the job summary; the fix commit and pull request. All of it stays in your repository |
| The app service | The run's OIDC token (GitHub signs into it the repository, owner, ref, workflow and event), to get the installation token. See [PRIVACY.md](PRIVACY.md#the-github-app-service-app-serve) |
| Tomosu cloud: PRI if merged | For each pull request, with the app's token: the repository's owner/name and the nameless PRI facts of the merge base and the head (rules passed and failed by category, with rule ids replaced by numbers; counts of open findings and files). No code, file names, function names, findings, commits or branch names. Nothing is stored |
| Tomosu cloud: the badge | Only with `publish-badge: true`, on pushes to the default branch: what [badge.md](badge.md#what-is-sent) lists |

The baseline stays in your repository's Actions cache. Details: [PRIVACY.md](PRIVACY.md).

### Turning Tomosu cloud off

To send nothing to Tomosu cloud, add `cloud: false` to the workflow file:

```yaml
jobs:
  tomosu:
    uses: tomosuai/tomosu/.github/workflows/app.yml@v0
    with:
      publish-badge: false
      cloud: false   # no PRI if merged, no badge
```

The workflow then runs `tomosu app run` with `TOMOSU_CLOUD_ENABLED=false`: the pull request comment
leaves out PRI if merged, and the badge is never published or refreshed. Setting
`TOMOSU_CLOUD_ENABLED` in your own workflow's `env:` does not work: GitHub does not pass a caller's
environment to a reusable workflow.

`cloud: false` does not stop the token request to the app service: that is the app itself, which
needs the token to post the check run, the comment and fixes. It carries the run's OIDC token and
the step, nothing else. To stop it, uninstall the app (the workflow then runs in
[plain mode](#pull-requests-from-forks-and-plain-mode)).

## `tomosu app run` reference

`tomosu app run` is what the official workflow runs. It reads the run from GitHub Actions'
environment: `GITHUB_EVENT_NAME`, `GITHUB_EVENT_PATH` (the event payload), `GITHUB_REPOSITORY`,
`GITHUB_SHA`, `GITHUB_REF_NAME`, `GITHUB_STEP_SUMMARY`, `GITHUB_API_URL` and the OIDC request
variables (`ACTIONS_ID_TOKEN_REQUEST_URL`, `ACTIONS_ID_TOKEN_REQUEST_TOKEN`).

```
tomosu app run [flags] [path]      path: the checkout (default .)
```

| Flag | Default | What |
|---|---|---|
| `--baseline FILE` | `.tomosu/baseline.json` | The baseline: written on pushes to the default branch, read on pull requests. The official workflow keeps it outside the checkout, in the runner's temporary folder |
| `--publish-badge` | off | On the default branch, refresh the PRI badge (or publish it the first time, from the official workflow) |
| `--app-url URL` | the build's (`app_url` in `branding.yaml`) | The app service that hands out tokens. Also `TOMOSU_APP_URL`. A placeholder address (`go build`) means plain mode |
| `--api-url URL` | `GITHUB_API_URL`, else `https://api.github.com` | GitHub's REST API (`https://HOST/api/v3` on GitHub Enterprise Server) |
| `--dry-run` | off | Print what would be posted to GitHub and Tomosu cloud, and post nothing. Reads still happen. Works outside GitHub Actions too |
| `--fail-on-new` | off | Exit 1 when a pull request adds problems |
| `--rules DIR` | the signed rules in the build | Rules from a folder or bundle (a badge refuses them) |

| Event | What it does |
|---|---|
| `pull_request` | The [pull request](#what-a-pull-request-gets) flow |
| `push`, `schedule`, or `workflow_dispatch` with no `pr` | A full scan: [baseline, check run, badge](#pushes-to-the-default-branch) |
| `workflow_dispatch` with `command` `rescan`, `fix` or `explain` and a `pr` | The [commands](#fix-all-and-commands-in-pull-requests) |
| `pull_request_target`, `workflow_run` | Nothing: they run with the base repository's rights on behalf of forks |

Exit codes: `0` when the scan ran, whatever it found and whether or not the app was reachable; `1`
with `--fail-on-new` and new problems; `2` when the scan itself could not run (and for invalid
`workflow_dispatch` inputs).

**Self-hosting.** The app service is `tomosu app serve` ([github-app-service.md](github-app-service.md)).
To point the official workflow at your own, build with your `app_url` in `branding.yaml`, or set
`TOMOSU_APP_URL` in the job's environment.
