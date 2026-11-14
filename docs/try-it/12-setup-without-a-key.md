# Try it: set up without a key, and access keys

**What you'll see:**

- Setting up the console on your own computer with one click, with no key to find or type.
- Making a named access key in the console for a script or an install, and revoking it.
- Doing the same from the terminal, if you prefer.

**Time:** about 10 minutes.

**You don't need to know how to program.**

---

## 1. One-time setup

If you followed an earlier guide, you're set up. Otherwise, do **section 1 of [guide 1](01-live-linking.md#1-one-time-setup)**. If you downloaded the code before this guide existed, download it again.

If the demo is already running from an earlier guide, reset it first so the engine starts fresh:

```
docker compose -f demo/docker-compose.yml down -v
```

## 2. Start the demo

```
docker compose -f demo/docker-compose.yml up -d --build
```

Wait two minutes, then open <http://127.0.0.1:7600/dashboard>.

## 3. Set up with one click

**What to look at:** a strip at the top says **View only**, with a **Set up Tomosu** link next to it (no key needed on this computer).

1. Click **Set up Tomosu**.
2. On the next page, the first box says **Set up Tomosu: nobody can sign in yet**. Click **Start setup**.

**What "working" looks like:** you land on **Connect GitHub**, and the bottom of the left menu says **Unlocked**. You didn't type any key. From here you could connect GitHub so your team signs in with it ([guide 7](07-connect-github.md)). For this guide, carry on to step 4.

**Why this is safe:** setup without a key only works on the computer that runs the engine, and only until GitHub is connected or an access key exists. Someone opening the console from another computer only sees **View only**.

## 4. Make an access key

Access keys are for scripts, CI and installs that have no person behind them. People sign in with GitHub.

1. Open **Settings** in the left menu and click **Access keys** (top right).
2. Type a name, for example `installer`, and click **Create key**.

**What "working" looks like:** a green box says **Key "installer" created** and shows a key starting with `ak_`, with a **Copy** button. Copy it now; it is never shown again. The list below shows the key's name, its first few letters, who made it and **Last used: never**.

3. Check the key works: in a terminal, run (paste your key in place of `PASTE-KEY`):

   ```
   curl -H "Authorization: Bearer PASTE-KEY" http://127.0.0.1:7600/api/keys
   ```

   You get a short list in JSON with your key's name. Reload the Access keys page: **Last used** now has a time.

4. Click the **✗** next to the key to revoke it, then run the same `curl` again. This time it answers `only admins can list access keys`: the key stopped working at once.

## 5. The same from the terminal (optional)

If you'd rather not use the console, the engine's own computer can manage keys from the terminal:

```
docker compose -f demo/docker-compose.yml exec engine tomosu keys create --name CI --data-dir /data
docker compose -f demo/docker-compose.yml exec engine tomosu keys list --data-dir /data
docker compose -f demo/docker-compose.yml exec engine tomosu keys revoke CI --data-dir /data
```

Outside the demo (the engine installed directly), it's just `tomosu keys create --name CI`, `tomosu keys list` and `tomosu keys revoke CI`. A key made in the terminal shows up on the Access keys page right away, and the other way round.

## 6. Reset

```
docker compose -f demo/docker-compose.yml down -v
```

This removes everything, including the keys. The next start offers **Set up Tomosu** again.

## If something looks wrong

| You see | Do this |
|---|---|
| No **Set up Tomosu** link, only **Unlock to make changes** | GitHub is already connected or a key already exists (an earlier guide). Reset (step 6) and start again, or type the demo's key `demo-token-change-me`. |
| "First-time setup without a key is only possible on the computer that runs the engine" | Open the console at `http://127.0.0.1:7600` on the same computer that runs Docker. |
| `curl` says `only admins can list access keys` before you revoked | Check you pasted the whole key, starting with `ak_`. |
