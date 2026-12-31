# GitHub App service (`tomosu app serve`)

`tomosu app serve` runs the small web service behind a GitHub App whose scans and fixes run in each
repository's **own GitHub Actions runner**. The service never clones, reads or receives code. It
does three things:

1. it receives the app's **webhooks** and remembers which accounts and repositories the app is
   installed on;
2. it hands a workflow run a **short-lived installation token for its own repository only**, with
   only the permissions its step needs, after checking the run's GitHub Actions **OIDC token**;
3. it **starts the work** in the repository: it opens one [setup pull request](#setup-pull-requests)
   that adds the workflow, and starts that workflow when someone with write access clicks
   **Fix all** on a check run or [comments a command](#commands-in-pull-requests) on a pull request.

It is generic and self-hostable: the app, the GitHub address and the OIDC issuer and audience are
all configuration. This is different from [Connect GitHub](github.md), where each engine creates its
own private app with no webhook; the service is for an app installed on many accounts, whose work
happens in their runners.

## Run it

```bash
tomosu app serve \
  --app-id 123456 \
  --private-key-file /run/secrets/github-app.pem \
  --webhook-secret-file /run/secrets/github-webhook-secret \
  --oidc-audience https://app-service.example.com \
  --listen 0.0.0.0:7700
```

Put it behind an HTTPS reverse proxy, and point the app's webhook (in the app's settings on GitHub)
at `https://<your address>/webhook`, with the same webhook secret. The events it needs:

- `installation` and `installation_repositories`: GitHub sends these to every app; they cannot be
  subscribed to or turned off;
- `check_run` (the **Fix all** button): sent automatically to an app with Checks write;
- `issue_comment` (commands in pull requests): subscribe to **Issue comment**, which needs the
  Issues read permission.

`pull_request` and `push` are accepted too, and need nothing from the service.

### Permissions the app needs

Set these in the app's settings on GitHub. Every token the service or a workflow gets is narrowed
further, to one repository and to what that one call or step needs.

| Permission | Access | Why |
|---|---|---|
| Metadata | Read | Required by GitHub; the service also reads a commenter's access level with it |
| Contents | Read and write | The setup pull request's branch and file; in the runner, reading the code and pushing a fix pull request's branch |
| Workflows | Read and write | The setup pull request adds a file under `.github/workflows/`, which GitHub allows only with this permission. Fix pull requests never change workflow files |
| Pull requests | Read and write | Opening the setup pull request; answering commands; in the runner, the review comment and fix pull requests |
| Checks | Read and write | In the runner, the check run, its annotations and its **Fix all** button |
| Actions | Read and write | Starting the workflow (`workflow_dispatch`) for a button or a command |
| Issues | Read | Required to subscribe the app to the **Issue comment** event, which carries `/tomosu` commands. Read only: the service never writes to issues, and adds no reaction to a command |

It stops cleanly on Ctrl-C or SIGTERM: it stops taking requests and lets those in flight finish.

### Flags and environment

Every flag can also be set as `TOMOSU_APP_SERVE_<FLAG>` (for example `TOMOSU_APP_SERVE_OIDC_AUDIENCE`);
a flag on the command line wins. All of them are in `tomosu config init --env`.

| Flag | Environment | Default | What |
|---|---|---|---|
| `--listen` | `TOMOSU_APP_SERVE_LISTEN` | `127.0.0.1:7700` | address to listen on |
| `--app-id` | `TOMOSU_APP_SERVE_APP_ID` | (required) | the GitHub App's numeric id (its client id works too) |
| `--private-key-file` | `TOMOSU_APP_SERVE_PRIVATE_KEY_FILE` | (required) | the app's private key, as GitHub downloaded it (PEM) |
| `--webhook-secret-file` | `TOMOSU_APP_SERVE_WEBHOOK_SECRET_FILE` | (required, or the next row) | file holding the app's webhook secret (a trailing newline is ignored) |
| | `TOMOSU_APP_SERVE_WEBHOOK_SECRET` | | the webhook secret itself, for platforms that pass secrets as variables |
| `--data-dir` | `TOMOSU_DATA_DIR` | `~/.tomosu/data` | where the installations are kept (`<data-dir>/app-service/app.db`) |
| `--github-api` | `TOMOSU_APP_SERVE_GITHUB_API` | `https://api.github.com` | GitHub's REST API; `https://HOST/api/v3` for GitHub Enterprise Server |
| `--oidc-issuer` | `TOMOSU_APP_SERVE_OIDC_ISSUER` | `https://token.actions.githubusercontent.com` | issuer of the workflows' OIDC tokens; `https://HOST/_services/token` for GitHub Enterprise Server |
| `--oidc-audience` | `TOMOSU_APP_SERVE_OIDC_AUDIENCE` | (required) | the audience workflows request their OIDC token for; any token for another audience is refused. Use the service's own address |
| `--trust-proxy` | `TOMOSU_APP_SERVE_TRUST_PROXY` | `false` | behind a reverse proxy that appends the client's address to `X-Forwarded-For`: rate-limit by that address (the last entry) instead of the proxy's |
| `--setup-pr-limit` | `TOMOSU_APP_SERVE_SETUP_PR_LIMIT` | `20` | how many repositories of one installation event get a [setup pull request](#setup-pull-requests); `0` turns setup pull requests off |
| `--workflow-ref` | `TOMOSU_APP_SERVE_WORKFLOW_REF` | `v0` | the tag (or branch, or commit) of the reusable workflow `tomosuai/tomosu/.github/workflows/app.yml` that the added workflow calls |
| `--badge-base-url` | `TOMOSU_APP_SERVE_BADGE_BASE_URL` | (none) | where PRI badges are served (`<url>/badge/OWNER/REPO.svg`, `<url>/report/OWNER/REPO`), for the badge line the setup pull request offers; without it the pull request points to the [badge docs](badge.md) instead |
| `--docs-url` | `TOMOSU_APP_SERVE_DOCS_URL` | (none) | documentation linked from setup pull requests and from replies to commands; without it they name the docs without a link |
| `--events-url` | `TOMOSU_APP_SERVE_EVENTS_URL` | (none: off) | where to send [events](#events) about what the service did; `https://`, or `http://` only to this machine (`localhost`, `127.0.0.1`, `::1`) |
| `--events-token-file` | `TOMOSU_APP_SERVE_EVENTS_TOKEN_FILE` | (required with `--events-url`) | file holding the bearer token sent with the events (a trailing newline is ignored) |

The service **refuses to start** without a webhook secret (it would accept forged webhooks) or an
audience (it would accept a workflow token minted for any other service). With `--events-url` it also
refuses to start without a token file, or with an `http://` address that is not this machine, or with a
user name or password in the address.

## Endpoints

### `POST /webhook`

GitHub's webhooks. The body (at most 25 MiB, GitHub's limit) is checked against
`X-Hub-Signature-256` (HMAC-SHA256 with the webhook secret, compared in constant time) **before**
anything in it is read; a missing or wrong signature is `401`.

| Event | What the service does |
|---|---|
| `ping` | `200` |
| `installation` (`created`, `deleted`, `suspend`, `unsuspend`, `new_permissions_accepted`) | Adds, updates or removes the installation (its id, the account's login, id and type, whether it is suspended) and, when the payload lists them, its repositories |
| `installation_repositories` (`added`, `removed`) | Adds or removes repositories (id and full name). When the event's `repository_selection` differs from the stored one (from all repositories to selected ones GitHub lists none removed), or the installation is new to the service and covers selected repositories, it also queues a fresh list from GitHub (`GET /installation/repositories`), which replaces the stored one |
| `installation` `created`, `installation_repositories` `added` | Also queues [setup pull requests](#setup-pull-requests) for the repositories listed |
| `check_run` `requested_action` | `202`; the **Fix all** button: see [Commands in pull requests](#commands-in-pull-requests) |
| `issue_comment` `created` | `202`; a `/tomosu` command on a pull request: see [Commands in pull requests](#commands-in-pull-requests) |
| `pull_request`, `push` | `202`, nothing else (the workflow in the repository does that work) |
| anything else | `202`, ignored |

Each delivery id (`X-GitHub-Delivery`) is remembered for three days, the time GitHub allows a
redelivery; a delivery seen before is answered `200` and changes nothing, and queues no work.

GitHub expects an answer within 10 seconds, so nothing that calls GitHub back (setup pull requests,
access checks, starting workflows, listing an installation's repositories) runs while the webhook waits. It goes on a small queue (4 workers,
256 waiting); when the queue is full, the work is dropped and logged, and the webhook is still
answered. On Ctrl-C or SIGTERM the service lets queued work finish for up to 30 seconds after the
last request, then cancels what is left.

### `POST /token`

A workflow run asks for a token for its own repository:

```
POST /token
Authorization: Bearer <the run's GitHub Actions OIDC token>
Content-Type: application/json

{"step": "scan"}
```

`step` is `scan` (the default) or `fix`. The answer:

```json
{"token": "ghs_…", "expires_at": "2026-12-30T13:00:00Z", "repository": "acme/shop",
 "permissions": {"checks": "write", "contents": "read", "metadata": "read", "pull_requests": "write"}}
```

| Step | Permissions |
|---|---|
| `scan` | contents: read, checks: write, pull requests: write, metadata: read |
| `fix` | contents: write, pull requests: write, metadata: read; only for a run started by `workflow_dispatch` (the fix workflow the app starts) |

For a pull request run, the service first reads that pull request (the number in the token's `ref`,
`refs/pull/<number>/merge`) with a second installation token for the same repository that can only
read pull requests and metadata, and refuses a pull request from a fork; see [Security
model](#security-model).

Which installation covers the repository comes from the webhooks the service has received. When it has
no record (a webhook was missed while it was down, or a new repository joined an "all repositories"
installation, which GitHub sends no event for), it asks GitHub once with the app's own key. Either way
the token is minted for the one repository id, and GitHub refuses it if the installation does not cover
that repository.

The token is GitHub's own installation token, limited by GitHub to the one repository and those
permissions, and it expires when GitHub says (one hour at most); the service does not extend it,
keep it or log it.

| Answer | When |
|---|---|
| `401` | No OIDC token, or one that fails a check below |
| `403` | The token names no repository; the run was started by `pull_request_target` or `workflow_run`; a `fix` step from any event but `workflow_dispatch`; the app is not installed on the repository; the installation is suspended; the repository's owner is not the installation's account; or a pull request run (`pull_request`, `pull_request_review`, `pull_request_review_comment`) whose pull request is from a fork (or a deleted one), or whose `ref` names no pull request |
| `400` | A body that is not JSON, or an unknown `step` |
| `429` | More than 30 requests a minute (bursts of 10) from one address |
| `502` | GitHub did not issue the token (for example, the installation lacks a permission), could not be asked which installation covers the repository, or could not say whether a pull request run's pull request is from a fork |
| `503` | The OIDC issuer's keys could not be fetched |

A workflow gets a token like this (it needs `permissions: id-token: write`):

```yaml
permissions:
  id-token: write
  contents: read
steps:
  - name: Token from the app service
    run: |
      oidc=$(curl -sSf -H "Authorization: bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" \
        "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=https://app-service.example.com" | jq -r .value)
      token=$(curl -sSf -X POST -H "Authorization: Bearer $oidc" -H "Content-Type: application/json" \
        -d '{"step":"scan"}' https://app-service.example.com/token | jq -r .token)
      echo "::add-mask::$token"
      echo "APP_TOKEN=$token" >> "$GITHUB_ENV"
```

### `GET /healthz`

`200` while the service is up, for load balancers and container health checks.

## Setup pull requests

When the app is installed, or repositories are added to an installation, the service opens one pull
request in each repository that adds the workflow the app runs, `.github/workflows/tomosu.yml`. It
skips a repository that is archived or empty, that already has that file on its default branch, or
that already has an open pull request from a setup branch (`tomosu/setup` or `tomosu/setup-<commit>`). At most `--setup-pr-limit`
repositories (20) of one event are looked at; the rest are logged by name, and their owners can add
the file by hand (below). A suspended installation gets none.

For each repository it:

1. gets a token for that repository only, with contents, workflows and pull requests write;
2. creates the branch `tomosu/setup` from the default branch's head. A branch that is already there
   (left by an earlier, closed setup pull request, say) is never written to: the service creates
   `tomosu/setup-<first 7 characters of the default branch's commit>` instead, and skips the
   repository, with a log line, when that one exists too;
3. adds the file on that branch, in a commit named `Add Tomosu reliability checks`;
4. opens the pull request `Add Tomosu reliability checks` into the default branch.

A setup branch the service has just created is the only branch it ever writes to, and it never
merges anything. Merging
the pull request is the repository owner's choice, and merging it as it is publishes nothing: the
PRI badge stays off (`publish-badge: false`) until the owner sets it to `true` and adds the badge
line to the README, as the pull request's description explains.

The file, with the default branch and `--workflow-ref` filled in. GitHub reads `branches:` as glob
patterns, so any `*`, `?`, `+`, `[`, `]`, `!` or `\` in the default branch's name is escaped with `\`
(a branch `release+1` becomes `"release\\+1"` in the file), and the filter matches that branch only:

```yaml
# .github/workflows/tomosu.yml — added by the Tomosu GitHub App
name: "Tomosu"
on:
  pull_request:
  push:
    branches: ["main"]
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
      publish-badge: false   # set true to publish your PRI badge (see the badge docs)
```

## Commands in pull requests

Once the workflow is on the default branch, people with **write access** to the repository (write,
maintain or admin) can ask for work on a pull request:

| Ask | What happens |
|---|---|
| Click **Fix all** on the Tomosu check run | A pull request with the drop-in fixes for every new finding that has one |
| Comment `/tomosu fix <finding>` | A pull request with that finding's fix |
| Comment `/tomosu fix all` | The same as **Fix all** |
| Comment `/tomosu explain <finding>` | A comment explaining the finding |
| Comment `/tomosu rescan` | The pull request is scanned again at its current head |

A finding id looks like `f-0123456789ab`; the check run lists them. The command must open the
comment's first line. The service starts `tomosu.yml` on the default branch with `workflow_dispatch`
and the inputs `command`, `pr`, `finding` and `requested_by`; the work runs in the repository's own
runner. The service adds no reaction to the comment (that would need issues write, which the app
does not ask for): the run's reply, comment or check run is the answer. Fixes are proposals: each arrives as a new pull request for you
to review, the pull request's own branch is never pushed to, and nothing is merged.

- **No write access:** no response at all.
- **Bots** (including the app itself) are ignored.
- **An unknown command** from someone with write access gets one reply listing the commands.
- **A pull request from a fork:** `fix` gets a reply that fixes can't be pushed to a fork; `explain`
  and `rescan` still run.
- **No `tomosu.yml` on the default branch** (or one that takes no commands): one reply saying so,
  linking `--docs-url` when it is set, once per pull request; later commands on it are only logged.
  The service remembers which pull requests it told in memory (the last 10,000), so a restart can
  lead to one more reply.
- **Fix all** works only on check runs this app created (matched by `--app-id`; a client id is matched
  against the check run's app's client id).

## Events

Off by default. With `--events-url`, the service tells that address what it did, so whoever runs the
app can count installations, setup pull requests, commands and tokens. The address is yours to choose;
the service sends nothing anywhere else.

Events are sent in batches, as `POST <events-url>` with `Authorization: Bearer <the token in
--events-token-file>`, `Content-Type: application/json` and the body `{"events": [...]}`: up to 100
events per request, and whatever is waiting at least every 5 seconds. Each event has exactly these
keys:

```json
{"event": "command.dispatched", "at": "2026-12-30T13:00:00Z", "installation_id": 7,
 "account": {"id": 11, "login": "acme", "type": "Organization"},
 "repository": {"id": 101, "full_name": "acme/shop"}, "pr": 17,
 "detail": {"command": "rescan"}}
```

`installation_id`, `account`, `repository` and `pr` are `null` when they do not apply (or are not
known, as for a token request whose repository the app is not installed on). `account` is the account
the app is installed on, an organization or a personal account (`type` `Organization` or `User`).
`detail` holds only these keys, each when it applies: `step` (`scan` or `fix`), `event_name` (a GitHub
event name), `command` (`fix`, `explain` or `rescan`), `reason` (a `lower_snake_case` code, 40
characters at most) and `count` (a number).

| Event | When | Carries |
|---|---|---|
| `installation.created`, `.deleted`, `.suspended`, `.unsuspended`, `.permissions_accepted` | An `installation` webhook (`created`, `deleted`, `suspend`, `unsuspend`, `new_permissions_accepted`) | The installation and its account; `count`: the repositories the payload lists, when it lists them |
| `repositories.added`, `repositories.removed` | An `installation_repositories` webhook: one event per repository | The installation, its account and the repository |
| `setup_pr.opened` | A [setup pull request](#setup-pull-requests) was opened | The installation, its account, the repository and the pull request number |
| `setup_pr.skipped` | A repository got no setup pull request | As above, without a number; `reason`: `exists` (the workflow is already on the default branch), `open_pr`, `archived`, `disabled`, `empty`, `limit` (past `--setup-pr-limit`), `branch_taken` (both setup branches exist), `suspended`, `error` |
| `command.dispatched` | A comment command started the workflow | The installation, its account, the repository, the pull request and `command` |
| `fix_all.dispatched` | The **Fix all** button started the workflow | The installation, its account, the repository and the pull request |
| `command.refused` | A command or a button press was not run | As above; `command` when it is known, `event_name` (`issue_comment` or `check_run`) and `reason`: `not_writer`, `fork`, `unknown`, `bot`, `workflow_missing`, `workflow_outdated` (the workflow takes no such command), `github_error` |
| `token.issued` | `POST /token` gave a workflow run a token | The installation, its account, the repository from the run's OIDC token, `step` and `event_name` (the run's workflow event) |
| `token.refused` | `POST /token` refused a run with a valid OIDC token | The repository (when the token names one), the installation and account when known, `step`, `event_name` and `reason`: `no_repository`, `refused_event`, `step_event`, `not_installed`, `suspended`, `owner_mismatch`, `fork` (a pull request run from a fork, or one whose `ref` names no pull request), `bad_request`, `store_error`, `github_error` |

A token request whose OIDC token fails a check (`401`), that is rate-limited (`429`) or that arrives
while the issuer's keys are unavailable (`503`) sends no event: nothing in it can be trusted. A
redelivered webhook sends nothing again.

**Never who.** No event names the person who installed the app, commented, pressed a button or
started a workflow: no sender or commenter login, no comment text, no finding id, no token, no
address. The names are in the service's code (`engine/appcontract`), and a test checks that a
sender's login and a comment's words never reach the events.

**It never gets in the way.** Events wait in memory, at most 10,000; when that is full, new events are
dropped and counted. A batch that meets a network error, a `429` or a `5xx` is tried three times in
all, with a pause between tries, and then dropped; any other `4xx` drops it at once. Trouble with the
address is logged at most once a minute, with how many events were lost, and never with the token.
Webhooks and `POST /token` are answered the same whether the address works or not. On Ctrl-C or
SIGTERM, after queued work finishes, what is waiting is sent for up to 5 seconds more; the rest is
dropped. Events are not kept on disk, so a restart loses those not yet sent.

## Security model

- **Code never reaches the service.** Scans and fixes run in the repository owner's runner; the
  service only sees webhooks and OIDC tokens.
- **One repository, one step, one hour.** Every token is minted with `repository_ids` set to the
  run's own repository and only its step's permissions. No token given to a workflow, or used to
  write, is minted for a whole installation: an empty scope is refused before GitHub is asked. The
  one installation-wide token is the service's own, with metadata read only, minted to list an
  installation's repositories when its repository selection changes, and used for that alone.
- **The OIDC token is checked in full** with the standard library: the algorithm must be RS256
  (`none` and HMAC are refused), the key comes from the issuer's published key set (found through
  its `/.well-known/openid-configuration`, cached, fetched again at most once a minute when a token
  names an unknown key, and again once the cached set is an hour old), the issuer must match exactly, the audience must
  include the configured one, and `exp`, `nbf` and `iat` must hold within 60 seconds, for a token
  that lives no longer than an hour.
- **The repository must belong to the installation's account.** The run's `repository_owner_id` must
  be the installation's account id, so a repository that moved to another account gets nothing
  until the app is installed there.
- **Forks get nothing.** By default GitHub gives no OIDC token to workflows run for pull requests
  from forks. A private repository can change that ("Send write tokens to workflows from pull
  requests"), and the OIDC token does not say whether the pull request is from a fork, so for a run
  started by `pull_request`, `pull_request_review` or `pull_request_review_comment` the service reads
  the pull request named in the token's `ref` (`refs/pull/<number>/merge`) and refuses (`403`) one
  whose head is in another repository, or in a deleted one, and a run whose `ref` names no pull
  request. Runs started by `pull_request_target` or `workflow_run` (the base repository's rights on a
  fork's behalf) are refused. Fork pull requests get the plain Action's results only.
- **Suspended installations get nothing.**
- **Webhooks are signed.** Unsigned or wrongly signed webhooks are refused before they are read, and
  replays of a delivery are ignored.
- **The service's own calls are narrow too.** For a setup pull request, a button or a command it mints
  an installation token for that one repository, per kind of call: setup (contents, workflows and pull
  requests write), dispatch (actions write) and reply (pull requests write). It writes only to a
  setup branch it has just created (`tomosu/setup`, or `tomosu/setup-<commit>`), and never merges.
- **What is stored.** `<data-dir>/app-service/app.db` (folder `0700`, files `0600`) holds, for each
  installation: its id, the account's login, id and type, whether it is suspended and whether it
  covers all or selected repositories; the id and full name of each repository it covers; and
  webhook delivery ids for three days. Nothing else: no code, no tokens, no OIDC claims.
- **What is logged.** Event names; for each token request the repository, the installation id, the
  step and the workflow event, and why a request was refused; for each setup pull request, button and
  command, the repository, the pull request number, the command and finding id, and what was done or
  why it was not. Never a token, a comment's text or who asked.
- **What is sent elsewhere.** Nothing, unless `--events-url` is set: then the [events](#events)
  above, to that address only.
