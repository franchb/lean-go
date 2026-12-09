package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/franchb/lean-go/internal/artifacts"
	"github.com/franchb/lean-go/internal/leanversion"
	"github.com/franchb/lean-go/internal/pipeline"
)

// tracked is a path of the checkout this package belongs to.
func tracked(parts ...string) string {
	return filepath.Join(append([]string{"..", ".."}, parts...)...)
}

func manifestOf(pkg string) string { return tracked(filepath.FromSlash(pkg), "manifest.json") }

// The quota package: a v1 contract, its manifest and its tracked report.
var (
	quotaContract = tracked("libraries", "quota", "proof-contract.json")
	quotaManifest = manifestOf("generated/quota")
	quotaReport   = tracked("testdata", "quota.validation.json")
)

// scratch is a temporary directory whose path has no symbolic link.
func scratch(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(scratch(t), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// required applies the checks that need no Lean, under the default budget.
func required(manifests, reports []string) ([]*acceptedReport, error) {
	return requireValidation(manifests, reports, defaultBudget())
}

// editedReport writes a copy of a tracked report after edit changed it.
func editedReport(t *testing.T, source string, edit func(report map[string]any)) string {
	t.Helper()
	var report map[string]any
	if err := json.Unmarshal(readFile(t, source), &report); err != nil {
		t.Fatal(err)
	}
	edit(report)
	out, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	return writeFile(t, "edited.validation.json", out)
}

func entry(report map[string]any, list string, i int) map[string]any {
	return report[list].([]any)[i].(map[string]any)
}

// recount brings the summary of an edited report back in line with its
// entries, so that an edit is refused for what it changed and not for a
// summary that no longer follows from it.
func recount(report map[string]any) {
	summary := report["summary"].(map[string]any)
	count := func(list, status string) int {
		n := 0
		for i := range report[list].([]any) {
			if entry(report, list, i)["status"] == status {
				n++
			}
		}
		return n
	}
	functions := len(report["functions"].([]any))
	summary["functions"], summary["proved"], summary["failed"] = functions, count("functions", "proved"), count("functions", "failed")
	summary["not_attempted"] = functions - count("functions", "proved") - count("functions", "failed")
	summary["roots"], summary["roots_proved"] = len(report["roots"].([]any)), count("programs", "proved")
	// A root is witnessed when its witnesses are checked in at least one
	// case and in every case.
	witnessed := 0
	for i := range report["programs"].([]any) {
		witnesses, _ := entry(report, "programs", i)["witnesses"].(map[string]any)
		cases, _ := witnesses["cases"].([]any)
		checked := witnesses["status"] == "checked" && len(cases) > 0
		for _, c := range cases {
			checked = checked && c.(map[string]any)["status"] == "checked"
		}
		if checked {
			witnessed++
		}
	}
	summary["roots_witnessed"] = witnessed
}

// unwitnessed are witnesses that were not attempted, for the given reason.
func unwitnessed(reason string) map[string]any {
	return map[string]any{"status": "not_attempted", "reason_class": reason, "fuel": 64, "cases": []any{}}
}

// unprove records that function i was not proved, the way the runner does:
// the function names no theorem, and the root of the same name is not
// established and has no witnesses. The summary is left to the caller.
func unprove(report map[string]any, i int, status, reason string) {
	function := entry(report, "functions", i)
	function["status"], function["reason_class"] = status, reason
	delete(function, "theorem")
	for j := range report["programs"].([]any) {
		if program := entry(report, "programs", j); program["root"] == function["name"] {
			program["status"], program["missing"] = "not_established", []any{function["name"]}
			program["witnesses"] = unwitnessed("root_not_proved")
		}
	}
}

// countProofChecks replaces the proof check by one that succeeds and counts.
func countProofChecks(t *testing.T) *int {
	t.Helper()
	calls := new(int)
	old := checkProofsFunc
	checkProofsFunc = func(pipeline.CheckProofsOptions) (string, error) {
		*calls++
		return "checked", nil
	}
	t.Cleanup(func() { checkProofsFunc = old })
	return calls
}

// stubValidate replaces the validation run.
func stubValidate(t *testing.T, run func(pipeline.ValidateOptions) (*pipeline.ValidationResult, error)) {
	t.Helper()
	old := validateFunc
	validateFunc = run
	t.Cleanup(func() { validateFunc = old })
}

// fresh is the result of a validation run that writes the given report file.
func fresh(t *testing.T, path string) *pipeline.ValidationResult {
	t.Helper()
	data := readFile(t, path)
	report, err := pipeline.ParseValidationReport(data)
	if err != nil {
		t.Fatal(err)
	}
	return &pipeline.ValidationResult{Report: report, ReportJSON: data}
}

// The tracked reports were written by the validation runner, which digests the
// IR file. Every tracked package, metered or native, must be found covered by
// the report of its IR: this is the relation between a manifest's program and
// a report's ir_sha256 that the option relies on.
func TestEveryTrackedPackageIsCoveredByItsValidationReport(t *testing.T) {
	for _, p := range artifacts.Packages {
		accepted, err := required([]string{manifestOf(p.Package)}, []string{tracked(filepath.FromSlash(p.Validation()))})
		if err != nil {
			t.Errorf("%s: %v", p.Package, err)
			continue
		}
		if len(accepted) != 1 || len(accepted[0].irs) != 1 || accepted[0].irs[0].module != p.Module {
			t.Errorf("%s: %+v", p.Package, accepted)
			continue
		}
		if c := accepted[0].counts; c.Functions == 0 || c.Proved != c.Functions || c.Roots == 0 || c.RootsProved != c.Roots || c.RootsWitnessed != c.Roots {
			t.Errorf("%s: %+v", p.Package, c)
		}
	}
	names, err := artifacts.FormatNames(tracked())
	if err != nil || len(names) == 0 {
		t.Fatal(names, err)
	}
	for _, name := range names {
		manifest := tracked(artifacts.FormatsDir, name, "internal", "extracted", "manifest.json")
		report := tracked(artifacts.FormatsDir, name, name+".validation.json")
		if _, err := required([]string{manifest}, []string{report}); err != nil {
			t.Errorf("format %s: %v", name, err)
		}
	}
}

func TestRequireValidationRejectsReportsThatDoNotCoverTheManifest(t *testing.T) {
	admitted := leanversion.Version + " " + leanversion.Commit
	for name, c := range map[string]struct {
		report string
		want   string
	}{
		// Not a report of this IR by this lean-go.
		"the report of another program": {tracked("examples", "proofs", "clamp", "clamp.validation.json"), "validates another IR"},
		"another IR digest": {editedReport(t, quotaReport, func(r map[string]any) {
			r["ir_sha256"] = strings.Repeat("0", 64)
		}), "validates another IR (ir_sha256 " + strings.Repeat("0", 64)},
		"another validation library": {editedReport(t, quotaReport, func(r map[string]any) {
			r["library"].(map[string]any)[pipeline.ValidationToolInput] = strings.Repeat("0", 64)
		}), "written by another lean-go version"},
		"a validation library file left out": {editedReport(t, quotaReport, func(r map[string]any) {
			delete(r["library"].(map[string]any), "producer/LeanGo/Validate/Semantics.lean")
		}), "written by another lean-go version"},
		"an earlier schema": {editedReport(t, quotaReport, func(r map[string]any) {
			r["schema"] = "lean-go-validation/v1"
		}), `unsupported validation report schema "lean-go-validation/v1"`},
		"an unknown field": {editedReport(t, quotaReport, func(r map[string]any) {
			r["proved_by_hand"] = true
		}), "invalid validation report"},
		"a manifest in place of a report": {quotaManifest, "invalid validation report"},
		"no file":                         {filepath.Join(scratch(t), "absent.validation.json"), "absent.validation.json"},
		"a directory":                     {scratch(t), "not a regular file"},

		// Not the document the runner writes for this IR.
		"another compiler commit": {editedReport(t, quotaReport, func(r map[string]any) {
			r["lean_commit"] = "0000"
		}), "validated with another Lean (" + leanversion.Version + " 0000) than the package was generated with (" + admitted + ")"},
		"another compiler version": {editedReport(t, quotaReport, func(r map[string]any) {
			r["lean_version"] = "4.35.0"
		}), "validated with another Lean (4.35.0 " + leanversion.Commit + ") than the package was generated with (" + admitted + ")"},
		"another module name": {editedReport(t, quotaReport, func(r map[string]any) {
			r["module"] = "Quotas"
		}), "its module or roots are not those of the IR in"},
		"roots trimmed together with their entries": {editedReport(t, quotaReport, func(r map[string]any) {
			r["roots"], r["programs"] = r["roots"].([]any)[:3], r["programs"].([]any)[:3]
			recount(r)
		}), "its module or roots are not those of the IR in"},
		"a function left out": {editedReport(t, quotaReport, func(r map[string]any) {
			r["functions"] = r["functions"].([]any)[1:]
			recount(r)
		}), "does not account for IR function Quota.create"},
		"a function listed twice": {editedReport(t, quotaReport, func(r map[string]any) {
			r["functions"] = append(r["functions"].([]any), entry(r, "functions", 0))
			recount(r)
		}), "lists function Quota.create twice"},
		"a function the IR does not have": {editedReport(t, quotaReport, func(r map[string]any) {
			extra := map[string]any{}
			for key, value := range entry(r, "functions", 0) {
				extra[key] = value
			}
			extra["name"] = "Quota.refund"
			r["functions"] = append(r["functions"].([]any), extra)
			recount(r)
		}), "lists 5 functions, the IR has 4"},
		"a root listed twice": {editedReport(t, quotaReport, func(r map[string]any) {
			r["programs"] = append(r["programs"].([]any), entry(r, "programs", 0))
			recount(r)
		}), "has an entry for Quota.create, which is not a root of the IR or is listed twice"},
		"an entry for a root the IR does not have": {editedReport(t, quotaReport, func(r map[string]any) {
			entry(r, "programs", 0)["root"] = "Quota.refund"
		}), "has an entry for Quota.refund, which is not a root of the IR or is listed twice"},
		"a proved function without its theorem": {editedReport(t, quotaReport, func(r map[string]any) {
			delete(entry(r, "functions", 1), "theorem")
		}), "function Quota.release is proved but names no theorem"},
		"an established root without its theorem": {editedReport(t, quotaReport, func(r map[string]any) {
			delete(entry(r, "programs", 2), "theorem")
		}), "root Quota.remaining is established but names no theorem"},
		"an established root without its explicit theorem": {editedReport(t, quotaReport, func(r map[string]any) {
			delete(entry(r, "programs", 2), "explicit_theorem")
		}), "root Quota.remaining is established but names no theorem"},
		"an established root without its prefixed theorem": {editedReport(t, quotaReport, func(r map[string]any) {
			delete(entry(r, "programs", 2), "prefixed_theorem")
		}), "root Quota.remaining is established but names no theorem"},
		"a summary that counts more than is listed": {editedReport(t, quotaReport, func(r map[string]any) {
			r["summary"].(map[string]any)["proved"] = 99
		}), "summary does not match its functions and programs"},
		"a summary that counts more roots than are listed": {editedReport(t, quotaReport, func(r map[string]any) {
			r["summary"].(map[string]any)["roots_proved"] = 5
		}), "summary does not match its functions and programs"},
		"a summary that hides a failed function": {editedReport(t, quotaReport, func(r map[string]any) {
			unprove(r, 3, "failed", "heartbeat_limit")
		}), "summary does not match its functions and programs"},

		// Not produced under the budget this command expects.
		"a budget of one thousand heartbeats": {editedReport(t, quotaReport, func(r map[string]any) {
			r["budget"].(map[string]any)["heartbeats"] = 1
		}), "produced under another validation budget (1 thousand heartbeats, 120000 ms per obligation, 4096 MiB, 3600000 ms per process) " +
			"than this command expects (200000 thousand heartbeats, 120000 ms per obligation, 4096 MiB, 3600000 ms per process)"},
		"a larger budget": {editedReport(t, quotaReport, func(r map[string]any) {
			r["budget"].(map[string]any)["memory_mb"] = 8192
		}), "produced under another validation budget (200000 thousand heartbeats, 120000 ms per obligation, 8192 MiB, 3600000 ms per process)"},

		// Consistent, and not complete.
		"a failed function": {editedReport(t, quotaReport, func(r map[string]any) {
			unprove(r, 3, "failed", "heartbeat_limit")
			recount(r)
		}), "not fully proved (3/4 functions proved, 3/4 roots established, 3/4 roots witnessed): " +
			"Quota.reserve: failed: heartbeat limit; root Quota.reserve: not established (needs Quota.reserve)"},
		"a function that was not attempted": {editedReport(t, quotaReport, func(r map[string]any) {
			unprove(r, 0, "not_attempted", "no_encoding")
			recount(r)
		}), "not fully proved (3/4 functions proved, 3/4 roots established, 3/4 roots witnessed): " +
			"Quota.create: not_attempted: no encoding; root Quota.create: not established (needs Quota.create)"},
		"a root that is not established": {editedReport(t, quotaReport, func(r map[string]any) {
			program := entry(r, "programs", 1)
			program["status"], program["reason_class"], program["witnesses"] = "failed", "heartbeat_limit", unwitnessed("root_not_proved")
			recount(r)
		}), "not fully proved (4/4 functions proved, 3/4 roots established, 3/4 roots witnessed): root Quota.release: failed: heartbeat limit"},
		"a root without its entry": {editedReport(t, quotaReport, func(r map[string]any) {
			r["programs"] = r["programs"].([]any)[:3]
			recount(r)
		}), "not fully proved (4/4 functions proved, 3/4 roots established, 3/4 roots witnessed): root Quota.reserve: not reported"},

		// Established, and not shown to return: the theorem behind such a
		// root says nothing if its program never returns.
		"witnesses that were not attempted": {editedReport(t, quotaReport, func(r map[string]any) {
			entry(r, "programs", 0)["witnesses"] = unwitnessed("heartbeat_limit")
			recount(r)
		}), "not fully proved (4/4 functions proved, 4/4 roots established, 3/4 roots witnessed): root Quota.create: witnesses not attempted: heartbeat limit"},
		"witnesses without sample inputs": {editedReport(t, quotaReport, func(r map[string]any) {
			entry(r, "programs", 2)["witnesses"] = unwitnessed("no_samples")
			recount(r)
		}), "not fully proved (4/4 functions proved, 4/4 roots established, 3/4 roots witnessed): root Quota.remaining: witnesses not attempted: no samples"},
		"witnesses skipped after a process limit": {editedReport(t, quotaReport, func(r map[string]any) {
			entry(r, "programs", 3)["witnesses"] = unwitnessed("memory_limit")
			recount(r)
		}), "not fully proved (4/4 functions proved, 4/4 roots established, 3/4 roots witnessed): root Quota.reserve: witnesses not attempted: memory limit"},
		"witnesses that failed": {editedReport(t, quotaReport, func(r map[string]any) {
			entry(r, "programs", 0)["witnesses"] = map[string]any{"status": "failed", "reason_class": "returns_none", "fuel": 64, "cases": []any{
				map[string]any{"theorem": "LeanGo.Validated.nonwitness_0_0", "statement": "…", "status": "failed", "reason_class": "returns_none"}}}
			recount(r)
		}), "not fully proved (4/4 functions proved, 4/4 roots established, 3/4 roots witnessed): root Quota.create: witnesses failed: returns none"},
		"checked witnesses without a case": {editedReport(t, quotaReport, func(r map[string]any) {
			entry(r, "programs", 0)["witnesses"].(map[string]any)["cases"] = []any{}
			recount(r)
		}), "root Quota.create: witnesses not checked: no cases, or a case not checked"},
		"checked witnesses with a case that was not attempted": {editedReport(t, quotaReport, func(r map[string]any) {
			first := entry(r, "programs", 0)["witnesses"].(map[string]any)["cases"].([]any)[0].(map[string]any)
			first["status"], first["reason_class"] = "not_attempted", "heartbeat_limit"
			recount(r)
		}), "root Quota.create: witnesses not checked: no cases, or a case not checked"},
		"witnesses not attempted under the summary of the complete report": {editedReport(t, quotaReport, func(r map[string]any) {
			entry(r, "programs", 0)["witnesses"] = unwitnessed("heartbeat_limit")
		}), "summary does not match its functions and programs"},
		"a checked witness without its theorem": {editedReport(t, quotaReport, func(r map[string]any) {
			delete(entry(r, "programs", 0)["witnesses"].(map[string]any)["cases"].([]any)[0].(map[string]any), "theorem")
		}), "a checked witness of root Quota.create names no theorem"},
		"a root without a witnesses entry": {editedReport(t, quotaReport, func(r map[string]any) {
			delete(entry(r, "programs", 0), "witnesses")
		}), "root Quota.create has no witnesses entry"},
		"a run that did not complete": {editedReport(t, quotaReport, func(r map[string]any) {
			r["status"], r["reason_class"] = "process_failed", "memory_limit"
		}), "validation process_failed (memory limit)"},
		"a program that is not the exported IR": {editedReport(t, quotaReport, func(r map[string]any) {
			r["ir_file_matches"] = false
		}), "the validated program is not the exported IR"},
	} {
		accepted, err := required([]string{quotaManifest}, []string{c.report})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %+v %v", name, accepted, err)
		}
	}
	// The unedited copy passes, so the rejections above are due to the edits.
	if _, err := required([]string{quotaManifest}, []string{editedReport(t, quotaReport, func(map[string]any) {})}); err != nil {
		t.Fatal(err)
	}
}

// The counts in a refusal are counted from the report's entries. A summary
// that says otherwise is itself a reason to refuse, so the command cannot
// print "4/4 functions proved" above a function that failed.
func TestRequireValidationCountsTheEntriesNotTheSummary(t *testing.T) {
	partial := editedReport(t, quotaReport, func(r map[string]any) {
		unprove(r, 3, "failed", "heartbeat_limit")
		recount(r)
	})
	want := partial + ": not fully proved (3/4 functions proved, 3/4 roots established, 3/4 roots witnessed): " +
		"Quota.reserve: failed: heartbeat limit; root Quota.reserve: not established (needs Quota.reserve)"
	if _, err := required([]string{quotaManifest}, []string{partial}); err == nil || err.Error() != want {
		t.Errorf("a partial report:\n got %v\nwant %s", err, want)
	}

	// The same entries under the summary of the complete report.
	hidden := editedReport(t, quotaReport, func(r map[string]any) { unprove(r, 3, "failed", "heartbeat_limit") })
	_, err := required([]string{quotaManifest}, []string{hidden})
	if err == nil || !strings.HasPrefix(err.Error(), hidden+": ") || !strings.HasSuffix(err.Error(), "summary does not match its functions and programs") {
		t.Errorf("a summary that hides a failure: %v", err)
	}
	calls := countProofChecks(t)
	code, stdout, stderr := runMain("check-proofs", "--contract", "c.json", "--manifest", quotaManifest, "--evidence", "e.json", "--require-validation", hidden)
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "validation requirement failed: "+hidden+": ") ||
		strings.Contains(stderr, "functions proved") || *calls != 0 {
		t.Errorf("%d %q %q %d", code, stdout, stderr, *calls)
	}
}

