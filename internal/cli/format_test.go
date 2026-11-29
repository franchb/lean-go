package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The format command through Main. Neither test needs Lean: check only reads
// the spec, and -sources-only stops before extraction.

func TestFormatCheckAndSourcesOnly(t *testing.T) {
	example := filepath.Join("..", "..", "examples", "formats", "dns")
	spec := filepath.Join(example, "spec.json")
	code, stdout, stderr := runMain("format", "check", "-spec", spec)
	if code != 0 || stderr != "" || !strings.HasPrefix(stdout, "dns: 12-byte header, ") || !strings.HasSuffix(stdout, " theorems\n") {
		t.Fatalf("check: %d %q %q", code, stdout, stderr)
	}
	out := t.TempDir()
	if code, stdout, stderr := runMain("format", "generate", "-sources-only", "-spec", spec, "-out", out); code != 0 || stderr != "" {
		t.Fatalf("generate -sources-only: %d %q %q", code, stdout, stderr)
	}
	// What the command writes without Lean is what the tracked example holds.
	for _, name := range []string{"go.mod", "proof-contract.json", "source/DnsHeader.lean",
		"proof/DnsHeaderContract.lean", "proof/DnsHeaderProofs.lean", "dns/dns.go", "dns/lean.go", "dns/dns_gen_test.go"} {
		written, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(name)))
		if err != nil {
			t.Error(err)
			continue
		}
		tracked, err := os.ReadFile(filepath.Join(example, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if string(written) != string(tracked) {
			t.Errorf("%s differs from the tracked example", name)
		}
	}
	// -sources-only writes sources and nothing that extraction produces.
	for _, name := range []string{"dns.ir.json", "proof-evidence.json", "internal"} {
		if _, err := os.Stat(filepath.Join(out, name)); err == nil {
			t.Errorf("-sources-only wrote %s", name)
		}
	}
}

func TestFormatUsageAndSpecErrors(t *testing.T) {
	spec := filepath.Join("..", "..", "examples", "formats", "dns", "spec.json")
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"no subcommand":                        {nil, "missing command"},
		"check without spec":                   {[]string{"check"}, "missing -spec"},
		"generate without an output directory": {[]string{"generate", "-spec", spec}, "missing -out"},
		"an unknown subcommand":                {[]string{"frobnicate", "-spec", spec}, `unknown command "frobnicate"`},
		"an unknown option":                    {[]string{"check", "-spec", spec, "-repo", "."}, "unrecognized arguments: -repo"},
	} {
		code, stdout, stderr := runMain(append([]string{"format"}, c.args...)...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, c.want) || !strings.Contains(stderr, "lean-go format generate -spec FILE -out DIR") {
			t.Errorf("%s: %d %q %q", name, code, stdout, stderr)
		}
	}
	// A spec that cannot be used is a failure of the run, not of the command line.
	directory := t.TempDir()
	if code, _, stderr := runMain("format", "generate", "-spec", filepath.Join(directory, "absent.json"), "-out", directory); code != 1 || strings.Contains(stderr, "usage:") {
		t.Errorf("a missing spec: %d %q", code, stderr)
	}
	bad := filepath.Join(directory, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"name": "demo", "fields": [{"name": "a", "type": "uint8", "colour": 1}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runMain("format", "check", "-spec", bad); code != 1 || !strings.Contains(stderr, `unknown field "colour"`) {
		t.Errorf("an unknown field: %d %q", code, stderr)
	}
}
