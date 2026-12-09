package pipeline

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Evidence v5 records what the check bound besides the source theorems and
// what remains trusted; verification never accepts a recorded condition
// stronger than the one the verifying run established.

func evidenceFields(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var evidence map[string]any
	if err := json.Unmarshal(raw, &evidence); err != nil {
		t.Fatal(err)
	}
	return evidence
}

func TestEvidenceRecordsConditionsAndTrustedList(t *testing.T) {
	f := newContractFixture(t)
	fakeProve(t, nil)
	for _, c := range []struct {
		conditions EvidenceConditions
		validation string
		contains   string
		absent     string
	}{
		{EvidenceConditions{}, "none", "translation validation not bound", "IR semantics"},
		{EvidenceConditions{Validation: EvidenceValidationReport}, "report", "IR semantics", "translation validation not bound"},
		{EvidenceConditions{Validation: EvidenceValidationRevalidated}, "revalidated", "IR semantics", "translation validation not bound"},
	} {
		raw, _, err := EvidenceWith(f.contractPath, f.manifestPath, c.conditions)
		if err != nil {
			t.Fatal(err)
		}
		evidence := evidenceFields(t, raw)
		if evidence["schema"] != EvidenceSchema || evidence["validation"] != c.validation || evidence["sandbox"] != SandboxNone {
			t.Fatalf("%v: %v %v %v", c.conditions, evidence["schema"], evidence["validation"], evidence["sandbox"])
		}
		trusted, _ := json.Marshal(evidence["trusted"])
		if !strings.Contains(string(trusted), c.contains) || strings.Contains(string(trusted), c.absent) ||
			!strings.Contains(string(trusted), "not sandboxed") {
			t.Fatalf("%v: trusted %s", c.conditions, trusted)
		}
	}
	if _, _, err := EvidenceWith(f.contractPath, f.manifestPath, EvidenceConditions{Validation: "proved"}); err == nil {
		t.Fatal("unknown validation level accepted")
	}
}

func TestVerificationAcceptsOnlyConditionsTheRunEstablished(t *testing.T) {
	f := newContractFixture(t)
	fakeProve(t, nil)
	output := filepath.Join(f.root, "proof-evidence.json")
	write := func(validation string) {
		t.Helper()
		opts := evidenceOptions(f, "output", output)
		opts.Validation = validation
		if _, err := CheckProofs(opts); err != nil {
			t.Fatal(err)
		}
	}
	verify := func(validation string) (string, error) {
		opts := evidenceOptions(f, "evidence", output)
		opts.Validation = validation
		return CheckProofs(opts)
	}
	// Recorded "none" is confirmed by any run.
	write("")
	for _, level := range []string{"", EvidenceValidationReport, EvidenceValidationRevalidated} {
		if _, err := verify(level); err != nil {
			t.Fatalf("none verified with %q: %v", level, err)
		}
	}
	// Recorded "revalidated" needs a run that revalidated.
	write(EvidenceValidationRevalidated)
	for _, level := range []string{"", EvidenceValidationReport} {
		_, err := verify(level)
		expectError(t, err, "records validation")
	}
	summary, err := verify(EvidenceValidationRevalidated)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"evidence and generated files match", "reproduced by a fresh validation", "Proof build sandbox: none", "Trusted:"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, summary)
		}
	}
	if !strings.HasPrefix(summary, "Checked ") {
		t.Fatalf("summary first line changed:\n%s", summary)
	}
}

func TestVerificationRefusesEarlierEvidenceSchemas(t *testing.T) {
	f := newContractFixture(t)
	calls := fakeProve(t, nil)
	output := filepath.Join(f.root, "proof-evidence.json")
	if _, err := CheckProofs(evidenceOptions(f, "output", output)); err != nil {
		t.Fatal(err)
	}
	before := *calls
	current := readText(t, output)
	for _, schema := range []string{"lean-go-proof-evidence/v3", "lean-go-proof-evidence/v4", "lean-go-proof-evidence/v1"} {
		writeText(t, output, strings.Replace(current, EvidenceSchema, schema, 1))
		_, err := CheckProofs(evidenceOptions(f, "evidence", output))
		expectError(t, err, "from an earlier lean-go; regenerate it with --output")
	}
	if *calls != before {
		t.Fatal("proofs ran for evidence from an earlier schema")
	}
}

func TestTrustedListOrderIsStable(t *testing.T) {
	a := EvidenceConditions{Validation: EvidenceValidationNone, Sandbox: SandboxNone}.trusted()
	b := EvidenceConditions{Validation: EvidenceValidationNone, Sandbox: SandboxNone}.trusted()
	if !reflect.DeepEqual(a, b) || len(a) == 0 {
		t.Fatal(a, b)
	}
}

func TestSandboxFailsClosedWithoutBwrap(t *testing.T) {
	old := lookPath
	lookPath = func(name string) (string, bool) {
		if name == "bwrap" {
			return "", false
		}
		return name, true
	}
	t.Cleanup(func() { lookPath = old })
	_, err := newProofSandbox()
	if err == nil {
		t.Fatal("sandbox accepted without bwrap")
	}
	f := newContractFixture(t)
	calls := fakeProve(t, nil)
	opts := evidenceOptions(f, "output", filepath.Join(f.root, "proof-evidence.json"))
	opts.Sandbox = SandboxBwrap
	if _, err := CheckProofs(opts); err == nil || *calls != 0 {
		t.Fatalf("check ran without bwrap: %v, %d proof runs", err, *calls)
	}
	if exists(opts.Output) {
		t.Fatal("evidence written without the requested sandbox")
	}
}

func TestSandboxWrapsCommands(t *testing.T) {
	var none *proofSandbox
	if got := none.wrap([]string{"lake", "build"}, "/w", nil); !reflect.DeepEqual(got, []string{"lake", "build"}) {
		t.Fatal(got)
	}
	s := &proofSandbox{bwrap: "/usr/bin/bwrap", hidden: []string{"/home/u", "/tmp"}, toolchain: []string{"/home/u/.elan"}}
	got := strings.Join(s.wrap([]string{"lake", "build"}, "/tmp/w", []string{"/tmp/ro"}), " ")
	want := "/usr/bin/bwrap --unshare-all --die-with-parent --new-session --ro-bind / / --tmpfs /home/u --tmpfs /tmp " +
		"--ro-bind /home/u/.elan /home/u/.elan --bind /tmp/w /tmp/w --ro-bind /tmp/ro /tmp/ro --dev /dev --proc /proc --chdir /tmp/w -- lake build"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
