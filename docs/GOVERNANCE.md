# Governance

## Licenses, permanently

- The community rules in `rules/`, and rules sent from the product to `contributions/`, are licensed
  under the **Apache License 2.0**, as are the GitHub Action (`action/`), the demo (`demo/`), the
  documentation (`docs/`), the MCP install packages (`packaging/`), `setup.sh` and `scripts/`.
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
   Detection and fixes are reviewed separately:
   - **Detection** is read as logic that can hide real problems or invent false ones. It needs
     negative examples that look like the real thing but are fine, and must stay clean on the
     pinned open-source corpus (`make evals`).
   - **A new or changed fix template** needs a maintainer's explicit approval, as code.
     `rules validate` refuses dangerous constructs and imports outside a short standard-library
     list, but review is the real control. Fix pull requests are never merged automatically.
   - **A file may change another rule** only to describe or retire it. Its detection, fix,
     weight or a higher status can only come from the rule's own folder, or from a file that
     says `overrides: true`, which a reviewer should question.
3. **Shadow mode**: the rule runs without being shown, and its precision is measured.
4. **Release** with credit to the contributor, in the rule, the release notes and the
   contributors list.
5. **Scorecard**: rules that prove noisy are tuned or retired, and their contributors are told.

### Switching off a bad rule

If a released rule turns out to be harmful (it hides problems, floods people with false findings,
or its fix is unsafe), maintainers switch it off everywhere without waiting for a release:

1. Build and sign a bundle whose manifest lists it as disabled: `tomosu rules bundle --disable <id>`
   (with the release key, as for any release). Engines that update rules apply it at once; others
   apply it when they install the bundle.
2. Anyone running the engine can roll back to the previous rule bundle at once (**Rules → Roll
   back**), or replace the rule with their own copy marked `overrides: true` and `status: retired`.
3. Every finding records the rule's id and version and the rules version it came from, so the
   findings it produced can be found and reviewed.

CI never gives pull requests from forks any secret: pull requests run with read-only access, and
the release signing key is used only by the release workflow on a version tag.

## Paid features

Tomosu cloud and its Pro rules are separate, proprietary services. They never limit the open
engine: it works fully offline, with no account and no limit on repositories or services.

## Decisions

Maintainers decide by consensus in issues and pull requests. Questions about direction are
welcome as issues.
