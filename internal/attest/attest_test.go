package attest

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// goBinary is the go command of the toolchain running the tests.
func goBinary() string {
	name := "go"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(runtime.GOROOT(), "bin", name)
}

// clampCopy copies the clamp proof example into a temporary module.
func clampCopy(t *testing.T) string {
	t.Helper()
	source := filepath.Join("..", "..", "examples", "proofs", "clamp")
	target := filepath.Join(t.TempDir(), "clamp module")
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(filepath.Join(target, relative), 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(target, relative), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func options(module string) Options {
	return Options{Module: module, Package: "clamp", Evidence: "proof-evidence.json", Go: goBinary(), Work: os.TempDir()}
}

func TestBuildIsReproducibleBindsEvidenceAndVerifies(t *testing.T) {
	module := clampCopy(t)
	result, err := Build(options(module))
	if err != nil {
		t.Fatal(err)
	}
	s := result.Statement
	p := s.Predicate
	if s.Type != StatementType || s.PredicateType != PredicateType || p.Schema != Schema || !p.Reproduced.Identical || p.Reproduced.Builds != 2 {
		t.Fatalf("statement header: %+v", s)
	}
	if got := s.Subject[0].Digest["sha256"]; got != digest(result.Binary) {
		t.Fatalf("subject digest %s is not the binary's", got)
	}
	if !strings.HasPrefix(s.Subject[0].Name, "proved-clamp-") {
		t.Fatalf("subject name %q", s.Subject[0].Name)
	}
	if p.Toolchain.GoVersion != runtime.Version() || p.Toolchain.Env["CGO_ENABLED"] != "0" || p.Toolchain.Env["GOARCH"] == "" {
		t.Fatalf("toolchain %+v", p.Toolchain)
	}
	if p.Package.ImportPath != "example.com/proved-clamp/clamp" || p.Package.Files["manifest.json"] != p.Package.ManifestSHA256 {
		t.Fatalf("package %+v", p.Package)
	}
	if p.Evidence.Schema != "lean-go-proof-evidence/v5" || len(p.Evidence.Claims) != 3 || p.Evidence.Module != "Clamp" {
		t.Fatalf("evidence %+v", p.Evidence)
	}
	if p.Module.Files["proof-evidence.json"] != p.Evidence.SHA256 || p.Module.SHA256 != treeDigest(p.Module.Files) {
		t.Fatal("module inventory does not cover the evidence")
	}
	data, err := Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{module, filepath.ToSlash(module)} {
		if bytes.Contains(data, []byte(path)) || bytes.Contains(result.Binary, []byte(path)) {
			t.Fatalf("statement or binary contains the machine path %s", path)
		}
	}
	read, err := Read(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "binary")
	if err := os.WriteFile(binary, result.Binary, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Verify(read, VerifyOptions{Module: module, Binary: binary, Go: goBinary(), Work: os.TempDir()}); err != nil {
		t.Fatalf("verify: %v", err)
	}

	// A different binary, and a changed module file, are refused.
	if err := os.WriteFile(binary, append(result.Binary, 0), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Verify(read, VerifyOptions{Module: module, Binary: binary, Go: goBinary()}); err == nil || !strings.Contains(err.Error(), "differs from the attested") {
		t.Fatalf("changed binary: %v", err)
	}
	mainGo := filepath.Join(module, "main.go")
	source, err := os.ReadFile(mainGo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainGo, bytes.Replace(source, []byte("42"), []byte("43"), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Verify(read, VerifyOptions{Module: module, Go: goBinary()}); err == nil || !strings.Contains(err.Error(), "changed main.go") {
		t.Fatalf("changed source: %v", err)
	}
}

func TestCrossCompiledTargetRecordsItsSettings(t *testing.T) {
	o := options(clampCopy(t))
	o.GOOS, o.GOARCH = "linux", "arm64"
	o.Env = map[string]string{"GOARM64": "v8.0"}
	result, err := Build(o)
	if err != nil {
		t.Fatal(err)
	}
	env := result.Statement.Predicate.Toolchain.Env
	if env["GOOS"] != "linux" || env["GOARCH"] != "arm64" || env["GOARM64"] != "v8.0" || env["GOAMD64"] != "" {
		t.Fatalf("env %v", env)
	}
	if result.Statement.Subject[0].Name != "proved-clamp-linux-arm64" {
		t.Fatalf("name %q", result.Statement.Subject[0].Name)
	}
	// ELF header: 64-bit little endian, machine EM_AARCH64 (183).
	b := result.Binary
	if len(b) < 20 || string(b[1:4]) != "ELF" || b[18] != 183 || b[19] != 0 {
		t.Fatal("binary is not an arm64 ELF file")
	}
}

func TestBindingsFailClosed(t *testing.T) {
	cases := []struct {
		name   string
		change func(t *testing.T, module string, o *Options)
		want   string
	}{
		{"edited generated file", func(t *testing.T, module string, o *Options) {
			appendTo(t, filepath.Join(module, "clamp", "api.go"), "\n// edited\n")
		}, "generated file hash differs from the manifest: api.go"},
		{"extra file in package", func(t *testing.T, module string, o *Options) {
			write(t, filepath.Join(module, "clamp", "extra.go"), "package clamp\n")
		}, "holds extra.go"},
		{"evidence of another manifest", func(t *testing.T, module string, o *Options) {
			o.Evidence = "native-proof-evidence.json"
		}, "names a different generated manifest"},
		{"earlier evidence schema", func(t *testing.T, module string, o *Options) {
			replace(t, filepath.Join(module, "proof-evidence.json"), "lean-go-proof-evidence/v5", "lean-go-proof-evidence/v4")
		}, "is not lean-go-proof-evidence/v5"},
		{"evidence outside the module", func(t *testing.T, module string, o *Options) {
			o.Evidence = filepath.Join(module, "..", "proof-evidence.json")
		}, "must be inside the module"},
		{"package not imported", func(t *testing.T, module string, o *Options) {
			o.Package, o.Evidence = "clampnative", "native-proof-evidence.json"
		}, "does not import the generated package clampnative"},
		{"cgo", func(t *testing.T, module string, o *Options) {
			o.Env = map[string]string{"CGO_ENABLED": "1"}
		}, "CGO_ENABLED=0 only"},
		{"unrecorded setting", func(t *testing.T, module string, o *Options) {
			o.Env = map[string]string{"GOFLAGS": "-race"}
		}, "not a recorded code-generation setting"},
		{"wrong go release", func(t *testing.T, module string, o *Options) {
			o.GoVersion = "go1.0"
		}, "expected go1.0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			module := clampCopy(t)
			o := options(module)
			c.change(t, module, &o)
			_, err := Build(o)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error containing %q", err, c.want)
			}
		})
	}
}

func TestReadRejectsOtherStatements(t *testing.T) {
	for _, text := range []string{
		`{"_type":"https://in-toto.io/Statement/v1","subject":[{"name":"x","digest":{"sha256":"00"}}],"predicateType":"https://slsa.dev/provenance/v1","predicate":{"schema":"lean-go-binary-attestation/v1"}}`,
		`{"_type":"https://in-toto.io/Statement/v1","subject":[],"predicateType":"` + PredicateType + `","predicate":{"schema":"` + Schema + `"}}`,
		`{"_type":"https://in-toto.io/Statement/v1","extra":1}`,
	} {
		if _, err := Read(strings.NewReader(text)); err == nil {
			t.Fatalf("accepted %s", text)
		}
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, string(data)+text)
}

func replace(t *testing.T, path, old, new string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s lacks %q", path, old)
	}
	write(t, path, strings.Replace(string(data), old, new, 1))
}
