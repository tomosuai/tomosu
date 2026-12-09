# Security policy

## Supported versions

Tomosu is before 1.0. Security fixes go into the latest release only; upgrade to it to get them.
Older releases are not patched.

| Version | Supported |
|---|---|
| Latest release | Yes |
| Any earlier release | No |

## Reporting a vulnerability

Please report vulnerabilities **privately**, through this repository's **Security → Report a
vulnerability** page on GitHub. If you cannot use it, e-mail
[contact@tomosu.ai](mailto:contact@tomosu.ai?subject=Security) with the subject "Security". Do not
open a public issue.

Include what you found, how to reproduce it, and the version (`tomosu version`). We aim to
acknowledge a report within three working days and to agree a disclosure date with you.

## In scope

- The engine: the OTLP receiver, the console and its sign-in, rule bundle verification, fix pull
  requests, uploads to Tomosu cloud, and anything that could expose source code, secrets or
  personal data.
- The rules: a rule that executes code, reads files or reaches the network (rules must be
  sandboxed CEL).

## Good to know

- The console binds to localhost by default; making changes needs a sign-in or the machine key.
- Rule bundles are signed; the engine refuses bundles that fail verification. A signature proves
  who published a rule and that it was not changed, not that the rule is harmless: rules are
  reviewed (see [GOVERNANCE.md](GOVERNANCE.md#how-rules-are-reviewed)), a rule can be switched
  off fleet-wide quickly, and fix pull requests always wait for a person.
- Rule text and source code are treated as untrusted data when a model drafts a fix: every draft
  is checked (it must parse, keep signatures and add nothing dangerous) and reviewed by a person.
- What the engine sends outside your environment is listed in [PRIVACY.md](PRIVACY.md).
