# Try it: Profile, Pro rules and the PRI banner

What this shows: the **Profile** page (your plan), the **Pro rules** page, the new **PRI banner** and what happens for repositories scanned before you signed up.

## Before you start

- The engine running with its console open (see [01](01-live-linking.md) or any earlier guide).
- For the Pro parts: a Tomosu cloud address set (`cloud.url`). Without one, the pages show what Pro adds and a sign-up button.

## Profile

1. Click **Profile** in the left menu (under Setup), or click your name at the bottom of the menu.
2. At the top you see your plan: **Pro** or **Community**.
3. **Tomosu account** shows the account you signed up with on Tomosu cloud and the plan it gives this engine. Not signed up yet? Choose **Sign up for Pro** and sign in with Google or GitHub.
4. **This engine** shows how you signed in here: with your company's own GitHub (or GitLab, Bitbucket) app, or a key. That sign-in only says who you are on this engine and what you can change; on its own it is **Community**.

## PRI banner

1. Open **Findings** and pick a repository (or the **Dashboard** with a repository chosen, or a service page).
2. Under the title, a strip shows the PRI score and band, then each index with its number and a thin bar. An index with no data yet shows a dash; hover it to see what it needs.
3. "incl. 19 accepted, not merged" means the score already counts fixes you accepted whose pull requests have not merged.
4. Signed in, but a repository has no score? The banner says **PRI unavailable for this repository** with two buttons:
   - **Rescan**: scan it again; the score appears a few seconds after the scan finishes.
   - **Score past scans**: sends its saved scans with their own dates, so the history fills in. Those points show as calculated later.

## The PRI page

Click **Details →** on a banner. The page is a set of cards: the **Score** with its trend line, what it is **Based on** (indices with data, rules that apply, accepted fixes not merged), **Your account**, then one card per index with its value, a bar and what it measures, and the three bands.

## Agent, Memory and Audit reports

Each starts with a strip of three small cards: your **Plan**, the **PRI** (how many scores, when last updated) and **Pro Rules** (how many in use, until when). Audit reports also show each repository's PRI in the Repositories table, and sign-ins, Pro rules updates and scored past scans in Decisions and changes.

## Pro rules

1. Click **Pro Rules** in the left menu (under Rules, next to **Community Rules**, the rules that ship with the engine).
2. **Community:** you see what Pro adds and **Sign up for Pro**.
3. **Pro:** within a minute of signing in you see "N Pro rules in use", when they were updated ("Updated today"), when they expire ("expires in 14 days"; they renew by themselves long before), how many **Pro prompts** your model calls use, and each rule by name with what it protects against and how many open findings it has in your code. **Update now** checks for newer ones; they also update daily by themselves.
4. How a Pro rule detects, and what a Pro prompt says, is never shown anywhere. They arrive encrypted for this engine only; a copy on another computer does not open. With Tomosu Intelligence on, the first model call prints "model calls use the Pro prompts (encrypted, not shown)".
5. **Setup health** has a **Pro rules** line: in use, version, expiry, and the exact fix when something is wrong.

## Servers and CI: license key

Where nobody signs in, use a license key instead:

1. In Tomosu cloud, create a license key (it is shown once). Each key serves up to 10 engines; you can remove engines you no longer use.
2. On the engine or in CI, set `TOMOSU_CLOUD_LICENSE_KEY` (a CI secret, a Kubernetes secret, or `.env`).
3. `tomosu run` fetches the Pro rules within a minute; `tomosu scan` fetches them at the start of each scan and prints "Pro rules: N in use (with the license key …)". Without a license key, `scan` is exactly as before.
4. In CI, keep the engine's data folder between runs (a CI cache of `--data-dir`), so your pipeline counts as one engine rather than a new one each run.

## Settings

| Setting | What it does |
|---|---|
| `cloud.pro_rules.update_interval` | How often Pro rules are fetched: `24h` (default) or `168h` |
| `cloud.pro_rules.allow_readable` | Development only: accept Pro rules that are signed but not encrypted. The Pro rules page shows a warning while it is on |
| `cloud.license_key` | License key for Pro rules where nobody signs in (servers, CI). Secret: `.env` or `TOMOSU_CLOUD_LICENSE_KEY`. A sign-in wins |

Command line and tools: `GET /api/profile`, `GET /api/prorules`.
