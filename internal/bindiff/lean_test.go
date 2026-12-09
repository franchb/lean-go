package bindiff

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestBinariesAgreeWithLean runs the whole harness on two demos for the
// host and every target that can run here, then plants a bug in the native
// clamp channel and requires the harness to report it. It needs Lean and
// runs with LEAN_GO_BINARY_DIFFERENTIAL=1.
func TestBinariesAgreeWithLean(t *testing.T) {
	if os.Getenv("LEAN_GO_BINARY_DIFFERENTIAL") != "1" {
		t.Skip("set LEAN_GO_BINARY_DIFFERENTIAL=1 to build Lean references and compare compiled binaries")
	}
	demos, err := FindDemos([]string{"clamp", "crc16"})
	if err != nil {
		t.Fatal(err)
	}
	options := Options{Repo: repo, Demos: demos, Cases: 400, Seed: 3, Timeout: 10 * time.Minute, Log: func(line string) { t.Log(line) }}
	report, err := Run(options)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "passed" || len(report.Mismatches) != 0 {
		t.Fatalf("report %+v", report)
	}
	ran := 0
	for _, target := range report.Targets {
		if target.Ran {
			ran++
			if target.Compared == 0 {
				t.Fatalf("%s on %s compared nothing", target.Demo, target.Target)
			}
		} else if target.Reason == "" {
			t.Fatalf("%s on %s did not run and gives no reason", target.Demo, target.Target)
		}
	}
	if ran == 0 {
		t.Fatal("no target ran")
	}

	// A wrong native result must be found and reported with its case.
	options.Demos = demos[:1]
	options.Targets = DefaultTargets()[:1]
	if options.Targets[0].GOOS != "linux" {
		options.Targets = nil
	}
	options.Consumer = func(d Demo, module string) string {
		return strings.Replace(ConsumerSource(d, module), "clampnative.Clamp(a0, a1)", "clampnative.Clamp(a0, a1)|1", 1)
	}
	report, err = Run(options)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "failed" || len(report.Mismatches) == 0 || report.Targets[0].Mismatches == 0 {
		t.Fatalf("planted bug not reported: %+v", report)
	}
	for _, m := range report.Mismatches {
		if m.Channel != "native" || m.Demo != "clamp" || !strings.HasPrefix(m.Case, "Clamp.clamp ") || m.Lean == m.Go {
			t.Fatalf("unexpected mismatch %+v", m)
		}
	}
}
