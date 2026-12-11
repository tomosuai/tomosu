# Try it: the PRI preview, GitLab and Bitbucket, and the agent's week

**What you'll see:**

- A locked **PRI** banner on the Findings page and on each service page, and a column on Runtime.
- **GitLab** and **Bitbucket** on Connect: sign in, scan branches, and Accept opening a merge or pull request.
- **This week** on the Agent page as cards, and a shorter Memory page.

**Time:** about 10 minutes (plus a few for GitLab or Bitbucket if you have an account).

**You don't need to know how to program.**

## 1. Start the demo

Do **section 1 of [guide 1](01-live-linking.md#1-one-time-setup)** if you haven't, then:

```
docker compose -f demo/docker-compose.yml up -d --build
```

Wait two minutes and open <http://127.0.0.1:7600/findings>. If the top says **View only**, open the one-time unlock link the engine printed: run `docker compose -f demo/docker-compose.yml logs engine | grep unlock` and open the address after **unlock** (it works once, within 15 minutes). Or click **Unlock to make changes** and type the demo's key `demo-token-change-me`.

## 2. The PRI preview

1. Choose the repository **demo/shop** in the filter bar.

**What "working" looks like:**

- Under the title, a **PRI** banner: a blurred number with a lock, the indices (Fragility, Guardrails, Volatility, Runtime…) blurred, and **See your score with Tomosu cloud →**. It shows no real score: there is none until you sign up.
- Click it: the PRI page explains the index, with **Continue with Google** and **Continue with GitHub**. In this build Tomosu cloud is not open yet, so the buttons are greyed out and the page says so.
- Open **Runtime**: a **PRI** column beside **Code index**, with a small locked ring per service. Click a service: the same banner sits under its title.

## 3. GitLab or Bitbucket (needs an account there)

1. Open **Connect**. Below GitHub there are **Code: GitLab** and **Code: Bitbucket**.
2. Click **Connect GitLab** (or Bitbucket) and follow the steps on the page: open the link to create an application, paste the **callback address** it shows, tick the listed scopes, and paste the id and secret back.
3. Click **Sign in with GitLab**. GitLab asks you to authorise; you come back signed in.

**What "working" looks like:**

- Connect says **Signed in as <you>** and lists your repositories.
- **Pre-Merge** lists them too. Scan a branch: the finished scan shows **· GitLab** under its name.
- Accept a finding with a fix: a **merge request** opens on GitLab as you (on Bitbucket: a pull request), left open for review.

## 4. The agent's week and Memory

Open **Agent**: **This week** is a row of cards (runs, rule findings checked, fixes drafted, new patterns, your decisions). Open **Memory**: it starts with how much is kept; the long "What it stores" table is gone (`tomosu memory stats` still prints it).

## 5. Reset

```
docker compose -f demo/docker-compose.yml down -v
```
