package pipeline

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// Lean-gated (LEAN_GO_PROOFS=1) checks of check-proofs --sandbox. They skip
// when bubblewrap is not installed or cannot create namespaces on this host;
// check-proofs itself fails in both cases instead.

func requireBwrap(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the proof sandbox uses bubblewrap, which needs Linux")
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		t.Skip("bubblewrap (bwrap) is not installed; skipping the --sandbox tests")
	}
	if out, err := exec.Command(bwrap, "--unshare-all", "--ro-bind", "/", "/", "--", "true").CombinedOutput(); err != nil {
		t.Skipf("bubblewrap cannot create namespaces on this host (%v: %s); skipping the --sandbox tests", err, out)
	}
}

// escapeModule tries to write target while the proof workspace is built.
func escapeModule(target string) string {
	return "import Clamp\n#eval IO.FS.writeFile " + jsonString(target) + " \"escaped\"\n"
}

func TestSandboxedProofBuildCannotWriteOutsideItsWorkspace(t *testing.T) {
	clampFixture(t)
	requireBwrap(t)
	outside := t.TempDir()
	target := filepath.Join(outside, "escaped.txt")
	contract, project, tools := gateProject(t, nil, map[string]string{"GateEscape": escapeModule(target)})
	compiler, _ := SelectedCompiler()

	// Without the sandbox the proof module does write outside the workspace:
	// the attack is real.
	if _, err := prove(contract.Claims, project, tools, compiler); err != nil {
		t.Fatalf("unsandboxed build: %v", err)
	}
	if !exists(target) {
		t.Fatal("the proof module did not write outside the workspace without the sandbox")
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}

	sandboxed := *tools
	sandbox, err := newProofSandbox()
	if err != nil {
		t.Fatal(err)
	}
	sandboxed.sandbox = sandbox
	_, err = prove(contract.Claims, project, &sandboxed, compiler)
	expectError(t, err, `escaped\.txt`)
	if exists(target) {
		t.Fatal("the sandboxed proof build wrote outside its workspace")
	}
}

func TestSandboxedCheckRecordsBwrap(t *testing.T) {
	clampFixture(t)
	requireBwrap(t)
	work := t.TempDir()
	project := filepath.Join(work, "project")
	copyTree(t, "../../examples/proofs/clamp", project)
	opts := CheckProofsOptions{Contract: filepath.Join(project, "proof-contract.json"),
		Manifest: filepath.Join(project, "clampnative", "manifest.json"), Output: filepath.Join(work, "evidence.json"), Sandbox: SandboxBwrap}
	if _, err := CheckProofs(opts); err != nil {
		t.Fatal(err)
	}
	var evidence map[string]any
	if err := json.Unmarshal([]byte(readText(t, opts.Output)), &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence["sandbox"] != SandboxBwrap {
		t.Fatalf("sandbox %v", evidence["sandbox"])
	}
	verify := opts
	verify.Output, verify.Evidence = "", opts.Output
	if _, err := CheckProofs(verify); err != nil {
		t.Fatal(err)
	}
	verify.Sandbox = ""
	_, err := CheckProofs(verify)
	expectError(t, err, `records sandbox "bwrap"`)
}