// The report the review of this option forged: the clamp report with another
// compiler commit, a budget of one thousand heartbeats and 99 proved
// functions. Each of the three is a reason to refuse it.
func TestRequireValidationRefusesAForgedReport(t *testing.T) {
	manifest := manifestOf("examples/proofs/clamp/clamp")
	report := tracked("examples", "proofs", "clamp", "clamp.validation.json")
	edits := map[string]func(map[string]any){
		"validated with another Lean (" + leanversion.Version + " 0000)":   func(r map[string]any) { r["lean_commit"] = "0000" },
		"produced under another validation budget (1 thousand heartbeats,": func(r map[string]any) { r["budget"].(map[string]any)["heartbeats"] = 1 },
		"summary does not match its functions and programs":                func(r map[string]any) { r["summary"].(map[string]any)["proved"] = 99 },
	}
	for want, edit := range edits {
		if _, err := required([]string{manifest}, []string{editedReport(t, report, edit)}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q: %v", want, err)
		}
	}
	forged := editedReport(t, report, func(r map[string]any) {
		for _, edit := range edits {
			edit(r)
		}
	})
	calls := countProofChecks(t)
	code, stdout, stderr := runMain("check-proofs", "--contract", "c.json", "--manifest", manifest, "--evidence", "e.json", "--require-validation", forged)
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "validation requirement failed: "+forged+": ") ||
		strings.Contains(stderr, "functions proved") || *calls != 0 {
		t.Errorf("%d %q %q %d", code, stdout, stderr, *calls)
	}
}

