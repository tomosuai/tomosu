# Try it: unlock the PRI with Google or GitHub

The PRI card on **Findings** is locked until you sign up for Tomosu cloud. This guide shows it unlocking on your own computer. You do not need to read any code.

## What you need

- Docker Desktop, or the `tomosu` program already running (`tomosu run`), with at least one code index so there is a repository to score (the demo has one: see guide 1).
- An engine built from this repository with `make build`, Docker or `setup.sh`: those already point at Tomosu cloud. (A plain `go build` has no cloud address, so it never connects.)

## Steps

1. Make sure the engine can reach Tomosu cloud: it uses the address it was built with. To use another one, set `cloud.url` in `config.yaml` or `TOMOSU_CLOUD_URL` (it must be `https`, except for localhost).
2. Open the console and unlock this browser (guide 12). Open **Findings** and pick a repository. The PRI card shows a lock and a blurred sample.
3. Click the card, then **Continue with Google**. You go to Google, sign in, and come back to the engine. The page says *Signed in as you@example.com*.
4. The card now says **Waiting**. The first score appears within a minute (the engine syncs right after you sign in). There is nothing to press: from then on every Accept, Reject or finished scan updates the score within seconds, and the engine checks again every minute.
5. The card shows a number, a band (Fragile under 50, Good 50 to 74, Reliable 75 and up) and how many of the 8 indices it used. The PRI page lists each index. An index shows *no data* when the engine has nothing to report for it: connect OpenTelemetry (guide 3) to add runtime signals.

## What to check

- **Nothing for the PRI is sent before step 3.** Open `/api/pri/preview` in the console to see exactly what would be sent: numbers and random codes, never repository names or code.
- **Cut the engine off from the cloud** (turn off your network) **and reload Findings.** The findings are the same; the PRI page shows the last error.
- **Sign out** on the PRI page, or run `tomosu cloud logout`. The card locks again and the cached scores are deleted.
- `tomosu cloud status` tells you whether this engine is signed in, and when it last synced.

## Behind a proxy or a gateway

Set `cloud.proxy: http://proxy.example.com:3128` (or `HTTPS_PROXY`), and `cloud.ca_file: /path/to/ca.pem` if the proxy or gateway uses a private certificate.

## Start over

`tomosu cloud logout`, then delete nothing else: the engine's own findings and settings are not touched.
