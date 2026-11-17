# Try-it guides

Step-by-step guides to see each part of the product working on your own computer. They assume no programming knowledge. Each one is checked automatically on a fresh machine for every change.

| Guide | What it shows | Since |
|---|---|---|
| [Production data linked to code](01-live-linking.md) | A demo shop's live OpenTelemetry data in the engine, with every endpoint and log line linked to the function behind it | Milestone 3 |
| [Problems spotted in production](02-runtime-findings.md) | The rules matrix's runtime signals firing on the demo's live data, each traced to the function that causes it | Milestone 4 |
| [Code and production together, with ready fixes](03-fixes-and-labels.md) | The three labels, ready-made code changes with their safety checks, the step-by-step reasoning, and Accept / Reject | Milestone 5 |
| [Code indexes delivered through your own storage](04-code-indexes.md) | A CI step building a code index and uploading it to a private bucket, and the engine picking it up by itself, verified, with no restart | Indexer coverage and batch delivery |
| [Model assist](05-model-assist.md) | A model (a practice one, or your own) confirming or doubting the rules' findings, drafting fixes that pass the same checks, and spotting a problem no rule covers, without changing what the rules found | Model assist, agents and evals |
| [The console](06-console.md) | The left menu, the dashboard, settings, the rules editor, GitHub and turning a rejected finding into a contribution | Console and integrations |
| [Sign in with GitHub](07-connect-github.md) | Creating your own GitHub App in one click, signing in with GitHub instead of a key, and write access to a repository deciding who may accept or reject its findings | Connect GitHub |
| [Accept opens a fix pull request](08-accept-opens-a-pull-request.md) | Accept and Reject on every finding in the list; Accept opening a pull request as you with auto-merge; the dashboard counting fix pull requests | Fix pull requests |
| [Rejected findings → your rules, Agent memory and Audit reports](09-contribute-memory-audit.md) | Rejected findings that can make their rule more precise; what the agent remembers, why, and statistics; audit reports by repository and file with the reliability weakness rate; the same from the terminal | Contributions queue, memory and audit |
| [The easier console](10-easier-console.md) | Unlocking once instead of typing a key, severity on every finding, small accept/reject buttons, pages for long lists, rule names on the dashboard, essential settings, and making a rule from a few answers | Easier console |
| [Scan any branch](11-scan-a-branch.md) | Picking a repository and branch, scanning it in seconds (code downloaded to a temporary folder and deleted), and a fix pull request into that branch | Pre-Merge |
| [Set up without a key](12-setup-without-a-key.md) | One-click setup on your own computer with no key, then named access keys for scripts and installs, made and revoked in the console or the terminal | Setup and access keys |
| [Public repositories, progress, OpenTelemetry, theme](13-public-repos-otel-theme.md) | Scanning any public repository with no setup, a progress window for every scan, the OpenTelemetry part of Integrations, and a System / Light / Dark switch | Public scans, progress, runtime connection, appearance |
| [Auto Fix and the "Why" cards](14-auto-fix.md) | A confidence score on every finding, Tomosu Agent deciding a whole repository's findings for you to apply with one click, Reset filters, and the reasoning as small cards | Auto Fix |
| [PRI preview, GitLab and Bitbucket](15-pri-gitlab-bitbucket.md) | A locked PRI card on Findings, services and Runtime; signing in with GitLab or Bitbucket to scan and open merge or pull requests; the agent's week as cards | PRI, GitLab, Bitbucket |
| [The Production Context Graph](18-context-graph.md) | How code and production connect, on one page: functions, endpoints, services, dependencies and findings; exports for your own tools; the paid layers shown locked | Context graph |
| [Profile, Pro rules and the PRI banner](19-profile-pro-rules-pri.md) | Your plan, the Pro rules in use, the PRI as a strip of all its indices, and PRI for repositories scanned before sign-up | Profile, Pro rules |
| [Learning signals](20-learning-signals.md) | The anonymous counts this engine shares with Tomosu cloud, exactly as sent, with look-alike names instead of real ones, and how to turn them off | Shared data |
| [Fix safety](17-fix-safety.md) | Following an accepted fix after its pull request: merged, in the code, deployed, kept 14 days or reverted, on the finding, the Dashboard and from the terminal; the paid steps shown locked | Fix safety |
| [Unlock the PRI](16-unlock-pri.md) | Sign up with Google or GitHub from the PRI card, watch it unlock with a real score, see exactly what is sent, and sign out | PRI, Tomosu cloud |

Later milestones add guides here: the full demo, including applying a fix and watching the problem go away (6), and a real open-source project.
