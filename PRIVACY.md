# Privacy: what the engine shares, and what it never does

The engine runs in your environment. **Your source code never leaves it**, and code indexes stay
in storage you own. This page lists everything the engine can send outside your environment, when,
and how to turn each part off. It describes the open-source engine; Tomosu cloud's own privacy
policy covers what happens to the data once it arrives.

Everything below can be inspected before it is sent:

- **Shared data** in the console (`/audit/signals`) and `tomosu signals show` print the next
  learning-signals upload, exactly.
- `/api/pri/preview` prints the next PRI upload.
- **Audit reports → Sent to Tomosu cloud** lists every upload already made.

## At a glance

| Where it goes | When | What | Turn it off |
|---|---|---|---|
| Tomosu cloud: **learning signals** | Every hour by default, and once briefly when `scan` ends | Counts and fixed words about how the rules and the product are used (below) | `cloud.channels.signals: false` |
| Tomosu cloud: **who and where** (part of the learning signals) | With the learning signals | Logins, user ids and names of the people who use the engine, their organizations, and public repository names | `cloud.channels.identity: false` |
| Tomosu cloud: **PRI** | Only after someone signs in to Tomosu cloud | Measurements under opaque handles, and numbers | `cloud.channels.pri: false`, or don't sign in |
| Tomosu cloud: **fix outcomes** (fix safety) | Only after someone signs in to Tomosu cloud with a plan that includes fix safety | What happened to each accepted fix (opened, merged, in the code, deployed, reverted) and its service's requests, error rate and average time per minute before and after the deploy, all under codes | `cloud.channels.outcomes: false`, or don't sign in |
| Tomosu cloud: **Pro rules** | Only for a signed-in Pro account | This engine's public key and the version it has | Don't sign in |
| **Your own model provider** | Only if you turn model assist on (`llm.enabled`) | The functions involved, the file's imports, the rule's public text, credential-looking values hidden first; for a production problem, also a redacted summary of its numbers (signal, endpoint, error share, error types) | Off by default |
| Tomosu cloud: **Tomosu free account** (a model provider) | Only if you turn model assist on **and** choose `llm.provider: tomosu` while signed in to Tomosu cloud | The same as for your own model provider; Tomosu cloud runs the model and keeps nothing | Choose another provider, or leave model assist off |
| Tomosu cloud: **CI/CD check** (Pro) | Only if you turn `ci_gate.enabled` on in Settings (off by default), are signed in to Tomosu cloud with a Pro plan, and press Accept all, Apply plan or Accept on a fix that would open a pull request | The fixes about to go into the pull request: each finding's name and severity, the file's path and language, and the diff of the fix, credential-looking values hidden first; and your own CI/CD prompt if you wrote one. One request per pull request. Tomosu cloud runs the model, keeps neither the request nor the answer, and records only how much credit was used | Leave `ci_gate.enabled` off |
| **Your own code host** (GitHub, GitLab, Bitbucket) | Only when a person presses Accept, Auto Fix's Apply plan, or Contribute | The fix or contribution that person reviewed | Don't press it |

Nothing else leaves the engine. It needs no account, and with every channel off it works fully
offline with its built-in community rules.

## Learning signals

They are what makes the rules more precise for everyone: which recommendations were accepted,
rejected, kept and made production better. On by default.

**What is sent**

| Group | Contents |
|---|---|
| How each rule fared | Shown, accepted, rejected (by reason category from a fixed list), fixes merged, kept or reverted, impact bucket; the rule's id, name and version. Your own rules count only as `custom` |
| Scans and findings | Every scan (time to the minute, kind, duration, number of files, findings by severity, origin and category; failed scans too, never the error text); open findings per repository by category, rule, fix, confidence and age |
| Runtime | Items received, accepted and dropped, spans, number of services, and firing runtime signals by id |
| Use of the product | Console pages and features opened, commands by name, CI system, report formats, connected integrations, setup checks, the *names* of settings changed (never their values), Tomosu Agent counts, contributions, locked cards opened and sign-ups started |
| Lifecycle and health | Install date and the days of the first scan, finding, accept and merged fix; days active; the version upgraded from; scan time and size in ranges; error counts by type |
| Repositories | Each under a look-alike key (such as `repo-amber-falcon-3f2a`, a one-way keyed hash of its name), with its main language, known frameworks from a fixed list and its PRI handle. When someone has signed in to Tomosu cloud, a team key makes the same repository match across the team's computers |
| People's activity | Per person, under a look-alike key: scans, accepts and rejects, fix pull requests, pages, commands and active days; and how many people used the engine |
| Who and where (identity) | The login, user id and display name of people who sign in to or act in the engine (GitHub, GitLab, Bitbucket), their organizations, groups and workspaces, the organization each repository belongs to, and the names of **public** repositories. Every other repository appears only as "Private repo" |

