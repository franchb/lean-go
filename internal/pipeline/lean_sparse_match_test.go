package pipeline

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const sparseTypes = `namespace Retry
inductive Action where | send | arm | cancel | commit | abandon
inductive Input where | beginPart (part : UInt32) | sent (token : UInt64) | ack (part : UInt32) (token : UInt64) | pause | resume (token : UInt64) | cancel
`
const actionMatch = `def selectToken (a : Action) (old fresh : UInt64) : UInt64 :=
  match a with | .cancel => old | _ => fresh
`
const inputMatch = `def recordSent (input : Input) (previous : UInt64) : UInt64 :=
  match input with | .sent token => token | _ => previous
`
const scopedCases = "set_option backward.match.sparseCases false in"

func TestSparseMatchAuditHint(t *testing.T) {
	requireModules(t)
	for _, tc := range []struct{ root, decl string }{
		{"selectToken", "Retry.Action.ctorIdx"}, {"recordSent", "Retry.Input.ctorIdx"},
	} {
		t.Run(tc.root, func(t *testing.T) {
			f := newLeanFixture(t)
			f.write("Retry.lean", sparseTypes+actionMatch+inputMatch+"end Retry\n")
			d := diagnosticOf(t, f.reject("Retry", "Retry."+tc.root, "implemented_by source dependency"))
			if d["code"] != "source_audit" || d["declaration"] != tc.decl || !strings.Contains(d["hint"].(string), scopedCases) {
				t.Fatalf("diagnostic = %v", d)
			}
		})
	}
	t.Run("unrelated replacement", func(t *testing.T) {
		f := newLeanFixture(t)
		f.write("Other.lean", `namespace Other
def replacement (_ : Bool) : Bool := false
@[implemented_by replacement] def ctorIdx (_ : Bool) : Bool := true
def run (x : Bool) : Bool := ctorIdx x
end Other
`)
		d := diagnosticOf(t, f.reject("Other", "Other.run", "implemented_by source dependency"))
		if d["code"] != "source_audit" || strings.Contains(d["hint"].(string), scopedCases) {
			t.Fatalf("diagnostic = %v", d)
		}
	})
}

func TestScopedSparseMatchesValidateAndRun(t *testing.T) {
	requireValidate(t)
	f := newLeanFixture(t)
	f.write("Retry.lean", sparseTypes+scopedCases+"\n"+actionMatch+scopedCases+"\n"+inputMatch+"end Retry\n")
	_, err := Generate(GenerateOptions{SourceDir: f.source, Module: "Retry", Roots: []string{"Retry.selectToken", "Retry.recordSent"},
		Out: f.pkg, IROutput: f.ir, Emit: EmitOptions{Mode: NativeMode}, Cache: testCache(t), Validation: &ValidationOptions{Mode: ValidateRequire}})
	if err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(f.dir, "go.mod"), "module example.org/retry\n\ngo 1.27.4\n")
	writeText(t, filepath.Join(f.dir, "main.go"), `package main
import m "example.org/retry/package"
func main() {
	for _, tc := range []struct{ a m.Action; want uint64 }{
		{m.ActionSend(), 8}, {m.ActionArm(), 8}, {m.ActionCancel(), 7}, {m.ActionCommit(), 8}, {m.ActionAbandon(), 8},
	} { if m.SelectToken(tc.a, 7, 8) != tc.want { panic(tc.a.String()) } }
	for _, tc := range []struct{ i m.Input; want uint64 }{
		{m.InputBeginPart(42), 7}, {m.InputSent(8), 8}, {m.InputAck(42, 8), 7},
		{m.InputPause(), 7}, {m.InputResume(8), 7}, {m.InputCancel(), 7},
	} { if m.RecordSent(tc.i, 7) != tc.want { panic("incorrect recordSent result") } }
}
`)
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "run", ".")
	cmd.Dir = f.dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated Go: %v\n%s", err, out)
	}
}