// A report must name the compiler of the package, and that compiler must be
// one this lean-go admits, whatever the manifest says.
func TestRequireValidationNeedsAnAdmittedCompiler(t *testing.T) {
	decoder := json.NewDecoder(bytes.NewReader(readFile(t, quotaManifest)))
	decoder.UseNumber()
	var manifest map[string]any
	if err := decoder.Decode(&manifest); err != nil {
		t.Fatal(err)
	}
	manifest["program"].(map[string]any)["lean_commit"] = "0000"
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	path := writeFile(t, "manifest.json", data)
	ir, err := manifestIR(path)
	if err != nil {
		t.Fatal(err)
	}
	report := editedReport(t, quotaReport, func(r map[string]any) { r["ir_sha256"], r["lean_commit"] = ir.digest, "0000" })
	want := report + ": validated with a Lean this lean-go does not admit (" + leanversion.Version + " 0000)"
	if _, err := required([]string{path}, []string{report}); err == nil || err.Error() != want {
		t.Errorf("got %v\nwant %s", err, want)
	}
}

// The budget a report must record is the caller's: the default one, or the
// one named by the --validate-* options. It is never read from the report.
func TestRequireValidationBudgetIsTheCallersNotTheReports(t *testing.T) {
	budget := pipeline.ValidationBudget{Heartbeats: 400000, TimeoutMs: 60000, MemoryMB: 2048, ProcessTimeoutMs: 90000}
	other := editedReport(t, quotaReport, func(r map[string]any) {
		recorded := r["budget"].(map[string]any)
		recorded["heartbeats"], recorded["timeout_ms"], recorded["memory_mb"], recorded["process_timeout_ms"] =
			budget.Heartbeats, budget.TimeoutMs, budget.MemoryMB, budget.ProcessTimeoutMs
	})
	if _, err := required([]string{quotaManifest}, []string{other}); err == nil || !strings.Contains(err.Error(), "produced under another validation budget") {
		t.Errorf("another budget under the default one: %v", err)
	}
	if _, err := requireValidation([]string{quotaManifest}, []string{other}, budget); err != nil {
		t.Errorf("the budget the caller names: %v", err)
	}
	if _, err := requireValidation([]string{quotaManifest}, []string{quotaReport}, budget); err == nil {
		t.Error("accepted the default budget where the caller named another")
	}

	calls := countProofChecks(t)
	options := [][]string{{"--validate-heartbeats", "400000"}, {"--validate-timeout-ms", "60000"}, {"--validate-memory-mb", "2048"}, {"--validate-process-timeout", "90"}}
	base := []string{"check-proofs", "--contract", "c.json", "--manifest", quotaManifest, "--evidence", "e.json", "--require-validation", other}
	if code, _, stderr := runMain(append(slices.Clone(base), slices.Concat(options...)...)...); code != 0 || *calls != 1 {
		t.Errorf("the options that name the budget: %d %q", code, stderr)
	}
	// Each of the four limits is compared.
	for i := range options {
		args := slices.Clone(base)
		for j, option := range options {
			if j != i {
				args = append(args, option...)
			}
		}
		if code, _, stderr := runMain(args...); code != 1 || !strings.Contains(stderr, "produced under another validation budget") || *calls != 1 {
			t.Errorf("without %s: %d %q", options[i][0], code, stderr)
		}
	}
}

