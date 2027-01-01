# Code indexes: build, publish, pull

The running engine links production signals to code through **code indexes**: the facts the checks run against, for one repository at one commit. Indexes are built in CI and delivered to your own storage. The engine reads them from there, so it never needs repository credentials. Indexes hold facts and short fragments (call names, argument values, SQL strings), never whole source files.

```
CI (every push to main)                  your storage                 engine (tomosu run)
tomosu index . --pack --out dist   ──►   s3:// gs:// azblob://   ──►  pulls new packages every minute,
tomosu index push --to <store> dist      or a shared folder           verifies them, links production
```

The console's **Indexes & storage** page shows what is loaded and what is in it: the repository and commit, the languages, how many files and lines it covers, how many sites the checks can match and of what kind (calls, functions, loops, SQL, error handling), the file's size and path on disk, and a per-file breakdown. A file the parser could not fully read says so, because part of it is not being checked.

## 1. Build a package

```bash
tomosu index . --pack --out dist/indexes --service shop
```

This writes `dist/indexes/<owner>-<repo>@<commit>.json.gz` (the index, gzip-compressed, about 10× smaller) and `<owner>-<repo>@<commit>.manifest.json`. The manifest holds the repository, commit, services, languages, counts and the SHA-256 of the data file. The same commit always produces the same bytes.

To let the engine check that an index really came from your CI, sign it with your own key:

```bash
tomosu keys generate --out ci-keys          # once; keep ci-keys/signing.json as a CI secret
tomosu index . --sign-key ci-keys/signing.json --out dist/indexes
```

## 2. Push the batch

```bash
tomosu index push --to s3://acme-tomosu-index/shop dist/indexes
```

`index push` uploads every package under the given folders, files or plain `.json` indexes. Plain `.json` indexes are packed first.

- **Idempotent.** A package already stored with identical content is skipped, so it is safe to run on every commit and to re-run a failed job.
- **Safe ordering.** Each data file is uploaded before its manifest. A reader that sees a manifest always finds complete data.
- **Retries.** Each object is tried up to `--attempts` times (default 5), with backoff doubling from 0.5 s plus jitter. Refused credentials are not retried.
- **Parallel.** `--concurrency` uploads at once (default 4).
- **Checked.** A package that fails its own digest locally is refused before anything is sent.

| Option | Default | Meaning |
|---|---|---|
| `--to <location>` | `$TOMOSU_INDEX_STORE` | Where to upload (see Storage). |
| `--concurrency <n>` | 4 | Parallel uploads. |
| `--attempts <n>` | 5 | Tries per object. |
| `--force` | off | Upload even when the same package is stored. |
| `--json` | off | Print the result as JSON (`uploaded`, `unchanged`, `failed`, per package). |

Exit codes: `0` every package uploaded or already stored, `1` at least one failed, `2` usage error.

## 3. The engine pulls

```bash
tomosu run --index-source s3://acme-tomosu-index/shop \
  --index-key ci-keys/signing.pub.json --index-require-signed
```

The engine looks for new manifests every `--index-pull-interval` (default 1 minute), downloads only what changed, verifies each package, and writes it to its index folder (`--index-dir`). The index folder is then picked up without a restart.

Verification checks the digest, and the signature when keys are configured. A package that fails is never written to the index folder. It is reported and tried again after a wait that grows from one minute to an hour, or at once when it changes. If storage is unreachable, the engine keeps working with the indexes it already has.

Every index is also checked before it is used: it may be at most `run.index_max_mb` megabytes, compressed or decompressed (default 256; raise it, up to 2048, for a very large repository), list at most a million files, and every file path in it must be relative and stay inside the repository (no `/` at the start, no `..`). Files are never read through a symbolic link that points out of the repository.

The engine keeps the newest `--index-keep` packages per repository (default 20). It always keeps a repository's newest package.

### Or choose the storage in the console

**Settings → Code indexes** sets the same thing without command-line flags. Pick the storage from the list and fill in only its fields; the others are hidden:

| Storage | Fields |
|---|---|
| Local folder | Index folder (`run.index_dir`). CI or a volume puts the indexes there. |
| Amazon S3 (or S3-compatible) | Bucket, folder inside it, region, endpoint (only for MinIO, R2, Ceph), access key id and secret access key |
| Google Cloud Storage | Bucket, folder inside it, HMAC access id and HMAC secret |
| Azure Blob Storage | Storage account, container, folder inside it, account key or SAS token, endpoint (only for Azurite) |

The index folder stays the one place the engine reads from: with a bucket chosen, new packages are pulled into it every **pull interval** (`run.index_pull_interval`, default 1 minute). **Test connection** checks the values in the form without saving them: it lists the bucket (read-only) and says how many code index packages it found, or why it could not. **Validate and save** writes the plain values to the config file and the keys to `.env` (never shown again); restart the engine to apply them.

