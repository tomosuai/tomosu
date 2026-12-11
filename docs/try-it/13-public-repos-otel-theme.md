# Try it: scan a public repository, watch progress, connect OpenTelemetry, pick a theme

**What you'll see:**

- Scanning any public GitHub repository with no GitHub connection or setup.
- A small window at the bottom right showing each scan's progress as a percentage.
- The **Connect** page showing your production data (OpenTelemetry) next to GitHub.
- A **System default / Light / Dark** switch in Settings.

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

Wait two minutes, then open <http://127.0.0.1:7600/scan>. If the top says **View only**, open the one-time unlock link the engine printed: run `docker compose -f demo/docker-compose.yml logs engine | grep unlock` and open the address after **unlock** (it works once, within 15 minutes). Or click **Unlock to make changes** and type the demo's key `demo-token-change-me`. Then open <http://127.0.0.1:7600/scan> again.

## 3. Scan a public repository

1. In **Scan a public repository**, type `pallets/click` (or paste any public GitHub address, such as `https://github.com/psf/requests`) and click **Show branches**.
2. The branch list appears with the default branch selected (marked **(default)**). Click **Scan this branch**.

**What "working" looks like:**

- A small window appears at the bottom right: **Scanning 1 branch**, the repository and branch, a progress bar, the percentage, and what it's doing (*Downloading the code…*, *Reading the code…*, *Running the checks…*).
- When it reaches 100%, the window says how many findings it found, with a **View** link. The **Scanned branches** table below updates by itself and lists the repository with the type **Public**.
- Start a second scan while the first is running: both show in the window, each with its own percentage.
- Click **×** in the window to hide finished scans.

The code was downloaded to a temporary folder in the engine, checked and deleted; only the findings are kept. GitHub allows about 60 requests an hour without signing in, which is plenty for trying it.

## 4. Production data: OpenTelemetry

Open **Setup health** (<http://127.0.0.1:7600/health>). (**Connect** has a short box that links here.)

**What "working" looks like:**

- Below the checks, **Production: OpenTelemetry · runtime** has three steps, and the first has a tick: **Receiving data**, with how many spans, metric points and log records arrived from how many services.
- **How to receive your data** says the engine runs in a Docker container and has three steps. **1.** Where to send: from containers on `tomosu-demo_default`, `engine:4317` (gRPC) and `http://engine:4318` (HTTP); from your own computer the engine is not reachable unless its ports are published. Then the lines to add to an OpenTelemetry Collector (safe settings) or the SDK variables. **2.** `OTEL_SERVICE_NAME` and `service.version`. **3.** What a code index is and what links it to a service (`service.name` = `--service`, `service.version` = the indexed commit or `--version` label), then a full example for a made-up repository `acme/payments-service` (service `payments`): clone, check out the deployed commit, `tomosu index`, copy it into the engine, and the two `OTEL_*` settings the app reports. The section is general guidance and lists none of your services; which services are linked to code is on **Runtime**.
- **Settings** starts with **OpenTelemetry · production data**: the listen address, the two ports, the address and Docker network apps use to reach the engine (the demo sets them to `engine` and `tomosu-demo_default`), the index folder and source folders.
- There's no section for pull request comments from CI any more; that's set up from the command line.

## 5. Pick a theme

Open **Settings**. At the top, **Appearance** has **System default**, **Light** and **Dark**. Click **Dark**: the console turns dark straight away, and stays dark on every page and after a reload. **System default** follows your computer's setting again.

## 6. Reset

```
docker compose -f demo/docker-compose.yml down -v
```

## If something looks wrong

| You see | Do this |
|---|---|
| "GitHub has no public repository …" | Check the spelling (`owner/name`), or that it really is public. Private repositories are scanned with the GitHub App (guide 11). |
| "GitHub is limiting requests from this engine" | You've hit GitHub's limit for anonymous use; wait up to an hour. |
| The scan window says *failed* | Hover or read the message under the bar; then try again. Very large repositories (over 1 GB or 100,000 files) are refused. |
| **Waiting for data** on Setup health | The demo's load generator needs a minute or two after start. |