func TestRequireValidationNeedsAManifestWithItsProgram(t *testing.T) {
	directory := scratch(t)
	write := func(name, text string) string {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for name, c := range map[string]struct{ manifest, want string }{
		"not JSON":                   {write("a.json", "manifest"), "invalid JSON"},
		"not an object":              {write("b.json", "[]"), "not a generated manifest with its program"},
		"no program":                 {write("c.json", `{"ir_sha256":"00"}`), "not a generated manifest with its program"},
		"a program by digest":        {write("d.json", `{"program":"00"}`), "not a generated manifest with its program"},
		"a program without roots":    {write("e.json", `{"program":{"module":"Quota","lean_version":"4","lean_commit":"0","functions":[]}}`), "not a generated manifest with its program"},
		"a program without compiler": {write("f.json", `{"program":{"module":"Quota","roots":[],"functions":[]}}`), "not a generated manifest with its program"},
		"a validation report":        {quotaReport, "not a generated manifest with its program"},
		"no file":                    {filepath.Join(directory, "absent.json"), "absent.json"},
	} {
		if _, err := required([]string{c.manifest}, []string{quotaReport}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := required(nil, []string{quotaReport}); err == nil {
		t.Error("accepted a report without a manifest")
	}
}

func TestRequireValidationCoversEveryComponent(t *testing.T) {
	wire16, crc16 := manifestOf("examples/proofs/wire16/wire16"), manifestOf("examples/proofs/crc16/crc16")
	wire16Report := tracked("examples", "proofs", "wire16", "wire16.validation.json")
	crc16Report := tracked("examples", "proofs", "crc16", "crc16.validation.json")
	clampReport := tracked("examples", "proofs", "clamp", "clamp.validation.json")
	accepted, err := required([]string{wire16, crc16}, []string{crc16Report, wire16Report})
	if err != nil || len(accepted) != 2 || accepted[0].irs[0].module != "Crc16" || accepted[1].irs[0].module != "Wire16" {
		t.Fatal(accepted, err)
	}
	if _, err := required([]string{wire16, crc16}, []string{wire16Report}); err == nil ||
		!strings.Contains(err.Error(), "crc16") || !strings.Contains(err.Error(), "no validation report given for its IR") {
		t.Errorf("a component without a report: %v", err)
	}
	if _, err := required([]string{wire16, crc16}, []string{wire16Report, crc16Report, clampReport}); err == nil ||
		!strings.Contains(err.Error(), "validates another IR") {
		t.Errorf("a report for no component: %v", err)
	}
	if _, err := required([]string{wire16, crc16}, nil); err == nil {
		t.Error("accepted components without reports")
	}
	// The metered and the native package of one IR share its report.
	clamp, clampNative := manifestOf("examples/proofs/clamp/clamp"), manifestOf("examples/proofs/clamp/clampnative")
	if accepted, err := required([]string{clamp, clampNative}, []string{clampReport}); err != nil || len(accepted) != 1 || len(accepted[0].irs) != 2 {
		t.Error(accepted, err)
	}
}

func TestRequireValidationRejectsSymlinkedPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a symbolic link needs a privilege on Windows")
	}
	directory := scratch(t)
	manifest, err := filepath.Abs(quotaManifest)
	if err != nil {
		t.Fatal(err)
	}
	report, err := filepath.Abs(quotaReport)
	if err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"manifest.json": manifest, "quota.validation.json": report} {
		if err := os.Symlink(target, filepath.Join(directory, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := required([]string{manifest}, []string{filepath.Join(directory, "quota.validation.json")}); err == nil ||
		!strings.Contains(err.Error(), "must not contain symlinks") {
		t.Errorf("a linked report: %v", err)
	}
	if _, err := required([]string{filepath.Join(directory, "manifest.json")}, []string{report}); err == nil ||
		!strings.Contains(err.Error(), "must not contain symlinks") {
		t.Errorf("a linked manifest: %v", err)
	}
}

func TestCheckProofsRequireValidationOption(t *testing.T) {
	calls := 0
	var seen pipeline.CheckProofsOptions
	old := checkProofsFunc
	checkProofsFunc = func(opts pipeline.CheckProofsOptions) (string, error) {
		calls++
		seen = opts
		return "checked", nil
	}
	t.Cleanup(func() { checkProofsFunc = old })
	stubValidate(t, func(pipeline.ValidateOptions) (*pipeline.ValidationResult, error) {
		t.Error("validated again without --revalidate")
		return nil, nil
	})

	// The second line carries the counts of the report's entries.
	code, stdout, stderr := runMain("check-proofs", "--contract", "c.json", "--manifest", quotaManifest, "--evidence", "e.json", "--require-validation", quotaReport)
	want := "checked\n" + quotaReport + " covers the IR of module Quota: 4/4 functions proved, 4/4 roots established, 4/4 roots witnessed.\n"
	if code != 0 || stdout != want || stderr != "" || calls != 1 {
		t.Fatalf("%d %q %q %d", code, stdout, stderr, calls)
	}
	if seen.Contract != "c.json" || seen.Manifest != quotaManifest || seen.Evidence != "e.json" || seen.Output != "" ||
		seen.Validation != pipeline.EvidenceValidationReport {
		t.Fatalf("%+v", seen)
	}

	// A requirement that fails stops before the proof check: nothing is built
	// and no evidence is written.
	other := tracked("examples", "proofs", "clamp", "clamp.validation.json")
	code, stdout, stderr = runMain("check-proofs", "--contract", "c.json", "--manifest", quotaManifest, "--output", "e.json", "--require-validation", other)
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "validation requirement failed: "+other+": validates another IR") || calls != 1 {
		t.Fatalf("%d %q %q %d", code, stdout, stderr, calls)
	}

	// A composition names one report per component IR.
	wire16, crc16 := manifestOf("examples/proofs/wire16/wire16"), manifestOf("examples/proofs/crc16/crc16")
	composition := []string{"check-proofs", "--contract", "c.json", "--component-manifest", "wire16", wire16, "--component-manifest", "crc16", crc16, "--evidence", "e.json",
		"--require-validation", tracked("examples", "proofs", "wire16", "wire16.validation.json")}
	if code, _, stderr := runMain(composition...); code != 1 || !strings.Contains(stderr, "no validation report given for its IR") || calls != 1 {
		t.Fatalf("%d %q %d", code, stderr, calls)
	}
	composition = append(composition, "--require-validation", tracked("examples", "proofs", "crc16", "crc16.validation.json"))
	if code, stdout, _ := runMain(composition...); code != 0 || strings.Count(stdout, " covers the IR of module ") != 2 || calls != 2 {
		t.Fatalf("%d %q %d", code, stdout, calls)
	}

	// A failed proof check prints no validation line.
	checkProofsFunc = func(pipeline.CheckProofsOptions) (string, error) { return "", os.ErrInvalid }
	code, stdout, stderr = runMain("check-proofs", "--contract", "c.json", "--manifest", quotaManifest, "--evidence", "e.json", "--require-validation", quotaReport)
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "proof check failed: ") {
		t.Fatalf("%d %q %q", code, stdout, stderr)
	}

	if code, _, _ := runMain("check-proofs", "--contract", "c.json", "--manifest", quotaManifest, "--evidence", "e.json", "--require-validation"); code != 2 {
		t.Fatal("--require-validation without a report accepted")
	}
	code, stdout, _ = runMain("check-proofs", "--help")
	for _, option := range []string{"--require-validation REPORT", "--revalidate", "--validate-memory-mb N", "--validate-heartbeats N", "--validate-timeout-ms N", "--validate-process-timeout SECONDS"} {
		if code != 0 || !strings.Contains(stdout, option) {
			t.Errorf("help lacks %s", option)
		}
	}
}

// The options that qualify --require-validation mean nothing without it, and
// saying so is better than ignoring them.
func TestCheckProofsValidationOptionsNeedTheRequirement(t *testing.T) {
	calls := countProofChecks(t)
	base := []string{"check-proofs", "--contract", "c.json", "--manifest", quotaManifest, "--evidence", "e.json"}
	for _, extra := range [][]string{{"--revalidate"}, {"--validate-memory-mb", "2048"}, {"--validate-heartbeats", "5000"},
		{"--validate-timeout-ms", "300"}, {"--validate-process-timeout", "60"}} {
		code, stdout, stderr := runMain(append(slices.Clone(base), extra...)...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, "error: "+extra[0]+" requires --require-validation") {
			t.Errorf("%v: %d %q %q", extra, code, stdout, stderr)
		}
	}
	for _, extra := range [][]string{{"--validate-heartbeats", "0"}, {"--validate-memory-mb", "lots"}, {"--validate-process-timeout", "0"}} {
		code, stdout, stderr := runMain(append(append(slices.Clone(base), "--require-validation", quotaReport), extra...)...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, "argument "+extra[0]+": expected a positive integer") {
			t.Errorf("%v: %d %q %q", extra, code, stdout, stderr)
		}
	}
	if *calls != 0 {
		t.Errorf("the proof check ran %d times", *calls)
	}
}

func TestCheckProofsRevalidate(t *testing.T) {
	contract, err := pipeline.LoadContract(quotaContract)
	if err != nil {
		t.Fatal(err)
	}
	calls := countProofChecks(t)
	var seen []pipeline.ValidateOptions
	var ir []byte
	result := fresh(t, quotaReport)
	stubValidate(t, func(opts pipeline.ValidateOptions) (*pipeline.ValidationResult, error) {
		if *calls != 0 {
			t.Error("the proof check ran before the validation")
		}
		seen = append(seen, opts)
		ir = readFile(t, opts.IR)
		return result, nil
	})
	before := readFile(t, quotaReport)
	args := []string{"check-proofs", "--contract", quotaContract, "--manifest", quotaManifest, "--evidence", "e.json", "--require-validation", quotaReport, "--revalidate"}
	code, stdout, stderr := runMain(args...)
	want := "checked\n" + quotaReport + " covers the IR of module Quota: 4/4 functions proved, 4/4 roots established, 4/4 roots witnessed. " +
		"A fresh validation gives the same report.\n"
	if code != 0 || stdout != want || stderr != "" || *calls != 1 || len(seen) != 1 {
		t.Fatalf("%d %q %q %d %d", code, stdout, stderr, *calls, len(seen))
	}
	// The validation is of the contract's sources and of the manifest's
	// program as an IR file, under the default budget, in a private
	// directory that is gone afterwards.
	opts := seen[0]
	if opts.SourceDir != contract.SourceDir || opts.Module != "Quota" || !slices.Equal(opts.Roots, contract.Roots) || len(opts.Roots) != 4 {
		t.Errorf("sources: %+v", opts)
	}
	if !bytes.Equal(ir, readFile(t, tracked("testdata", "quota.ir.json"))) {
		t.Error("the validated IR file is not the tracked IR of the package")
	}
	if v := opts.Validation; v.Mode != pipeline.ValidateReport || v.Diagnostics != "" ||
		v.Heartbeats != pipeline.DefaultValidateHeartbeats || v.TimeoutMs != pipeline.DefaultValidateTimeoutMs ||
		v.MemoryMB != pipeline.DefaultValidateMemoryMB || v.ProcessTimeout != pipeline.DefaultValidateProcessTimeout {
		t.Errorf("validation: %+v", v)
	}
	private := filepath.Dir(opts.IR)
	if filepath.Dir(opts.Validation.Report) != private {
		t.Errorf("the fresh report goes to %s, the IR to %s", opts.Validation.Report, opts.IR)
	}
	if _, err := os.Stat(private); !os.IsNotExist(err) {
		t.Errorf("%s was left behind: %v", private, err)
	}
	if !bytes.Equal(readFile(t, quotaReport), before) {
		t.Error("the required report was rewritten")
	}

	// Anything but the same bytes is refused, before the proof check.
	refused := func(name, report, want string) {
		t.Helper()
		*calls = 0
		argv := slices.Clone(args)
		argv[slices.Index(argv, "--require-validation")+1] = report
		code, stdout, stderr := runMain(argv...)
		if code != 1 || stdout != "" || stderr != "validation requirement failed: "+report+": "+want+"\n" || *calls != 0 {
			t.Errorf("%s: %d %q %q %d", name, code, stdout, stderr, *calls)
		}
	}
	differs := "differs from a fresh validation of the same IR (fresh: 4/4 functions proved, 4/4 roots established, 4/4 roots witnessed); " +
		"it is not the report this lean-go writes for these sources"
	// A report that says the same in other bytes passes every check that
	// needs no Lean.
	reencoded := editedReport(t, quotaReport, func(map[string]any) {})
	if _, err := required([]string{quotaManifest}, []string{reencoded}); err != nil {
		t.Fatal(err)
	}
	refused("the same report in another encoding", reencoded, differs)
	refused("a forged theorem name", forgedQuotaReport(t), differs)

	stubValidate(t, func(opts pipeline.ValidateOptions) (*pipeline.ValidationResult, error) {
		return nil, fmt.Errorf("%s is not the IR these sources export to; regenerate it first", opts.IR)
	})
	refused("a manifest that is not an export of the sources", quotaReport,
		"revalidation failed: the program in "+quotaManifest+" is not the IR these sources export to; regenerate it first")
	stubValidate(t, func(pipeline.ValidateOptions) (*pipeline.ValidationResult, error) { return nil, nil })
	refused("a validation without a result", quotaReport,
		"differs from a fresh validation of the same IR (fresh: no report); it is not the report this lean-go writes for these sources")
	// The counts given for the fresh validation are counted from its entries.
	inflated := *result.Report
	inflated.Summary.Proved = 99
	stubValidate(t, func(pipeline.ValidateOptions) (*pipeline.ValidationResult, error) {
		return &pipeline.ValidationResult{Report: &inflated, ReportJSON: []byte("{}")}, nil
	})
	refused("a fresh report under another summary", quotaReport, differs)

	// The sources come from the contract, so it has to be readable here.
	stubValidate(t, func(pipeline.ValidateOptions) (*pipeline.ValidationResult, error) {
		t.Error("validated without a contract")
		return nil, nil
	})
	*calls = 0
	absent := filepath.Join(scratch(t), "absent-contract.json")
	code, stdout, stderr = runMain("check-proofs", "--contract", absent, "--manifest", quotaManifest, "--evidence", "e.json", "--require-validation", quotaReport, "--revalidate")
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "validation requirement failed: ") || !strings.Contains(stderr, "absent-contract.json") || *calls != 0 {
		t.Errorf("an unreadable contract: %d %q %q %d", code, stdout, stderr, *calls)
	}
}

