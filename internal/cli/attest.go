package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/franchb/lean-go/internal/attest"
)

var attestOptions = []option{
	{name: "module", values: 1, meta: "DIR", help: "Go module to build (contains go.mod)"},
	{name: "main", values: 1, meta: "DIR", help: "main package directory inside the module (default .)"},
	{name: "package", values: 1, meta: "DIR", help: "generated lean-go package inside the module (contains manifest.json)"},
	{name: "evidence", values: 1, meta: "FILE", help: "proof evidence (v5) of that package, inside the module"},
	{name: "goos", values: 1, meta: "OS", help: "target operating system (default: the go command's GOOS)"},
	{name: "goarch", values: 1, meta: "ARCH", help: "target architecture (default: the go command's GOARCH)"},
	{name: "env", values: 1, repeat: true, meta: "KEY=VALUE", help: "code-generation setting such as GOAMD64=v3; repeatable"},
	{name: "name", values: 1, meta: "NAME", help: "subject name (default <main package>-<goos>-<goarch>)"},
	{name: "go", values: 1, meta: "FILE", help: "go command to build with, run with GOTOOLCHAIN=local (default: go on PATH)"},
	{name: "go-version", values: 1, meta: "VERSION", help: "require this go command release, such as go1.27.4"},
	{name: "output", values: 1, meta: "FILE", help: "write the attestation here instead of standard output"},
	{name: "binary-output", values: 1, meta: "FILE", help: "write the reproduced binary here"},
	{name: "verify", values: 1, meta: "FILE", help: "rebuild from --module with the settings an attestation records and compare"},
	{name: "binary", values: 1, meta: "FILE", help: "with --verify: also require this binary's SHA-256 to be the attested one"},
}

const attestSummary = `Build a main package twice, reproducibly, and write an in-toto statement
binding the binary's SHA-256 to the module files, a generated package and its
proof evidence. This records provenance only: the Go compiler stays trusted.`

func attestCommand(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, usageText("attest", attestSummary, attestOptions))
		return 0
	}
	p, err := parse(args, attestOptions)
	if err == nil {
		switch {
		case !p.has("module"):
			err = errors.New("the following arguments are required: --module")
		case p.has("verify"):
			for _, name := range []string{"main", "package", "evidence", "goos", "goarch", "env", "name", "go-version", "output", "binary-output"} {
				if p.has(name) {
					err = fmt.Errorf("--%s cannot be combined with --verify; the attestation records it", name)
					break
				}
			}
		case p.has("binary"):
			err = errors.New("--binary requires --verify")
		case !p.has("package") || !p.has("evidence"):
			err = errors.New("the following arguments are required: --package, --evidence")
		}
	}
	env := map[string]string{}
	if err == nil {
		for _, pair := range p.all("env") {
			key, value, ok := strings.Cut(pair, "=")
			if !ok || key == "" {
				err = fmt.Errorf("argument --env: expected KEY=VALUE, got %q", pair)
				break
			}
			env[key] = value
		}
	}
	if err != nil {
		return usageFailure(stderr, "attest", attestSummary, attestOptions, err)
	}
	attest.LeanGoVersion = Version
	if p.has("verify") {
		file, err := os.Open(p.one("verify"))
		if err != nil {
			fmt.Fprintln(stderr, "lean-go attest:", err)
			return 1
		}
		statement, err := attest.Read(file)
		file.Close()
		if err == nil {
			err = attest.Verify(statement, attest.VerifyOptions{Module: p.one("module"), Binary: p.one("binary"), Go: p.one("go")})
		}
		if err != nil {
			fmt.Fprintln(stderr, "lean-go attest:", err)
			return 1
		}
		fmt.Fprintf(stdout, "attestation verified: %s sha256 %s rebuilt from module %s\n",
			statement.Subject[0].Name, statement.Subject[0].Digest["sha256"], statement.Predicate.Module.SHA256)
		return 0
	}
	for _, name := range []string{"output", "binary-output"} {
		if path := p.one(name); path != "" && within(p.one("module"), path) {
			fmt.Fprintf(stderr, "lean-go attest: --%s must be outside the module, whose files the attestation records\n", name)
			return 1
		}
	}
	result, err := attest.Build(attest.Options{Module: p.one("module"), Main: p.one("main"), Package: p.one("package"),
		Evidence: p.one("evidence"), GOOS: p.one("goos"), GOARCH: p.one("goarch"), Env: env, Name: p.one("name"),
		GoVersion: p.one("go-version"), Go: p.one("go")})
	if err == nil && p.has("binary-output") {
		err = os.WriteFile(p.one("binary-output"), result.Binary, 0o755)
	}
	var data []byte
	if err == nil {
		data, err = attest.Marshal(result.Statement)
	}
	if err == nil {
		if p.has("output") {
			err = os.WriteFile(p.one("output"), data, 0o644)
		} else {
			_, err = stdout.Write(data)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "lean-go attest:", err)
		return 1
	}
	if p.has("output") {
		fmt.Fprintf(stdout, "attested %s sha256 %s (2 identical builds, %s)\n", result.Statement.Subject[0].Name,
			result.Statement.Subject[0].Digest["sha256"], result.Statement.Predicate.Toolchain.GoVersion)
	}
	return 0
}

// within reports whether path is inside dir.
func within(dir, path string) bool {
	dir, err1 := filepath.Abs(dir)
	path, err2 := filepath.Abs(path)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
