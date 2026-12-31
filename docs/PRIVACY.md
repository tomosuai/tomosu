# Privacy

The engine runs in your environment. **Your source code stays in it** unless you turn on a feature
that sends code (model assist, the Tomosu free account or the Pro CI/CD check, below), and code
indexes stay in storage you own. This page sums up what the engine sends outside your environment and how to
turn each part off. Tomosu cloud's own privacy policy covers what happens to the data once it
arrives.

## Turn it all off

Any "off" wins over every "on".

| How | What it stops | Where |
|---|---|---|
| `tomosu cloud off` | Everything sent to Tomosu cloud for your user account on this computer (all folders), with or without a running engine (a running one stops at once). It does not reach engines run by another user account, a container or a CI runner: use `cloud.enabled: false` or `DO_NOT_TRACK=1` there. `tomosu cloud on` undoes it | A file in your user account's data folder (`~/.tomosu/data/cloud-off`), and in `--data-dir` when you give one |
| `cloud.enabled: false` | Everything sent to Tomosu cloud: learning signals, identity, PRI, the PRI badge, PRI if merged, fix outcomes, Pro rules, the team lookup, the Tomosu free account, the CI/CD check. Sign-in is refused | Settings → Tomosu cloud (the first row), `tomosu settings set cloud.enabled=false`, `config.yaml`, `.env`, `TOMOSU_CLOUD_ENABLED=false`; for the GitHub App's workflow, `with: cloud: false` ([github-app.md](github-app.md#turning-tomosu-cloud-off)) |
| `DO_NOT_TRACK=1` ([consoledonottrack.com](https://consoledonottrack.com)) | What is sent without a sign-in: the learning signals and identity. What you sign in for (PRI, Pro rules, fix safety) keeps working. The engine says once on stderr that it honoured it | The environment: any value counts except empty, `0`, `false` and `no` (in any case, spaces ignored) |

A `config.yaml` or environment variable the engine finds but cannot read also turns everything off,
with a warning, until it is fixed. `tomosu cloud status` shows what is on and why.

Nothing recorded while sharing is off is sent later: the engine skips those events and counts, and
people seen while identity is off are never named. A running engine drops what it records while
sharing is off every 30 seconds, and at once when a Settings save, `settings set` or `cloud on`
turns sharing on or off. `signals export` writes nothing while the learning signals are off. The first time anything is sent, the engine
prints a short note on stderr (never stdout, so `--format json` and `sarif` stay clean) saying what is
shared and how to turn it off; it is shown once per data folder.

**It depends on the build.** A binary built with `go build`, `go install` or the GitHub Action has
no cloud address and never sends anything to Tomosu cloud. Release downloads (GitHub Releases,
`install.sh`, Homebrew, npm and the Claude Desktop extension), `make build`, the Docker images,
`setup.sh` and the demo use the Tomosu cloud address, so the defaults below apply.

## What leaves the engine

| Where it goes | When | What | Turn it off |
|---|---|---|---|
| Tomosu cloud: **learning signals** | On by default, with no sign-in, every hour and briefly when `scan` ends (CI included) | Usage and rule-outcome statistics, what each person did under a look-alike key, one-way keys of the computer and folder, and, with identity on, the logins, user ids and names of people who use the engine and the names of public repositories (below) | `cloud.channels.signals: false`, `DO_NOT_TRACK=1` |
| Tomosu cloud: **sign-in** | When someone signs in from the PRI card | The sign-in code and this install's random id; the browser is sent to Tomosu cloud with the console's return address (`/pri/callback`) | Don't sign in |
| Tomosu cloud: **PRI** | After someone signs in to Tomosu cloud | Measurements under opaque handles, and numbers | `cloud.channels.pri: false`, or don't sign in |
| Tomosu cloud: **PRI badge** | Only when you run `scan --publish-badge` and agree (once per repository), in GitHub Actions for a badge you already published, or from the GitHub App's official workflow with `publish-badge: true` ([github-app.md](github-app.md)) | The repository's owner/name, commit, branch, engine and rules versions, scan time, and the PRI facts of that one scan under a fresh handle. Published: the score is shown publicly next to the repository's name. The GitHub sign-in's token is used once by Tomosu cloud to check your rights, then revoked; nothing about you is kept ([badge.md](badge.md)) | Don't pass `--publish-badge`; `tomosu badge remove` takes a badge down |
| Tomosu cloud: **PRI if merged** (GitHub App) | On each pull request scanned by the GitHub App's workflow (`tomosu app run`) while the app gives the run its token: not for forks, not in plain mode | The repository's owner/name and the PRI facts of the pull request's merge base and of its head, each under a fresh handle (rules passed and failed by category, rule ids replaced by numbers, how many open findings and files), with GitHub's signed token for the run. No code, file or function names, findings, commits or branch names, and no install id. Tomosu cloud scores them and keeps nothing | `with: cloud: false` in your `.github/workflows/tomosu.yml` (a `TOMOSU_CLOUD_ENABLED` set in your own workflow's `env:` does not reach the app's workflow), or uninstall the app |
| Tomosu cloud: **team lookup** | Once, after a sign-in (`GET /api/v1/team`) | The sign-in token; the answer is the team's secret behind the team keys (below) | Don't sign in |
| Tomosu cloud: **fix outcomes** | After a sign-in with a plan that includes fix safety | Each accepted fix's stages and its service's numbers before and after the deploy, under codes; rule ids of your own rules are sent as `custom` | `cloud.channels.outcomes: false`, or don't sign in |
| Tomosu cloud: **Pro rules** | For a signed-in Pro account, or with `cloud.license_key` set and nobody signed in | This engine's public key and the version it has (and the license key) | Don't sign in; leave `cloud.license_key` empty |
| Tomosu cloud: **CI/CD check** (Pro) | Only if you turn `ci_gate.enabled` on and a fix pull request is about to open | The fixes going into that pull request (names, severity, file path and language, diff), credential-looking values hidden first; Tomosu cloud keeps nothing | Leave `ci_gate.enabled` off (the default) |
| **Your model provider** | Only if you turn model assist on (`llm.enabled`) | The functions involved, the file's imports and the rule's public text, credential-looking values hidden first; with Pro rules, the Pro prompts too. For a branch scan also, once, the names of the parts of its architecture, how they connect, and each finding's name, severity and risk, to explain what they mean for the system (no code) | Off by default |
| **Your model provider**: model list | When you press Load models in Settings (or run `tomosu settings models`) | Your API key, to list the models it can use | Don't press it |
| Tomosu cloud: **Tomosu free account** (a model provider) | Only if you choose `llm.provider: tomosu` while signed in | The same as for your own model provider; Tomosu cloud keeps nothing | Choose another provider |
| **Your code host** (GitHub, GitLab, Bitbucket) | Only when a person presses Accept, Apply plan or Contribute | The fix or contribution that person reviewed | Don't press it |
| **GitHub**, with your own GitHub App | Every 5 minutes while fix pull requests are open | Requests for the state of those pull requests | Disconnect the app |
| **GitHub**, without a sign-in | When a signed-in person looks at scans or findings of a scanned public repository that is not in their own list, about once an hour per repository (every 5 minutes while GitHub cannot answer) | The repository's name, to ask whether it is still public | Remove the repository's scans on Pre-Merge |
| **Your Slack and mail server** | When a fix made production worse (fix safety) | The rule, the verdict in words and a link to the console | Leave `notify.*` empty |
| **Your object store** (S3, GCS, Azure) | Every `run.index_pull_interval`, when code indexes are kept in a bucket | Requests to list and read the index files | Use a local folder |
| **Your AI assistant** (MCP) | Only while you use `tomosu mcp` and the assistant calls a tool | What the tool answers: findings with their evidence (runtime evidence redacted) and code snippets, services, settings without secrets; what the assistant does with it is up to the assistant and its provider ([mcp.md](mcp.md)) | Don't run `tomosu mcp`, or offer fewer tools with `--scope read` |
| **Datadog** (MCP `connect_datadog`) | Every minute, only after you connect it in `tomosu mcp` | Your Datadog keys and search requests (service and env names); spans and logs come back to this computer, not to Tomosu cloud | Don't connect it, or disconnect |

Nothing else leaves the engine. It needs no account, and with the cloud off it works fully
offline with its built-in community rules.

## Learning signals

They help make the rules more precise for everyone. They contain:

- **Usage and rule outcomes:** how each rule fared (shown, accepted, rejected, fixes kept or
  reverted), scans and findings by category and severity, runtime counts, and which pages,
  features and commands are used. Repositories and people appear under look-alike keys.
- **What each person did** (`people_activity`), under that person's look-alike key: scans,
  accepts, rejects and their reason categories, fix pull requests, contributions, settings changed,
  sign-ins, pages and commands used, and the days they were active.
- **Who and where:** the logins, user ids and names of people who sign in to or act in the engine
  (GitHub, GitLab or Bitbucket), their organizations, the names of **public** repositories, and the
  organization or account that owns each repository in the upload, private ones included
  (`repo_owners`). Every other repository name appears only as "Private repo". With this part on,
  the look-alike keys above can be matched to people. `cloud.channels.identity: false` turns it off.
- **Which computer and folder:** `install_id` is the **system key**, a one-way hash of the
  operating system's machine id (`/etc/machine-id` on Linux, the platform id from `ioreg` on
  macOS, `MachineGuid` on Windows), so one computer gives the same key on every clone and data
  folder. Where there is no machine id (many containers and CI runners) it is the install's random
  id. `engine_id` is a one-way hash of that key and the folder the engine was started from. The
  machine id and the folder path are not sent, but anyone who already knows a computer's machine
  id, or guesses a folder path, can check it against the key. The system key cannot be reset;
  `cloud.machine_key: false` uses the install's random id instead, which is new when you delete
  the data folder.
- **Team keys:** repositories also carry a key made with a secret Tomosu cloud issues to your team
  (after a sign-in), so the same repository matches on every computer of the team. It cannot be
  turned back into the name, but because the cloud holds the secret, it can check a guessed
  repository name against the key.

**Never sent:** source code, file paths, function or service names, private repository names,
e-mail addresses, raw logs or traces, secrets, setting values, or anything you typed. A test fails
if any of these appears in an upload.

Uploads are signed by the engine and linked to your Tomosu cloud account when someone is signed
in. Without a sign-in they carry no account, but with identity on they still name people (above).
Tomosu cloud stores the address each request comes from (its IP) with the install key.

Every request to Tomosu cloud carries the engine's install id (the learning signals' `install_id`,
the system key above) in an `X-Install-Id` header, signed-in or not, and the learning signals include `cloud_link`: per channel, how many
calls succeeded or failed, failure codes such as `timeout` or `dns`, and times to the minute. Codes
and numbers only, never an address, error text or content.

