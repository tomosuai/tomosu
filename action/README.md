# GitHub Action

Runs the reliability engine in GitHub Actions. It has two modes:

- **`scan`**, for pull requests. Findings on the changed lines go to code scanning as SARIF, and into one summary comment. The comment is updated on later pushes rather than duplicated. Each finding has its risk and drop-in fix.
- **`index`**, for pushes to the main branch. It builds a packaged code index for the commit and pushes it to your own storage, where the running engine picks it up ([docs/code-indexes.md](../docs/code-indexes.md)).

The engine is built from this repository's source, so no account or download is needed. The scan runs on your runner; see [PRIVACY.md](../docs/PRIVACY.md) for how code and data are handled. Pull request comments contain pre-merge results only; production evidence is never posted.

## Pull requests

```yaml
name: reliability
on: pull_request
permissions:
  contents: read
  pull-requests: write     # the summary comment
  security-events: write   # SARIF upload
jobs:
  scan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0     # the scan compares with the base branch
      - uses: tomosuai/tomosu/action@main
        with:
          mode: scan
```

`@main` follows the latest code. Once a release is tagged, pin to it (for example
`tomosuai/tomosu/action@v0.1.0`, or that tag's commit SHA) so a change on `main` cannot change your CI.

## Publishing code indexes

```yaml
name: code-index
on:
  push:
    branches: [main]
permissions:
  contents: read
  id-token: write          # only for cloud OIDC sign-in
jobs:
  index:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: aws-actions/configure-aws-credentials@v4   # or set AWS_* secrets as env
        with:
          role-to-assume: arn:aws:iam::123456789012:role/code-index-writer
          aws-region: eu-west-1
      - uses: tomosuai/tomosu/action@main
        with:
          mode: index
          store: s3://acme-code-indexes/shop
          service: shop
          sign-key: ${{ secrets.INDEX_SIGN_KEY }}   # optional
```

For Google Cloud Storage, use `store: gs://bucket/prefix` with `GCS_HMAC_ACCESS_ID` and `GCS_HMAC_SECRET` in `env:`. For Azure, use `store: azblob://account/container/prefix` with `AZURE_STORAGE_SAS_TOKEN`.

## Inputs

| Input | Default | Meaning |
|---|---|---|
| `mode` | `scan` | `scan`, `index`, or `both`. |
| `path` | `.` | Folder to scan or index. |
| `base` | the PR's base branch | `scan`: report only lines changed since this ref. |
| `comment` | `true` | `scan`: post or update the summary comment. |
| `sarif` | `true` | `scan`: upload SARIF to code scanning. |
| `fail-on-findings` | `false` | `scan`: fail the job when there are findings. |
| `store` | — | `index`: `s3://`, `gs://`, `azblob://` or a folder. |
| `service` | — | `index`: the `service.name` values built from this code, comma-separated. |
| `version` | — | `index`: the release label, if `service.version` is not the commit. |
| `sign-key` | — | `index`: private key JSON (from `keys generate`) to sign the index; pass a secret. |
| `go-version` | the engine's `go.mod` | Go used to build the engine. |

Outputs: `findings`, `sarif-file`, `index-manifest`.