Empty keys on S3 fall back to the environment (`AWS_ACCESS_KEY_ID`, or the pod's workload identity), so a Kubernetes install can leave them empty. When a storage is chosen here, the engine uses it. `--index-source` and `$TOMOSU_INDEX_STORE` are used only while Settings has no storage chosen (Local folder), which is how CI and containers without a console point the engine at a bucket.

| Setting | Variable | Meaning |
|---|---|---|
| `run.index_store` | `TOMOSU_RUN_INDEX_STORE` | `local` (default), `s3`, `gcs` or `azure` |
| `run.index_dir` | `TOMOSU_RUN_INDEX_DIR` | Index folder (default `<data dir>/indexes`) |
| `run.index_bucket` | `TOMOSU_RUN_INDEX_BUCKET` | Bucket (S3, GCS) or container (Azure) |
| `run.index_prefix` | `TOMOSU_RUN_INDEX_PREFIX` | Folder inside the bucket |
| `run.index_region` | `TOMOSU_RUN_INDEX_REGION` | S3 region |
| `run.index_endpoint` | `TOMOSU_RUN_INDEX_ENDPOINT` | S3-compatible store or Azurite address |
| `run.index_azure_account` | `TOMOSU_RUN_INDEX_AZURE_ACCOUNT` | Azure storage account |
| `run.index_pull_interval` | `TOMOSU_RUN_INDEX_PULL_INTERVAL` | How often to look for new packages (at least 10s) |
| `run.index_access_key_id` | `TOMOSU_RUN_INDEX_ACCESS_KEY_ID` | S3 access key id or GCS HMAC access id (secret) |
| `run.index_secret_key` | `TOMOSU_RUN_INDEX_SECRET_KEY` | S3 secret access key or GCS HMAC secret (secret) |
| `run.index_azure_key` | `TOMOSU_RUN_INDEX_AZURE_KEY` | Azure account key (secret) |
| `run.index_azure_sas` | `TOMOSU_RUN_INDEX_AZURE_SAS` | Azure SAS token with read and list (secret; used before the key) |

For cron jobs or an air-gapped transfer, the same pull runs once:

```bash
tomosu index pull --from s3://acme-tomosu-index/shop --to /var/lib/tomosu/indexes --keep 20
```

| Option | Default | Meaning |
|---|---|---|
| `--from <location>` | `$TOMOSU_INDEX_STORE` | Where to read from. |
| `--to <folder>` | — | The index folder to fill. |
| `--keep <n>` | 0 (all) | Packages kept per repository. |
| `--max-age <duration>` | 0 (never) | Drop older packages, keeping each repository's newest. |
| `--index-key <file>` | — | Trusted public key (repeat during a key rotation). |
| `--require-signed` | off | Refuse unsigned packages. |
| `--json` | off | Print the result as JSON. |

Exit codes: `0` success, `1` storage error, `3` one or more packages rejected.

## Storage

| Location | Service | Credentials (environment) |
|---|---|---|
| `/path` or `file:///path` | A local or mounted folder (NFS, a Kubernetes volume) | None |
| `s3://bucket/prefix` | Amazon S3 | `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` (and `AWS_SESSION_TOKEN`), or workload identity: `AWS_WEB_IDENTITY_TOKEN_FILE` + `AWS_ROLE_ARN` (EKS IRSA). Region from `?region=` or `AWS_REGION`. |
| `s3://bucket/prefix?endpoint=https://minio:9000` | S3-compatible: MinIO, Ceph, Cloudflare R2, Wasabi | As for S3. Path-style addressing is used with a custom endpoint. |
| `gs://bucket/prefix` | Google Cloud Storage (S3-compatible API) | An HMAC key: `GCS_HMAC_ACCESS_ID`, `GCS_HMAC_SECRET`. |
| `azblob://account/container/prefix` | Azure Blob Storage | `AZURE_STORAGE_SAS_TOKEN`, or `AZURE_STORAGE_KEY`. For Azurite, add `?endpoint=http://127.0.0.1:10000/devstoreaccount1`. |

Credentials are never part of the location, so it is safe to log.

**Permissions.** The engine needs only list and read on the prefix. CI needs list, read and write.

**Expiring old packages.** The engine applies its own retention. To expire old packages in the bucket, use the storage's lifecycle rules (for example, delete objects older than 90 days under the prefix).

## In CI

GitHub Actions, using the bundled action (`action/`):

```yaml
- uses: tomosuai/tomosu/action@v0.1.0
  with:
    mode: index
    store: s3://acme-tomosu-index/shop
    service: shop
  env:
    AWS_ACCESS_KEY_ID: ${{ secrets.TOMOSU_INDEX_AWS_KEY }}
    AWS_SECRET_ACCESS_KEY: ${{ secrets.TOMOSU_INDEX_AWS_SECRET }}
```

Any other CI runs the same two commands; see `docs/ci/` for GitLab CI and Jenkins.
