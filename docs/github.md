# Connect GitHub (your own GitHub App)

Connecting GitHub lets people **sign in to the console with their GitHub account** instead of typing the start-up key. In the next release it also lets **Accept open a fix pull request** as the person who clicked it.

## Why your own app

The GitHub App is **created in your GitHub account or organisation, in one click, and owned by you**. Its private key and client secret go straight from GitHub to your engine's data folder. They never pass through tomosu, and tomosu has no app of its own that could reach your repositories. Your code stays where it is: the engine reads it in your environment, and GitHub only receives the pull requests you ask for.

The app:

- asks for **contents: write, pull requests: write, metadata: read**, and nothing else;
- has **no webhook**, so GitHub sends the engine nothing on its own;
- is **private** (only your account or organisation can install it);
- is installed only on the **repositories you choose**.

## Connect from the console

1. Start the engine (`tomosu run`). Note the **start-up key** it prints (or the one you set with `TOMOSU_UI_TOKEN`).
2. Open **Integrations → Connect GitHub** (or go to `/connect/github`).
3. Optionally type the **organisation** to create the app in (leave it empty for your personal account) and check the **address of this console**. People's browsers come back to that address after signing in, so use the one they open, for example `https://tomosu.internal.example`.
4. Enter the start-up key and press **Create the app on GitHub**. GitHub shows the app's name and permissions. Press **Create GitHub App**.
5. GitHub then asks **which repositories** to install it on. Choose them and press **Install**.
6. Back in the console, press **Sign in with GitHub**.

## Connect from the terminal

```bash
tomosu connect github --org acme --console https://tomosu.internal.example
tomosu login github            # opens the browser; --device prints a code for terminals without one
tomosu auth status             # app, who is signed in, and the repositories you can open pull requests on
tomosu logout
tomosu disconnect github       # forget the app's keys on this engine (then delete the app on GitHub)
```

`connect github` runs a temporary page on this machine (port 7699, `--port` to change it) that sends the app description to GitHub. The keys are kept in the data folder (`--data-dir`, `TOMOSU_DATA_DIR`), so run it with the same data folder as the engine. `login github --device` needs **Device Flow** turned on in the app's settings on GitHub (General → "Enable Device Flow").

## Who may do what

| Action | Who |
|---|---|
| Look at anything | Anyone who can open the console |
| Accept / reject a finding, rule edits, contributions | People with **write (push) access** to the finding's repository on GitHub |
| Settings, integrations, connect / disconnect | **Admins**: the logins in `run.admins`; when the list is empty, repository admins on GitHub, or anyone with push access if nobody is an admin |
| Anything, from scripts and CI | The **machine key** (the start-up key, `TOMOSU_UI_TOKEN` or `--ui-token-file`) |

The machine key keeps working after GitHub is connected. Keep it in your CI secrets. Every change records who made it in the operations log (the dashboard's activity list): the GitHub login, or "machine key".

```yaml
# config.yaml
run:
  admins: [ana, ben]          # TOMOSU_RUN_ADMINS=ana,ben
integrations:
  github:
    api: https://github.acme.example/api/v3   # GitHub Enterprise Server only
    web: https://github.acme.example          # only when it does not follow from api
```

## Security notes

- Sign-in uses GitHub's OAuth web flow with a one-time `state` value. The session is a random value in an `HttpOnly`, `SameSite=Lax` cookie, valid for 12 hours or until you sign out or restart the engine. The engine keeps sessions in memory only.
- Every change from a signed-in browser also needs a CSRF value that the page adds by itself.
- Sign-in tokens stay in the engine's memory (the console) or in `github/user.json` (the terminal). The app's keys are in `github/app.json`. Both files are readable by the engine's user only.
- Serve the console over HTTPS when it is not on localhost. Cookies are marked `Secure` behind HTTPS, including behind a proxy that sets `X-Forwarded-Proto: https`.

GitLab and Bitbucket keep using tokens for now (see [integrations](integrations.md)).
