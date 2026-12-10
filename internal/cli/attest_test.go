package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestAttestUsageErrors(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"attest"}, "required: --module"},
		{[]string{"attest", "--module", "m"}, "required: --package, --evidence"},
		{[]string{"attest", "--module", "m", "--verify", "a.json", "--goarch", "arm64"}, "--goarch cannot be combined with --verify"},
		{[]string{"attest", "--module", "m", "--package", "p", "--evidence", "e", "--binary", "b"}, "--binary requires --verify"},
		{[]string{"attest", "--module", "m", "--package", "p", "--evidence", "e", "--env", "GOAMD64"}, "expected KEY=VALUE"},
	} {
		code, _, stderr := runMain(c.args...)
		if code != 2 || !strings.Contains(stderr, c.want) {
			t.Errorf("%v: exit %d, stderr %q, want %q", c.args, code, stderr, c.want)
		}
	}
	code, stdout, _ := runMain("attest", "--help")
	if code != 0 || !strings.Contains(stdout, "provenance only") {
		t.Fatalf("help: %d %q", code, stdout)
	}
}

func TestAttestRefusesOutputsInsideTheModule(t *testing.T) {
	code, _, stderr := runMain("attest", "--module", clampExample, "--package", "clamp", "--evidence", "proof-evidence.json",
		"--output", filepath.Join(clampExample, "attestation.json"))
	if code != 1 || !strings.Contains(stderr, "--output must be outside the module") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}
