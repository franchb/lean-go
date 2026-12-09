# Threat model

This file is an index. It says which parts of lean-go are checked, which are
tested, and which are trusted, and links to the documents that give the
details. If this file and a linked document disagree, the linked document and
the code are authoritative; please report the difference.

## What lean-go claims

lean-go is not a verified compiler and does not formally verify Go programs.
It connects a Lean function to Go through three links of different assurance,
described in the README under
[What is and is not guaranteed](README.md#what-is-and-is-not-guaranteed):

1. **Source theorems: checked by the Lean kernel.** `lean-go check-proofs`
   replays every declaration of the project through the kernel in a separate
   process that runs none of the project's code, and accepts only the axioms
   `propext`, `Classical.choice` and `Quot.sound`. It also regenerates the
   package and compares it byte for byte.
   Details: [what the check does](docs/proof-contracts.md#what-the-check-does).
2. **Translation validation: checked by the Lean kernel, partial
   correctness.** Optional (`--validate`, `lean-go validate`). Proves that
   whenever the IR program returns, it returns the encoding of the Lean
   function's result, and checks that it returns on up to four sample inputs.
   It does not prove termination. Details:
   [translation validation](docs/research/translation-validation.md).
3. **IR to Go: tested, not proved.** Differential tests and fuzzing
   ([evidence](docs/native-mode.md#evidence)). The compiled binaries of four
   proof demos are also compared with Lean's evaluation for several
   architectures, under qemu where available
   ([binary-level differential testing](docs/binary-differential.md)); that
   is testing too.

Links 1 and 2 are separate checks. Nothing requires both unless you pass
`--require-validation` (and `--revalidate`) to `check-proofs`
([details](docs/cli.md#require-the-validation-report)).

## Adversary

- **Proof and contract modules are untrusted for logic.** They may contain any
  Lean, including meta code. `check-proofs` must not record a false claim as
  checked because of them
  ([what it guarantees, against whom](docs/proof-contracts.md#what-it-guarantees-against-whom)).
  The attack tests are in
  [`internal/pipeline/lean_proofgate_test.go`](internal/pipeline/lean_proofgate_test.go)
  and run with `LEAN_GO_PROOFS=1`.
- **Runtime source modules are trusted.** They are elaborated with macros and
  initializers enabled, as for extraction.
- **Validation reports read from disk are not trusted** when `--revalidate` is
  used: the report is produced again and compared byte for byte.

## Trusted computing base

Taken from the README and
[translation validation, section 10](docs/research/translation-validation.md#10-what-remains-trusted):

- the Lean kernel, the pinned Lean toolchain, its `.olean` files and the
  `.olean` reader;
- the meaning given to IR programs (`producer/LeanGo/Validate`) and the
  JSON-to-Lean bridge;
- the IR-to-Go printers (`internal/nativegen`, `internal/modulegen`) and the
  generated runtime;
- the Go compiler;
- the producer's choice of which functions are exported;
- your runtime Lean source;
- human review of the expected statements in the proof contract.

## Not defended against

From [what it does not guarantee](docs/proof-contracts.md#what-it-does-not-guarantee):

- **Hostile I/O during the proof build.** Lean code runs while the workspace
  is built, with your permissions, and by default there is no sandbox. The
  opt-in `check-proofs --sandbox` (Linux, needs bubblewrap) narrows this: no
  network, a read-only host file system, empty home and temporary
  directories, and only the private proof workspace writable. It does not
  hide host files you can read, it does not cover the `--revalidate` run or
  `lean-go generate`, and it is off unless you pass it; the evidence records
  `"sandbox": "bwrap"` when it was used ([details](docs/proof-contracts.md#what-it-does-not-guarantee)).
  The sandbox tests skip where bubblewrap is unavailable, so a CI run does not
  show they ran unless it installs bubblewrap. Check untrusted proofs in a
  disposable container or virtual machine.
- **Resource exhaustion.** Each Lean process is stopped after 300 seconds; a
  hostile proof can still make a check slow.
- **Wrong specifications.** The kernel shows that a theorem proves the
  expected statement. Whether that statement says what you need is for a
  reviewer.
- **Miscompilation** by Lean's compiler, the extractor, the Go emitter or
  runtime, or the Go compiler, beyond what translation validation and the
  differential tests cover.
  `lean-go attest` ([binary attestations](docs/binary-attestation.md))
  shows only that a binary was reproduced from the checked sources; it
  does not show that the Go compiler preserved their meaning.
- **Evidence from `v0.1.0-alpha.15` and earlier**, whose proof check could be
  bypassed ([status](README.md#status)).

## Reporting

See [SECURITY.md](SECURITY.md).
