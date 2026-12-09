package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const clampExample = "../../examples/proofs/clamp"

// The scaffold is a byte-for-byte copy of the clamp example's inputs.
func TestScaffoldMatchesClampExample(t *testing.T) {
	files, err := ScaffoldFiles()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"proof-contract.json", "proof/ClampContract.lean", "proof/ClampProofs.lean", "source/Clamp.lean", "source/Clamp/Bounds.lean"}
	if strings.Join(files, ",") != strings.Join(want, ",") {
		t.Fatalf("scaffold files %v, want %v", files, want)
	}
	for _, name := range files {
		got, err := scaffold.ReadFile("scaffold/" + name)
		if err != nil {
			t.Fatal(err)
		}
		example, err := os.ReadFile(filepath.Join(clampExample, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(example) {
			t.Errorf("internal/cli/scaffold/%s differs from examples/proofs/clamp/%s", name, name)
		}
	}
}

func TestInitWritesProjectAndNeverOverwrites(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	code, stdout, stderr := runMain("init", dir)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "lean-go check-proofs --contract proof-contract.json") {
		t.Fatalf("%d %q %q", code, stdout, stderr)
	}
	files, _ := ScaffoldFiles()
	for _, name := range files {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	// A second run refuses the non-empty directory and changes nothing.
	contract := filepath.Join(dir, "proof-contract.json")
	os.WriteFile(contract, []byte("edited\n"), 0o644)
	if code, _, stderr := runMain("init", dir); code != 1 || !strings.Contains(stderr, "not empty") {
		t.Fatalf("%d %q", code, stderr)
	}
	if data, _ := os.ReadFile(contract); string(data) != "edited\n" {
		t.Fatal("init overwrote a file")
	}
	// An existing empty directory is accepted; a file is not.
	empty := t.TempDir()
	if code, _, stderr := runMain("init", empty); code != 0 {
		t.Fatalf("empty directory: %d %q", code, stderr)
	}
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, nil, 0o644)
	if code, _, stderr := runMain("init", file); code != 1 || !strings.Contains(stderr, "not a directory") {
		t.Fatalf("file: %d %q", code, stderr)
	}
}

func TestInitUsage(t *testing.T) {
	for _, args := range [][]string{{"init"}, {"init", "a", "b"}, {"init", "--force"}} {
		if code, _, stderr := runMain(args...); code != 2 || !strings.Contains(stderr, "usage: lean-go init DIR") {
			t.Errorf("%v: %d %q", args, code, stderr)
		}
	}
	if code, stdout, _ := runMain("init", "--help"); code != 0 || !strings.Contains(stdout, "usage: lean-go init DIR") {
		t.Fatal(code, stdout)
	}
	if code, stdout, _ := runMain("--help"); code != 0 || !strings.Contains(stdout, "  init ") {
		t.Fatal("main usage lacks init")
	}
}

func TestInitRefusesSymlinkedPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	root := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}
	if code, _, stderr := runMain("init", filepath.Join(root, "link", "project")); code != 1 || !strings.Contains(stderr, "symlinks") {
		t.Fatalf("%d %q", code, stderr)
	}
}

// Lean-gated: the scaffold generates, validates and passes its proof check
// with the commands init prints.
func TestInitThenGenerateAndCheckProofs(t *testing.T) {
	if os.Getenv("LEAN_GO_PROOFS") != "1" {
		t.Skip("set LEAN_GO_PROOFS=1 to generate and check the scaffolded project with Lean")
	}
	dir := filepath.Join(t.TempDir(), "project")
	if code, _, stderr := runMain("init", dir); code != 0 {
		t.Fatal(stderr)
	}
	at := func(name string) string { return filepath.Join(dir, name) }
	code, stdout, stderr := runMain("generate", "--source-dir", at("source"), "--module", "Clamp", "--root", "Clamp.clamp",
		"--out", at("clampnative"), "--ir-output", at("clamp.ir.json"), "--validate", "require")
	if code != 0 {
		t.Fatalf("generate: %d\n%s\n%s", code, stdout, stderr)
	}
	code, stdout, stderr = runMain("check-proofs", "--contract", at("proof-contract.json"), "--manifest", at("clampnative/manifest.json"),
		"--output", at("proof-evidence.json"), "--require-validation", at("clamp.validation.json"), "--revalidate")
	if code != 0 || !strings.HasPrefix(stdout, "Checked 3 source theorems") {
		t.Fatalf("check-proofs: %d\n%s\n%s", code, stdout, stderr)
	}
}
