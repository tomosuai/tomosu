# Try it: Rejected findings → your rules, Agent memory and Audit reports

**What you'll see:**

- **Rejected findings → your rules:** findings you rejected wait in a list, ready to make their rule more precise.
- **Agent memory:** what model assist remembers on your machine, why, and how much.
- **Audit reports:** which repositories and files were checked and when, which agents ran, and the reliability weakness rate. You can download the report as a file.
- **The terminal:** the same three things from the command line.

**Time:** about 10 minutes.

**You don't need to know how to program.**

---

## 1. One-time setup

If you followed an earlier guide, you're set up. Otherwise, do **section 1 of [guide 1](01-live-linking.md#1-one-time-setup)**. If you downloaded the code before this guide existed, download it again.

## 2. Start the demo

```
docker compose -f demo/docker-compose.yml up -d --build
```

Wait two minutes. When you first make a change, click **Unlock to make changes** and type the demo's key, `demo-token-change-me`.

## 3. Reject a finding, and find it waiting

1. Open <http://127.0.0.1:7600/findings?view=pre-merge>.
2. On any finding, click the small **✗** and pick **False positive: the code is fine**.
3. Open **Contributions** in the left menu.

**What "working" looks like:** at the top, **Rejected findings → your rules (1)** lists the finding you rejected, why, and that it would become *a negative example*. Click **Correct the rule**: it copies that rule into your own rules, with the rejected code as an example the rule must not flag, and opens the rule's page (with model assist on, Tomosu Agent also rewrites and tests the rule's condition). From the rule's page you can contribute it; nothing is sent until you review it, tick the sign-off box and press Send, as in [guide 6](06-console.md#5-reject-a-finding-and-offer-it-as-a-contribution).

A reject with the reason *Other* doesn't appear here, because it doesn't say what the rule got wrong.

## 4. Agent memory

Open **Agent memory** in the left menu.

**What to look at:**

- **What it stores, and why:** one row for each kind of memory. That's the model's verdicts on findings, its suggestions where no rule matched, and a summary of each run, plus your accept and reject decisions.
- **How much:** the number of entries, the size on disk, how many days they're kept, the oldest entry, model runs and suggested patterns. Below that: verdicts, drafted fixes, the checks remembered most, and entries per day.
- **Entries:** the latest ones, with tabs for each kind.
- **Delete it:** type `reset` to start again from nothing.

In the plain demo, model assist is off, so the memory is empty and the page says so. To see it filled, run the demo with the practice model from [guide 5](05-model-assist.md) and come back.

## 5. Audit report

Open **Audit reports** in the left menu.

**What to look at:**

- **The two rates at the top:** the share of files, and of functions, that have at least one open finding. This is the *reliability weakness rate*. It counts places, not problems: one file with ten findings counts once.
- **Repositories:** `demo/shop` and `demo/partners`, with their commit, when they were indexed and last scanned, and their files, functions and weak ones.
- **Files with open findings**, most first.
- **Scans** and **Agents that ran**, with date and time.
- **Decisions and changes:** your reject from step 3, with who and when.

Change **Period** to see a different stretch of time. **Download** gives the same report as JSON, text, or CSV tables (repos, files, scans, agents, activity) to open in a spreadsheet.

## 6. The same from the terminal

```
docker compose -f demo/docker-compose.yml exec engine tomosu contrib queue --engine http://127.0.0.1:7600
docker compose -f demo/docker-compose.yml exec engine tomosu audit --engine http://127.0.0.1:7600
docker compose -f demo/docker-compose.yml exec engine tomosu memory stats --data-dir /data
docker compose -f demo/docker-compose.yml exec engine tomosu health --engine http://127.0.0.1:7600
```

They print the queue, the audit report, the agent memory and the setup health. [docs/parity.md](../parity.md) lists every feature with its command and its page.

## 7. Reset

```
docker compose -f demo/docker-compose.yml down -v
```
