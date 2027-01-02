# Development

## Layout

| Path | What |
|---|---|
| `engine/` | Open-source engine (Go). `cmd/engine` builds the single binary. |
| `engine/rules` | Check model, loader, validator, sandboxed CEL evaluator, Go analyzer registry |
| `engine/bundle` | Rule bundles: channels, signing, verification, license binding, hot-swappable store |
| `engine/ruletest` | Harness that runs checks against their examples |
| `engine/transfer` | Transfer manifests (file list, sizes, SHA-256) and atomic writes for moving bundles across an air gap |
| `engine/install` | The one install path behind CLI import, the inbox watcher and the UI upload: verify, no-downgrade, rollback, status |
| `engine/registry` | `rules pull` client and a folder-backed development registry |
| `engine/ui` | Local web UI: services, findings with fixes and reasoning, token-protected Accept/Reject, bundle status and upload/rollback |
| `engine/finding` | Recommendation model: origin labels, evidence, reasoning, fixes |
| `engine/indexer` | Language-neutral code index (files, sites, facts). `indexer/tsnode` copies a tree-sitter parse tree once per file; `indexer/python` and `indexer/javascript` extract the facts. A new language implements `indexer.Language` and calls `indexer.Register`, and nothing else changes |
| `engine/premerge` | Indexes a repository, runs pre-merge checks, builds findings; git diff support |
| `engine/report` | Text, JSON and SARIF 2.1.0 output |
| `engine/telemetry` | Normalized event model; OTLP decoding with attribute allowlist and redaction |
| `engine/redact` | Turns free text, SQL and URLs into value-free templates |
| `engine/ingest` | OTLP/gRPC and OTLP/HTTP receivers, bounded queues, load modes, per-source limits |
| `engine/graph` | Context graph in SQLite: services, instances, versions, aggregates, kept spans, logs, links |
| `engine/link` | Linking strategies from runtime events to code, with confidence |
| `engine/codestore` | Loads code indexes from a folder and picks the one for a running service version |
| `engine/runtime` | Windowed evaluation of runtime signals; active and resolved runtime findings |
| `engine/fixspec` | Fix template format (insert-only actions) shared by the rules and the language fixers |
| `engine/fixes` | Applies a fix template and verifies it: additive only, parses, signatures unchanged, resolves the finding; patch and edits |
| `engine/correlate` | Joins pre-merge and runtime findings by pairing and code location; origin labels and ranking |
| `engine/book` | The engine's recommendations: pre-merge checks on received indexes, joined with runtime findings, minus rejected ones |
| `engine/explain` | The reasoning trail behind a finding, shared by the CLI and the UI |
| `demo/` | Instrumented demo shop, partner services, load generator, collector config, Compose file |
| `engine/internal/snapshot` | Signed rules bundle embedded in the binary (filled by `make snapshot`) |
| `rules/` | Rules matrix data: the community rules, `tier: community`, open under Apache-2.0. |
| `branding.yaml` | The product name and URLs, in one place |

## Common tasks

```bash
make deps            # download the Go modules pinned in engine/go.sum and verify them
make tidy-check      # fails if `go mod tidy` would change engine/go.mod or go.sum
make third-party-licenses  # dist/THIRD_PARTY_LICENSES: licences of everything compiled into the binary
make build           # bin/<binary_name>
make test            # unit tests
make dev-keys        # throwaway signing key in .dev-keys/ (gitignored, never commit)
make rules-validate  # validate the rules matrix
make rules-test      # run check examples
make bundle-dev      # build, sign and verify a dev-channel bundle
make snapshot        # embed that bundle in bin/<binary_name> so scan works with no setup
make scan-smoke      # the built binary flags the planted lines in every check example
docker compose -f demo/docker-compose.yml up -d --build   # live demo (docs/try-it); scripts/check-demo.sh checks it
make rename-test     # prove the product can be renamed in one step
make ci              # everything CI runs
```

Building needs a C compiler, because the language parsers (tree-sitter) are C. GitHub's Ubuntu runners and most Linux and macOS machines have one.

## The engine image

```bash
docker build -t tomosu:local \
  --build-arg VERSION="$(git describe --tags --always --dirty)" \
  --build-arg COMMIT="$(git rev-parse --short HEAD)" .
```

