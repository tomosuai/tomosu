# Scenario: pre-merge and runtime end to end, in the console

This is the same scenario as [e2e-pm-runtime.md](e2e-pm-runtime.md), done from the console. It covers a sample full-stack app, from a first scan of its code to a production incident and back to a merged fix. The terminal appears only where something has to run outside the console: starting the engine, your app's and Collector's configuration, and building code indexes in CI.

Every step says who does what, and where:

| Label | Meaning |
|---|---|
| 🖱️ **You do, in the console** | Clicks in the Tomosu console (`http://<engine>:7600`) |
| ⌨️ **You do, outside the console** | A command, a CI workflow or a configuration file. The console can't do these for you |
| ⚙️ **Tomosu does** | The engine, or the GitHub Action, on its own |
| 👀 **You see** | Where the result appears |

**The sample app:** `acme/shop` on GitHub. It has a React front end and a Python API (FastAPI) that runs in production as the service `shop-api`. The API uses PostgreSQL and calls an external payments service over HTTP.

---

## Part 1: one-time setup

Usually done once, by a platform or SRE engineer.

### 1. Start the engine

⌨️ **You do, outside the console:** start the engine where it can receive telemetry and pull code indexes:

```bash
tomosu run --listen 0.0.0.0 --data-dir /var/lib/tomosu --index-source s3://acme-tomosu/shop
```

It receives telemetry on ports 4317 and 4318 and serves the console on 7600. In a container, add `--local-console`, so your own browser counts as "on the engine's computer". The demo does this: `docker compose -f demo/docker-compose.yml up -d`.

🖱️ **You do, in the console:** open `http://localhost:7600`.
- **On the engine's own computer, engine installed directly:** first-time setup shows **Set up Tomosu**. One click unlocks the browser and takes you to Connect.
- **In a container (the demo):** open the one-time unlock link the engine printed (`docker compose -f demo/docker-compose.yml logs engine | grep unlock`). A published container port never gets the one-click setup, so an exposed port cannot hand out an admin session.
- **From another computer:** click **Unlock to make changes** and type the start-up key the engine printed, or open the one-time unlock link it printed.

👀 **You see:** the **Dashboard**, with **Recommended actions** for what is left to set up.

### 2. Connect GitHub

🖱️ **You do, in the console:**
1. Open **Connect** → **Sign in with GitHub**.
2. Choose **An organisation** (type `acme`) or **My personal account**.
3. On GitHub, press **Create GitHub App**. The app is created in your account and owned by you.
4. Choose the repositories (`acme/shop`) and press **Install & Authorize**.

⚙️ **Tomosu does:** keeps the app's keys in its own data folder. From now on, people sign in with GitHub, and **Accept** opens fix pull requests in their name.

👀 **You see:** Connect says you're signed in, with your repositories listed. **Pre-Merge** lists them too.

### 3. Turn on Tomosu Agent (optional)

🖱️ **You do, in the console:**
1. Open **Settings**, and in the model assist settings choose the provider (Anthropic or OpenAI) and the model.
2. Paste your key into its write-only field and **Save**.
3. Press **Restart now** on the bar that appears.

⚙️ **Tomosu does:** restarts in place, with nobody signed out. Your code goes only to your own provider, with likely secrets removed first.

👀 **You see:** Setup health checks the key and the model. **Pre-Merge** now offers **Ask Tomosu Agent about these findings**.

Without a key, everything below still works, using the rules alone.

### 4. Send production data

🖱️ **You do, in the console:** open **Setup health** → **How to receive your data**. It is filled in with this engine's own address and ports, for the way the engine runs (on a computer, in Docker or in Kubernetes).

