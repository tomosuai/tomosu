# Try it: sign in with GitHub

**What you'll see:** connecting the engine to GitHub through **your own GitHub App**, created in one click. People then sign in to the console with their GitHub account instead of typing a key, and only people with write access to a repository can accept or reject its findings.

**Time:** about 10 minutes.

**You don't need to know how to program.** You'll copy and paste a command and click through a few pages.

This guide uses a **stand-in GitHub** that runs on your computer, so you don't need a GitHub organisation. Section 7 explains how to do the same with the real GitHub.

---

## 1. One-time setup

If you followed an earlier guide, you're already set up. Skip to step 2.

Otherwise, do **section 1 of [guide 1](01-live-linking.md#1-one-time-setup)**: install Docker Desktop, download the code and open a terminal in the `tomosu-main` folder.

If you downloaded the code before this guide existed, download it again.

## 2. Start the demo with the stand-in GitHub

If the demo from another guide is running, stop it first: `docker compose -f demo/docker-compose.yml down -v`.

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.github.yml up -d --build
```

Wait one minute, then open <http://127.0.0.1:7600/integrations>.

**What to look at:** the first box, *Sign-in, branch scans and fix pull requests (GitHub)*, shows a **Sign in with GitHub** button. Until you connect, you make changes by unlocking the browser with the demo's start-up key, `demo-token-change-me`.

## 3. Create the app (one click)

1. Click **Sign in with GitHub**. It offers two choices: an organisation, or your personal account.
2. If the top of the page says **View only**, click **Unlock to make changes** and type `demo-token-change-me` first. Then click **Connect my personal account** (the stand-in GitHub has no organisations).
3. The console hands over to GitHub by itself. (Under *Permissions the app asks for* you can see exactly what it may do: **contents: write, pull requests: write, metadata: read**.)
4. The stand-in GitHub asks where to install the app. It offers `demo/shop` and `demo/partners`. Click **Install**.

**What "working" looks like:** you're back on the *Connect GitHub* page, **already signed in**: installing the app signs you in at the same time. A green message says *The app is installed and you are signed in as octo*, and the GitHub box shows two ticks: *Signed in as octo* and the repositories you can use.

On the real GitHub, step 3 shows GitHub's own page with a green **Create GitHub App** button, and step 4 lets you pick the repositories.

## 4. Signed in

1. You're already signed in from step 3. (If you ever sign out, **Sign in with GitHub** signs you in again as **octo** straight away.)
2. Look at the bottom of the left menu (point at it to open it). It shows **octo** and a **Sign out** button.
3. Open **Findings**. You're signed in, so the small **✓** (accept) and **✗** (reject) buttons work straight away. On a `demo/shop` finding, click **✗** and pick *False positive*.

## 5. Write access matters

In this demo, octo can change `demo/shop` but can only read `demo/partners`.

1. On a finding of the `partners` service, click **✗** and pick a reason. These are problems seen in production, so they appear a few minutes after the demo starts.
2. A red message says **octo has no write access to demo/partners**, and nothing changes.

Open **Settings** too. octo can save settings, because no admin list is set and octo has write access to a repository. Add `run.admins` with another name, such as `ana`, and save. From then on, only ana can change settings.

## 6. Who did what

Open the **Dashboard** and look at *Recent operations*. It lists *connected app*, *signed in with GitHub* and your rejection, each with the name **octo**. Changes made with the start-up key say **machine key**.

The start-up key still works, for scripts and CI.

## 7. With the real GitHub

Run the engine without the stand-in (the plain demo, or your own install) and do steps 3 and 4. On the real GitHub:

- type your **organisation** in step 3 to create the app there (you need to be an owner of it), or leave it empty for your personal account;
- choose **only the repositories** the engine should open pull requests on;
- the app's keys are saved in the engine's data folder, readable by the engine only. You can see and delete the app on GitHub under *Settings → Developer settings → GitHub Apps* (organisation: *Settings → GitHub Apps*).

From a terminal, the same thing is `tomosu connect github` and `tomosu login github`. See [docs/github.md](../github.md).

## 8. Reset

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.github.yml down -v
```

This removes the demo, the stand-in GitHub and everything they saved, including the app's keys.
