# Agent guide

Instructions for coding agents working in this repository. Humans should read
[CONTRIBUTING.md](CONTRIBUTING.md) first; this file only summarizes it and
adds the repository's working rules.

## Tools

- Go 1.27.4 and Lean 4.36.0 (commit `611c117bfaf7b7ae1cfcf246ce6fba31e8f509e9`)
  with `lean` and `lake` on `PATH`. Check with `go run ./cmd/lean-go doctor`.
- Tracked artifacts are byte-exact only with Go 1.27.4.

## Checks before a pull request

```sh
gofmt -l .            # must print nothing
go vet ./...
go test -count=1 ./...
```

Tests that run Lean are enabled by environment variables (`LEAN_GO_PROOFS`,
`LEAN_GO_NATIVE`, `LEAN_GO_VALIDATE`, and others listed in CONTRIBUTING.md).
Run them with `go test -p 1` so that one Lean build runs at a time. Run the ones
that cover the change and say in the pull request which checks ran and which
did not.

After a change to the command line or the proof demos, also run
`go run ./cmd/lean-go-dev installed-cli`.

## Generated files

Generated Go, IR, manifests, proof evidence and validation reports are
tracked. Never edit them by hand. Regenerate with
`go run ./cmd/lean-go regenerate` (use `--jobs 1` on a small machine) and
review the source, IR, manifest and evidence together. Keep text files LF.

## Git and pull requests

- Work on a feature branch; never push to `main` and never force-push a shared
  branch.
- Conventional commit titles (`feat(cli): ...`, `fix(producer): ...`,
  `docs: ...`, `chore(release): ...`). Pull requests are squash-merged.
- Do not weaken, skip or delete checks or tests to make CI pass.
- Releases follow [Versions and release tags](CONTRIBUTING.md#versions-and-release-tags).

## Claims

Documentation must match the code. Do not describe something as proved,
checked or sandboxed unless the code does it; the trust boundary is in
[THREAT_MODEL.md](THREAT_MODEL.md). For writing proof contracts, see
[skills/spec-authoring/SKILL.md](skills/spec-authoring/SKILL.md).
