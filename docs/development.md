# Development

## Layout

| Path | What |
|---|---|
| `engine/` | Open-source engine (Go). `cmd/engine` builds the single binary. |
| `engine/rules` | Check model, loader, validator, sandboxed CEL evaluator, Go analyzer registry |
| `engine/bundle` | Rule bundles: channels, signing, verification, license binding, hot-swappable store |
| `engine/ruletest` | Harness that runs checks against their examples |
| `engine/finding` | Recommendation model: origin labels, evidence, reasoning, fixes |
| `rules/` | Rules matrix data. **Private**: every check is `tier: unassigned` until tiers are final. |
| `branding.yaml` | The product name and URLs, in one place |

## Common tasks

```bash
make deps            # resolve Go modules and write engine/go.sum
make build           # bin/<binary_name>
make test            # unit tests
make dev-keys        # throwaway signing key in .dev-keys/ (gitignored, never commit)
make rules-validate  # validate the rules matrix
make rules-test      # run check examples
make bundle-dev      # build, sign and verify a dev-channel bundle
make rename-test     # prove the product can be renamed in one step
make ci              # everything CI runs
```

## Naming

Never write the product name in code. Use `internal/brand` (set from `branding.yaml` through `-ldflags`) or read it from configuration. To rename:

```bash
scripts/rename.sh <new-name> ["Display Name"]
```

The script updates `branding.yaml`, rewrites every tracked file, and fails if the old name remains anywhere. CI runs it on a scratch copy with a dummy name.

## Signing keys

- **Development:** `make dev-keys` writes `.dev-keys/signing.json` (private) and `signing.pub.json`. These are disposable and gitignored.
- **Production:** owner-held keys in a cloud KMS, signing with Sigstore/cosign. That plugs in behind `bundle.Signer`; nothing else changes.
- Engines trust a keyring of several public keys at once, so keys can be rotated without breaking installed engines.

## Bundles and channels

| Channel | Carries |
|---|---|
| `community` | `tier: community` checks |
| `pro` | community and pro checks; must be bound to a license with an expiry |
| `dev` | everything, including `unassigned` (development only) |

Retired checks never ship, and pairings that point to checks outside a bundle are removed, so a channel never reveals checks it doesn't carry. A manifest's `disabled` list is the fleet-wide kill switch. Engines can also disable a check locally, install a new bundle or roll back, all without restarting. A lapsed or mismatched Pro license falls back to the community bundle instead of failing.

## Commits

Commit as the owner's GitHub identity (see CLAUDE.md §19), on a branch, with one pull request per milestone.