`.git` is not in the build context (`.dockerignore`), so the image cannot work out its own
version: without the two arguments, `tomosu version` in it says `dev (unknown)`. A plain build
embeds the community rules signed with a throwaway development key; release images use the
release key (see [Releases](#releases)).

## Dependencies

`engine/go.mod` and `engine/go.sum` are committed. Builds (`make deps`, CI, the release workflow,
the Dockerfile and the GitHub Action) only download and verify the modules they pin; nothing runs
`go mod tidy` at build time. To add, upgrade or remove a dependency, change it in `engine/`, run
`go mod tidy`, and commit both files together; `make tidy-check` (part of `make ci`) fails if they
are out of step. A new dependency needs a licence file in its module, or
`make third-party-licenses` fails. Dependabot proposes weekly updates for Go modules, GitHub
Actions, the demo's Python packages and the Docker base images (`.github/dependabot.yml`).

The demo images install from `demo/requirements.lock` and `demo/litellm/requirements.lock`, which
pin every package, transitive ones too, with hashes (`pip install --require-hashes`). After
changing `demo/requirements.txt` or the LiteLLM version, regenerate the lock with the command at
the top of each file. Base images are pinned by digest with `scripts/pin-images.sh` (run it once
where Docker can reach the registries; `--check` lists any that are not), and Dependabot proposes
new digests. CI's `images` job scans the built engine and demo images for known vulnerabilities in
OS packages and bundled native code (Trivy); `make vulncheck` covers Go code. `go-pdf/fpdf` is
archived upstream: it has no known vulnerability, and replacing it is on the follow-up list.

Third-party GitHub Actions, in the workflows and in `action/action.yml`, are pinned to a full
commit SHA with the version in a comment. Keep it that way when you add or bump one:

```bash
gh api repos/<owner>/<repo>/git/ref/tags/<tag>     # an annotated tag gives a tag object:
gh api repos/<owner>/<repo>/git/tags/<sha>          # its object.sha is the commit
```

## Naming

Never write the product name in code. Use `internal/brand` (set from `branding.yaml` through `-ldflags`) or read it from configuration. To rename:

```bash
scripts/rename.sh <new-name> ["Display Name"]
```

The script updates `branding.yaml`, rewrites every tracked file, and fails if the old name remains anywhere. CI runs it on a scratch copy with a dummy name.

## Signing keys

- **Development:** `make dev-keys` writes `.dev-keys/signing.json` (private) and `signing.pub.json`. These are disposable and gitignored.
- **Production:** maintainer-held keys in a cloud KMS, signing with Sigstore/cosign. That plugs in behind `bundle.Signer`; nothing else changes.
- **Releases:** a dedicated release key signs the community rules embedded in release binaries and images (see [Releases](#releases)).
- Engines trust a keyring of several public keys at once, so keys can be rotated without breaking installed engines.

## Releases

Pushing a tag such as `v0.1.0` runs `.github/workflows/release.yml`: binaries for Linux and macOS
(amd64 and arm64) with checksums on the GitHub Release, the engine image on the registry named
in `branding.yaml` (`container_registry`), and the MCP install packages (npm, the Homebrew tap, the
Claude Desktop extension and the MCP Registry entry; see [mcp.md](mcp.md)). A tag with a hyphen (`v0.2.0-rc.1`) is a pre-release and
does not move the image's `latest` tag.

How the workflow is laid out:

- **`sign-rules`** is the only job that reads the release key. It signs the community rules once
  (`make rules-release`) and checks them against `release.pub.json`.
- **`release-build.yml`** builds everything from that one bundle and checks it, reading no
  secrets: the four binaries (each smoke-tested and its tarball's files checked), `checksums.txt`,
  the MCP install packages, and the image for both platforms (the amd64 image is run and its
  labels checked).
- **The publish jobs** then put out what it built: the GitHub Release, the image (pushed from the
  layers that were checked, cached for that run only), npm and the Homebrew tap.

`release-dryrun.yml` runs the same `release-build.yml` with a throwaway key, on pull requests that
change the release files and by hand (Actions → release-dryrun → Run workflow). A passing dry run
has run every build step of a release; only the publishing is left untried.

Each tarball holds the binary, `LICENSE` (AGPL-3.0-only, the engine), `ADDITIONAL-TERMS.md`
(its section 7 terms), `TRADEMARKS.md`, `LICENSE-rules` (Apache-2.0,
the community rules embedded in the binary, from `rules/LICENSE`), `NOTICE`, `README.md` and
`THIRD_PARTY_LICENSES` (generated at release time by `make third-party-licenses`, for that
platform); the image has the same six legal files in `/usr/share/doc/tomosu/`. The tarballs, `checksums.txt`, the Claude
Desktop extension, the Homebrew formula and `server.json` get a build provenance attestation (also
attached to the release as `tomosu_<tag>.intoto.jsonl`, for `gh attestation verify --bundle`), and the image gets an SBOM and provenance from BuildKit, a
provenance attestation and a keyless cosign signature:

```bash
gh attestation verify tomosu_v0.1.0_linux_amd64.tar.gz --repo <owner>/<repo>
gh attestation verify oci://ghcr.io/<owner>/tomosu:v0.1.0 --repo <owner>/<repo>
cosign verify ghcr.io/<owner>/tomosu:v0.1.0 \
  --certificate-identity-regexp '^https://github.com/<owner>/<repo>/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

### Checking a release candidate end to end

Before announcing a release, push a pre-release tag (`v0.2.0-rc.1`) and check what it published
from a clean machine, not from CI:

```bash
scripts/release-verify.sh v0.2.0-rc.1
```

It checks, as a user meets them: the assets, their checksums and build provenance (tarballs,
`checksums.txt`, the Claude Desktop extension, the formula, `server.json`); the image's provenance,
cosign signature, SBOM, MCP Registry label and a trivy scan (findings accepted with a reason and an
expiry are in `.trivyignore.yaml`); an MCP handshake from the image; `install.sh`, then `version`
and a scan; the Claude Desktop extension started as Claude Desktop starts it; the npm package on
its dist-tag, with provenance, started with `npx`; `server.json` against the MCP Registry; and the
Homebrew tap. For a release (no hyphen) it also checks that the release is GitHub's latest and that
the tap has its formula. It needs `gh`, `docker`, `cosign`, `trivy`, `node`, `curl`, `python3` and
`mcp-publisher`, and writes `release-verify-<tag>.log`.

Then install the Claude Desktop extension from the release in Claude Desktop itself.

### Before the first release

Done for `tomosuai/tomosu` (v0.1.0 was released with it); the steps stay here for forks that
publish their own releases.

The workflow's first job (`preflight`) stops the release in seconds, with a message pointing
here, if the first two items are missing.

1. **Release signing key.** Generate it, commit the public half, and store the private half as a
   secret:

   ```bash
   make build
   ./bin/tomosu keys generate --out ~/tomosu-release-key     # keep this folder offline, with a backup
   cp ~/tomosu-release-key/signing.pub.json engine/internal/snapshot/release.pub.json
   git add engine/internal/snapshot/release.pub.json && git commit -s -m "Release signing public key"
   ```

2. **The `release` environment and its `RULES_RELEASE_KEY` secret.** Create the environment
   (Settings → Environments → `release`), limit its deployments to tags matching `v*`, then
   `gh secret set RULES_RELEASE_KEY --env release < ~/tomosu-release-key/signing.json`. Keep it an
   environment secret, not a repository secret: anyone who can push a branch can run a workflow
   that reads repository secrets.
3. **Packages.** The image job pushes to `ghcr.io` with the workflow token. After the first push,
   make the package public (organization **Packages**, package settings) and link it to the
   repository, or `docker pull` needs a login.
4. **Actions settings.** Keep the default workflow token read-only (the workflows ask for what
   they need per job), and allow the actions the workflows use (GitHub's own, `docker/*` and
   `sigstore/cosign-installer`) if the organization restricts them.
5. **Rulesets.** Only maintainers may create `v*` tags, since a tag push publishes a release; and
   pull requests to `main` must pass the `ci` and `dco` checks. The workflow also refuses a tag
   whose commit is not on `main`.
6. **Dry run.** Run `release-dryrun` on the commit to release, then push a pre-release tag
   (`v0.1.0-rc.1`), which tries the publishing too and does not move `latest`. If a release run
   fails, fix it, delete the tag (and the release, if one was created), and tag again.

If a tag was pushed before `release.pub.json` was committed, delete the tag
(`git push --delete origin <tag>`), commit the key, and tag the new commit.

**Each release:**

```bash
git tag v0.1.0 && git push origin v0.1.0
```

Locally, `make snapshot-release RELEASE_KEY=<signing.json> VERSION=<tag>` builds the same binary: it
runs `make rules-release` (sign) and `make snapshot-signed` (embed), the two halves the workflow
runs in different jobs. The build stops if the bundle's signature does not match `release.pub.json`.
The image build never sees the key: it gets the signed bundle as the build context `rules`
(`docker build --build-arg RELEASE=1 --build-arg VERSION=<tag> --build-context rules=<folder> .`).

### Rolling back a release

Never reuse a version number: fix forward with a new tag (`v0.1.1`, or `-rc.N+1` for a candidate).
For the first release there is no previous version to go back to: skip the "previous" parts below and
mark, deprecate or revert only.

**A bad release** (broken binary, wrong files, a security problem):

1. **Stop new installs from the GitHub Release.** Mark it as a pre-release so `install.sh` and
   "latest" stop picking it (`gh release edit <tag> --prerelease`), or delete it if it must not be
   downloaded at all (`gh release delete <tag>`; keep the git tag so the history stays readable).
2. **Image.** Point `latest` back at the previous good version:
   `docker buildx imagetools create -t ghcr.io/<owner>/tomosu:latest ghcr.io/<owner>/tomosu:<previous>`.
   Leave the bad version's own tag in place, so anyone who pinned it can still see what they ran.
3. **npm.** `npm deprecate @tomosu/mcp@<version> "<reason>; use <previous>"`, then
   `npm dist-tag add @tomosu/mcp@<previous> latest`. Unpublishing is limited by npm's unpublish
   policy; deprecating is the normal path.
4. **Homebrew.** In `<owner>/homebrew-tap`, revert the commit that updated `Formula/tomosu.rb`
   (`git revert <sha> && git push`), so `brew upgrade` goes back to the previous version.
5. **Tell users** in the release notes of the bad version and in the fix release.

**A leaked secret:**

- **`RULES_RELEASE_KEY` (the rules signing key).** Delete the environment secret at once
  (`gh secret delete RULES_RELEASE_KEY --env release`), so no new release can be signed with it, and
  restrict `v*` tag creation until it is replaced. Engines trust the public half embedded in their
  binary, so a leaked key stays trusted by every installed engine until a new release with a new
  key (see [Signing keys](#signing-keys)) replaces it. Plan that release immediately.
- **`HOMEBREW_TAP_TOKEN`.** Revoke the token on GitHub, create a new one limited to
  `<owner>/homebrew-tap`, and set it again (`gh secret set HOMEBREW_TAP_TOKEN --env release`).
  Check the tap's recent commits for anything you did not release.
- **npm.** Publishing uses trusted publishing (OIDC), so there is no npm token to leak. If a
  maintainer's npm account is compromised, revoke its sessions on npmjs.com and check
  `npm view @tomosu/mcp time` for versions you did not publish.

## Bundles and channels

| Channel | Carries |
|---|---|
| `community` | `tier: community` checks |
| `pro` | community and pro checks; must be bound to a license with an expiry |
| `dev` | everything, including `unassigned` (development only) |

Retired checks never ship, and pairings that point to checks outside a bundle are removed, so a channel never reveals checks it doesn't carry. A manifest's `disabled` list is the fleet-wide kill switch. Engines can also disable a check locally, install a new bundle or roll back, all without restarting. A lapsed or mismatched Pro license falls back to the community bundle instead of failing.

## Rule delivery

`rules pull`, `rules import`, `rules watch`, `rules status`, `rules rollback`, `ui` and `dev registry` are documented in [air-gapped.md](air-gapped.md), including exit codes and scheduler examples. To try the whole flow locally:

```bash
make bundle-dev
echo devtoken-devtoken > /tmp/tok
bin/tomosu dev registry --dir dist --token-file /tmp/tok &          # stands in for the cloud registry
bin/tomosu rules pull --registry http://127.0.0.1:7700 --channel dev \
  --license-file /tmp/tok --trust .dev-keys/signing.pub.json --out /tmp/outbox
bin/tomosu ui --data-dir /tmp/engine --trust .dev-keys/signing.pub.json --inbox /tmp/engine/inbox
cp /tmp/outbox/rules-* /tmp/engine/inbox/                            # "cross the gap"; installed within a minute
```

## Commits

Work on a branch and open a pull request. Every commit is signed off under the DCO (`git commit -s`); see [CONTRIBUTING.md](../CONTRIBUTING.md). Use your GitHub no-reply e-mail address if you do not want your own published.
