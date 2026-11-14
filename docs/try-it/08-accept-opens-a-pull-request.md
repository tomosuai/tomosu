# Try it: Accept opens a fix pull request

**What you'll see:** Accept and Reject on every finding in the list. When you're signed in with GitHub, Accept opens a **pull request with the fix, as you**, and turns on auto-merge, so it merges once the repository's own checks pass. The dashboard then counts those pull requests.

**Time:** about 10 minutes.

**You don't need to know how to program.** As in [guide 7](07-connect-github.md), this uses a **stand-in GitHub** on your computer that holds a copy of the demo shop's code. Section 8 explains the real GitHub.

---

## 1. One-time setup

Same as [guide 7, section 1](07-connect-github.md#1-one-time-setup). If you downloaded the code before this guide existed, download it again.

## 2. Start the demo with the stand-in GitHub

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.github.yml up -d --build
```

Wait one minute.

## 3. Connect and sign in

If you did guide 7 and didn't reset, you're already connected: just sign in. Otherwise do **steps 3 and 4 of [guide 7](07-connect-github.md#3-create-the-app-one-click)**. That's Connect GitHub with the key `demo-token-change-me`, Create, Install, then Sign in with GitHub.

## 4. Accept from the list

1. Open <http://127.0.0.1:7600/findings?view=pre-merge>.
2. Every finding now shows its severity (**Critical**, **High** or **Low**) on the left, and ends with two small buttons: **✓** (accept) and **✗** (reject, with a reason), plus **›** for the details. Pick a finding of `demo/shop` whose tag says **drop-in fix ready**, for example *Retry policy with backoff* in `checkout`.
3. Click its **✓**.

**What "working" looks like:** you stay on the list, and a green banner says **Accepted … Pull request opened: auto-merge is on**. Click **Pull request opened**. The stand-in GitHub shows the pull request:

- it's **opened by octo**, the person who clicked, not by a robot;
- its description has the risk, the change, the checks the fix passed, and "Unverified until this repository's own checks pass";
- it says **auto-merge on (merges when the checks pass)**.

Nothing was written to the main branch. The change sits on its own branch, `tomosu/fix-…`, until GitHub merges it.

Open the finding itself (click **Why →**): it now shows **Fix pull request demo/shop#1: open**.

## 5. GitHub merges it; the dashboard counts it

1. On the stand-in GitHub's pull request page, click **Pretend the checks passed: merge**. (On the real GitHub, this happens by itself when the repository's checks pass.)
2. Open the **Dashboard**. Under **Fix pull requests**, click **Check status on GitHub now**. The engine also checks by itself every 5 minutes.

**What to look at:** *opened from Accept* is 1, *merged after the repository's checks passed* is 1, and *median time to merge* has a value. **By fix source** lists `template`, and **Latest** lists `demo/shop#1 merged`. The *Fix pull requests per day* chart shows the day.

## 6. Reject from the list

On another finding, click **✗** and pick a reason such as *False positive: the code is fine*. The banner confirms it, and the finding moves to the **Rejected** tab.

Unlocked with the start-up key instead of signed in, both buttons still work; Accept then gives you the change to apply yourself (a patch) instead of a pull request.

## 7. Reset

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.github.yml down -v
```

## 8. With the real GitHub

This tries the same thing on a real GitHub organisation, for example **your-org**. You'll copy the demo shop into a new private repository there and let the engine open real pull requests on it.

**On GitHub (once):**

1. Create a **private** repository in the organisation, for example `tomosu-demo-shop`. Tick *Add a README* so it has a main branch.
2. Click **Add file → Upload files** and upload `demo/shop/app.py` from the downloaded code. Commit it to `main`.
3. In the repository, go to **Settings → General**, scroll to *Pull Requests* and tick **Allow auto-merge**.
4. Give `main` a check to wait for. Click **Add file → Create new file**, name it `.github/workflows/check.yml`, paste the lines below and commit:

   ```yaml
   name: check
   on: [pull_request]
   jobs:
     compile:
       runs-on: ubuntu-latest
       steps:
         - uses: actions/checkout@v4
         - run: python3 -m py_compile app.py
   ```

5. Go to **Settings → Branches → Add branch protection rule** (or *Rulesets*) for `main`. Tick **Require status checks to pass**, choose `compile`, and save. (The check appears in the list after it has run once; open any pull request, or come back to this step after step 4 of the next part.)

**On your computer:**

1. Start the demo with the shop's code named as that repository:

   ```
   SHOP_REPO=your-org/tomosu-demo-shop docker compose -f demo/docker-compose.yml -f demo/docker-compose.real-github.yml up -d --build
   ```

   On Windows PowerShell: `$env:SHOP_REPO="your-org/tomosu-demo-shop"; docker compose -f demo/docker-compose.yml -f demo/docker-compose.real-github.yml up -d --build`

2. Open <http://127.0.0.1:7600/connect/github>, unlock the browser with `demo-token-change-me` if asked, type the organisation `your-org` and click **Continue**, then **Create the app on GitHub**. On GitHub, click **Create GitHub App**, then install it **only on `tomosu-demo-shop`**. You need to be an owner of the organisation, or ask one to approve the installation.
3. Click **Sign in with GitHub** and approve.
4. Open **Findings**, pick a `your-org/tomosu-demo-shop` finding marked **drop-in fix ready**, and click **Accept**.

**What "working" looks like:**

- A real pull request opens in your name on `tomosu-demo-shop`.
- GitHub runs the `compile` check, and once it passes, the pull request **merges by itself**.
- Within 5 minutes, or right away with **Check status on GitHub now**, the dashboard shows it as merged.

**Reset:** run `docker compose -f demo/docker-compose.yml -f demo/docker-compose.real-github.yml down -v`. On GitHub, you can delete the app (organisation *Settings → GitHub Apps*) and the test repository.

From a terminal, the same is `tomosu fix accept --pr <finding-id>` (after `tomosu login github`), and `tomosu fix prs` lists the pull requests and their status.
