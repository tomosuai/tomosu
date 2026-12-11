# Try it: Auto Fix, confidence scores, Reset filters and the "Why" cards

**What you'll see:**

- A **confidence score** (for example **82%**) on every open finding, with its reasons when you point at it.
- **Auto Fix**: Tomosu Agent decides every open finding of a repository, or of one service's **What to fix** (accept, reject, or leave for you), and you apply its plan with one click.
- **Reset filters** on the Findings page.
- A finding's **Why** as six small cards instead of a long list, with the full reasoning one click away.
- A slightly larger logo and name in the menu.

**Time:** about 10 minutes.

**You don't need to know how to program.**

---

## 1. One-time setup

If you followed an earlier guide, you're set up. Otherwise, do **section 1 of [guide 1](01-live-linking.md#1-one-time-setup)**. If you downloaded the code before this guide existed, download it again.

## 2. Start the demo

If a demo from an earlier guide is running, reset it first:

```
docker compose -f demo/docker-compose.yml down -v
```

Then start the demo:

```
docker compose -f demo/docker-compose.yml up -d --build
```

Wait two minutes, then open <http://127.0.0.1:7600/findings>. If the top says **View only**, open the one-time unlock link the engine printed: run `docker compose -f demo/docker-compose.yml logs engine | grep unlock` and open the address after **unlock** (it works once, within 15 minutes). Or click **Unlock to make changes** and type the demo's key `demo-token-change-me`. Then open <http://127.0.0.1:7600/findings> again.

## 3. Confidence scores and Reset filters

**What "working" looks like:**

- Each open finding has a small coloured score next to **Open**: how sure the engine is that the **problem is real**. Green from 70%, amber from 50%, red under 50% (only when there is a reason to doubt it). A finding starts at 70% when a rule matched, 60% when Tomosu Agent found it and the engine checked it against the code; production evidence, the agent confirming it, your build verifying the fix and your team accepting the rule raise it; the agent doubting it or your team rejecting the rule lower it. Point at it to see why.
- Beside the score, a tag says how ready the **fix** is: **Ready to apply** (a checked change that only adds protective code) or **Guidance only** (no code change); other fixes carry no tag and are reviewed in their pull request.
- Choose a **Severity** (for example *Critical*). A **Reset filters** link appears at the end of the filter bar. Click it: every filter clears and you stay on the same tab.

## 4. Auto Fix

1. Choose the repository **demo/shop** in the filter bar. (With **All repositories**, **Auto Fix** is greyed out: it works on one repository at a time.)
2. Click **Auto Fix** (right of *N matching findings*).

**What "working" looks like:**

- The **Auto Fix plan** page opens with three numbers: **to accept**, **to reject** and **for you to read**, and one row per finding with the decision, a one-line reason and the confidence score.
- Without a model, a note says the plan comes from the confidence scores alone. With Tomosu Agent on (Settings → Tomosu Agent, using your own model), it reviews each finding, and rows decided by it say **by Tomosu Agent**. A row where a guardrail stopped it says which one.
- **Nothing has changed yet.** Untick any row you disagree with, then click **Apply plan**.
- You're back on Findings with a green banner: *Auto Fix applied in demo/shop: N accepted, M rejected.* With GitHub connected and signed in, the accepted fixes go into **one pull request**, opened as you, which merges only once the repository's checks pass. The ✓ and ✗ on each finding work as before.

**Auto Fix on a service.** Open **Runtime**, click the service **shop**, and scroll to **What to fix** (the production signals on that service, traced to the code causing them). **Auto Fix** sits beside the heading. It makes the same kind of plan for that service's findings only, across every repository behind it; signals with no code index are left out and the plan says how many. **Apply plan** brings you back to the service with the same green banner, and opens one pull request per repository. The score of a finding whose signal is still firing gets a small boost (*+4 still firing in production*).

The rules, also shown under the plan: every finding with a code change at **50% or more** is ticked to accept, whatever its severity and whether it came from pre-merge or runtime, fixes that **need your review** included (read their pull request; it still has to pass your repository's checks). If Tomosu Agent is unsure about one, its note goes with it rather than unticking it. A finding is rejected only under 50% and with a concrete reason (the agent doubted it, or your team keeps rejecting that rule). Guidance-only findings are left for you to read. Nothing changes until you press **Apply plan**; when you are signed in to Tomosu cloud, the plan says how many more fixes the PRI will count once applied.

## 5. The "Why" cards

Open any finding (click its file and line).

**What "working" looks like:**

- Under **Why**, six cards: **What matched**, **Seen in production** (with a bar for how sure the link to the code is), **Why it matters**, **The fix** (ticks for each safety check, and any behaviour change), **Confidence** (a bar and its plus and minus reasons) and **Track record** (how often your team accepted this rule).
- Each card has **More** with the full lines; **Full reasoning trail** below the cards opens the complete list as before.
- The score also appears next to the severity at the top.

## 6. Reset

```
docker compose -f demo/docker-compose.yml down -v
```
