# Fact samples

Code the rules contract learns facts from (see `ruletest/contract.go`).

The contract indexes every rule example and every file here, and records which
facts each language gives each kind of site. A rule may only read facts that
appear for every language it is scoped to (or test for them with `has()`).

Add a file here when a language really gives a fact but no rule example shows
it yet, for example TypeScript model calls when the only examples are
JavaScript. Files are indexed under their path below the language folder, so
`python/migrations/0001_init.py` is seen as a migration. They are never run.