⌨️ **You do, outside the console:** copy two things from that page:
- **Into your app's deployment:**
  ```bash
  OTEL_SERVICE_NAME=shop-api
  OTEL_RESOURCE_ATTRIBUTES=service.version=<git commit>,deployment.environment.name=prod
  ```
  plus OpenTelemetry auto-instrumentation if the app has none yet. The code examples per language are in [e2e-pm-runtime.md, Part 1 step 3](e2e-pm-runtime.md#3-add-opentelemetry-to-the-app).
- **Into the Collector you already run:** the extra `otlp/tomosu` exporter, with its safe settings.

⚙️ **Tomosu does:** receives a copy of the telemetry. With the safe settings, a slow or stopped engine never affects your app or your current backend.

👀 **You see:** Setup health changes from **Waiting for data** to **Receiving data**, with counts of spans, metric points, log records and services. It refreshes by itself.

### 5. Build code indexes on every merge

⌨️ **You do, outside the console:** add the GitHub Action's two workflows to `acme/shop`. The full files are in [e2e-pm-runtime.md, Part 1 step 2](e2e-pm-runtime.md#2-add-the-github-action):
- `reliability.yml`, on every pull request: checks the changed lines and comments on the pull request.
- `code-index.yml`, on every merge to main: builds that commit's code index and pushes it to your bucket. The service name must equal `OTEL_SERVICE_NAME`.

This is the one part that needs CI, or a command. An index is built from the repository at a commit, where your code lives:

```bash
tomosu index . --pack --out dist/indexes --service shop-api
tomosu index push --to s3://acme-tomosu/shop dist/indexes
```

⚙️ **Tomosu does:** checks the bucket every minute and loads new indexes without a restart. It keeps the newest 20 per repository, so the previous deploy's index is there to compare against.

👀 **You see:** **Indexes & storage** lists each loaded index: its repository, commit, languages, files and lines, and what the checks can match.

### 6. Give the engine your code at the deployed commit (optional)

🖱️ **You do, in the console:** **Settings** → the OpenTelemetry section → `run.sources`. Set it to `acme/shop=/srv/checkouts/shop`: a folder on the engine's machine holding the repository at the deployed commit. Keeping that folder at the deployed commit is part of your deploy, outside the console.

⚙️ **Tomosu does:** uses it to make drop-in fixes and, with Tomosu Agent on, drafts for runtime findings. Without it, runtime findings carry written guidance.

---

## Part 2: what happens, step by step

### Phase A: start with the code you already have

#### Step 1. Scan your existing code

🖱️ **You do, in the console:**
1. Open **Pre-Merge**, choose `acme/shop` and its main branch.
2. Optionally tick **Ask Tomosu Agent about these findings**.
3. Press **Scan this branch**.

⚙️ **Tomosu does:** downloads the branch to the engine's machine, reads the code into facts, runs every pre-merge check on all of it, and deletes the code again. With Tomosu Agent on, it also checks the findings and drafts fixes where a rule has none.

👀 **You see:**
- **During the scan:** a small window at the bottom right of every page, showing what the scan is doing and how far it has got. You can keep working meanwhile.
- **After the scan:** a new row under **Scanned branches**, with:
  - the branch and commit, and when and by whom it was scanned;
  - the findings by severity;
  - how they were found and fixed, and what Tomosu Agent did;
  - a **Report** button that opens the PDF report, ready to share.

#### Step 2. Review, then Accept or Reject

🖱️ **You do, in the console:** press **View** on the scan's row. It opens **Findings** for that repository and branch:
- **One card per rule:** its severity, and a row for each place it matched. Open a finding to read its full reasoning: what matched, why it matters, and why this fix.
- **Accept** on a row: a pop-up shows the change, and you confirm.
- **Reject** on a row: choose why (*not applicable*, *handled elsewhere*, *fix is wrong*, *false positive*, *other*).
- **Leave it open** for later. The refund worker's unlimited retry, say, waits for another sprint.

⚙️ **Tomosu does:**
1. On Accept, recomputes the fix on the current main branch.
2. Opens a fix pull request **as you**. Later Accepts on the same repository and branch are added to it.
3. Leaves it open for review: Tomosu never merges it.

It never pushes to main. A rejected finding stays away for that code until the code changes.

👀 **You see:**
- the pull request chip on the finding's row;
- the pull request on GitHub;
- its status under **Dashboard → Fix pull requests**: open, merged or closed, and the time to merge.

#### Step 3. Merge, and the index is built

🖱️ **You do:** review and merge it on GitHub once your checks pass.

⚙️ **Tomosu does:** the `code-index` workflow builds and pushes the merge commit's index, and the engine loads it within a minute.

👀 **You see:** the new commit on **Indexes & storage**.

#### Step 4. Deploy, and production is matched to code

⌨️ **You do, outside the console:** deploy as usual, with the commit as `service.version` (Part 1, step 4).

⚙️ **Tomosu does:** matches the running service and version to the index for that commit, and links its endpoints, dependencies, exceptions and logs to functions.

👀 **You see:** `shop-api` on **Runtime**. The **Code index** column shows `shop` with `@<commit> · commit` underneath, and **Linked to code** shows how many endpoints are linked. If something is off, **Setup health** says what, with the fix. For example, a version reported as `latest` instead of a commit.

### Phase B: every change after that, through a pull request

#### Step 5. A pull request

🖱️ **You do** (the developer, on GitHub): open a pull request that adds a retry loop around the payments call in `checkout()`, with no wait between attempts.

⚙️ **Tomosu does:** the `reliability` workflow checks only the changed lines and posts one summary comment. It updates the same comment on later pushes.

👀 **You see:** the comment with `01.retry-backoff`, labelled **Pre-merge review**, with its risk and a ready-to-apply fix.

🖱️ **You do, in the console** (to take the fix without leaving the browser):
1. **Pre-Merge** → choose the pull request's branch → **Scan this branch**.
2. **Accept** the finding.

⚙️ **Tomosu does:** opens a small pull request *into your branch*. Merge it, then merge your pull request as usual. Steps 3 and 4 repeat.

### Phase C: production shows a problem

#### Step 6. A retry storm

⚙️ **Tomosu does:** weeks later, the payments service slows down. The refund worker you left open in Step 2 retries failed calls with no limit and no deadline, and the runtime signal `R11.retry-amplification` fires.

👀 **You see,** on **Runtime** (it refreshes every 15 seconds):
- the service's **Errors** in red once they reach 5%;
- its **To fix** count going up;
- its **Report** button marked **New**, with a soft pulse, because what to fix has changed since you last opened that report.

#### Step 7. The engine finds the code behind it

⚙️ **Tomosu does:** investigates the signal:
1. Gathers the evidence from production: the code it links to, exceptions, and the slow or failing calls.
2. Compares the running commit's index with the previous one, to see which functions changed.
3. Follows the call graph and ranks the likely causes.
4. Applies the rules to them. `22.retry-no-cap-or-deadline` matches the refund worker.

🖱️ **You do, in the console:** click the service, or its **To fix** link.

👀 **You see:**
- **What to fix**, at the top of the service's page: the refund worker finding, now **Pre-merge + Runtime** and ranked first. Its **What production points at** section shows the evidence, the likely causes with their scores, and what changed since the last deploy.
- **The service's Report** on Runtime: the same, as a PDF to share with the team. Opening it clears **New**.

#### Step 8. The fix

⚙️ **Tomosu does:** routes the cause through the same fixes as pre-merge, and labels how each was made:
- **Rule Passed with Code Fix:** the rule's own drop-in change.
- **Rule updated by Tomosu Agent:** when the rule has no safe template, as here. It needs Tomosu Agent on (Part 1, step 3) and the source folder (Part 1, step 6). The draft is checked before it is shown.
- **Rule Passed with Guidance:** written steps, when no change could be made safely.
- **New rule discovered by Tomosu Agent:** when no rule matched and Tomosu Agent named the cause.

👀 **You see:** the label and the change, or the guidance, on the finding's card.

#### Step 9. Accept, and the fix ships

🖱️ **You do, in the console:** **Accept** on the card, as in Step 2.

⚙️ **Tomosu does:** opens the fix pull request as you, with the production evidence in its description (never on public repositories). A person merges it once your checks pass. Steps 3 and 4 repeat.

#### Step 10. Measure

⚙️ **Tomosu does:** after the fixed version is deployed, it checks whether the signal calmed down, and whether the fix was kept or reverted.

👀 **You see:**
- **The finding:** its impact, and its move to resolved once the signal stops.
- **Dashboard:** fix pull requests opened and merged, with time to merge.
- **Audit reports:** what was checked, decided and changed, per repository.
- **Agent** and **Memory:** what Tomosu Agent did, and what it remembers on this machine.

---

## What needs the terminal, and why

| Step | Why the console can't do it | What runs |
|---|---|---|
| Start the engine | The console is served by the engine | `tomosu run`, or your container or Helm setup |
| Telemetry from your app | It is your app's configuration | `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES` and instrumentation |
| Copy to Tomosu | It is your Collector's configuration | The `otlp/tomosu` exporter from Setup health |
| Code indexes | Built where the code is, at each commit | The `code-index` workflow, or `tomosu index` + `tomosu index push` |
| Pull request comments | They run in your CI | The `reliability` workflow |

Everything else, including connecting GitHub, scanning, reviewing, Accept and Reject, settings, runtime triage and reports, is in the console.

## The same thing from the terminal

| In the console | From a terminal |
|---|---|
| Connect → Sign in with GitHub | `tomosu connect github --org acme`, `tomosu login github` |
| Pre-Merge → Scan this branch | `tomosu scan --github acme/shop --branch main` (local checkout: `tomosu scan .`) |
| Scanned branches → Report | `tomosu scan --pdf report.pdf` |
| Findings → Accept / Reject | `tomosu fix accept --pr <id>`, `tomosu fix reject <id> --reason <reason>` |
| A finding's reasoning | `tomosu explain <id>` |
| Runtime | `tomosu runtime` |
| Runtime → Report | `tomosu runtime --pdf report.pdf --service shop-api` |
| Dashboard → Fix pull requests | `tomosu fix prs` |
| Setup health | `tomosu health` |
| Settings | `tomosu config check`, `config.yaml`, `.env` or `TOMOSU_*` variables |

For how production is linked to the exact code, see [How it works](e2e-pm-runtime.md#how-it-works-from-telemetry-to-the-exact-code) in the terminal version.
