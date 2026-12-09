# Binary-level differential testing

The proofs are about the Lean source. Translation validation links Lean's IR
to the Lean function. The link from the generated Go to the machine code
is the Go compiler's, and it is trusted
([threat model](../THREAT_MODEL.md#trusted-computing-base)). The tests in
this repository run the generated Go in-process on the host. This harness
runs the **compiled binaries** instead, for several architectures, and
compares them with **Lean's own evaluation** of the same functions.

```sh
go run ./cmd/lean-go-dev binary-differential
```

It needs Go, and Lean and Lake at the pinned release. Running binaries for
other architectures also needs qemu user-mode emulators (`qemu-user` or
`qemu-user-static` on Debian and Ubuntu).

## What it does

For each covered demo:

1. **Lean reference.** It copies the demo's `source/` into a fresh Lake
   project, next to a generated `Reference.lean` that imports the demo's
   library unchanged. The reference reads one case per line
   (`Clamp.clamp 5 3`), calls the Lean function and prints the result. Lake
   builds it into a native executable. An argument out of range of its Lean
   type stops the reference instead of wrapping.
2. **Cases.** The cases are the cross product of each parameter's boundary
   values (0, 1, 2^(w-1)±1, 2^w-1, alternating bit patterns, 2^53 and 2^32
   for `UInt64`, empty and short byte lists), followed by seeded random
   values. A quarter of the random values are near a power of two, a
   quarter have few significant bits, and some pairs of one type are equal
   or adjacent. `--seed` and `--cases` (per function, default 2000) choose
   them, and the same seed gives the same cases.
3. **Go consumer.** A small `main` package that imports the demo's
   **tracked** generated packages (a copy of `examples/proofs/<demo>`),
   reads the same lines and prints the result of every Go API for the
   function: the metered typed API (`RunTyped`, `RunSet`, …) and, for
   clamp, the native package too. A failing call prints `error:<message>`,
   which never equals a Lean result.
4. **Targets.** The consumer is compiled for each target with
   `CGO_ENABLED=0 GOTOOLCHAIN=local go build -trimpath -buildvcs=false -ldflags=-buildid=`.
   On a Linux host the default targets are `linux/amd64` with `GOAMD64=v1`
   and `v3`, `linux/386`, `linux/arm64`, `linux/arm` (`GOARM=7`),
   `linux/riscv64`, `linux/ppc64le` and `linux/s390x` (big-endian). Choose
   others with `--target GOOS/GOARCH[,KEY=VALUE]`.
5. **Run and compare.** A binary for the host architecture (and `386` on
   `linux/amd64`) runs directly. Others run under `qemu-<arch>` or
   `qemu-<arch>-static`, searched in `--qemu-dir` and then on `PATH`, or
   through a registered `binfmt_misc` handler. A binary that cannot run is
   still built, and the report gives the reason (no emulator, or a CPU
   without `GOAMD64=v3`). Every result of every API is compared with Lean's
   result for the same case.

The JSON report (stdout, and `--report FILE`) lists the Lean and Go
releases, the build flags, the cases per function, the SHA-256 of each
package manifest, of the reference source and of every binary, and per
demo and target whether the binary ran, how it ran, how many results it
compared and how many disagreed. The first 20 mismatches of each demo and
target are listed with the case, Lean's result and Go's result, and are
also printed to stderr:

```text
MISMATCH clamp on linux/arm64, native API: Clamp.clamp 1 9: Lean 1, Go 2
```

The command exits 1 when any result differs, when no binary ran, or when a
target named with `--require-run` did not run. A CI job with qemu
installed should pass `--require-run` for every emulated target, so that a
missing emulator fails the job instead of silently narrowing it.

## Coverage

| Demo | Functions | Go APIs compared |
| --- | --- | --- |
| [clamp](../examples/proofs/clamp) | `Clamp.clamp` | metered `RunTyped`, native `Clamp` |
| [flags](../examples/proofs/flags) | `Flags.set`, `clear`, `toggle`, `contains` | metered typed API |
| [words](../examples/proofs/words) | `Words.widen`, `narrow`, `pack`, `high`, `low` | metered typed API |
| [crc16](../examples/proofs/crc16) | `Crc16.updateByte`, `update` (byte lists up to 64 bytes) | metered typed API |

A test checks that each demo's list matches the roots of its tracked
manifests. `TestBinariesAgreeWithLean` runs the harness on clamp and CRC-16,
then plants a bug in the native clamp call and requires it to be reported.
It is enabled by `LEAN_GO_BINARY_DIFFERENTIAL=1`.

## What it shows, and what it does not

A passing report shows that, for the targets that ran, the compiled
binaries returned Lean's results on every case that was run. It catches a
miscompilation, an ABI or endianness problem, or a runtime difference that
those cases reach on those targets.

It is testing, not proof:

- inputs that were not run, targets that did not run, and other Go releases
  or settings are not covered;
- an emulated run trusts qemu to execute the target's instructions as the
  hardware would;
- the reference is Lean's compiled code, not kernel evaluation. lean-go
  extracts from the same Lean compiler output, so a Lean compiler bug that
  affects both sides alike is not visible here. Translation validation
  addresses that link where it is enabled.

To tie a shipped binary to the checked sources, see
[binary attestations](binary-attestation.md); that records provenance and is
a separate check from this one.
