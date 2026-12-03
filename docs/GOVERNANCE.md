# Governance

## Licenses, permanently

- The community rules in `rules/` are licensed under the **Apache License 2.0**, as are the GitHub
  Action (`action/`), the demo (`demo/`), the documentation (`docs/`), `setup.sh` and `scripts/`.
  In plain words: [license FAQ](license-faq.md).
- The engine (`engine/`) and the rest of the repository are licensed under the **GNU Affero General
  Public License, version 3 only**, with the [additional terms](../ADDITIONAL-TERMS.md) under its
  section 7. Tomosu AI Inc also offers the engine under a commercial license.
- **Community rules are never relicensed.** A rule released under the community license stays
  open, permanently, including every version already released. Future versions of a rule may
  change; released versions stay available under the same license.
- Contributions to the rules, the GitHub Action, the demo and the docs are accepted under the
  Developer Certificate of Origin alone. Engine contributions from outside the Tomosu team are not
  open yet, and will also need a contributor agreement once they are (see
  [CONTRIBUTING.md](../CONTRIBUTING.md#engine-contributions-are-not-open-yet)).
- "Tomosu" and its logo are trademarks of Tomosu AI Inc. The license covers the code
  and rules, not the name (see [TRADEMARKS.md](../TRADEMARKS.md)).

## How rules are reviewed

1. **Automated checks** on every pull request: the rule parses, passes its positive and negative
   examples, stays within time limits, uses sandboxed CEL only, and does not duplicate an
   existing rule.
2. **Maintainer review**: the rule is in scope, the failure it prevents is real and sourced, and
   any fix is safe (additive, compiles, no signature or behaviour change beyond what is stated).
3. **Shadow mode**: the rule runs without being shown, and its precision is measured.
4. **Release** with credit to the contributor, in the rule, the release notes and the
   contributors list.
5. **Scorecard**: rules that prove noisy are tuned or retired, and their contributors are told.

## Paid features

Tomosu cloud and its Pro rules are separate, proprietary services. They never limit the open
engine: it works fully offline, with no account and no limit on repositories or services.

## Decisions

Maintainers decide by consensus in issues and pull requests. Questions about direction are
welcome as issues.
