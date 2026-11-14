# Rule updates for air-gapped installs

An air-gapped engine never reaches the rules registry. Bundles cross the gap in two steps:

1. **Download** on a machine that can reach the registry, into an *outbox*.
2. **Load** into the engine from an *inbox*, by hand or automatically.

Both steps can run **unattended** from cron, systemd timers or Kubernetes CronJobs, and both can also be done **by hand**, from the command line or the local UI. Every path uses the same verification code: checksums, signature, license, no-downgrade, reject handling and status reporting. A bundle that one path accepts, every path accepts.

The same commands work for every channel (community, dev and Pro).

```
connected side                        your transfer                 air-gapped side
┌───────────────────────────┐        (rsync, diode, USB,          ┌──────────────────────────────┐
│ tomosu rules pull ──► outbox ──────► approved file share) ──────► inbox ──► engine verifies │
│  (cron / by hand)         │                                      │  watcher, `rules import`, or │
└───────────────────────────┘                                      │  upload page in the local UI │
                                                                   └──────────────────────────────┘
```

## What crosses the gap

Each pull writes a *transfer set* of three files:

| File | Purpose |
|---|---|
| `rules-<channel>-<version>.json` | The bundle |
| `rules-<channel>-<version>.json.sig` | Its detached signature |
| `rules-<channel>-<version>.json.transfer.json` | Manifest: every file's size and SHA-256, plus channel, version and digest. **Written last.** |