// forgedQuotaReport is the tracked quota report, in its own encoding, with
// one statement changed: Quota.release is said to be proved by the theorem
// that proves Quota.create. Nothing that can be checked without Lean is wrong
// with it.
func forgedQuotaReport(t *testing.T) string {
	t.Helper()
	data := readFile(t, quotaReport)
	forged := bytes.Replace(data, []byte(`"theorem": "LeanGo.Validated.obl_1"`), []byte(`"theorem": "LeanGo.Validated.obl_0"`), 1)
	if bytes.Equal(forged, data) {
		t.Fatal("the tracked quota report does not name the theorem this test forges")
	}
	path := writeFile(t, "forged.validation.json", forged)
	if _, err := required([]string{quotaManifest}, []string{path}); err != nil {
		t.Fatalf("the forged report fails a check that needs no Lean: %v", err)
	}
	return path
}

// --revalidate runs under the budget the command names and compares with a
// report that records it.
func TestCheckProofsRevalidateUnderTheNamedBudget(t *testing.T) {
	countProofChecks(t)
	other := editedReport(t, quotaReport, func(r map[string]any) {
		recorded := r["budget"].(map[string]any)
		recorded["heartbeats"], recorded["timeout_ms"], recorded["memory_mb"], recorded["process_timeout_ms"] = 400000, 60000, 2048, 90000
	})
	var seen pipeline.ValidationOptions
	stubValidate(t, func(opts pipeline.ValidateOptions) (*pipeline.ValidationResult, error) {
		seen = opts.Validation
		return fresh(t, other), nil
	})
	code, stdout, stderr := runMain("check-proofs", "--contract", quotaContract, "--manifest", quotaManifest, "--evidence", "e.json", "--require-validation", other, "--revalidate",
		"--validate-heartbeats", "400000", "--validate-timeout-ms", "60000", "--validate-memory-mb", "2048", "--validate-process-timeout", "90")
	if code != 0 || !strings.HasSuffix(stdout, "A fresh validation gives the same report.\n") {
		t.Fatalf("%d %q %q", code, stdout, stderr)
	}
	if seen.Heartbeats != 400000 || seen.TimeoutMs != 60000 || seen.MemoryMB != 2048 || seen.ProcessTimeout.Seconds() != 90 {
		t.Errorf("%+v", seen)
	}
}