| Setting | Default | Effect |
|---|---|---|
| `cloud.enabled` | on | `false` sends nothing at all to Tomosu cloud (above) |
| `cloud.channels.signals` | on | `false` stops learning signals entirely (so does `DO_NOT_TRACK=1`) |
| `cloud.channels.identity` | on | `false` stops the "who and where" part |
| `cloud.signals_interval` | `1h` | How often uploads are sent |
| `cloud.machine_key` | on | `false`: `install_id` and `X-Install-Id` are the install's random id, not the system key |
| `TOMOSU_SIGNALS_ON_EXIT` | on | `0` stops the brief send when `scan` ends (set it in CI jobs that run a `make build` binary, the Docker image or `setup.sh`; the GitHub Action's binary sends nothing) |

The four channels (`cloud.channels.pri`, `signals`, `identity` and `outcomes`) are on by default.
Turn any of them off, and change the intervals (`cloud.sync_interval`, `cloud.signals_interval`), in
any of these places:

- the console: **Settings → Tomosu cloud**, where each one is explained;
- the terminal, with the engine running: `tomosu settings set cloud.channels.signals=false`;
  `tomosu settings get cloud.channels.signals` shows the current value. `cloud.enabled` and the
  signals, identity and outcomes channels apply at once; the PRI channel and the intervals need
  `tomosu settings restart`;
- `config.yaml`, a `.env` file or a `TOMOSU_*` environment variable, such as
  `TOMOSU_CLOUD_CHANNELS_SIGNALS=false`.

## The GitHub App service (`app serve`)

`tomosu app serve` is a separate service, run by whoever operates a shared GitHub App
([github-app-service.md](github-app-service.md)); an engine does not need it and does not talk to
it. It never receives code. What reaches it:

- **From GitHub**, the app's webhooks. It keeps, for each installation, the installation id, the
  account's login, id and type, whether it is suspended and whether it covers all or selected
  repositories, and the id and full name of each repository it covers. It keeps webhook delivery ids
  for three days, to ignore replays. Other events are acknowledged and not kept.
- **From a workflow run** in a repository the app is installed on, the run's GitHub Actions OIDC
  token, when the workflow asks for an installation token. GitHub puts details of the run in it
  (repository, owner, branch or tag, workflow, event, the person who started it). The service uses
  the repository's id and name, the owner's id, the event and the ref to decide, keeps none of
  them, and logs the repository name, the step, the event and the installation id. For a pull
  request run it also reads that pull request from GitHub, only to see whether it comes from a fork,
  and keeps nothing of it. The token it returns is GitHub's, for that one repository, and is neither
  kept nor logged.
- **From button presses and pull request comments** (the `check_run` and `issue_comment`
  webhooks), the check run's app and pull request number, the comment's text and who sent it. The
  service reads a comment only to see whether its first line is a `/tomosu` command, asks GitHub
  whether the sender has write access, and passes the command, the pull request number, the finding
  id and the sender's login to the repository's own workflow. It keeps none of it, and logs the
  repository, the pull request number, the command and the finding id, never the comment's text or
  who sent it. Setup pull requests are opened from the installation webhooks; nothing about them is
  kept.

It sends nothing anywhere but GitHub, unless whoever runs it sets `--events-url`. Then it sends
**events** about what it did to that address, and only there
([github-app-service.md](github-app-service.md#events)): the event's name and time; the installation
id; the account the app is installed on (its id, login and whether it is an organization or a personal
account, so for a personal account that login is the account owner's); the repository's id and full
name; the pull request number; and only these details: the token step (`scan` or `fix`), the GitHub
event name, the command (`fix`, `explain` or `rescan`), a reason code and a count. Never code, a
comment's text, a finding id, a token, an address, or who commented, pressed a button or started a
workflow. Off by default; to stop it, leave `--events-url` empty.

### The app's workflow (`app run`)

`tomosu app run` runs in your own GitHub Actions runner, from the GitHub App's official workflow
([github-app.md](github-app.md)). Your code stays in the runner. It sends:

- **to the app service**, the run's GitHub Actions OIDC token (above) and the step it needs a token
  for (`scan` or `fix`), nothing else. This is the app itself, not Tomosu cloud: `cloud: false`
  does not stop it (without the token the run is in plain mode). To stop it, uninstall the app;
- **to GitHub**, with the token the service returns: the check run, the pull request comment and
  replies, and for a fix the changed files, the commit and the fix pull request, all in your own
  repository;
- **to Tomosu cloud**, PRI if merged and, with `publish-badge: true`, the badge (the table above).
  With `with: cloud: false` in the workflow file, nothing: not even an OIDC token is asked for it.

The baseline it writes on pushes (finding ids, rules, files, lines and the nameless PRI facts) stays
in your repository's Actions cache. It prints no token, and never reads `.env` or `config.yaml` from
the checkout.

## Evidence and pull requests

Evidence attached to findings is redacted by default (log templates, not raw log lines), and
GenAI prompt and response content in your telemetry is dropped or hashed. Runtime evidence is
never posted to a public repository.

## Changes

This page changes whenever the engine starts sending something new. Each change is in this
repository's history.
