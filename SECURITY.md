# Security policy

## Reporting a vulnerability

Report vulnerabilities privately through GitHub's
[private vulnerability reporting](https://github.com/franchb/lean-go/security/advisories/new)
for this repository. Do not open a public issue or pull request with an
unfixed bypass. If you cannot use GitHub, write to hello@franchb.com.

Please include the lean-go version or commit (`lean-go version`), the Lean and
Go versions (`lean-go doctor`), and a minimal project that reproduces the
problem.

## What counts as a vulnerability

lean-go is a checker, so the most serious bugs are the ones that make a check
pass when it should fail. Examples:

- `lean-go check-proofs` records a claim as checked that the Lean kernel does
  not accept as a proof of its expected statement, or records it with axioms
  other than `propext`, `Classical.choice` and `Quot.sound`.
- `check-proofs` accepts evidence or a generated package that is not exactly
  what this lean-go produces from the bound sources.
- `lean-go validate`, `--validate require`, `--require-validation` or
  `--revalidate` accept a translation-validation report that does not hold for
  the IR in the manifest.
- A generated package panics or returns a result that differs from the Lean
  function for an input a caller can build without `unsafe` or reflection
  ([native-mode guarantees](docs/native-mode.md#guarantees)).

Limits that the documentation already states, such as the proof build running
unsandboxed unless you pass `check-proofs --sandbox`, are not vulnerabilities by themselves; see
[THREAT_MODEL.md](THREAT_MODEL.md). A way to turn one of them into a wrong
"checked" result is.

## Supported versions

This project is in alpha. Fixes go into the next prerelease only; earlier tags
are not patched. Evidence written by `v0.1.0-alpha.15` or earlier must be
produced again with `v0.1.0-alpha.16` or later
([status](README.md#status)).
