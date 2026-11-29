package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/franchb/lean-go/internal/leanversion"
	"github.com/franchb/lean-go/internal/pipeline"
)

// check-proofs --require-validation ties the two kernel-checked links to one
// program: the proof evidence speaks about the Lean function, the validation
// report about the IR, and a package is covered by both only when the report
// is about the IR the package was emitted from.
//
// A manifest records that IR whole, as "program". Encoded the way an IR file
// is (compact, keys sorted, one trailing newline) it is byte for byte what
// `generate --ir-output` writes, and the digest of those bytes is the
// ir_sha256 of a validation report. (The manifest's own ir_sha256 is the
// digest of another encoding of the same program and cannot be compared with
// it.) check-proofs requires the manifest's program to be a fresh export of
// the contract's sources, so a report accepted here covers the program the
// evidence is bound to.
//
// Without --revalidate the report is read, not proved again: what is checked
// is that the file is the report this lean-go writes for this IR, compiler
// and budget, and that it is consistent and complete. A file made up to pass
// those checks passes them. With --revalidate the validation is run again
// and the report must equal its result byte for byte, so nothing in the file
// is taken on trust.

const (
	maxManifestBytes = 4 * 1024 * 1024
	maxReportBytes   = 16 * 1024 * 1024
)

// boundIR is the IR recorded in a manifest.
type boundIR struct {
	// position is the manifest's place among the bound manifests; the
	// contract entries that bind them are kept in the same order.
	position int
	manifest string
	// file is the IR as an IR file; digest is its SHA-256.
	file                    []byte
	digest                  string
	module                  string
	leanVersion, leanCommit string
	roots                   []string
	functions               []string
}

// acceptedReport is a report that passed the checks that need no Lean.
type acceptedReport struct {
	path string
	data []byte
	// irs are the bound IRs the report is about: one, or several when
	// manifests record the same program (a metered and a native package).
	irs    []*boundIR
	counts pipeline.ReportSummary
}

func readBounded(path string, limit int64) ([]byte, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// The rule check-proofs applies to its other inputs.
	if !pipeline.SymlinkFree(absolute) {
		return nil, fmt.Errorf("%s: path must not contain symlinks", path)
	}
	file, err := os.Open(absolute)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s: larger than %d MiB", path, limit>>20)
	}
	return data, nil
}

func stringList(value any) ([]string, bool) {
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, len(items))
	for i, item := range items {
		if out[i], ok = item.(string); !ok {
			return nil, false
		}
	}
	return out, true
}

