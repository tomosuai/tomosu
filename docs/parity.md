# Every feature, in the terminal and in the console

Everything the product does can be done from the command line and from the web console. A test (`TestEveryFeatureInTerminalAndConsole`) checks every row on each change: the command is in the help, the page loads from a running engine, and this table lists both.

Commands that read a running engine take `--engine http://host:7600` (or `TOMOSU_ENGINE`); changes through an engine need the start-up key (`--token`) or, in the console, sign-in with GitHub.

| Feature | Terminal | Console | Notes |
|---|---|---|---|
| Findings and reasoning | `explain <finding-id>` | `/findings` | Every finding with its origin label, evidence, fix and step-by-step reasoning. |
| Pre-merge scan | `scan` | `/findings?view=pre-merge` | Problems in the code, before it merges. |
| Pre-Merge: scan a branch on GitHub | `scan --github` | `/scan` | Any branch of a repository your GitHub App is installed on; downloaded to a temporary folder, scanned, deleted. |
| Scan a public repository | `--public` (with `scan --github owner/name`) | `/scan` | No GitHub App or sign-in; the console shows progress at the bottom right. |
| PDF report of a scan | `scan --pdf` | `/scan` | Scanned branches → **Report**: open a PDF with a summary and charts, the problem categories, the pattern detectors that fired, the findings, the recommended fixes in four groups (rule fix, fix drafted by Tomosu Agent, guidance only, found by Tomosu Agent), and an appendix on how the rules decide. Pro detection logic is never included. |
| PDF report of a service in production | `runtime --pdf` | `/runtime` | Runtime → **Report**, after **To fix** (terminal: `runtime --pdf <file> --service <name>`): open a PDF of what production shows on the service over the last 15 minutes (traffic, versions, code index) and every recommendation carrying its evidence, grouped like the scan report. The button is marked **New** when what to fix changed since that browser last opened the report. Evidence is redacted; Pro detection logic is never included. |
| Accept and Reject | `fix accept|reject` | `/findings` | On every finding, in the list and on its page. |
| Fix pull request on Accept | `fix accept --pr` | `/findings` | Signed in with GitHub: a pull request with the fix, as you, with auto-merge. |
| Fix pull requests and their status | `fix prs` | `/dashboard` | Opened, merged, open, closed; time to merge; by fix source. |
| Fix safety timeline | `fix timeline` | `/dashboard` | Each accepted fix: merged, in the code, deployed, kept or reverted (also on each finding). |
| Production Context Graph | `graph` | `/graph` | Code and production connected; export as JSON, GraphML or Cypher. |
| AI-drafted fix with your own model | `fix draft` | `/findings` | Off unless you configure your own provider. |
| Dashboard numbers | `audit` | `/dashboard` | The terminal gets the same numbers as an audit report (text, JSON or CSV). |
| Audit report | `audit` | `/audit` | Repositories, files, when they were checked, agents run, reliability weakness rate, decisions and changes. |
| Agent work and weekly digest | `digest` | `/agent` | What model assist did this week. |
| Agent memory: what, why, how much | `memory stats` | `/memory` | What is remembered locally, why, and statistics. |
| Delete agent memory | `memory reset` | `/memory` | Model assist starts again from nothing. |
| Rejected findings → your rules | `contrib queue` | `/contributions` | Rejected findings that can make a rule more precise (**Correct the rule**). |
| Contribute a rejected finding | `rules contribute finding:<id>` | `/contributions` | You see and edit exactly what is sent; DCO sign-off. |
| Auto Contribute | `rules contribute --all --engine URL` | `/contributions` | A plan of everything not yet sent (send, merge duplicates, leave out with a reason); Apply plan opens one pull request to `contributions/` as you, or GitHub links without a GitHub sign-in. |
| Learning signals | `signals show`, `signals export --out DIR` | `/audit/signals` | Exactly what the next anonymous upload holds; on by default, `cloud.channels.signals` turns it off. |
| Contribute your own rule | `rules contribute <rule-id>` | `/rules/catalog` | Custom and proposed rules. |
| Rules catalogue | `rules stats` | `/rules/catalog` | Every check, its status and scorecard. |
| Write and test a rule | `rules new|test|try` | `/rules/catalog` | Scaffold, run on its examples and on your code. |
| Create a rule from a few answers | `rules create` | `/rules/new` | Name, functions, when they are a problem, the fix and two examples; written in the usual rule format, tested, saved in shadow. |
| Access keys for scripts, CI and installs | `keys create|list|revoke` | `/settings/keys` | Named keys an admin creates; each is shown once, can be revoked at any time, and is recorded in the activity log. |
| Unlock the console for changes | `unlock-link` | `/unlock` | Type the start-up key or an access key once, or open the one-time link printed at start; or sign in with GitHub. Before anyone can sign in, the engine's own computer can start first-time setup with no key. |
| Install, check and roll back rule bundles | `rules import|status|rollback` | `/rules` | Signed bundles for air-gapped installs. Not in the menu: open `/rules` directly, or use the commands. |
| Settings | `config init|check` | `/settings` | Also `.env` and `TOMOSU_*` variables. |
| Code hosts: comments and reports | `publish` | `/integrations` | GitHub, GitLab and Bitbucket. |
| Code indexes | `index push|pull` | `/indexes` | Built in CI, delivered through your own storage. |
| Setup health | `health` | `/health` | What is missing and the exact fix. |
| Production services | `runtime` | `/` | Services, endpoints and signals from OpenTelemetry. |
| Connect GitHub | `connect github` | `/connect/github` | Your own GitHub App, in one click. |
| Sign in with GitHub | `login github` | `/connect/github` | Instead of the start-up key. |
| Who is signed in | `auth status` | `/connect/github` | And the repositories you can open pull requests on. |
