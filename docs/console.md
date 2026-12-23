# The console (local UI)

`tomosu run` serves a web console at `http://localhost:7600` (`--ui`). It needs no account and no cloud connection, and it is bound to localhost by default. Looking needs nothing. **To make changes, unlock the browser once** or **sign in with GitHub** (once GitHub is connected, see [github.md](github.md)):

- **Unlock:** click *Unlock to make changes*, type the start-up key (printed when the engine starts, or set with `TOMOSU_UI_TOKEN` / `--ui-token-file`), and the browser stays unlocked until you lock it (7 days from its last use, 30 at most; restarting the engine keeps it). No form asks for the key again.
- **One-click link:** the engine prints `unlock http://127.0.0.1:7600/unlock/…` when it starts (one use, 15 minutes); `tomosu run --open` opens it for you, and `tomosu unlock-link` makes a new one.
- **First-time setup, no key:** before anyone can sign in (GitHub not connected, no access key yet), opening the console on the computer that runs the engine shows **Set up tomosu**; one click unlocks the browser and goes to *Connect GitHub*. This needs the browser to use a local address (`localhost`, `127.0.0.1`, `[::1]`, or a name you add to `run.console_hosts`), so a web page that points its own name at your computer can't use it. From any other computer, or through a proxy, it is not offered. If the console runs in a container published only on this computer (as in the demo), start the engine with `--local-console` (or `TOMOSU_LOCAL_CONSOLE=true`): your browser can then read without signing in, and first-time setup uses the one-time **unlock** link the engine prints when it starts (`setup.sh` opens it for you). If the link has expired, restart the engine for a new one, or use the start-up key on `/unlock`.
- **Access keys:** *Settings → Access keys* (or `tomosu keys create --name CI`, `keys list`, `keys revoke <id>` on the engine's computer) makes named keys for scripts, CI and installs. A key is shown once, only a scrambled copy (SHA-256) is kept in the engine's state database (`<data-dir>/state/state.db`), and revoking it stops it at once, including in browsers it unlocked. Give each key only what it needs: **read** (look at findings and data), **write** (also accept, reject, scan and open fix pull requests) or **admin** (everything, settings, keys and rule bundles too), and an expiry if it is temporary (`keys create --name CI --scope write --expires 90d`). A browser unlocked with a key can do only what the key can. Keys made before scopes existed are admin keys, and the start-up key is always admin.
- **Keeping stored credentials safe:** sign-in tokens, sessions, the GitHub App's keys and access-key hashes are in `<data-dir>/state/state.db`, which only the engine's user can read; files imported from older versions are renamed `*.migrated`, made private too, and can be deleted once the engine works. Treat backups of the data folder like the credentials they contain: encrypt them and limit who can read them. To cut off access quickly, revoke keys (*Settings → Access keys*), disconnect and reconnect GitHub (signs out everyone signed in with it), or remove access on GitHub, which stops working within a minute.
- **The terminal** can do everything the console does: `tomosu login github|gitlab|bitbucket --engine URL` signs it in through the engine (you check a code in the browser), and commands then act as you. See [parity.md](parity.md) for every action and its command.
- **Scripts and CI** send the start-up key or an access key as `Authorization: Bearer <key>`. Every change is recorded in the operations log with who made it (an access key is recorded by its name).

## Navigation

A menu on the left shows icons only and opens when you point at it. **Keep open** pins it (remembered by your browser). The logo comes from `branding.yaml` (`logo`). The favicon and the light and dark variants are made from that one file, so a rename can swap it.

| Page | What it shows |
|---|---|
| Docs | Opens tomosu.ai/docs in a new tab. |
| Dashboard | Recommended actions until setup is done (connect GitHub, scan a branch, send production data, model assist), then what the engine and your scans did, from the operations log |
| Findings | Grouped by rule: one card per rule with its severity and count, and a row for each place it was found (file and line, repository, branch, and its pull request). Accept and Reject happen in place, with a pop-up. Accepted fixes go into one pull request per repository and branch: the first opens it, later ones are added to it, agent-drafted fixes included. 15 rules per page. |
| Pre-Merge | Scan a branch of your repositories or any public repository, with progress at the bottom right; **Scanned branches** lists every scan as its own row (scanning a branch again adds one; the newest of a branch holds its findings) with its counts, how findings were found, and a **Report** button that opens the PDF report (same as `scan --pdf`; download it from the viewer) |
| Memory | What model assist remembers locally, why, statistics, and a reset |
| Audit reports | Repositories, files, when they were checked, agents run, decisions and changes, and the reliability weakness rate; JSON, text and CSV downloads |
| Runtime (`/runtime`; the console opens here when the engine is running) | Services, endpoints and their links to code, and per service **What to fix**: each production signal traced to its likely cause, with the rule's fix, Tomosu Agent's fix, or guidance. **Report**, after To fix, opens a PDF of the service; it is marked **New** when what to fix changed since you last opened that report in this browser |
| Rules | The rules catalogue, your own rules and their editor, and **+ New rule**: a rule made from a few answers (see below) |
| Agent | Model assist's recent work and the week's digest (see [model-assist.md](model-assist.md)) |
| Contributions | *Rejected findings → your rules* (rejected findings; **Correct the rule** copies the rule into your rules with that code as an example it must not flag), and the contributions you sent and their status |
| Connect | GitHub sign-in, and a link to the OpenTelemetry setup on Setup health (GitLab and Bitbucket: see [integrations.md](integrations.md)) |
| Indexes & storage | Loaded code indexes and where they are pulled from |
| Settings | Every setting, its value and where it came from |
| Setup health | What the engine checked about its setup, with the fix for each gap; OpenTelemetry: whether data is arriving, where to send it and step-by-step instructions |

## How each finding was found

Every finding carries a label saying which of model assist's three cases produced it, on the list, on the finding itself, in `scan`'s output and in SARIF (`route`, `route_label`):

| Label | What it means |
|---|---|
| **Rule Passed with Code Fix** | A rule matched and the fix comes from its check's own template. No model needed. With model assist on it also says whether the model agreed, doubted it, or offered an alternative |
| **Rule updated by Tomosu Agent** | A rule matched but its check has no drop-in fix, so the model drafted one, and the draft passed the same verification a template fix gets |
| **Rule Passed with Guidance** | A rule matched and no change could be made safely. It says whether the model tried and failed, or was never asked |
| **New rule discovered by Tomosu Agent** | No rule matched. The model named the pattern, the engine checked the claim against the indexed facts, and the fix was drafted and verified |
| **Runtime signal** | Seen in production but not linked to any code index, so there is nothing to investigate yet |

The Contributions page is grouped the same way. Only two groups need the user, and only once someone accepts them: **Rule updated by Tomosu Agent** (a rule matched with no ready-made fix and Tomosu Agent drafted one; sending it gives the rule that fix) and **New rule discovered by Tomosu Agent** (no rule matched; send one finding as a candidate rule, or use **By pattern → your rules** to make a rule of your own from every accepted finding of that pattern). **Rule Passed with Code Fix** and **Rule Passed with Guidance** need nothing unless rejected, and a rejected finding of any group appears under **Rejected findings → your rules** with its group shown. When nothing in an Agent group has been accepted yet, the section says how many wait for a decision on the Findings page. Nothing is sent without the usual review and sign-off. The Dashboard's Contributions cards follow the same groups.

The Findings page counts them under **How it was found**, and each count filters the list. The same counts appear per scan on **Pre-Merge**, in the **Audit report** (and its JSON, as `by_route`), and the **Agent** page groups this week's work by the three cases.

## Narrowing what you are looking at

Findings and the Audit report share one **Repository** picker. It lists every repository with how many it would show, and keeps the filters already chosen, so picking a repository after a severity does not widen back to everything. Two things it is careful about:

- Findings that belong to **no repository** — runtime signals with no code index — cannot be shown under one repository's name. While a repository is picked, the picker says how many are hidden.
- A repository with nothing in the view you are on stays in the list, at zero, while it is the one picked, so the control always says what is applied.

With one scanned repository and branch chosen, **What this means for your architecture** comes first: a diagram of the repository worked out from its code (user interface, API and its route groups, the code behind them, databases and other services, build tools and tests) with the open findings on the parts they are in.

- **Today** marks each part's weak points; **With fixes** shows what fixing them adds: ✓ has a drafted code change, ◇ is guidance that needs your design decision. It is a proposal, not a test result.
- Above it, a few sentences say what the findings do to **scalability** and **reliability**. With model assist on, Tomosu Agent writes them during the scan, and a sentence is kept only if it cites findings of that scan and states no number they do not; otherwise they are the most urgent findings in the rules' own words.
- Every finding counts. A plugin or helper that production code imports is part of what runs in production, whatever its folder is called. Build tools and tests are shown under **Build & release**, since they reach production through releases.
- Dotted lines are likely connections the code does not state outright. Hosting, load balancers and replicas are not in the code, so they are not shown.
- Select a part to list only its findings. A scan made before the architecture was recorded asks for a new scan. The map keeps names, paths and line ranges, never code. The PDF report of the scan has the same summary and both diagrams.

Beside it sits **Origin**: any, Pre-merge + Runtime, Runtime, or Pre-merge review. Origin used to be three of the view tabs, which mixed *what state is this finding in* with *where did it come from*; the tabs are the state now (All open, Accepted, Rejected, Resolved signals) and the origin is its own control. Links written before the move still work. A pre-merge finding and a runtime one can each come from a rule or from the model, so origin and the **How it was found** labels are separate questions, and the Audit report crosses them in one table.

On the Audit report the picker moves the figures with the tables: every tile, table and download is that repository's own, never a total for everything under one repository's name. Pre-merge and runtime stay the **view tabs** on Findings (All open, Pre-merge + Runtime, Runtime, Pre-merge review), which the picker combines with rather than repeating.

Accepting findings one at a time opens one pull request each, which for a file with forty findings of the same kind is forty reviews of the same change. Findings offers **one pull request for all of a repository's accepted fixes**: one branch, one commit per finding so a reviewer can drop one without losing the rest, and a record per finding, so each finding's page, the fix-pull-request list and the audit report all show it as before. A fix that no longer applies is left out with its reason rather than failing the rest.

A branch scan runs **on the engine, not in the page**: starting one comes straight back, the scan carries on if you go elsewhere, and a small window at the bottom right of every page shows each scan: what it is doing (downloading, reading the code, running the checks, asking the model) and how far it has got as a percentage, then how many findings it left, with a link to them. One scan per repository and branch at a time. Branch scans index the code in a temporary folder and delete it when the scan ends, so they never become loaded indexes; **Indexes & storage** lists them separately, with the findings they left behind.

Long lists are paged: findings, the agent's recent work, and the audit report's files, scans, agent runs and activity.

## The operations log

Everything the dashboard draws comes from a local log in the data folder (`events/events.db`). `scan`, `fix accept|reject`, `publish` and `run` all write to it. The first time the engine opens it, it is filled from earlier Accept and Reject decisions and model-assist runs. Events are kept for `events_days` (default 365; `TOMOSU_EVENTS_DAYS`). The log stays on the machine; the learning signals sent to Tomosu cloud are counts built from it (see [PRIVACY.md](PRIVACY.md)).

## Dashboard

At the top are the headline figures, one number each: open findings (with a thin red, amber and grey bar for critical, high and low; hover a part for its count, click it to filter), findings seen in production, the share accepted (hover for the accepted and rejected counts), median time to fix, scans and model requests. Below them are these charts:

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
- Most changes apply when the engine restarts. The agent's schedule and daily budget (in the Tomosu Agent section: `llm.runtime_schedule`, `llm.runtime_min_severity`, `llm.runtime_signals`, `llm.max_daily_calls`, `llm.max_daily_tokens`) and `run.ingest` (in the OpenTelemetry section: on or paused) apply at once.
- Each change is recorded with who made it (the optional name field) and the old and new values. Secrets are masked in the record.

## Rules

The catalogue lists shipped rules, your **custom** rules and **proposed** rules (from `rules propose`). You can filter it by origin, category (shown by name, for example *01 · Stability*) or text. Each rule shows how many findings it has produced (**Shown** counts every one, so accepting or rejecting a finding never lowers it), and how many were accepted and rejected. A **report card** at the top sums up the rules matching the filter: how many there are, how many are active, how many have detection and how many are only catalogued, the findings shown, accepted and rejected, the share accepted of those reacted to, the rules with the most findings and the most rejected ones (the first to check for precision).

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

Nothing is sent automatically. Contributions go as a pull request to the rules repository (`contrib.github_repo`), or into a bundle; a contributed rule arrives as `tier: unassigned` and the maintainers set its tier when they merge it. The Contributions page tracks each one (bundle saved, pull request open, merged or closed).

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
- the agent's schedule and today's model budget (for example *every hour · next run 14:00 · 12 of 200 model requests today*), a warning when the budget is used up
- whether taking in OpenTelemetry data is paused, and how much was dropped while paused
- whether a fixed UI token is set
- the operations log
- each configured code host has a token

Each check that is not fine comes with the fix.

## Severity

Every finding is **Critical**, **High** or **Low**, the same in the console, the API, `scan`, SARIF and pull request comments:

- **Critical:** seen in production on code the rules matrix weighs as risky (weight 0.7 or more), or a check weighed 0.9 or more.
- **High:** weight 0.75 or more, or seen in production.
- **Low:** everything else.

On public repositories the pull request comment ranks as if nothing was seen in production, so the severity reveals no runtime data.

## New rule (the rule builder)

**Rules → + New rule** makes a rule from a few answers: its name, category and severity; the functions it looks at and when a call is a problem (without a certain argument, inside a loop, with its result ignored, outside a try block, always, or your own CEL condition); what can go wrong and how to fix it; and one example of code to flag and, optionally, one to leave alone. **Preview and test** shows the rule exactly as it will be saved (the usual `check.yaml`), which lines of your example it flags, and where it would flag your code. **Create rule** saves it as one of your rules in shadow, with your examples as its tests. From the terminal: `tomosu rules create --name … --category 01 --calls requests.post --when missing-arg --arg timeout --risk … --fix … --bad bad.py [--good good.py]`.

Bundle upload and rollback (for air-gapped installs) are not in the menu any more; they are still at `/rules` and in `tomosu rules import|status|rollback`.

## Settings

The Settings page shows the essentials: who may change settings (`run.admins`), your own AI model, **Code indexes** (where they come from: a local folder, Amazon S3, Google Cloud Storage or Azure Blob Storage, with only the chosen storage's fields shown and a **Test connection** button; see [code-indexes.md](code-indexes.md)), where contributions go, and how long history is kept. **All settings** shows every setting with where its value came from.

## PRI: Production Reliability Index

A score from 0 to 100 (**Fragile**, **Good**, **Reliable**) with its eight indices, shown as a banner
on Findings, each service page and the Dashboard (per repository), and as a Runtime column.

![The PRI banner for a repository](images/pri-banner.png)

| | |
|---|---|
| **Needs** | A free Tomosu cloud account: sign up with Google or GitHub (`cloud_url` in `branding.yaml`, or `TOMOSU_CLOUD_URL`). Until then it is locked. |
| **Live** | Updates a few seconds after every Accept, Reject, scan or fix PR change; an accepted fix counts at once (the banner says how many are not merged yet). |
| **Details** | The PRI page shows the score, a score-over-time chart, what it is based on and each index as a card with its own trend line. |
| **Dashboard** | Its second row draws PRI over time, service PRI trends, the PRI now per repository and service (lowest first) and what the score is made of. The engine keeps this history itself, from the scores the cloud returns. |
| **Older repositories** | "PRI unavailable" offers **Rescan**, or **Score past scans** (saved scans scored with their dates, marked as calculated later). |
| **Private** | Only opaque handles and numbers leave the engine; see them at `/api/pri/preview`. |

Auto Fix plans say how many fixes the PRI will count once applied.

![PRI over time and what the score is made of](images/pri-charts.png)

## Fix safety

Every accepted fix is followed after its pull request. What is free and what needs Tomosu cloud:

| Stage | Free, in the engine | With Tomosu cloud |
|---|---|---|
| **Merged** | ✅ | ✅ |
| **In the code** at a later commit (its fix marker is recorded in each code index) | ✅ | ✅ |
| **Deployed** (a running service reports that commit) | ✅ | ✅ |
| **Kept 14 days**, or **reverted** | ✅ | ✅ |
| Following the pull request's **checks** | 🔒 locked | ✅ |
| **Checking production after the deploy** (early access): a fix that made things worse reopens its finding, alerts you on Slack or by email, and offers a revert pull request | 🔒 locked | ✅ |

The timeline is on the finding, in **Fixes in flight** on the Dashboard and from `tomosu fix timeline`.
More: [github.md](github.md). Walkthrough: [`docs/try-it/17-fix-safety.md`](try-it/17-fix-safety.md).

![Fixes in flight on the Dashboard (repository names blurred)](images/fix-safety.png)

## Community Rules and Pro Rules

- **Profile** shows your plan: a Tomosu cloud account is **Pro**; the engine's own GitHub, GitLab or
  Bitbucket sign-in alone is Community.
- **Pro Rules** (under Rules, next to **Community Rules**) lists a Pro account's rules by name and
  what they protect against.
- They arrive from Tomosu cloud as one encrypted package for this engine (no extra program to
  install), are opened in memory only, update daily and work offline until they expire, and how they
  detect is never shown.

![The Community Rules catalogue](images/rules.png)

## Long pages

Long text folds to a few lines with **See more**, and long lists show their first rows with **Show more**, on every page.