func TestCheckProofsRevalidatesEveryComponent(t *testing.T) {
	calls := countProofChecks(t)
	contract := tracked("examples", "proofs", "checkedframe-contract.json")
	reports := map[string]string{
		"Wire16": tracked("examples", "proofs", "wire16", "wire16.validation.json"),
		"Crc16":  tracked("examples", "proofs", "crc16", "crc16.validation.json"),
	}
	irs := map[string]string{
		"Wire16": tracked("examples", "proofs", "wire16", "wire16.ir.json"),
		"Crc16":  tracked("examples", "proofs", "crc16", "crc16.ir.json"),
	}
	sources := map[string]string{}
	stubValidate(t, func(opts pipeline.ValidateOptions) (*pipeline.ValidationResult, error) {
		if !bytes.Equal(readFile(t, opts.IR), readFile(t, irs[opts.Module])) {
			t.Errorf("%s is validated against another IR than its own", opts.Module)
		}
		sources[opts.Module] = filepath.ToSlash(opts.SourceDir)
		return fresh(t, reports[opts.Module]), nil
	})
	args := func(first, second string) []string {
		return []string{"check-proofs", "--contract", contract,
			"--component-manifest", first, manifestOf("examples/proofs/wire16/wire16"),
			"--component-manifest", second, manifestOf("examples/proofs/crc16/crc16"), "--evidence", "e.json",
			"--require-validation", reports["Wire16"], "--require-validation", reports["Crc16"], "--revalidate"}
	}
	code, stdout, stderr := runMain(args("wire16", "crc16")...)
	if code != 0 || strings.Count(stdout, " A fresh validation gives the same report.\n") != 2 || *calls != 1 {
		t.Fatalf("%d %q %q %d", code, stdout, stderr, *calls)
	}
	if len(sources) != 2 || !strings.HasSuffix(sources["Wire16"], "examples/proofs/wire16/source") || !strings.HasSuffix(sources["Crc16"], "examples/proofs/crc16/source") {
		t.Errorf("%v", sources)
	}
	// A component the composition does not have binds no sources.
	code, stdout, stderr = runMain(args("wire16", "crc32")...)
	if code != 1 || stdout != "" || stderr != "validation requirement failed: the composition contract has no component crc32\n" || *calls != 1 {
		t.Errorf("%d %q %q %d", code, stdout, stderr, *calls)
	}
}