The engine only picks up a set once its manifest is present. If the manifest arrives before the other files (some copy tools don't preserve order), the set waits, up to `--grace` (default 10 minutes), for the rest to arrive. After that it is rejected as incomplete. For the fastest pickup, copy the manifest last.

## Step 1: download (connected side)

```bash
tomosu rules pull --channel pro --out /srv/tomosu/outbox \
  --license-file /etc/tomosu/license-token \
  --trust /etc/tomosu/trusted-keys.json
```

- **Non-interactive.** The license token comes from `--license-file` or `TOMOSU_LICENSE_TOKEN`, and the registry from `--registry` or `TOMOSU_REGISTRY_URL`.
- **Idempotent.** Repeated runs download nothing until a new release exists. This holds even after your transfer job has moved the files away, because a small `.last-pull-<channel>.json` state file in the outbox remembers the last pull.
- **Verified before writing.** The digest is always checked. With `--trust`, the signature is checked too. Nothing reaches the outbox unless the download passes.
- **Atomic.** Files are written under temporary names and renamed into place, with the manifest last.
- `--json` prints a machine-readable result.

| Exit code | Meaning |
|---|---|
| 0 | New bundle written to the outbox |
| 10 | Up to date, nothing written |
| 3 | License token rejected |
| 4 | Registry unreachable (retry later) |
| 5 | License expired or not entitled to this channel |
| 6 | Download failed verification |
| 7 | No release on this channel |
| 1 | Other error |
| 2 | Usage error |

**By hand:** run the same command yourself. A download button in the customer portal arrives with the cloud milestone and produces the same three files.

## Step 2: load (air-gapped side)

### Automatically: inbox watcher

The engine watches an inbox folder and installs complete sets as they appear. The newest bundle ends up active, even after a backlog. Sets that installed (or were already active) move to `inbox/processed/`. Sets that failed a check move to `inbox/rejected/`, with a `<name>.reason.txt` saying why. Nothing that fails a check ever changes the active rules.

```bash
# long-running, alongside the local UI
tomosu ui --data-dir /var/lib/tomosu --inbox /var/lib/tomosu/inbox

# or as a standalone watcher
tomosu rules watch --data-dir /var/lib/tomosu --interval 1m

# or one pass at a time from cron
tomosu rules watch --once --data-dir /var/lib/tomosu
```

### By hand: command line

```bash
tomosu rules import rules-pro-2026.11.10.json                  # bundle + .sig (+ manifest if next to it)
tomosu rules import rules-pro-2026.11.10.json.transfer.json    # the set, with checksums
tomosu rules import /media/usb/outbox/                         # every set in a folder
```

### By hand: local UI

`tomosu ui` serves the local engine UI on `127.0.0.1:7600` (change it with `--addr`). The page shows the active and previous bundles and recent attempts from every path. It also has an **Upload a bundle** form: choose the bundle, its signature and, optionally, the transfer manifest, which adds the checksum check.

Uploading and rolling back need the **UI token** (the start-up key). Type it once on the unlock page (`/unlock`), or open the one-time unlock link printed when the UI starts; the browser then stays unlocked. Scripts send it as `Authorization: Bearer <token>`. The upload page is not in the console's menu; open `/rules` directly.

- By default a new one-time token is printed when the UI starts and works until that process exits.
- For a fixed token, use `--token-file` or `TOMOSU_UI_TOKEN`, at least 16 characters.
- The token is never shown in the page. Viewing status needs no token.
- Scripts can call the same endpoint: `POST /api/rules/import` (multipart fields `bundle`, `signature`, optional `manifest`) with `Authorization: Bearer <token>`.

### Exit codes for import and watch

| Exit code | Meaning |
|---|---|
| 0 | At least one bundle installed |
| 10 | Nothing new (already active, or empty inbox) |
| 20 | At least one bundle rejected; the active rules did not change |

### Checks applied on every path

1. Sizes and SHA-256 against the transfer manifest, when present (the watcher always requires one).
2. Signature against the trusted keys (`--trust` or `TOMOSU_TRUST`). Several keys can be trusted at once, for key rotation.
3. Pro bundles: bound to this installation's license (`--license-id` or `TOMOSU_LICENSE_ID`) and not expired.
4. The manifest's channel, version and digest must match the bundle itself.
5. **No downgrade:** a bundle older than the active one on the same channel is refused, so a stale or replayed bundle can't undo precision fixes. Use `--allow-downgrade` deliberately, or `rules rollback`.

### Status and rollback

```bash
tomosu rules status [--json]     # active, previous, last attempt (also in the UI and GET /api/rules/status)
tomosu rules rollback            # previous bundle becomes active again (also in the UI)
```

`<data-dir>/rules/status.json` holds the same information for monitoring tools. `doctor` will report it when `doctor` lands.

## Scheduler examples

### cron (both sides)

```cron
# connected side: pull daily at 02:17, then hand the outbox to your transfer tool
17 2 * * *  tomosu rules pull --channel pro --out /srv/outbox --license-file /etc/tomosu/token --trust /etc/tomosu/keys.json; [ $? -eq 0 ] && /usr/local/bin/push-to-gap /srv/outbox

# air-gapped side: install whatever has arrived, every 5 minutes
*/5 * * * * tomosu rules watch --once --data-dir /var/lib/tomosu >> /var/log/tomosu-rules.log 2>&1
```

### systemd timer (connected side)

```ini
# /etc/systemd/system/tomosu-pull.service
[Service]
Type=oneshot
ExecStart=/usr/local/bin/tomosu rules pull --channel pro --out /srv/outbox --license-file /etc/tomosu/token --trust /etc/tomosu/keys.json
SuccessExitStatus=10

# /etc/systemd/system/tomosu-pull.timer
[Timer]
OnCalendar=daily
RandomizedDelaySec=1h
Persistent=true
[Install]
WantedBy=timers.target
```

### Kubernetes CronJob (air-gapped cluster)

Mount the volume your transfer process writes to as the inbox:

```yaml
apiVersion: batch/v1
kind: CronJob
metadata: { name: tomosu-rules-import }
spec:
  schedule: "*/5 * * * *"
  concurrencyPolicy: Forbid
  jobTemplate:
    spec:
      template:
        spec:
          restartPolicy: Never
          containers:
            - name: import
              image: ghcr.io/tomosuai/tomosu:VERSION   # set from branding.yaml
              args: ["rules", "watch", "--once", "--data-dir", "/data", "--inbox", "/inbox"]
              volumeMounts:
                - { name: data,  mountPath: /data }
                - { name: inbox, mountPath: /inbox }
          volumes:
            - { name: data,  persistentVolumeClaim: { claimName: tomosu-data } }
            - { name: inbox, persistentVolumeClaim: { claimName: tomosu-inbox } }
```

Exit code 10 means "nothing new". Treat it as success in schedulers that alert on non-zero exits.

## Not yet in this milestone

- **Pro encryption (Edition 2)** plugs into the same import path. Decryption becomes one more check between signature and install, so none of the commands above change.
- **Offline license activation** (`license activate --offline`), **signal export** for the return trip, the **portal download button** and `doctor` reporting arrive with the cloud milestone.
- The running engine (`tomosu run`) will host the watcher and UI itself. Until then, `tomosu ui --inbox` does both.
