# lean-go

lean-go turns functions written in a small, first-order subset of
[Lean 4](https://lean-lang.org/) into a standalone Go package that depends
only on the standard library. You write the logic in Lean and prove
properties about it there. It is for Go developers who want a few small,
critical functions (a header parser, a checksum, a quota rule) to come with
machine-checked statements about what they compute.

There are two ways to use the generated package:

- **As a test oracle.** Keep the Go you wrote and optimized by hand, and test
  it against the generated package: differential tests and fuzzing against a
  model whose properties are proved. Nothing generated runs in production, so
  its speed and API do not constrain yours
  ([models as test oracles](#models-as-test-oracles)).
- **As the implementation.** Import the generated package and call it.

Using a generated package needs only Go; generating one needs Lean as well.

## A complete example

The [clamp example](examples/proofs/clamp) is a Lean function in
`source/Clamp.lean`:

```lean
def clamp (value limit : UInt64) : UInt64 :=
  Bounds.cap value limit
```

with its helper in `source/Clamp/Bounds.lean`:

```lean
def cap (value limit : UInt64) : UInt64 :=
  if value ≤ limit then value else limit
```

and three theorems about it, one of which is (`proof/ClampProofs.lean`):

```lean
theorem bounded (value limit : UInt64) : Clamp.clamp value limit ≤ limit := by
  by_cases within : value ≤ limit
  · simp [Clamp.clamp, Clamp.Bounds.cap, within]
  · simp [Clamp.clamp, Clamp.Bounds.cap, within]
```

From `examples/proofs/clamp`, extract the function, check the proofs against
the generated package, and run the example's Go tests:

```sh
lean-go generate --source-dir source --module Clamp --root Clamp.clamp \
  --out clampnative --ir-output clamp.ir.json
lean-go check-proofs --contract proof-contract.json \
  --manifest clampnative/manifest.json --evidence native-proof-evidence.json
go test -count=1 ./...
```

`generate` writes `clampnative/` (identical existing output is accepted;
differing output is refused without `--replace`). `check-proofs` rebuilds the
proofs and the package and prints `Checked 3 source theorems; evidence and generated files
match.` The generated function (`clampnative/functions.go`) is:

```go
// cap2 implements the Lean function Clamp.Bounds.cap.
func cap2(v1 uint64, v2 uint64) uint64 {
	if v1 <= v2 {
		return v1
	}
	return v2
}

// Clamp is the Lean function Clamp.clamp.
func Clamp(value uint64, limit uint64) uint64 {
	return cap2(value, limit)
}
```

A caller imports it like any Go package (`native_test.go`; generated packages
are named `extracted`, so import them under a name of your choice):

```go
native "example.com/proved-clamp/clampnative"

got := native.Clamp(value, limit)
```

## Models as test oracles

You do not have to ship the extracted code to benefit from it. The
[oracle example](examples/oracle) keeps the generated native packages of
the proved Adler-32 and CRC-16 sources as reference models and tests
hand-optimized Go against them: seeded and random chunked inputs, an
exhaustive pass over every CRC register, two fuzz targets, and three
deliberately wrong variants that the harness must catch and shrink. The
fast code is what you would deploy; the model says what it must compute.
That your code agrees with the model is tested on the inputs that ran, not
proved. See [models as test oracles](docs/oracle-testing.md).

## What is and is not guaranteed

This is not a verified compiler and does not formally verify Go programs. It
connects a Lean function to Go through three links of different assurance:

1. **Source theorems (proved, kernel-checked).** A
   [proof contract](docs/proof-contracts.md) maps your theorems to
   separately written expected statements. `lean-go check-proofs` builds
   them with the pinned Lean and then, in a separate process that runs none
   of your code, replays every declaration of your modules through the Lean
   kernel and has the kernel decide that each theorem proves its expected
   statement. It rejects `sorry`, `native_decide` and any axiom other than
   `propext`, `Classical.choice` and `Quot.sound`. This holds even if the
   proof and contract files contain hostile Lean meta code, as long as that
   code does not tamper with files while the proofs are built: the build is
   not sandboxed unless you pass `--sandbox` (Linux, bubblewrap)
   ([details](docs/proof-contracts.md#what-it-does-not-guarantee)). The
   generated package must be exactly what this lean-go produces from the
   same sources, byte for byte, and the evidence records the digest of every
   generated file. Changing the source, the proofs or a generated file makes
   the evidence fail. The theorems are about the Lean function; whether they
   say what you need is for a reviewer to decide. Tags up to
   `v0.1.0-alpha.15` have a weaker proof check than the one described here
   ([status](#status)).
2. **Translation validation (proved, kernel-checked, partial correctness).**
   Generation first produces an intermediate program (the *IR*, a JSON file
   such as `clamp.ir.json`). With `--validate report` or `--validate require`,
   or with `lean-go validate`, Lean proves for each exported function that
   *whenever the IR program returns a value, it is the encoding of the Lean
   function's result*. It does not prove that the IR program terminates. A
   program that never returned would satisfy that statement, so for each
   exported function the kernel also runs the IR program on at most four
   fixed sample inputs and checks that it returns there. `--validate require`
   fails unless that check succeeded for every exported function. It shows
   that the program returns on those inputs, not that it terminates on others.
   Validation is off by default. Every tracked example has a checked-in
   report; together they establish all 61 exported functions (95 of 95 IR
   functions) under the default budget
   ([coverage table](docs/research/translation-validation.md#9-coverage)).
3. **Trusted, not proved.** The Lean kernel and toolchain; the meaning
   given to IR programs (`producer/LeanGo/Validate`) and the JSON-to-Lean
   bridge; the IR-to-Go printer and its runtime; the Go compiler; the
   producer's choice of exported functions; and your Lean source, which is
   elaborated with macros and initializers enabled. Proof and contract
   files are not trusted for logic, but code they run during the build can
   read and write files with your permissions. The IR-to-Go step is covered by
   differential tests and fuzzing ([evidence](docs/native-mode.md#evidence)),
   not by proof.

So a theorem from link 1 describes what the IR returns when it returns (link
2); that the Go code behaves like the IR is tested and trusted (link 3).

Links 1 and 2 are separate checks, and by default nothing stops you from
shipping a package with the first alone. To require both for the same
program, validate when you generate and hand the report to the proof check:

```sh
lean-go generate --source-dir source --module Clamp --root Clamp.clamp \
  --out clampnative --ir-output clamp.ir.json --validate require
lean-go check-proofs --contract proof-contract.json \
  --manifest clampnative/manifest.json --evidence native-proof-evidence.json \
  --require-validation clamp.validation.json --revalidate
```

With `--require-validation`, `check-proofs` also fails unless the report is
the one this lean-go writes for exactly the IR recorded in the manifest, with
the compiler of the package and under the default budget, and lists every
function proved and every root established and witnessed. On its own that
checks where a report comes from and what it says, not its proofs: the file
is read, and a file written by hand to satisfy the checks satisfies them.
`--revalidate` closes this. It validates again from the contract's sources
and requires the report to equal the result byte for byte, so nothing in the
file is taken on trust. Run both in CI
([details](docs/cli.md#require-the-validation-report)).

## What it supports today

Types: `Bool`, `UInt8`, `UInt16`, `UInt32`, `UInt64`, and your own
inductive types without parameters: structures, enumerations and recursive
types such as trees. Code: first-order functions, `if` and exhaustive
`match`, self-recursion, local `let` helpers that are called directly, up
to 64 exported functions sharing one package, and byte folds of the exact form `def f (s : T) (xs : List UInt8) := xs.foldl step s`, which
become a loop over a Go `[]byte`.

Integer operations admitted by the producer's primitive table
([`Primitives.lean`](producer/LeanGo/Module/Primitives.lean)): each of the
four unsigned widths has the same fourteen operations and the conversions to
the other three widths, 68 primitives in all
([support matrix](docs/support-matrix.md)).

| Operations | On `UInt8`, `UInt16`, `UInt32` and `UInt64` |
| --- | --- |
| `+` `-` `*` | wrap modulo 2^n |
| `/` `%` | total, as in Lean: `x / 0 = 0` and `x % 0 = x` |
| `&&&` `\|\|\|` `^^^` `~~~` | bitwise |
| `<<<` `>>>` | the count is reduced modulo the width |
| `==` `<` `≤` | unsigned comparisons |
| `toUInt8` … `toUInt64` | zero-extend or keep the low bits |

Literals of all four widths are supported. Lean's fixed-width integers
[wrap bit vectors](https://lean-lang.org/doc/reference/latest/Basic-Types/Fixed-Precision-Integers/);
`+`, `-`, `*` and `<<<` wrap modulo 2^n as in
[Go](https://go.dev/ref/spec#Integer_overflow). Go panics on an integer
[division by zero](https://go.dev/ref/spec#Integer_operators), so the
generated code tests the divisor first.

Not supported, each rejected with a diagnostic: signed integers, `USize`
and floating point; `Nat`, `Int`, `String`, `Array`, `Option` and
lists other than the byte-fold input; functions as arguments; polymorphism;
mutual recursion; `partial` and `unsafe` definitions; custom compiler
rewrites and external Lake packages. Ordinary-looking Lean can still compile to
a form the producer rejects; [diagnostics](docs/diagnostics.md) say where.

## Two output modes

Use native mode for a test oracle and for most code you ship: a model has to
be fast enough to fuzz, and the native Adler-32 below runs at about 570 MB/s.
Metered mode is for one case, untrusted recursive input whose work must be
bounded.

- **Native** (default): plain Go types and functions, as above. Every Go
  value of a generated type is a valid Lean value; functions return an error
  only on recursive call chains deeper than a fixed `MaxDepth`. There are no
  limits on memory or time.
- **Metered** (`--mode metered`): the same IR compiled to an explicit-stack
  state machine over boxed values, with seven resource budgets per call.
  Choose it when the package processes untrusted recursive input and must
  bound its work. A root without recursion runs native code instead when
  the limits cover its statically computed worst case, with the same
  results and errors ([metered fast path](docs/research/extraction-modules.md#metered-fast-path)).

Measured in [native mode, Benchmarks](docs/native-mode.md#benchmarks): every
native workload is within 1.1x of a hand-written Go transliteration of the
same Lean source. Metered mode was 7.1 to 285 times slower than native; with
the fast path, Numbers and Quota measure 15 to 145 times slower (Numbers
372 ns against 1,305 ns without it, Quota reserve 172 ns against 397 ns, in
one binary on an idle machine), while recursive Trees and the byte folds
stay 6 to 12 times slower.
A better algorithm still wins: `hash/adler32` takes 30.9 µs on 64 KiB
against 114.8 µs for the native Adler-32, whose Lean source reduces after
every byte. Record-heavy code is further off: for the DNS header, native
parse plus serialize takes 106.6 ns against 31.0 ns for a hand-written
`encoding/binary` codec, about 3.4 times slower (UDP 4.7, the demo header
2.3), and metered takes 3,162 ns with the fast path (11,230 ns without it,
in the same binary). The native gap is Go copying 12-field structs
through memory at the by-value API boundaries, not the extracted code
([wire formats](docs/wire-formats.md#native-against-metered)).

The ten [proof demos](examples/proofs) are metered packages. Eight of them
predate native mode, and the demo harness and each demo's Go consumer are
written against the metered API and its resource limits, so the demos are
what exercises that runtime. Native output is tracked for the same clamp source
([`clampnative`](examples/proofs/clamp/clampnative), with its own evidence),
for the two [oracle models](examples/oracle/model) and for the three
[wire-format examples](examples/formats). The IR and the proofs are the same
in both modes.

## Wire formats

`lean-go format generate -spec spec.json -out DIR` turns a JSON description
of a fixed-size binary header into the Lean parser and serializer, a proof
contract with generated proofs (exact acceptance conditions and both round
trips), the extracted native package, a `[]byte` Go API built not to panic
or retain the caller's slices, and generated property and fuzz tests that
check it. The
[DNS message header](examples/formats/dns) follows
[RFC 1035 section 4.1.1](https://www.rfc-editor.org/rfc/rfc1035#section-4.1.1);
the [UDP header](examples/formats/udp) follows
[RFC 768](https://www.rfc-editor.org/rfc/rfc768). See
[wire formats](docs/wire-formats.md) for the spec format and its limits.

## Install

To use a generated package you need only Go (the project pins and tests Go
1.27.4); generated code imports nothing outside the standard library and
builds with `CGO_ENABLED=0`.

To generate, you also need Lean 4.36.0 at commit
`611c117bfaf7b7ae1cfcf246ce6fba31e8f509e9`, with `lean` and `lake` on
`PATH` (see [installing Lean](https://lean-lang.org/install/);
`producer/lean-toolchain` names the toolchain for
[elan](https://github.com/leanprover/elan)). The Lean side of the tool is
embedded in the binary, so the command installs like any Go program:

```sh
go install github.com/franchb/lean-go/cmd/lean-go@v0.1.0-alpha.20
lean-go doctor
```

In a checkout, `go install ./cmd/lean-go` installs the tree you are in.

`lean-go doctor` checks the build's Go release, the exact Lean and Lake
versions, and the producer cache. The compiled producer is cached; with a
warm cache the clamp extraction above took 3.6 s here. The commands are `init`, `generate`, `emit`, `check-proofs`,
`validate`, `format`, `regenerate`, `doctor` and `version`; see the
[CLI guide](docs/cli.md).

Contributors need nothing else: the tests and the developer harnesses
(`go run ./cmd/lean-go-dev`) are Go. See [CONTRIBUTING.md](CONTRIBUTING.md).

## Status

This is an alpha. The IR and manifest schemas, the generated Go API, the
supported Lean subset and the command-line options may change between
prereleases, and IR and manifests from earlier versions are rejected; pin a
tag or a commit and regenerate the package, IR and proof evidence together.
Release history is in [CHANGELOG.md](CHANGELOG.md).

**`check-proofs` in tags up to `v0.1.0-alpha.15` can be bypassed.** In
`v0.1.0-alpha.3` through `v0.1.0-alpha.15`, `check-proofs` takes each theorem
from the environment that the proof files built and compares its type with
the expected statement. It never sends the proof to the Lean kernel. A proof
file can therefore run meta code that adds a theorem with the kernel check
switched off (`debug.skipKernelTC` and `addDecl`), and a false statement is
recorded as checked, with an empty axiom list. Proof files without such code
were kernel-checked when they were built, so evidence for proofs you wrote
or reviewed stands; evidence for anyone else's proofs from those tags does
not. The same tags also bind evidence to a generated package by the file
digests in its manifest and never regenerate the package, so a hand-edited Go
file passes once the manifest is re-hashed: their evidence does not show that
the Go files are the generator's output. From `v0.1.0-alpha.16` on, the check
replays every declaration through the kernel in a separate process, and
exports and emits the package again to compare it byte for byte
([what it guarantees](docs/proof-contracts.md#evidence-and-assurance)). Use
`v0.1.0-alpha.16` or later; evidence written by an earlier tag has to be
produced again with it.

Next: [getting started](docs/getting-started.md) (extract your own module),
the [CLI guide](docs/cli.md), [native mode](docs/native-mode.md),
[proof contracts](docs/proof-contracts.md), [wire formats](docs/wire-formats.md),
[models as test oracles](docs/oracle-testing.md),
[diagnostics](docs/diagnostics.md), the [quota library](docs/quota.md) and
[translation validation](docs/research/translation-validation.md) (semantics,
proof method, coverage).

Maintainer: [franchb](https://github.com/franchb) · hello@franchb.com

License: [Apache 2.0](LICENSE). See [CONTRIBUTING.md](CONTRIBUTING.md) for
the tools and the checks to run before sending a change.
