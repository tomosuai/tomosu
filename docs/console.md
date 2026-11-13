# The console (local UI)

`tomosu run` serves a web console at `http://localhost:7600` (`--ui`). It needs no account and no cloud connection, and it is bound to localhost by default. Looking needs nothing. **Every change needs sign-in with GitHub** (once GitHub is connected, see [github.md](github.md)) **or the machine key** (the UI token printed when the engine starts, or set with `TOMOSU_UI_TOKEN` / `--ui-token-file`). Every change is recorded in the operations log with who made it.

## Navigation

A menu on the left shows icons only and opens when you point at it. **Keep open** pins it (remembered by your browser). The logo comes from `branding.yaml` (`logo`). The favicon and the light and dark variants are made from that one file, so a rename can swap it.

| Page | What it shows |
|---|---|
| Dashboard | What the engine and your scans did, from the operations log |
| Findings | Every open recommendation with labels, reasoning, fixes and Accept / Reject (on every card in the list too) |
| Agent memory | What model assist remembers locally, why, statistics, and a reset |
| Audit reports | Repositories, files, when they were checked, agents run, decisions and changes, and the reliability weakness rate; JSON, text and CSV downloads |
| Runtime | Services, endpoints and their links to code |
| Rules | The rules catalogue, your custom rules and the custom-rule editor |
| Agent | Model assist's recent work and the week's digest (see [model-assist.md](model-assist.md)) |
| Contributions | *Ready to contribute* (rejected findings waiting to become contributions), and the contributions you sent and their status |
| Integrations | GitHub, GitLab and Bitbucket (see [integrations.md](integrations.md)) |
| Indexes & storage | Loaded code indexes and where they are pulled from |
| Settings | Every setting, its value and where it came from |
| Setup health | What the engine checked about its setup, with the fix for each gap |

## The operations log

Everything the dashboard draws comes from a local log in the data folder (`events/events.db`). `scan`, `fix accept|reject`, `publish` and `run` all write to it. The first time the engine opens it, it is filled from earlier Accept and Reject decisions and model-assist runs. Events are kept for `events_days` (default 365; `TOMOSU_EVENTS_DAYS`). The log never leaves the machine.

## Dashboard

At the top are the headline figures: open findings, findings seen in production, accepted and rejected, median time to fix, scans and model requests. Below them are these charts:

- findings over time, by origin label
- accepted and rejected per day
- open and fixed findings, by category and by service
- why findings were rejected
- fixes kept or reverted
- time to fix
- accepted fixes, by source (template, AI-drafted)
- runtime signals firing
- impact of applied fixes
- model requests
- agent outcomes
- code index pulls

There is also a list of recent operations, and the week's agent digest when model assist is on. You can filter by period, repository, service and environment. Every chart has a hover tooltip and a **Table** view. Charts whose data is not measured yet (kept and reverted, and impact, come with feedback tracking) say so instead of showing an empty frame.

## Settings

Every setting is listed with its value and its source: command-line flag, environment variable, `.env`, config file or default. **Validate and save** checks every value first; if one is invalid, nothing is saved.

- Plain settings go into the config file the engine was started with (or `./config.yaml`), and its comments are kept.
- Secrets (model and code-host tokens) go into `.env`, readable by you only, and are never shown again.
- A setting that comes from a real environment variable shows an **environment override** badge. Change it where the engine is started.
- Changes apply when the engine restarts.
- Each change is recorded with who made it (the optional name field) and the old and new values. Secrets are masked in the record.

## Rules

The catalogue lists shipped rules, your **custom** rules and **proposed** rules (from `rules propose`). You can filter it by origin, category or text. Each rule shows how often its findings are shown, accepted and rejected.

- Community and development rules show their full definition. **Pro rules show only their name, risk and fix, never their detection logic.**
- **Customize** copies a rule into your custom rules (`<data-dir>/custom-rules/<id>.custom`). The copy is in shadow and keeps its examples when it has them.
- In the editor:
  - **Test** runs the rule against its examples and against the engine's indexed code, and lists where it matches.
  - **Validate, test and save** saves a new version. A rule must pass its examples before it can be made `active`, and its tier stays `unassigned`.
  - Every save keeps the previous version, and **Roll back** restores any of them.
- Custom rules load into the running engine at once. Shadow rules are evaluated but never shown.

## Contributions

From a rejected finding (a false positive or a wrong fix), or from one of your custom or proposed rules, choose **Contribute**:

1. Review exactly what will be sent: a title, a description and the files (the rule, or the code as a negative example).
2. Edit the files to neutralise them: replace names, URLs and anything specific to your code.
3. Sign off: tick the Developer Certificate of Origin box and give `Name <email>`.
4. Send it as a pull request to the rules repository set in `contrib.repo`, or save it as a bundle you send yourself.

Nothing is sent automatically. **While rule tiers are unassigned, a public repository is refused**: contributions go only to the private rules repository, or into a bundle. The Contributions page tracks each one (bundle saved, pull request open, merged or closed).

The same works from the terminal for your rules:

```bash
tomosu rules contribute <rule-id>                                    # shows exactly what would be sent
tomosu rules contribute <rule-id> --signoff "Ana B <ana@example.com>" --yes   # sends it (or --target bundle)
```

## Setup health

This page checks:

- rules loaded
- code indexes loaded and readable
- telemetry arriving
- load and drops
- index delivery from your bucket
- model assist (on or off, and which model)
- whether a fixed UI token is set
- the operations log
- each configured code host has a token

Each check that is not fine comes with the fix.
