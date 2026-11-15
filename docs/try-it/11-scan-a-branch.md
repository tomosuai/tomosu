# Try it: scan any branch

**What you'll see:** choosing a repository and one of its branches, and getting that branch's findings in a few seconds. The code is downloaded to a temporary folder on your engine's machine, checked and deleted. Then you'll accept a fix that opens a pull request into that branch.

**Time:** about 5 minutes.

This uses the **stand-in GitHub** from [guide 7](07-connect-github.md). Its `demo/shop` repository has two branches, `main` and `feature/new-checkout`.

---

## 1. Start the demo with the stand-in GitHub

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.github.yml up -d --build
```

Wait one minute.

## 2. Connect and sign in

Do **steps 3 and 4 of [guide 7](07-connect-github.md#3-create-the-app-one-click)**: Connect GitHub, Create, Install, then Sign in with GitHub. If you're still connected from before, just sign in.

## 3. Scan a branch

1. In the left menu, under **Work**, click **Pre-Merge**.
2. Choose the repository **demo/shop**. A **Branch** list appears, with `main (default)` and `feature/new-checkout`.
3. Choose **feature/new-checkout** and click **Scan this branch**.

**What "working" looks like:**

- A small **Scanning** window appears at the bottom right with a progress bar and a percentage. After a few seconds it says how many findings there are, with a **View** link. Click **View**: you're on **Findings**, with a green line saying **Scanned demo/shop at feature/new-checkout**, how many findings there are, and that the code was deleted after the scan.
- The list shows only that branch's findings, each tagged **branch feature/new-checkout**, with its severity and the small ✓ / ✗ buttons. **Show all findings** takes you back to everything.

Back on **Pre-Merge**, the **Scanned branches** table lists the scan:

- the commit, when it ran and who ran it;
- its Critical, High and Low counts, which open those findings;
- under **Report**, two small icons: the page icon opens a PDF report of the scan in a new tab, and the arrow downloads it;
- a button to scan again, and one (✗) to remove the scan and its findings.

**The PDF report** has, in a few pages:

- a summary: the counts, three or four sentences on what was found, a severity chart, a chart of how findings were found and fixed, and a chart of findings by problem category (Stability, Traffic Management and so on);
- **Problem categories**: a table per category and a chart of the files with the most findings;
- **Pattern detectors that fired**: for each one, what it looks for, what kind of detector it is, what it prevents, an example match and what kind of fix it has;
- **Findings**: the list, most urgent first;
- **Recommended fixes**, in four groups: **Rule Passed with Code Fix**, **Rule updated by Tomosu Agent**, **Rule Passed with Guidance** and **New rule discovered by Tomosu Agent**. Four tiles show how many fall in each group. Each detector appears once, with the places it applies and one example of the change (added lines in green, removed lines in red), or the guidance and the code it is about;
- **Appendix: How the rules decide**: a five-step picture (read, index, detect, rank, fix) and short notes on severity and fixes.

Pro detectors are named with their risk and fix, but how they decide is never shown.

## 4. Fix it on that branch

On one of the branch's findings tagged **fix ready**, click **✓**. The banner says **Pull request opened**. Click it: the stand-in GitHub shows the pull request going **into feature/new-checkout**, not main.

## 5. The same from the terminal

On your own computer, after `tomosu connect github` and `tomosu login github`:

```
tomosu scan --github your-org/your-repo --branch feature/x
```

It prints the findings like any scan, and says the code was downloaded to a temporary folder and deleted afterwards. Add `--pdf report.pdf` to get the same PDF report as the console's **Report** column (it works for a folder too: `tomosu scan . --pdf report.pdf`).

## 6. Reset

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.github.yml down -v
```
