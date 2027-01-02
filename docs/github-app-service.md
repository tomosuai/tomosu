# GitHub App service (`tomosu app serve`)

`tomosu app serve` runs the small web service behind a GitHub App whose scans and fixes run in each
repository's **own GitHub Actions runner**. The service never clones, reads or receives code. It
does two things:

1. it receives the app's **webhooks** and remembers which accounts and repositories the app is
   installed on;
2. it hands a workflow run a **short-lived installation token for its own repository only**, with
   only the permissions its step needs, after checking the run's GitHub Actions **OIDC token**.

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
at `https://<your address>/webhook`, with the same webhook secret. Subscribe the app to the
`installation` and `installation_repositories` events (and `pull_request`, `check_run`,
`issue_comment` and `push`, which the service already accepts for later features).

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

The service **refuses to start** without a webhook secret (it would accept forged webhooks) or an
audience (it would accept a workflow token minted for any other service).

## Endpoints

### `POST /webhook`

GitHub's webhooks. The body (at most 25 MiB, GitHub's limit) is checked against
`X-Hub-Signature-256` (HMAC-SHA256 with the webhook secret, compared in constant time) **before**
anything in it is read; a missing or wrong signature is `401`.

| Event | What the service does |
|---|---|
| `ping` | `200` |
| `installation` (`created`, `deleted`, `suspend`, `unsuspend`, `new_permissions_accepted`) | Adds, updates or removes the installation (its id, the account's login, id and type, whether it is suspended) and, when the payload lists them, its repositories |
| `installation_repositories` (`added`, `removed`) | Adds or removes repositories (id and full name) |
| `pull_request`, `check_run`, `issue_comment`, `push` | `202`, nothing else yet (reviews, fix buttons and comment commands come later) |
| anything else | `202`, ignored |

Each delivery id (`X-GitHub-Delivery`) is remembered for three days, the time GitHub allows a
redelivery; a delivery seen before is answered `200` and changes nothing.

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
| `403` | The token names no repository; the run was started by `pull_request_target` or `workflow_run`; a `fix` step from any event but `workflow_dispatch`; the app is not installed on the repository; the installation is suspended; or the repository's owner is not the installation's account |
| `400` | A body that is not JSON, or an unknown `step` |
| `429` | More than 30 requests a minute (bursts of 10) from one address |
| `502` | GitHub did not issue the token (for example, the installation lacks a permission), or could not be asked which installation covers the repository |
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

## Security model

- **Code never reaches the service.** Scans and fixes run in the repository owner's runner; the
  service only sees webhooks and OIDC tokens.
- **One repository, one step, one hour.** Every token is minted with `repository_ids` set to the
  run's own repository and only its step's permissions. A token is never minted for a whole
  installation: an empty scope is refused before GitHub is asked.
- **The OIDC token is checked in full** with the standard library: the algorithm must be RS256
  (`none` and HMAC are refused), the key comes from the issuer's published key set (found through
  its `/.well-known/openid-configuration`, cached, fetched again at most once a minute when a token
  names an unknown key, and again once the cached set is an hour old), the issuer must match exactly, the audience must
  include the configured one, and `exp`, `nbf` and `iat` must hold within 60 seconds, for a token
  that lives no longer than an hour.
- **The repository must belong to the installation's account.** The run's `repository_owner_id` must
  be the installation's account id, so a repository that moved to another account gets nothing
  until the app is installed there.
- **Forks get nothing.** GitHub gives no OIDC token to workflows run for pull requests from forks,
  and runs started by `pull_request_target` or `workflow_run` (the base repository's rights on a fork's behalf) are
  refused. Fork pull requests get the plain Action's results only.
- **Suspended installations get nothing.**
- **Webhooks are signed.** Unsigned or wrongly signed webhooks are refused before they are read, and
  replays of a delivery are ignored.
- **What is stored.** `<data-dir>/app-service/app.db` (folder `0700`, files `0600`) holds, for each
  installation: its id, the account's login, id and type, whether it is suspended and whether it
  covers all or selected repositories; the id and full name of each repository it covers; and
  webhook delivery ids for three days. Nothing else: no code, no tokens, no OIDC claims.
- **What is logged.** Event names; for each token request the repository, the installation id, the
  step and the workflow event, and why a request was refused. Never a token.
