# Connect GitHub (your own GitHub App)

Connecting GitHub lets people **sign in to the console with their GitHub account** instead of typing the start-up key, and makes **Accept open a fix pull request** as the person who clicked it.

## Why your own app

The GitHub App is **created in your GitHub account or organisation, in one click, and owned by you**. Its private key and client secret go straight from GitHub to your engine's data folder. They never pass through tomosu, and tomosu has no app of its own that could reach your repositories. Your code stays where it is: the engine reads it in your environment, and GitHub only receives the pull requests you ask for.

The app:

- asks for **contents: write, pull requests: write, metadata: read**, and nothing else;
- has **no webhook**, so GitHub sends the engine nothing on its own;
- is **private** (only your account or organisation can install it);
- is installed only on the **repositories you choose**.

## Connect from the console

1. Start the engine (`tomosu run`). Unlock the browser with the **start-up key** it prints (on the engine's own computer, first-time setup needs no key).
2. Open **Connect** in the menu (on *Pre-Merge*, **Connect GitHub** takes you there and back), and press **Sign in with GitHub**. It offers two choices:
   - **An organisation**: type its name (from `github.com/NAME`) and press **Connect organisation**.
   - **My personal account**: press **Connect my personal account**.
3. The first time, GitHub shows a new private app for that account. Press **Create GitHub App**.
4. GitHub asks **which repositories** to install it on. Choose them and press **Install & Authorize**.
5. You come back to the page you started from, signed in, with your repositories listed.

People's browsers come back to the address you opened the console at, so open it at the address people use, for example `https://tomosu.internal.example`.

**Each account gets one app, reused.** The engine remembers every app it has connected. Connecting the same organisation or personal account again, after a disconnect or a switch, reuses that app; nothing new is created on GitHub. If an app was deleted on GitHub, the engine notices, forgets it and creates a new one. An app is reused only while the console's address is the one it was created for.

## Connect from the terminal

```bash
tomosu connect github --org acme --console https://tomosu.internal.example
tomosu login github            # opens the browser; --device prints a code for terminals without one
tomosu auth status             # app, who is signed in, and the repositories you can open pull requests on
tomosu logout
tomosu disconnect github       # forget the app's keys on this engine (then delete the app on GitHub)
```

**Acting as you through a running engine** (the same as the console, for every action): `tomosu login github --engine URL` signs this terminal in to that engine instead of this machine. It opens the engine's page, you check the code your terminal shows, and sign in with GitHub; commands with `--engine URL` then act as you (`fix accept --pr`, `fix accept-all`, `scans start --github`, `autofix plan --apply`). `logout --engine URL` ends it. See [parity.md](parity.md).

`connect github` runs a temporary page on this machine (port 7699, `--port` to change it) that sends the app description to GitHub. The keys are kept in the data folder (`--data-dir`, `TOMOSU_DATA_DIR`), so run it with the same data folder as the engine. `login github --device` needs **Device Flow** turned on in the app's settings on GitHub (General → "Enable Device Flow").

## Who may do what

| Action | Who |
|---|---|
| Look at findings, patches, the system map and other data | On the engine's own computer: anyone. From anywhere else: people who are signed in, a browser unlocked with a key, or a request with a key (`run.console_read`, below). People signed in with GitHub, GitLab or Bitbucket see only findings and branch scans of repositories they can open there, plus local code and what branch scans found in public GitHub repositories (checked with GitHub again about once an hour, so a repository made private later is hidden) |
| Accept / reject a finding | People with **write (push) access** to the finding's repository, on the code host they signed in with. A repository that isn't in their list, or that is on another code host, is refused, admins included |
| Findings in local code (a folder scanned from the command line, or a bare `repo` name) | **Admins** |
| Rule edits, contributions | Admins, or people with push access to any connected repository |
| Settings, integrations, connect / disconnect | **Admins**: the logins in `run.admins`; when the list is empty, repository admins on GitHub, or anyone with push access if nobody is an admin |
| Anything, from scripts and CI | The **machine key** (the start-up key, `TOMOSU_UI_TOKEN` or `--ui-token-file`) |

Access is checked against the code host's current answer: before a change, a list older than a minute is read again, so access removed on GitHub, GitLab or Bitbucket stops working within a minute. If the code host can't be reached, the change is refused ("your access could not be checked") rather than allowed on an old list; try again in a moment.

The machine key keeps working after GitHub is connected. Keep it in your CI secrets. Every change records who made it in the operations log (the dashboard's activity list): the GitHub login, or "machine key".

```yaml
# config.yaml
run:
  admins: [ana, ben]          # TOMOSU_RUN_ADMINS=ana,ben
integrations:
  github:
    api: https://github.acme.example/api/v3   # GitHub Enterprise Server only
    web: https://github.acme.example          # only when it does not follow from api
```

## Accept opens a fix pull request

Signed in with GitHub, **Accept** on a finding with a drop-in fix (on its page or in the findings list):

1. reads the file **as it is now on the repository's default branch** and runs the check and its fix template on it again. If the problem is no longer there, it says so and opens nothing. If the fix no longer applies cleanly, it says so instead of forcing it;
2. creates the branch `tomosu/fix-<finding>` from the default branch and commits the fix there, **as you** (the fix is marked in the code);
3. opens a pull request as you, with the risk, the change, the checks the fix passed and a link back to the full reasoning. **No runtime evidence is included when the repository is public**;
4. leaves it open for a person to review and merge. Tomosu never turns on auto-merge, never merges anything itself, never pushes to the default branch and never bypasses branch protection.

Accepting the same finding again shows the pull request that is already open. With the machine key (no sign-in), Accept works as before: you get the change to apply yourself.

The engine checks open fix pull requests on GitHub every 5 minutes with the app's own access, so merges and closes show up without anyone signed in. The **Dashboard → Fix pull requests** section shows how many were opened, merged, still open, closed without merging, the median time to merge, the counts by fix source (template or AI-drafted) and the latest ones. They are kept in the engine's state database (`<data-dir>/state/state.db`).

From the terminal:

```bash
tomosu fix accept --pr <finding-id> [path]                       # from your checkout
tomosu fix accept --pr <finding-id> --engine http://engine:7600  # a finding of a running engine
tomosu fix prs [--refresh] [--json] [--engine URL]               # the pull requests and their status
tomosu fix timeline [<finding-id>] [--engine URL] [--index-dir D] [--json]  # fix safety timeline
```

**Fix safety** (free): after a fix pull request merges, the engine follows it. The fix marker (`# tomosu: <check-id>`) is recorded in every code index CI builds, so the engine sees the fix *in the code* at a later commit, *deployed* when a running service reports a commit that contains it, *kept* 14 days after the merge, or *reverted* when a later index no longer has it. The timeline is on the finding's page, in **Fixes in flight** on the Dashboard, at `GET /api/fixes/timelines` and `GET /api/fixes/<id>/timeline`, and from `fix timeline`. Without `--engine` the command reads this data folder (and `--index-dir`, when given) and cannot see running services. Following the pull request's checks, checking production after the deploy and acting on a regression are part of the paid plan and show as locked (**Unlock to get this feature**, page `/fix-safety`).

**Fix safety after the deploy** (paid, early access): with a Tomosu cloud sign-in whose plan includes fix safety, the engine sends each accepted fix's stages and its service's requests, error rate and average time per minute, two hours before the deploy and then hour by hour while the fix is live, all as codes (never code, names or paths; [PRIVACY.md](PRIVACY.md)). Tomosu cloud answers with a verdict, shown on the timeline's **Production checked after the deploy** step: fixed in production, no change, or regressed. On a regression the finding is open again, an alert goes to your Slack webhook or mail server, and the finding offers **Open a revert pull request**: the fix's own change taken out of the code as it is now, opened as you, merging only once your repository's checks pass (when the lines around the fix changed since, use the Revert button on the fix's pull request). Settings:

| Setting | Default | Effect |
|---|---|---|
| `cloud.channels.outcomes` | on | `false` sends nothing; the paid steps stay locked |
| `fix_safety.auto_revert` | off | On: a fix that regressed gets its revert pull request opened by itself, with your GitHub App. A person still reviews and merges it |
| `notify.slack_webhook` | — | Slack incoming webhook for alerts (secret) |
| `notify.email_to`, `notify.email_from`, `notify.smtp_url` | — | Alert emails through your mail server, `smtp://user:password@host:587` (secret) |

Setup health has a **Fix safety** line. A rule whose fixes held up in production gains confidence; one whose fixes regressed loses some.

## CI/CD check before a fix pull request (Pro)

With a Pro plan, **Settings → CI/CD check** adds a gate in front of every fix pull request: Accept all, Auto Fix's Apply plan, the batch button and a single Accept. Before the pull request is opened, the engine makes **one** request through Tomosu cloud's model and asks whether the changes are safe and ready to merge. It answers with a ready score from 0 to 100. At **70 or more** the pull request opens as usual. Below 70, **no pull request is opened** (no branch, no commit), the findings stay accepted, and the page lists what is wrong and what to change, each with its file and line.

Turn it on in Settings, then choose:

| Mode | What is checked |
|---|---|
| **Tomosu's intelligent CI/CD** (default) | Tomosu's own review: security (injection, secrets, weakened authentication or validation, disabled TLS checks), behaviour (does the change do what its finding says and nothing else), scope and correctness |
| **My own CI/CD** | The same review, plus your prompt: say in your own words what you want checked ("reject any change that touches authentication", "every new network call needs a timeout"). Up to 4,000 characters. The security and safety checks always run; your prompt adds to them and cannot switch them off |

| Setting | Default | Effect |
|---|---|---|
| `ci_gate.enabled` | off | Pro only: turn the check on |
| `ci_gate.mode` | `tomosu` | `tomosu` or `custom` |
| `ci_gate.prompt` | — | Your own CI/CD prompt, used with `custom` |

**After a block you get corrected fixes, not just advice.** The same request that finds the problems also returns a corrected version of each blocked fix. The engine tries each one on your code as it is now (it must apply, still parse and keep every function signature) and shows it under the issue, marked "checked against the file" or "not checked against the file". Nothing is applied until you press **Use the corrected fixes, check again and open the pull request**: it accepts the findings, swaps in the corrected fixes, runs the CI/CD check again on them, and opens the pull request only if they now pass. If they still do not, you get a new banner with the new issues and new corrected fixes. The finding's own page has a **CI/CD check** section with the same, and a switch between the original and the corrected fix. A corrected fix is kept for 30 days and goes away if you reject the finding.

These are read each time, so a change applies at once with no restart. If the check cannot run (nobody signed in to Tomosu cloud, the free credit is used up, no answer in time, or the changes are too large for one request), no pull request is opened and the page says why; turn the check off in Settings to open them without it. What is sent is in [PRIVACY.md](PRIVACY.md).

Fix pull requests always wait for a person to merge them; protect the default branch with required status checks so reviewers see the results first. The code index must name the repository as on GitHub (`owner/name`).

## Pre-Merge: scan a branch

**Pre-Merge** (left menu, under Work) checks any branch of a repository the app is installed on, without CI:

1. Sign in with GitHub and pick a repository (only those the app is installed on and you can open) and a branch.
2. The engine downloads that branch, as you, into a temporary folder on its own machine (at most 300 MB compressed and 100,000 files; links and paths outside the folder are skipped), runs the checks, and **deletes the folder**. The code goes from GitHub to your engine and nowhere else.
3. The findings appear on **Findings**, tagged with the branch, with severities and fixes as usual; the engine keeps only the findings (file names, lines and the few lines each fix changes), in its data folder. Production signals are never joined to them, since production runs your deployed code.
4. **Accept** on a branch finding opens a pull request **into that branch**.

The page lists the scanned branches, one row per scan, newest first, with buttons to scan again or remove a scan. Scanning a branch again adds a row; the newest scan of each branch is the one whose findings are on Findings, and older rows (marked "earlier scan") keep their counts and PDF report as history. The latest 50 branch scans are kept, and on top of them the newest scan of every branch scanned in the last 90 days, so scanning many feature branches never pushes out the only scan of `main`. From a terminal, `tomosu scan --github owner/name --branch feature/x` does the same with your `login github` sign-in and prints the report (text, JSON or SARIF) like any scan.

## How the connection keeps your code yours

Connecting GitHub lets your team sign in with their GitHub accounts, and lets **Accept** open a pull request with the fix. GitLab and Bitbucket work the same way with your own OAuth application: its secret stays in the engine's data folder, people act as themselves, and only findings are kept.

- **It is your app, not ours.** *Connect GitHub* sends you to GitHub to create a small, private app in your own account or organisation. Its keys go straight to your engine and are kept in one file only the engine can read; we never see them. You choose which repositories it may use, and can change that or delete the app at any time.
- **It works from your engine.** Accept fetches the one file it is fixing; **Pre-Merge** (scan a branch) downloads that branch to a temporary folder and deletes it when the scan ends. Only findings and a pull request number are kept. How code and data are handled is described in [PRIVACY.md](PRIVACY.md).
- **People make the changes.** A pull request is opened as whoever clicked Accept, only if they have write access, never straight to your main branch, and it merges only after your own checks and reviews pass. Fix pull requests on public repositories never mention what was seen in production.
- **Easy to undo.** *Disconnect* (or `tomosu disconnect github`) deletes the keys; deleting the app on GitHub removes its access entirely.

## Security notes

- Sign-in uses GitHub's OAuth web flow with a one-time `state` value. The session is a random value in an `HttpOnly`, `SameSite=Lax` cookie, it lasts 7 days from its last use (30 days at most), or until you sign out. Sessions are kept in the engine's state database (`<data-dir>/state/state.db`, readable by the engine's user only), so restarting or rebuilding the engine does not sign anyone out. A GitHub session belongs to the app it was signed in with, and a browser unlocked with the start-up key stays unlocked only while that key is the same.
- Every change from a signed-in browser also needs a CSRF value that the page adds by itself.
- Sign-in tokens (the console's and the terminal's), the app's keys and those of apps connected before are all in the engine's state database, `<data-dir>/state/state.db`, which only the engine's user can read.
- Reading needs sign-in from other computers. `run.console_read` decides: `auto` (the default) lets a browser on the engine's own computer (or a console published only to it, `--local-console`) read freely, and everyone else signs in, unlocks the browser, or sends a key; `sign-in` asks everyone; `open` lets anyone who can reach the console read, as older versions did. A request that comes through a proxy (it carries `X-Forwarded-For`, `Forwarded` or `X-Real-IP`) counts as another computer. Sign-in pages, `/api/auth/me`, `/api/health` and `/api/runtime/status` stay open, so health checks keep working. Scripts that read the API from another computer send a key: `Authorization: Bearer <key>` (an access key from Settings → Access keys, or the start-up key).
- Serve the console over HTTPS when it is not on localhost. Cookies are marked `Secure` behind HTTPS, including behind a proxy that sets `X-Forwarded-Proto: https`.

GitLab and Bitbucket keep using tokens for now (see [integrations](integrations.md)).

## A shared GitHub App whose work runs in Actions (`app serve`)

Connect GitHub gives each engine its own private app. For one app installed on many accounts, whose
scans and fixes run in each repository's own GitHub Actions runner, `tomosu app serve` runs the
service behind it: it receives the app's webhooks and hands each workflow run a short-lived token
for its own repository only, after checking the run's OIDC token. The service never sees code. See
[github-app-service.md](github-app-service.md).

## If GitHub does not show your organisation or its repositories

The app is **private**, and GitHub only lets a private app be installed on the account that created it:

- **Created for an organisation** (`connect github --org ORG`, or *Connect organisation* in the console): it can be installed on that organisation's repositories, including private ones. You need to be an owner of the organisation, or an owner approves the request.
- **Created in your personal account** (*Connect my personal account*): it can only be installed on your own repositories. Your organisations don't appear in the list.

To use an organisation's repositories while a personal account is connected, press **Disconnect** in the GitHub box, then **Sign in with GitHub → Connect organisation**. Switching back later is one click (**Continue with** the account), with no new app.

The GitHub box is on *Connect* and *Connect GitHub*. *Pre-Merge* has no box of its own: signed out, it links to Connect, which brings you back; signed in, it lists your repositories with a **Scan** button (the default branch unless you choose another). It shows who is signed in, how many repositories (and how many private) they can use, and on one line which account is connected. The repository list is read again from GitHub while you're signed in, so repositories you add show up without signing in again.

**Installing also signs you in.** The app asks GitHub to authorise the person who installs it, so choosing repositories and signing in to the console happen in one step. Apps created before 2026-11-13 don't do this yet. To turn it on, tick *Request user authorization (OAuth) during installation* in the app's settings on GitHub, or simply click **Sign in with GitHub** once.

**Add or remove repositories** opens GitHub's own page, which sends you back to the page you came from. Open it in a browser where you're signed in to GitHub; if you aren't, GitHub asks you to sign in first. Pick *Only select repositories* to tick private repositories one by one. Back in the console, **Sign in with GitHub** asks you to authorise the app only the first time.

**Coming back to the console.** After you install the app or change its repositories, GitHub sends you back to the page you started from. Apps created before 2026-11-13 come back only after the first install, not after later changes. To fix that, tick *Redirect on update* in the app's settings on GitHub, or simply close GitHub's tab and reload the console.

**Disconnecting.** In the GitHub box, admins have one **Disconnect** button. After it, the pages show nothing about the old connection, only **Sign in with GitHub**. That offers **Continue with** each account connected before, plus a new organisation or personal account. Disconnecting signs people out of GitHub on this engine and stops fix pull requests until an app is connected again. Findings, scans and settings are kept. Connecting the same app again signs people back in. The browser that disconnected stays able to make changes, so it can connect again at once. From a terminal: `tomosu disconnect github`, then `tomosu connect github [--org ORG]`.

**Accept and reject while signed out.** With GitHub connected, pressing Accept or Reject while signed out takes you to GitHub's sign-in and back to the same page. GitHub doesn't ask again someone who has signed in before, so this is one quick round trip.
