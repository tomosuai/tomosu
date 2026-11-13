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
2. Every finding now ends with **Accept**, a reason menu, **Reject** and **Why →**. Pick a finding of `demo/shop` whose tag says **drop-in fix ready**, for example *Retry policy with backoff* in `checkout`.
3. Click **Accept**.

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

Pick another finding, choose a reason such as *False positive: the code is fine*, and click **Reject**. The banner confirms it, and the finding moves to the **Rejected** tab.

Without signing in, the start-up key still works for both buttons. Accept then gives you the change to apply yourself (a patch) instead of a pull request.

## 7. Reset

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.github.yml down -v
```

## 8. With the real GitHub

1. Connect GitHub in your own engine (guide 7, section 7) and install the app on the repository you want fixed.
2. In that repository on GitHub, turn on **Settings → General → Allow auto-merge**. Then protect the main branch with **required status checks** (Settings → Branches), so auto-merge has checks to wait for. Without them, the pull request simply stays open for someone to review and merge.
3. Make sure the engine's code index uses the repository's GitHub name (`owner/name`), for example `tomosu index . --repo your-org/shop`. The GitHub Action does this by itself.
4. Sign in with GitHub and click **Accept** on a finding with a drop-in fix.

From a terminal, the same is `tomosu fix accept --pr <finding-id>` (after `tomosu login github`), and `tomosu fix prs` lists the pull requests and their status.
