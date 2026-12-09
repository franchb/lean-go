# Reproducible builds and binary attestations

`lean-go check-proofs` ties proof evidence to the generated Go sources. It
says nothing about the binary you ship. `lean-go attest` closes the
provenance part of that gap. It builds a main package twice, reproducibly,
and writes an [in-toto Statement v1](https://github.com/in-toto/attestation/blob/main/spec/v1/statement.md)
that binds the binary's SHA-256 to:

- every file of the Go module it was built from;
- a generated lean-go package in that module, whose files must match its
  manifest;
- the proof evidence (`lean-go-proof-evidence/v5`) that names that manifest;
- the Go release and the code-generation settings.

## What it shows, and what it does not

An attestation shows **provenance**: anyone with the same Go release can
rebuild the recorded module files into the same bytes, and those files hold
the package the evidence was checked for. A swapped binary or an edited
source file is detected.

It does **not** show that the Go compiler, linker, runtime or CPU preserve
the meaning of the generated Go. The Go toolchain stays trusted, as in the
[threat model](../THREAT_MODEL.md#trusted-computing-base). Testing the
compiled binaries against Lean is a separate check. `attest` also does not
recheck the proofs: it reads the evidence file and checks its binding to the
manifest, without running Lean. Run `lean-go check-proofs --evidence` for
that. Code outside the generated package, such as your main package, is
attested as source but not checked in any way. Every statement repeats
these limits in `establishes` and `does_not_establish`.

## Build and attest

The module must contain the generated package and its evidence. From the
repository root, for the [clamp example](../examples/proofs/clamp):

```sh
lean-go attest --module examples/proofs/clamp \
  --package clamp --evidence proof-evidence.json \
  --go-version go1.27.4 \
  --output ../clamp.attestation.json --binary-output ../proved-clamp-linux-amd64
```

The command:

1. hashes every regular file of the module (`.git` directories and nested
   modules are skipped; symlinks are refused);
2. checks that the package directory holds exactly `manifest.json` and the
   files it lists, each with its recorded SHA-256, that the evidence is v5
   evidence whose `generated_manifest_sha256` is the manifest's digest, and
   that its module and roots are the manifest's;
3. checks, with `go list -deps`, that the main package imports the package;
4. copies the module twice, to directories with different paths, and builds
   each copy with a fresh `GOCACHE`:

   ```sh
   CGO_ENABLED=0 GOTOOLCHAIN=local GOWORK=off GOFLAGS=-mod=readonly GOPROXY=off \
     go build -trimpath -buildvcs=false -ldflags=-buildid= -o NAME .
   ```

5. requires the two binaries to be byte-identical, and writes the statement.

Outputs must be outside the module, since its files are recorded. With
`--output` the command prints one summary line; without it, it prints the
statement. Dependencies must already be in the module cache or vendored,
because the builds run with `GOPROXY=off`.

Options:

| Option | Meaning |
| --- | --- |
| `--main DIR` | main package inside the module (default `.`) |
| `--goos OS`, `--goarch ARCH` | cross-compile; the default is the go command's target |
| `--env KEY=VALUE` | code-generation setting: `GOAMD64`, `GOARM`, `GOARM64`, `GO386`, `GOEXPERIMENT` and the other architecture variables. Other variables are refused |
| `--go FILE` | go command to use (default `go` on `PATH`); it always runs with `GOTOOLCHAIN=local`, so it cannot switch to another release |
| `--go-version VERSION` | fail unless the go command is this release |
| `--name NAME` | subject name (default `<main package base>-<goos>-<goarch>`) |

Pin the Go release. Go builds are designed to be reproducible for one
release and one set of settings, and `attest` checks two of them each time;
another release generally produces different bytes. The statement
records `GOVERSION` and the values of the architecture variables reported by
`go env`, for example `"GOAMD64": "v1"`.

## Verify

Rebuild from the recorded settings and compare, optionally with a binary you
received:

```sh
lean-go attest --module examples/proofs/clamp \
  --verify ../clamp.attestation.json --binary ../proved-clamp-linux-amd64
```

Verification runs the same two builds with the recorded `GOOS`, `GOARCH`,
settings and subject name, requires the recorded Go release, and fails on
the first difference: the binary's digest, the go release, a changed, added
or missing module file, or a different package or evidence.

## Statement

```json
{
  "_type": "https://in-toto.io/Statement/v1",
  "subject": [{"name": "proved-clamp-linux-amd64", "digest": {"sha256": "…"}}],
  "predicateType": "https://github.com/franchb/lean-go/blob/main/docs/binary-attestation.md#v1",
  "predicate": {
    "schema": "lean-go-binary-attestation/v1",
    "lean_go_version": "0.1.0-alpha.20.dev",
    "toolchain": {"go_version": "go1.27.4", "env": {"CGO_ENABLED": "0", "GOAMD64": "v1", "GOARCH": "amd64", "GOOS": "linux"},
                  "command": ["go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-buildid=", "-o", "proved-clamp-linux-amd64", "."]},
    "reproduced": {"builds": 2, "identical": true},
    "module": {"path": "example.com/proved-clamp", "main": ".", "sha256": "…", "files": {"main.go": "…", "…": "…"}},
    "package": {"dir": "clamp", "import_path": "example.com/proved-clamp/clamp", "manifest_schema": "lean-go-manifest/v25",
                "manifest_sha256": "…", "files": {"api.go": "…", "…": "…"}},
    "evidence": {"path": "proof-evidence.json", "sha256": "…", "schema": "lean-go-proof-evidence/v5", "module": "Clamp",
                 "roots": ["Clamp.clamp"], "claims": ["ClampProofs.bounded", "…"], "validation": "none", "sandbox": "none",
                 "trusted": ["…"]},
    "establishes": ["…"],
    "does_not_establish": ["…"]
  }
}
```

`module.sha256` is the SHA-256 of the `sha256sum`-style listing
(`<digest>  <path>\n`, sorted by path) of `module.files`. The statement
contains no timestamps or machine paths, so it is itself reproducible.
`validation`, `sandbox` and `trusted` are copied from the evidence; read
them before relying on it.

## Sign the statement

`attest` does not sign. A statement on its own shows what was built, not
who built it. Sign it with your release identity. None of the following is
run by the tests.

**Sigstore (cosign), keyless:**

```sh
cosign sign-blob --yes --bundle clamp.attestation.sigstore.json clamp.attestation.json
cosign verify-blob --bundle clamp.attestation.sigstore.json \
  --certificate-identity you@example.com \
  --certificate-oidc-issuer https://accounts.google.com \
  clamp.attestation.json
```

Or attach the predicate to the binary itself, so that verification starts
from the artifact:

```sh
jq .predicate clamp.attestation.json > clamp.predicate.json
cosign attest-blob --yes --type https://github.com/franchb/lean-go/blob/main/docs/binary-attestation.md#v1 \
  --predicate clamp.predicate.json --bundle proved-clamp.sigstore.json proved-clamp-linux-amd64
```

**GitHub artifact attestations**, from a workflow with `id-token: write`
and `attestations: write` permissions:

```yaml
- run: jq .predicate "$RUNNER_TEMP/clamp.attestation.json" > "$RUNNER_TEMP/clamp.predicate.json"
- uses: actions/attest@v2
  with:
    subject-path: ${{ runner.temp }}/proved-clamp-linux-amd64
    predicate-type: https://github.com/franchb/lean-go/blob/main/docs/binary-attestation.md#v1
    predicate-path: ${{ runner.temp }}/clamp.predicate.json
```

and verify with

```sh
gh attestation verify proved-clamp-linux-amd64 --repo OWNER/REPO \
  --predicate-type https://github.com/franchb/lean-go/blob/main/docs/binary-attestation.md#v1
```

A signature binds the statement to an identity. It does not change what
the statement shows: provenance, with the Go toolchain trusted.
