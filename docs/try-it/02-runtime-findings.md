# Try it: problems spotted in production

**What you'll see:** the same demo shop as in [guide 1](01-live-linking.md). This time the engine watches its live data with the **runtime signals of the rules matrix**, such as "a dependency is failing", "retries are piling up", "the AI provider says too many requests" and "the same database query runs 21 times per request". Each problem it spots appears as a **finding**, traced to the function in the code that causes it, with the numbers that prove it. When a problem goes away, its finding is marked **resolved**.

**Time:** about 20 minutes, mostly waiting for data to build up.

**You don't need to know how to program.** You'll copy and paste a few commands.

---

## 1. One-time setup

If you followed guide 1, you're already set up. Skip to step 2.

Otherwise, do **section 1 of [guide 1](01-live-linking.md#1-one-time-setup)**: install Docker Desktop, download the code and open a terminal in the `tomosu-main` folder.

If you downloaded the code before this guide existed, download it again. The shop and engine have changed.

## 2. Start everything

Paste this into the terminal and press Enter:

```
docker compose -f demo/docker-compose.yml up -d --build
```

It's done when you see lines ending in `Started` and get your prompt back. If the demo was already running from guide 1, this rebuilds it with the new version.

## 3. Wait about 3 minutes, then look

Signals judge the last 5 minutes of data, so a fresh start needs a few minutes of customer traffic. In the demo, the engine checks every 30 seconds.

Open <http://localhost:7600/findings>. The page refreshes by itself.

**You should see around 20–25 findings, all labelled Runtime.** Each card shows:

- **The problem**, in plain words, and the part of the system it was seen on. For example `Retries multiplying load on a struggling service: POST /checkout → POST → payments` means: while serving checkout, the shop called the payments service and kept repeating the call.
- **Code:** the file, line and function responsible, for example `app.py:65 checkout`. Below it is how the link was made and how sure the engine is (`confidence 90%`).
- **Why it matters** and **What to do.**
- **Evidence:** the numbers from the last 5 minutes. They are counts and percentages only; no customer data or message contents are ever shown.

**Find these six.** They are the problems planted in the shop. A signal that matches a weakness in the code is shown **together with it**, labelled **Pre-merge + Runtime**, with the signal's numbers in a red "Seen in production" box ([guide 3](03-fixes-and-labels.md) is about that). So look on both the **Pre-merge + Runtime** and **Runtime** tabs:

| Look for | Function | What the evidence shows |
|---|---|---|
| `R11.dependency-error-share` on `POST /checkout → POST → payments` | `checkout` | about 1 in 5 payment calls fail |
| `R11.retry-amplification` on the same call | `checkout` | about 1 in 4 checkouts repeat the payment call, many less than a second after a failure |
| `E18.openai-429-rate.runtime` on `POST /summarize → chat → openai` | `summarize` | a large share of AI calls answered "429 too many requests" |
| `AR04.retry-storm-ignores-backoff` on the same call | `summarize` | it retries straight away instead of waiting as the provider asks |
| `R08.repeated-query-per-request` on `GET /orders → SELECT → sqlite` | `orders` | **21 calls per request**: one query per order, the classic "N+1" |
| `R02.extreme-tail` on `GET /quote/{sku}` | `quote` | the slowest requests take seconds, far more than the typical one |

The shop has three more planted problems (since 2026-11-24). Each shows up joined to its rule, under **Pre-merge + Runtime** or **Pre-merge review**:
- **A duplicate email at sign-up is reported as success.** Function `signup`, rule `E06.pg-23505.pre-merge`, with the database's duplicate-key errors as evidence.
- **A bad order message is put back on the queue forever.** Function `on_message`, rule `12.bad-message-redelivered-forever`, with the consumer's failures as evidence.
- **A price cache has no size limit.** Function `price_for`, rule `23.unbounded-inmemory-cache`. This one shows under **Pre-merge review**: the memory it costs takes longer than a demo run to show.

You'll also see findings on the **partners** service, such as `E02.http-500.runtime` on `POST /charge`. That's correct: the stand-in payment provider is set up to fail sometimes.

**Each service's page** (Services tab, then click a service) also lists that service's active findings.

## 4. Things to try

**Make the problems go away.** Stop the simulated customers:

```
docker compose -f demo/docker-compose.yml stop loadgen
```

Keep the Findings page open. After about 6 minutes, once the last 5 minutes contain no traffic, the production problems stop firing: **Runtime** findings disappear, and **Pre-merge + Runtime** findings drop back to **Pre-merge review** (the weakness is still in the code, it just isn't hurting right now). Click **Resolved signals** to see the signals that stopped, with when they were last seen. Two new findings appear instead: **`R03.traffic-drop`** for each service. The engine noticed that traffic fell to nothing, which is exactly what happened.

Bring the customers back:

```
docker compose -f demo/docker-compose.yml start loadgen
```

Within about 5 minutes the problems are active again, and a few minutes later the traffic-drop findings resolve.

**Compare with the pre-merge scan.** Paste:

```
docker compose -f demo/docker-compose.yml run --rm --entrypoint tomosu engine scan /src/shop
```

It finds the same problems by reading the code, before it ever runs. The engine joins the two: a finding seen both in the code and in production is labelled **Pre-merge + Runtime** and ranked first, with a ready-to-apply fix ([guide 3](03-fixes-and-labels.md)).

**Optional automatic check:** on a Mac or Linux, `scripts/check-demo.sh` waits until the six planted problems appear, prints every active finding and ends with `OK`.

## 5. Stop and clean up

```
docker compose -f demo/docker-compose.yml down -v
```

This stops everything and deletes the demo's data.

---

## If something goes wrong

| What you see | What to do |
|---|---|
| "No findings here" | Wait: a fresh start needs about 3 minutes of traffic. Check the Services page shows request counts going up. |
| Only some of the six appear | Wait another 2 minutes; the busier problems show first. If the N+1 (`R08`) never appears, you may have old code: download it again and rerun step 2. |
| `docker: command not found` or `Cannot connect to the Docker daemon` | Docker Desktop isn't running. Open it, wait until it's ready, and try again. |
| `port is already allocated` | Something else uses port 7600 or 8000. Quit it, or restart your computer, and try again. |
| Anything else | Send me the output of `docker compose -f demo/docker-compose.yml logs engine`. |

This guide is checked automatically on a fresh machine for every change: GitHub starts the demo and fails if the six planted problems don't appear as findings linked to the right functions.
