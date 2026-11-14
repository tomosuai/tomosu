# Try it: problems in code and production together, with ready fixes

**What you'll see:** the demo shop again. This time the engine checks the shop's **code** and its **live production data** together, and gives every problem one of three labels:

- **Pre-merge + Runtime**: a weakness in the code that is causing trouble in production right now. These come first.
- **Runtime**: a problem seen in production that no code check explains.
- **Pre-merge review**: a weakness in the code that isn't (yet) causing trouble in production.

Where it can, the engine also writes the exact **code change** that fixes the problem, checks it is safe, explains its reasoning step by step, and lets you **Accept** or **Reject** it.

**Time:** about 20 minutes, mostly waiting for data to build up.

**You don't need to know how to program.** You'll copy and paste a few commands.

---

## 1. One-time setup

If you followed guide 1 or 2, you're already set up. Skip to step 2.

Otherwise, do **section 1 of [guide 1](01-live-linking.md#1-one-time-setup)**: install Docker Desktop, download the code and open a terminal in the `tomosu-main` folder.

If you downloaded the code before this guide existed, download it again: the engine has changed.

## 2. Start everything

```
docker compose -f demo/docker-compose.yml up -d --build
```

It's done when you see lines ending in `Started` and get your prompt back.

## 3. Wait about 4 minutes, then look

Open <http://localhost:7600/findings>. The page refreshes itself.

Along the top are tabs with counts: **All open**, **Pre-merge + Runtime**, **Runtime**, **Pre-merge review**, **Accepted**, **Rejected** and **Resolved signals**.

**Click "Pre-merge + Runtime".** You should see these five, each with a red "Seen in production" box holding the production numbers:

| Problem | In the code | What production shows | Fix |
|---|---|---|---|
| Retry repeats payments or other one-time actions | `checkout` | about 1 in 6 checkouts repeat the payment call | **ready**: send one idempotency key on every attempt |
| Retry policy with backoff | `checkout` | retries less than a second after a failure | **ready**: wait a little longer between attempts |
| Retry policy with backoff | `summarize` | the same, on the AI provider | **ready** |
| OpenAI rate limit: retry ignores server delay | `summarize` | about 1 in 4 AI calls answered "too many requests" | written guidance |
| N+1 query detection | `orders` | **21 database queries per request** | written guidance |

A card that says **drop-in fix ready** shows the change itself: green lines are added, red lines are the old version of a changed line. Nothing is ever removed or rewritten, only added. Every added line ends with a `# tomosu: …` marker so the change can be traced later.

The two with **written guidance** have no ready change on purpose. A safe fix for them would change how the code works (for example, restructuring the database query), so the engine explains what to do instead of guessing.

**Click "Pre-merge review".** Code weaknesses not causing trouble right now, for example **External call timeouts** in `checkout` and `quote` (with ready fixes), and the silently swallowed error in `notify` (ready fix: log it).

**Click "Runtime".** Problems seen only in production, for example the partner service's own `500` errors (`E02.http-500.runtime` on `POST /charge`). The shop's code can't fix a partner's errors, so these have no code change.

## 4. Look at the reasoning

Click **Retry policy with backoff** (the one in `checkout`). Its page shows:

- **The change:** the exact edit, and a **Download patch** link.
- **Why**, in seven steps:
  1. What matched in the code.
  2. The production evidence: when it started, how often, on which version.
  3. How the code and production were linked, and how sure the engine is (for example *confidence 90%*).
  4. Why it matters.
  5. Why this fix, and the safety checks it passed (✓ only adds code, ✓ still parses, ✓ signatures unchanged, ✓ the problem is gone in the changed code). It also says the fix is unverified until your own tests run.
  6. Track record: empty for now; collected in a later milestone.
  7. How it was ranked.

## 5. Accept one, reject one

**Unlock once:** the first time you make a change, the page shows **View only** at the top. Click **Unlock to make changes**, type the demo's key and click **Unlock this browser**:

```
demo-token-change-me
```

The browser stays unlocked (7 days from its last use, also across engine restarts), so you never type it again. (A real engine also prints a one-click unlock link when it starts.)

**Accept:** on the same page, under **Your decision**, click **Accept**. A green message confirms it. The finding now shows an **accepted** tag and appears under the **Accepted** tab. Accepting records your decision and gives you the change. With GitHub connected it opens a pull request instead ([guide 8](08-accept-opens-a-pull-request.md)).

**Reject:** go back to **Findings**. On **Popular cache entry expiry causes recompute stampede** (in `top_products`), click the small **✗** at the right and pick a reason such as *Handled elsewhere*. It disappears from the open list and shows up under **Rejected**, with your reason. It would come back only if that code changed.

The small **✓** next to each finding accepts it straight from the list.

## 6. Optional: the same from the terminal

Every finding's page shows its id (for example `f-fb23ee1149b6`). Copy one, then paste this with your id in place of `ID`:

```
docker compose -f demo/docker-compose.yml exec engine tomosu explain ID --engine http://localhost:7600
```

You'll see the same seven-step reasoning and the change, as text.

**Optional automatic check:** on a Mac or Linux, `scripts/check-demo.sh` waits for everything above to appear, tries Accept and Reject, and ends with `OK`.

## 7. Stop and clean up

```
docker compose -f demo/docker-compose.yml down -v
```

This stops everything and deletes the demo's data, including your Accept and Reject decisions.

---

## Something worth noticing

On the **Runtime** tab you'll also see **extreme tail latency** on `GET /quote/{sku}`, while the **missing timeout** in `quote` sits under **Pre-merge review**. They are very likely the same problem, but they are not joined. That's because the rules matrix pairs the timeout check with "calls timing out" and "p99 far slower", not with "extreme tail". Pairings are your rules-matrix decisions; the milestone summary lists the pairings I suggest adding.

## If something goes wrong

| What you see | What to do |
|---|---|
| "Nothing here" on Findings | Wait: production findings need about 3–4 minutes of traffic. Code findings (Pre-merge review) appear within seconds of starting. |
| The Pre-merge + Runtime tab stays at 0 | Wait another 2 minutes. If it stays empty, check the Services page shows request counts going up. |
| No "drop-in fix ready" cards at all | You may have old code. Download it again and rerun step 2. |
| "That key is not right" on the unlock page | Type exactly `demo-token-change-me`, with no spaces. |
| Anything else | Send me the output of `docker compose -f demo/docker-compose.yml logs engine`. |

This guide is checked automatically on a fresh machine for every change: GitHub starts the demo and fails unless the labels, fixes, Accept and Reject above all work.
