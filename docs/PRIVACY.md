# Privacy

The engine runs in your environment. **Your source code never leaves it**, and code indexes stay
in storage you own. This page sums up what the engine sends outside your environment and how to
turn each part off. Tomosu cloud's own privacy policy covers what happens to the data once it
arrives.

## What leaves the engine

| Where it goes | When | What | Turn it off |
|---|---|---|---|
| Tomosu cloud: **learning signals** | On by default, every hour and briefly when `scan` ends | Usage and rule-outcome statistics, and the logins of people who use the engine and the names of public repositories (below) | `cloud.channels.signals: false` |
| Tomosu cloud: **PRI** | After someone signs in to Tomosu cloud | Measurements under opaque handles, and numbers | `cloud.channels.pri: false`, or don't sign in |
| Tomosu cloud: **fix outcomes** | After a sign-in with a plan that includes fix safety | Each accepted fix's stages and its service's numbers before and after the deploy, under codes | `cloud.channels.outcomes: false`, or don't sign in |
| Tomosu cloud: **Pro rules** | For a signed-in Pro account | This engine's public key and the version it has | Don't sign in |
| Tomosu cloud: **CI/CD check** (Pro) | Only if you turn `ci_gate.enabled` on and a fix pull request is about to open | The fixes going into that pull request (names, severity, file path and language, diff), credential-looking values hidden first; Tomosu cloud keeps nothing | Leave `ci_gate.enabled` off (the default) |
| **Your model provider** | Only if you turn model assist on (`llm.enabled`) | The functions involved, the file's imports and the rule's public text, credential-looking values hidden first | Off by default |
| Tomosu cloud: **Tomosu free account** (a model provider) | Only if you choose `llm.provider: tomosu` while signed in | The same as for your own model provider; Tomosu cloud keeps nothing | Choose another provider |
| **Your code host** (GitHub, GitLab, Bitbucket) | Only when a person presses Accept, Apply plan or Contribute | The fix or contribution that person reviewed | Don't press it |

Nothing else leaves the engine. It needs no account, and with every channel off it works fully
offline with its built-in community rules.

## Learning signals

They help make the rules more precise for everyone. They contain:

- **Usage and rule outcomes:** how each rule fared (shown, accepted, rejected, fixes kept or
  reverted), scans and findings by category and severity, runtime counts, and which pages,
  features and commands are used. Repositories and people appear under look-alike keys.
- **Who and where:** the logins, user ids and names of people who sign in to or act in the engine,
  their organizations, and the names of **public** repositories. Every other repository appears
  only as "Private repo". `cloud.channels.identity: false` turns this part off.

**Never sent:** source code, file paths, function or service names, private repository names,
e-mail addresses, raw logs or traces, secrets, setting values, or anything you typed. A test fails
if any of these appears in an upload.

Uploads are signed by the engine and linked to your Tomosu cloud account when someone is signed
in; otherwise they are anonymous.

Every request to Tomosu cloud carries the engine's install id (the learning signals' `install_id`)
in an `X-Install-Id` header, and the learning signals include `cloud_link`: per channel, how many
calls succeeded or failed, failure codes such as `timeout` or `dns`, and times to the minute. Codes
and numbers only, never an address, error text or content.

| Setting | Default | Effect |
|---|---|---|
| `cloud.channels.signals` | on | `false` stops learning signals entirely |
| `cloud.channels.identity` | on | `false` stops the "who and where" part |
| `cloud.signals_interval` | `1h` | How often uploads are sent |
| `TOMOSU_SIGNALS_ON_EXIT` | on | `0` stops the brief send when `scan` ends |

The four channels (`cloud.channels.pri`, `signals`, `identity` and `outcomes`) are on by default and
are turned off from the terminal, not the console: `tomosu settings set cloud.channels.signals=false`
(then `tomosu settings restart`), or in `config.yaml`, a `.env` file or a `TOMOSU_*` environment
variable. The console does not list them; `tomosu settings get cloud.channels.signals` shows the
current value. The intervals (`cloud.sync_interval`, `cloud.signals_interval`) are set the same way.

## Evidence and pull requests

Evidence attached to findings is redacted by default (log templates, not raw log lines), and
GenAI prompt and response content in your telemetry is dropped or hashed. Runtime evidence is
never posted to a public repository.

## Changes

This page changes whenever the engine starts sending something new. Each change is in this
repository's history.