// A metered and a native package of one program share its report. The
// validation runs once for the sources they share, and once more for any
// other sources bound to the same program.
func TestRevalidateRunsOncePerBoundSources(t *testing.T) {
	clamp, clampNative := manifestOf("examples/proofs/clamp/clamp"), manifestOf("examples/proofs/clamp/clampnative")
	report := tracked("examples", "proofs", "clamp", "clamp.validation.json")
	accepted, err := required([]string{clamp, clampNative}, []string{report})
	if err != nil || len(accepted) != 1 || len(accepted[0].irs) != 2 {
		t.Fatal(accepted, err)
	}
	contract, err := pipeline.LoadContract(tracked("examples", "proofs", "clamp", "proof-contract.json"))
	if err != nil {
		t.Fatal(err)
	}
	var runs []string
	stubValidate(t, func(opts pipeline.ValidateOptions) (*pipeline.ValidationResult, error) {
		runs = append(runs, opts.SourceDir)
		return fresh(t, report), nil
	})
	if err := revalidate(accepted[0], []*pipeline.Contract{contract, contract}, defaultBudget()); err != nil || len(runs) != 1 {
		t.Errorf("shared sources: %v %v", runs, err)
	}
	elsewhere := *contract
	elsewhere.SourceDir = filepath.Join(contract.SourceDir, "elsewhere")
	runs = nil
	if err := revalidate(accepted[0], []*pipeline.Contract{contract, &elsewhere}, defaultBudget()); err != nil ||
		!slices.Equal(runs, []string{contract.SourceDir, elsewhere.SourceDir}) {
		t.Errorf("two source directories: %v %v", runs, err)
	}
	runs = nil
	if err := revalidate(accepted[0], []*pipeline.Contract{contract}, defaultBudget()); err == nil ||
		!strings.Contains(err.Error(), "the contract binds no sources to "+clampNative) {
		t.Errorf("a manifest without its contract entry: %v %v", runs, err)
	}
	// One manifest bound twice, under two contract entries, is validated
	// from the sources of both: the entries are told apart by position, not
	// by the manifest's path.
	twice, err := required([]string{clamp, clamp}, []string{report})
	if err != nil || len(twice) != 1 || len(twice[0].irs) != 2 {
		t.Fatal(twice, err)
	}
	runs = nil
	if err := revalidate(twice[0], []*pipeline.Contract{contract, &elsewhere}, defaultBudget()); err != nil ||
		!slices.Equal(runs, []string{contract.SourceDir, elsewhere.SourceDir}) {
		t.Errorf("one manifest under two contract entries: %v %v", runs, err)
	}
}