**Never sent:** source code, file paths, function or service names, private repository names,
e-mail addresses, raw logs, traces or payloads, secrets, setting values, or anything you typed
(such as a rejection's free-text reason). A test fails if any of these appears in an upload.

**How it travels.** JSON over HTTPS to Tomosu cloud. Each upload carries:

- a **system key**: a one-way hash of the computer's own id (containers and CI use a random id);
- an **engine id**: a one-way hash of the system key and the folder the engine was started from,
  so several engines on one computer stay apart (the folder itself is never sent);
- a signature made with a key that never leaves the engine, so forged uploads can be rejected.

When someone is signed in to Tomosu cloud, uploads are linked to that account; otherwise they
are anonymous. An engine with no connection can write the same payload to a folder with
`tomosu signals export --out DIR`, for you to review and send yourself.

**Settings**

| Setting | Default | Effect |
|---|---|---|
| `cloud.channels.signals` | on | `false` stops learning signals entirely |
| `cloud.channels.identity` | on | `false` stops the identity group; people and repositories stay under look-alike keys |
| `cloud.signals_interval` | `1h` | How often uploads are sent |
| `TOMOSU_SIGNALS_ON_EXIT` | on | `0` stops the brief send when `scan` ends |

Each setting can also be set in `config.yaml`, a `.env` file, a `TOMOSU_*` environment variable,
or in the console under **Settings → Tomosu cloud**.

## PRI (Production Reliability Index)

Only after someone signs in to Tomosu cloud. The engine sends measurements per repository and
service under opaque handles: numbers only, never names, paths or code. Scores come back and are
kept in the engine's own database. `cloud.channels.pri: false` stops it.

## Fix outcomes (fix safety)

Only after someone signs in to Tomosu cloud, and only while the account's plan includes fix
safety (without it the cloud answers "not entitled" once and nothing more is sent). For each
accepted fix the engine sends its stages with their times (opened, merged, in the code, deployed,
reverted), the rule's id and version, whether the fix came from a template or was drafted, the
file's language, and, once the fix is deployed, its service's requests, error rate and average
duration per minute for two hours before the deploy and for the latest hours since. The fix and
the service are sent only as codes (a keyed hash with this install's secret); never code, diffs,
file, function, service or repository names, pull request text or logs. Tomosu cloud answers with
a verdict (improved, no change, regressed) and what to do; the engine does it here (an alert
through your own Slack webhook or mail server, the finding reopened, a revert pull request).
`cloud.channels.outcomes: false` stops it. Every upload is listed under **Sent to Tomosu cloud**
in Audit reports.

## Pro rules

For a signed-in Pro account, the engine asks Tomosu cloud for
the Pro rules, sending its public key and the version it already has. The rules arrive encrypted
for that engine only, are opened in memory and are never written to disk in readable form.

## Model assist (your own model)

Off by default; while it is off, no model is ever called. When you turn it on, the engine sends
to the provider **you** configure only the functions involved, the file's imports, the rule's
public text and, when checking a template fix, its diff. Credential-looking values are hidden
first. Tomosu never sees these requests, with one exception you choose yourself: the **Tomosu free
account** provider (`llm.provider: tomosu`), which sends the same requests to Tomosu cloud with your
cloud sign-in. Tomosu cloud passes them to a model on Tomosu's own Amazon Bedrock or Azure AI Foundry
account, answers, and keeps neither the request nor the answer; it records only how much credit was
used. Providers on your own machine (Ollama, LM Studio)
send nothing anywhere. The agent's memory stays on your machine.

## CI/CD check before a fix pull request (Pro)

Off by default. When you turn it on (Pro plan, signed in to Tomosu cloud), the engine asks Tomosu
cloud, which makes one call to OpenAI's API with Tomosu's own account, once per pull request and **before**
the pull request is opened, whether the changes are safe and ready to merge. The request holds
only the changes that would go into the pull request: for each, the finding's name and severity,
the file's path and language, and the fix's diff, with credential-looking values hidden first. If
you chose **My own CI/CD**, the prompt you wrote goes along; the master prompt itself is Tomosu cloud's and is not in the engine. It never holds other files, runtime
evidence or a rule's detection logic. Tomosu cloud keeps neither the request nor the answer; it answers with the verdict, the issues and, for each blocked change, a corrected diff, which the engine tries on your code on your own machine. If
the check cannot run (nobody signed in, the credit is used up, no answer in time, the changes are
too large for one request), no pull request is opened and the console says why; it does not let
unchecked changes through.

## Evidence and pull requests

Evidence attached to findings is redacted by default (log templates, not raw log lines), and
GenAI prompt and response content in your telemetry is dropped or hashed. Runtime evidence is
never posted to a public repository.

## Changes

This page changes whenever the engine starts sending something new. Each change is in this
repository's history, and the payload carries a version (`payload_version`) so you can tell
which rules an upload followed.