// manifestIR reads the IR a manifest records and digests it as an IR file.
func manifestIR(path string) (*boundIR, error) {
	data, err := readBounded(path, maxManifestBytes)
	if err != nil {
		return nil, err
	}
	malformed := fmt.Errorf("%s: not a generated manifest with its program", path)
	value, err := pipeline.ParseJSON(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	manifest, ok := value.(*pipeline.Object)
	if !ok {
		return nil, malformed
	}
	program, ok := manifest.Values["program"].(*pipeline.Object)
	if !ok {
		return nil, malformed
	}
	encoded, err := pipeline.EncodeCompactSorted(program)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	ir := &boundIR{manifest: path, file: append(encoded, '\n')}
	ir.digest = pipeline.Digest(ir.file)
	if ir.module, ok = program.Values["module"].(string); !ok {
		return nil, malformed
	}
	if ir.leanVersion, ok = program.Values["lean_version"].(string); !ok {
		return nil, malformed
	}
	if ir.leanCommit, ok = program.Values["lean_commit"].(string); !ok {
		return nil, malformed
	}
	if ir.roots, ok = stringList(program.Values["roots"]); !ok {
		return nil, malformed
	}
	functions, ok := program.Values["functions"].([]any)
	if !ok {
		return nil, malformed
	}
	for _, item := range functions {
		function, ok := item.(*pipeline.Object)
		if !ok {
			return nil, malformed
		}
		name, ok := function.Values["name"].(string)
		if !ok {
			return nil, malformed
		}
		ir.functions = append(ir.functions, name)
	}
	return ir, nil
}

func sameSet(a, b []string) bool {
	a, b = append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(a)
	sort.Strings(b)
	return reflect.DeepEqual(a, b)
}

// defaultBudget is the budget of a validation run without --validate-* options.
func defaultBudget() pipeline.ValidationBudget {
	return pipeline.ValidationBudget{
		Heartbeats: pipeline.DefaultValidateHeartbeats, TimeoutMs: pipeline.DefaultValidateTimeoutMs,
		MemoryMB: pipeline.DefaultValidateMemoryMB, ProcessTimeoutMs: pipeline.DefaultValidateProcessTimeout.Milliseconds(),
	}
}

// counted recomputes a report's summary from its entries, as the validation
// runner computes it. The recorded summary is not used for anything else.
func counted(report *pipeline.ValidationReport) pipeline.ReportSummary {
	counts := pipeline.ReportSummary{Functions: len(report.Functions), Roots: len(report.Roots)}
	for _, function := range report.Functions {
		switch function.Status {
		case "proved":
			counts.Proved++
		case "failed":
			counts.Failed++
		default:
			counts.NotAttempted++
		}
	}
	for _, program := range report.Programs {
		if program.Status == "proved" {
			counts.RootsProved++
		}
	}
	return counts
}

func budgetWords(budget pipeline.ValidationBudget) string {
	return fmt.Sprintf("%d thousand heartbeats, %d ms per obligation, %d MiB, %d ms per process",
		budget.Heartbeats, budget.TimeoutMs, budget.MemoryMB, budget.ProcessTimeoutMs)
}

func countsLine(counts pipeline.ReportSummary) string {
	return fmt.Sprintf("%d/%d functions proved, %d/%d roots established", counts.Proved, counts.Functions, counts.RootsProved, counts.Roots)
}

// consistent requires a report to be the kind of document the validation
// runner writes for ir: the same compiler, exactly the IR's functions and
// roots, a summary that follows from its entries, and a named theorem behind
// everything it calls proved.
func consistent(report *pipeline.ValidationReport, ir *boundIR) error {
	if report.LeanVersion != ir.leanVersion || report.LeanCommit != ir.leanCommit {
		return fmt.Errorf("validated with another Lean (%s %s) than the package was generated with (%s %s)",
			report.LeanVersion, report.LeanCommit, ir.leanVersion, ir.leanCommit)
	}
	if !leanversion.Supported(report.LeanVersion, report.LeanCommit) {
		return fmt.Errorf("validated with a Lean this lean-go does not admit (%s %s)", report.LeanVersion, report.LeanCommit)
	}
	if report.Module != ir.module || !sameSet(report.Roots, ir.roots) {
		return fmt.Errorf("its module or roots are not those of the IR in %s", ir.manifest)
	}
	listed := make(map[string]bool, len(report.Functions))
	for _, function := range report.Functions {
		if listed[function.Name] {
			return fmt.Errorf("lists function %s twice", function.Name)
		}
		listed[function.Name] = true
		if function.Status == "proved" && function.Theorem == "" {
			return fmt.Errorf("function %s is proved but names no theorem", function.Name)
		}
	}
	for _, name := range ir.functions {
		if !listed[name] {
			return fmt.Errorf("does not account for IR function %s", name)
		}
	}
	if len(listed) != len(ir.functions) {
		return fmt.Errorf("lists %d functions, the IR has %d", len(listed), len(ir.functions))
	}
	roots := make(map[string]bool, len(ir.roots))
	for _, root := range ir.roots {
		roots[root] = true
	}
	seen := make(map[string]bool, len(report.Programs))
	for _, program := range report.Programs {
		if !roots[program.Root] || seen[program.Root] {
			return fmt.Errorf("has an entry for %s, which is not a root of the IR or is listed twice", program.Root)
		}
		seen[program.Root] = true
		if program.Status == "proved" && (program.Theorem == "" || program.PrefixedTheorem == "" || program.ExplicitTheorem == "") {
			return fmt.Errorf("root %s is established but names no theorem", program.Root)
		}
	}
	// The counts this command prints and decides by, one by one.
	if counts, recorded := counted(report), report.Summary; recorded.Functions != counts.Functions || recorded.Proved != counts.Proved ||
		recorded.Failed != counts.Failed || recorded.NotAttempted != counts.NotAttempted ||
		recorded.Roots != counts.Roots || recorded.RootsProved != counts.RootsProved {
		return errors.New("summary does not match its functions and programs")
	}
	return nil
}

// reportFor requires path to be a complete, consistent validation report,
// written by this lean-go under budget, of one of the bound IRs.
func reportFor(path string, irs []*boundIR, budget pipeline.ValidationBudget) (*acceptedReport, error) {
	data, err := readBounded(path, maxReportBytes)
	if err != nil {
		return nil, err
	}
	report, err := pipeline.ParseValidationReport(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if !reflect.DeepEqual(report.Library, pipeline.ValidationInventory()) {
		return nil, fmt.Errorf("%s: written by another lean-go version (its validation library differs); validate again with this lean-go", path)
	}
	var matching []*boundIR
	var bound []string
	for _, candidate := range irs {
		bound = append(bound, candidate.digest)
		if candidate.digest == report.IRSHA256 {
			matching = append(matching, candidate)
		}
	}
	if len(matching) == 0 {
		return nil, fmt.Errorf("%s: validates another IR (ir_sha256 %s; the bound IR is %s); validate the IR this package was generated from",
			path, report.IRSHA256, strings.Join(bound, " or "))
	}
	// Manifests with one digest record one program, byte for byte, so the
	// first stands for all of them here.
	if err := consistent(report, matching[0]); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if report.Budget != budget {
		return nil, fmt.Errorf("%s: produced under another validation budget (%s) than this command expects (%s); "+
			"validate under the expected budget, or name the report's with the --validate-* options",
			path, budgetWords(report.Budget), budgetWords(budget))
	}
	counts := counted(report)
	if unproved := report.Unproved(); len(unproved) > 0 {
		return nil, fmt.Errorf("%s: not fully proved (%s): %s", path, countsLine(counts), strings.Join(unproved, "; "))
	}
	return &acceptedReport{path: path, data: data, irs: matching, counts: counts}, nil
}

// requireValidation requires every report to be accepted by reportFor and
// every manifest's IR to have a report.
func requireValidation(manifests, reports []string, budget pipeline.ValidationBudget) ([]*acceptedReport, error) {
	if len(manifests) == 0 {
		return nil, errors.New("no manifest to require a validation report for")
	}
	irs := make([]*boundIR, len(manifests))
	for i, path := range manifests {
		ir, err := manifestIR(path)
		if err != nil {
			return nil, err
		}
		ir.position = i
		irs[i] = ir
	}
	covered := map[string]bool{}
	var accepted []*acceptedReport
	for _, path := range reports {
		report, err := reportFor(path, irs, budget)
		if err != nil {
			return nil, err
		}
		covered[report.irs[0].digest] = true
		accepted = append(accepted, report)
	}
	for _, ir := range irs {
		if !covered[ir.digest] {
			return nil, fmt.Errorf("%s: no validation report given for its IR (ir_sha256 %s)", ir.manifest, ir.digest)
		}
	}
	return accepted, nil
}

// revalidate runs the validation again for an accepted report, from the
// sources of every contract entry bound to its IR, and requires each result
// to be the report, byte for byte. contracts holds the entry of each bound
// manifest, in the order of the manifests. The budget is the caller's, never
// the report's.
func revalidate(report *acceptedReport, contracts []*pipeline.Contract, budget pipeline.ValidationBudget) error {
	done := map[string]bool{}
	for _, ir := range report.irs {
		if ir.position >= len(contracts) || contracts[ir.position] == nil {
			return fmt.Errorf("%s: the contract binds no sources to %s", report.path, ir.manifest)
		}
		contract := contracts[ir.position]
		// Manifests of one program usually share their contract entry too.
		key := strings.Join(append([]string{contract.SourceDir, contract.Module}, contract.Roots...), "\x00")
		if done[key] {
			continue
		}
		done[key] = true
		if err := revalidateFrom(report, ir, contract, budget); err != nil {
			return err
		}
	}
	return nil
}

func revalidateFrom(report *acceptedReport, ir *boundIR, contract *pipeline.Contract, budget pipeline.ValidationBudget) error {
	directory, err := os.MkdirTemp("", "lean-go-revalidate-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	if directory, err = filepath.EvalSymlinks(directory); err != nil {
		return err
	}
	file := filepath.Join(directory, "program.ir.json")
	if err := os.WriteFile(file, ir.file, 0o644); err != nil {
		return err
	}
	// The validation exports the sources again and refuses an IR file that
	// is not that export, so the report is compared with a validation of the
	// program these sources mean, not of whatever the manifest records.
	result, err := validateFunc(pipeline.ValidateOptions{
		SourceDir: contract.SourceDir, Module: contract.Module, Roots: contract.Roots, IR: file,
		Validation: pipeline.ValidationOptions{
			Mode: pipeline.ValidateReport, Report: filepath.Join(directory, "program.validation.json"),
			Heartbeats: budget.Heartbeats, TimeoutMs: budget.TimeoutMs, MemoryMB: budget.MemoryMB,
			ProcessTimeout: time.Duration(budget.ProcessTimeoutMs) * time.Millisecond,
		},
		Cache: cacheFor(false),
	})
	if err != nil {
		// The IR file is a private copy; its name means nothing to the caller.
		return fmt.Errorf("%s: revalidation failed: %s", report.path, strings.ReplaceAll(err.Error(), file, "the program in "+ir.manifest))
	}
	if result == nil || !bytes.Equal(result.ReportJSON, report.data) {
		fresh := "no report"
		if result != nil && result.Report != nil {
			fresh = countsLine(counted(result.Report))
		}
		return fmt.Errorf("%s: differs from a fresh validation of the same IR (fresh: %s); it is not the report this lean-go writes for these sources",
			report.path, fresh)
	}
	return nil
}