// With Lean (LEAN_GO_VALIDATE=1): the forged report passes every check that
// needs no Lean, and a real validation of the quota sources refuses it. The
// counts in the refusal are those of that validation, so it ran to its end
// and proved everything; what differs is the forged name. (That the tracked
// report is the fresh one is the quota step of the CI workflow.)
func TestRevalidationRefusesAConsistentForgery(t *testing.T) {
	forged := forgedQuotaReport(t)
	if os.Getenv("LEAN_GO_VALIDATE") != "1" {
		t.Skip("set LEAN_GO_VALIDATE=1 to validate again with Lean")
	}
	calls := countProofChecks(t)
	code, stdout, stderr := runMain("check-proofs", "--contract", quotaContract, "--manifest", quotaManifest, "--evidence", "e.json",
		"--require-validation", forged, "--revalidate")
	want := "validation requirement failed: " + forged + ": differs from a fresh validation of the same IR " +
		"(fresh: 4/4 functions proved, 4/4 roots established, 4/4 roots witnessed); it is not the report this lean-go writes for these sources\n"
	if code != 1 || stdout != "" || stderr != want || *calls != 0 {
		t.Fatalf("%d %q %q %d", code, stdout, stderr, *calls)
	}
}

// The validation level recorded in the evidence follows the options that
// succeeded before the proof check.
func TestCheckProofsRecordsRevalidation(t *testing.T) {
	var seen pipeline.CheckProofsOptions
	old := checkProofsFunc
	checkProofsFunc = func(opts pipeline.CheckProofsOptions) (string, error) { seen = opts; return "checked", nil }
	t.Cleanup(func() { checkProofsFunc = old })
	result := fresh(t, quotaReport)
	stubValidate(t, func(pipeline.ValidateOptions) (*pipeline.ValidationResult, error) { return result, nil })
	code, _, stderr := runMain("check-proofs", "--contract", quotaContract, "--manifest", quotaManifest, "--evidence", "e.json",
		"--require-validation", quotaReport, "--revalidate")
	if code != 0 || seen.Validation != pipeline.EvidenceValidationRevalidated {
		t.Fatalf("%d %q %+v", code, stderr, seen)
	}
}
