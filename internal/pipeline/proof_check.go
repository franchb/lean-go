package pipeline

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/franchb/lean-go/producer"
)

// Fresh source-proof checking with evidence bound to generated Go.

const (
	// v5 and v6 replace v3 and v4: they add what the check bound besides the
	// source theorems (validation, sandbox) and the list of what remains
	// trusted. v3 and v4 rendered statements from the kernel term and
	// rebuilt the package, as v5 and v6 do.
	EvidenceSchema            = "lean-go-proof-evidence/v5"
	CompositionEvidenceSchema = "lean-go-proof-evidence/v6"
	assurance                 = "Kernel-replayed source statements; extraction and Go execution remain tested and trusted."
	checkerInput              = "producer/" + producer.CheckerFile
	toolchainInput            = "producer/" + producer.ToolchainFile
	// maxOleanBytes bounds one built runtime module read for hashing.
	maxOleanBytes = 256 * 1024 * 1024
)

var approvedAxioms = map[string]bool{"propext": true, "Classical.choice": true, "Quot.sound": true}

// earlierEvidenceSchemas are refused with a hint to regenerate, as manifests
// from earlier releases are.
var earlierEvidenceSchemas = map[string]bool{
	"lean-go-proof-evidence/v1": true, "lean-go-proof-evidence/v2": true,
	"lean-go-proof-evidence/v3": true, "lean-go-proof-evidence/v4": true,
}

// Validation levels recorded in evidence: what the check-proofs run that
// wrote it established about the translation-validation report of the bound
// IR. The command line establishes them (--require-validation, --revalidate)
// before it calls CheckProofs; other callers record EvidenceValidationNone.
const (
	// EvidenceValidationNone: this evidence says nothing about translation validation.
	EvidenceValidationNone = "none"
	// EvidenceValidationReport: a complete report for exactly the bound IR was read
	// and checked for consistency, but not produced again.
	EvidenceValidationReport = "report"
	// EvidenceValidationRevalidated: the report was also reproduced byte for byte by
	// a fresh validation from the contract's sources.
	EvidenceValidationRevalidated = "revalidated"
)

// Sandbox levels recorded in evidence for the proof build.
const (
	// SandboxNone: the proof workspace was built with the caller's permissions.
	SandboxNone = "none"
)

var validationRank = map[string]int{EvidenceValidationNone: 0, EvidenceValidationReport: 1, EvidenceValidationRevalidated: 2}
var sandboxRank = map[string]int{SandboxNone: 0, SandboxBwrap: 1}

// EvidenceConditions are the checks besides the source theorems that a
// check-proofs run established and its evidence records.
type EvidenceConditions struct {
	Validation string
	Sandbox    string
}

func (c EvidenceConditions) normalized() (EvidenceConditions, error) {
	if c.Validation == "" {
		c.Validation = EvidenceValidationNone
	}
	if c.Sandbox == "" {
		c.Sandbox = SandboxNone
	}
	if _, ok := validationRank[c.Validation]; !ok {
		return c, exportErrorf("unknown validation level %q", c.Validation)
	}
	if _, ok := sandboxRank[c.Sandbox]; !ok {
		return c, exportErrorf("unknown sandbox level %q", c.Sandbox)
	}
	return c, nil
}

// trusted lists what the evidence does not establish and a reader must
// trust, following "What is and is not guaranteed" in the README. The list
// depends on what this run checked.
func (c EvidenceConditions) trusted() []string {
	out := []string{
		"Lean kernel and the pinned Lean toolchain",
		"runtime Lean sources, elaborated with macros and initializers",
		"expected statements in the proof contract (human review)",
	}
	if c.Validation == EvidenceValidationNone {
		out = append(out, "Lean compiler and producer lowering to the IR (translation validation not bound)")
	} else {
		out = append(out,
			"IR semantics (producer/LeanGo/Validate) and the JSON-to-Lean bridge",
			"producer selection of exported functions")
	}
	out = append(out, "IR-to-Go emitter and generated runtime (tested)", "Go compiler")
	if c.Sandbox == SandboxNone {
		out = append(out, "host during the proof build (not sandboxed)")
	} else {
		out = append(out, "bubblewrap and the host kernel (proof build sandbox)")
	}
	return out
}

func (c EvidenceConditions) newSandbox() (*proofSandbox, error) {
	if c.Sandbox == SandboxBwrap {
		return newProofSandbox()
	}
	return nil, nil
}

func (c EvidenceConditions) record(record *Object) {
	record.Set("validation", c.Validation)
	record.Set("sandbox", c.Sandbox)
	record.Set("trusted", c.trusted())
}

// Summary describes what a check established, for people.
func (c EvidenceConditions) Summary(claims int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "  Source theorems: %d checked by the Lean kernel (axioms: propext, Classical.choice, Quot.sound at most).\n", claims)
	switch c.Validation {
	case EvidenceValidationNone:
		b.WriteString("  Translation validation: not recorded in this evidence (write it with --require-validation and --revalidate to record it).\n")
	case EvidenceValidationReport:
		b.WriteString("  Translation validation: report for the bound IR read and checked, not reproduced (add --revalidate).\n")
	case EvidenceValidationRevalidated:
		b.WriteString("  Translation validation: report for the bound IR reproduced by a fresh validation.\n")
	}
	b.WriteString("  IR to Go: tested, not proved.\n")
	if c.Sandbox == SandboxNone {
		b.WriteString("  Proof build sandbox: none; build untrusted proofs in a disposable container or VM.\n")
	} else {
		b.WriteString("  Proof build sandbox: bwrap (no network; home and temporary directories hidden; only the private workspace writable).\n")
	}
	b.WriteString("  Trusted: " + strings.Join(c.trusted(), "; ") + ".")
	return b.String()
}

// toolInputs are the proof tool's identities: embedded checker and pin
// digests plus the Go tool source digests.
type toolInputs struct {
	checker []byte
	digests map[string]string
	// sandbox runs the proof build and the checker; nil runs them directly.
	sandbox *proofSandbox
}

func proofTools() (*toolInputs, error) {
	pin, err := producer.Read(producer.ToolchainFile)
	if err != nil {
		return nil, err
	}
	if string(pin) != string(DefaultCompiler.PinFile()) {
		return nil, exportError("proof toolchain configuration differs from the pin")
	}
	checker, err := producer.Read(producer.CheckerFile)
	if err != nil {
		return nil, err
	}
	return &toolInputs{checker: checker, digests: map[string]string{
		checkerInput: Digest(checker), toolchainInput: Digest(pin),
		ToolInput: SourceDigest(), ProofToolInput: ProofSourceDigest(),
	}}, nil
}

func validateClaims(value any, claims [][2]string) ([]any, error) {
	items, ok := value.([]any)
	if !ok || len(items) != len(claims) {
		return nil, exportError("unexpected checked theorem inventory")
	}
	for i, pair := range claims {
		claim, ok := items[i].(*Object)
		if !ok || !claim.HasExactly("name", "expected", "statement", "axioms") ||
			claim.Values["name"] != pair[0] || claim.Values["expected"] != pair[1] {
			return nil, exportError("malformed checked theorem evidence")
		}
		if statement, ok := claim.Values["statement"].(string); !ok || statement == "" {
			return nil, exportError("malformed checked theorem evidence")
		}
		axioms, ok := claim.Values["axioms"].([]any)
		bad := !ok
		var names []string
		for _, axiom := range axioms {
			s, isString := axiom.(string)
			if !isString || !approvedAxioms[s] {
				bad = true
				break
			}
			names = append(names, s)
		}
		if !bad {
			sorted := append([]string(nil), names...)
			sort.Strings(sorted)
			for j := range sorted {
				if j > 0 && sorted[j] == sorted[j-1] || sorted[j] != names[j] {
					bad = true
				}
			}
		}
		if bad {
			return nil, exportError("unapproved or malformed theorem axiom evidence")
		}
	}
	return items, nil
}

// checkerCommand runs the staged checker program: lean --run CHECKER LIB
// MODULE... -- THEOREM EXPECTED ... Its only output is the claims JSON.
func checkerCommand(lean, checker, lib string, modules []string, claims [][2]string) []string {
	command := append([]string{lean, "--run", checker, lib}, modules...)
	command = append(command, "--")
	for _, claim := range claims {
		command = append(command, claim[0], claim[1])
	}
	return command
}

func workspaceSources(workspace string) (map[string]bool, error) {
	out := map[string]bool{}
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		var dirs []string
		for _, entry := range entries {
			full := filepath.Join(dir, entry.Name())
			info, err := os.Stat(full)
			if err == nil && info.IsDir() {
				if isSymlink(full) {
					return exportError("proof workspace source directory is symlinked")
				}
				dirs = append(dirs, entry.Name())
			} else if strings.HasSuffix(entry.Name(), ".lean") {
				rel, err := filepath.Rel(workspace, full)
				if err != nil {
					return err
				}
				out[filepath.ToSlash(rel)] = true
			}
		}
		for _, name := range dirs {
			if dir == workspace && name == ".lake" {
				continue
			}
			if err := walk(filepath.Join(dir, name)); err != nil {
				return err
			}
		}
		return nil
	}
	return out, walk(workspace)
}

func verifyProofWorkspace(workspace string, files map[string][]byte) error {
	found, err := workspaceSources(workspace)
	if err != nil {
		return err
	}
	expected := map[string]bool{}
	for name := range files {
		if strings.HasSuffix(name, ".lean") {
			expected[name] = true
		}
	}
	if !reflect.DeepEqual(found, expected) {
		return exportError("proof workspace source inventory changed")
	}
	for _, relative := range sortedKeys(files) {
		data, err := readRegular(filepath.Join(workspace, filepath.FromSlash(relative)), MaxSourceBytes)
		if err != nil {
			return err
		}
		if string(data) != string(files[relative]) {
			return exportErrorf("proof workspace input changed: %s", relative)
		}
	}
	lock, err := readRegular(filepath.Join(workspace, "lake-manifest.json"), maxDocumentBytes)
	if err != nil {
		return err
	}
	value, err := ParseJSON(lock)
	if err != nil {
		return exportError(err.Error())
	}
	manifest, ok := value.(*Object)
	packages, isList := manifest.Values["packages"].([]any)
	if !ok || !isList || len(packages) != 0 {
		return exportError("proof workspace must have no Lake dependencies")
	}
	return nil
}

// prove builds only snapshots in fixed, dependency-free scaffolding and then
// decides the claims with the checker program, which runs in its own process
// outside the workspace and executes no user code (see
// producer/LeanGo/Proofs/Check.lean). proveClaims is a variable so protocol
// tests can stand in for Lean.
var proveClaims = prove

// oleanDigests hashes the built .olean of each module.
func oleanDigests(lib string, modules map[string]Source) (map[string]string, error) {
	out := map[string]string{}
	for name, s := range modules {
		path := filepath.Join(lib, filepath.FromSlash(strings.TrimSuffix(s.Relative, ".lean")+".olean"))
		data, err := readRegular(path, maxOleanBytes)
		if err != nil {
			return nil, exportErrorf("proof workspace module was not built: %s", name)
		}
		out[name] = Digest(data)
	}
	return out, nil
}

func prove(claims [][2]string, project *ProjectSnapshot, tools *toolInputs, compiler Compiler) ([]any, error) {
	env := childEnvironment(compiler)
	lean, okLean := lookPath("lean")
	lake, okLake := lookPath("lake")
	if !okLean || !okLake {
		return nil, exportError("pinned Lean and Lake executables must be available on PATH")
	}
	if tools.sandbox != nil {
		// Run outside the sandbox: it runs no project code.
		prefix, err := run([]string{lean, "--print-prefix"}, "", env)
		if err != nil {
			return nil, err
		}
		if err := tools.sandbox.prepare(lean, lake, prefix, env); err != nil {
			return nil, err
		}
	}
	directory, err := os.MkdirTemp("", "lean-go-source-proofs-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(directory)
	workspace, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return nil, err
	}
	modules := project.modules()
	files := map[string][]byte{}
	for _, s := range modules {
		files[s.Relative] = s.Data
	}
	files["lean-toolchain"] = compiler.PinFile()
	files["lakefile.toml"] = LakeConfig(sortedKeys(modules))
	for _, relative := range sortedKeys(files) {
		if err := writeFile(filepath.Join(workspace, filepath.FromSlash(relative)), files[relative]); err != nil {
			return nil, err
		}
	}
	for _, command := range [][]string{{lean, "--version"}, {lake, "env", "lean", "--version"}} {
		text, err := run(tools.sandbox.wrap(command, workspace, nil), workspace, env)
		if err != nil {
			return nil, err
		}
		if err := compiler.CheckVersion(text); err != nil {
			return nil, err
		}
	}
	if err := verifyProofWorkspace(workspace, files); err != nil {
		return nil, err
	}
	// The trusted runtime modules are built first and alone; their .olean
	// files must be unchanged once the untrusted proof modules have been built.
	lib := filepath.Join(workspace, ".lake", "build", "lib", "lean")
	if _, err := run(tools.sandbox.wrap(append([]string{lake, "build"}, sortedKeys(project.Runtime)...), workspace, nil), workspace, env); err != nil {
		return nil, err
	}
	if err := verifyProofWorkspace(workspace, files); err != nil {
		return nil, err
	}
	runtime, err := oleanDigests(lib, project.Runtime)
	if err != nil {
		return nil, err
	}
	if _, err := run(tools.sandbox.wrap(append([]string{lake, "build"}, sortedKeys(modules)...), workspace, nil), workspace, env); err != nil {
		return nil, err
	}
	if err := verifyProofWorkspace(workspace, files); err != nil {
		return nil, err
	}
	if again, err := oleanDigests(lib, project.Runtime); err != nil || !reflect.DeepEqual(again, runtime) {
		return nil, exportError("proof workspace runtime build changed while proof modules were built")
	}
	// Code run by the build cannot reach the checker: it is staged only now,
	// from the embedded producer, in a new directory outside the workspace.
	stage, err := os.MkdirTemp("", "lean-go-proof-checker-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	checker := filepath.Join(stage, filepath.Base(producer.CheckerFile))
	if err := writeExclusive(checker, tools.checker); err != nil {
		return nil, err
	}
	// The checker gets the workspace read-only; its directory is writable
	// but holds only the staged checker.
	output, err := run(tools.sandbox.wrap(checkerCommand(lean, checker, lib, sortedKeys(modules), claims), stage, []string{workspace}), stage, env)
	if err != nil {
		return nil, err
	}
	if err := verifyProofWorkspace(workspace, files); err != nil {
		return nil, err
	}
	if len(output) > maxDocumentBytes {
		return nil, exportError("proof checker output exceeds byte limit")
	}
	value, err := ParseJSON([]byte(output))
	if err != nil {
		return nil, exportError("malformed proof checker output: " + err.Error())
	}
	return validateClaims(value, claims)
}

// writeExclusive creates a new file and never follows or replaces one.
func writeExclusive(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return exportError("proof checker path already exists")
	}
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func digestInputs(inputs map[string][]byte) map[string]string {
	out := map[string]string{}
	for name, data := range inputs {
		out[name] = Digest(data)
	}
	return out
}

func encodeEvidence(record *Object) ([]byte, error) {
	data, err := EncodeIndentedSorted(record)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Evidence freshly checks a v1 contract and returns deterministic evidence
// that records no validation and no sandbox.
func Evidence(contractPath, manifestPath string) ([]byte, *Contract, error) {
	return EvidenceWith(contractPath, manifestPath, EvidenceConditions{})
}

// EvidenceWith is Evidence recording conditions the caller established.
func EvidenceWith(contractPath, manifestPath string, conditions EvidenceConditions) ([]byte, *Contract, error) {
	conditions, err := conditions.normalized()
	if err != nil {
		return nil, nil, err
	}
	compiler, err := SelectedCompiler()
	if err != nil {
		return nil, nil, err
	}
	contract, err := LoadContract(contractPath)
	if err != nil {
		return nil, nil, err
	}
	project, err := SnapshotProject(contract)
	if err != nil {
		return nil, nil, err
	}
	tools, err := proofTools()
	if err != nil {
		return nil, nil, err
	}
	if tools.sandbox, err = conditions.newSandbox(); err != nil {
		return nil, nil, err
	}
	manifest, mode, err := verifyPackage(manifestPath, contract, project, compiler)
	if err != nil {
		return nil, nil, err
	}
	if err := rebuildPackage(manifestPath, contract, project, mode); err != nil {
		return nil, nil, err
	}
	claims, err := proveClaims(contract.Claims, project, tools, compiler)
	if err != nil {
		return nil, nil, err
	}
	changed := exportError("proof inputs or generated package changed during checking")
	// A failing recheck reports its own error.
	again, err := LoadContract(contractPath)
	if err != nil {
		return nil, nil, err
	}
	if !again.equal(contract) {
		return nil, nil, changed
	}
	freshProject, err := SnapshotProject(contract)
	if err != nil {
		return nil, nil, err
	}
	if !freshProject.equal(project) {
		return nil, nil, changed
	}
	freshManifest, err := VerifyManifest(manifestPath, contract, project, compiler)
	if err != nil {
		return nil, nil, err
	}
	if string(freshManifest) != string(manifest) {
		return nil, nil, changed
	}
	record := NewObject()
	record.Set("schema", EvidenceSchema)
	record.Set("lean_version", compiler.Version)
	record.Set("lean_commit", compiler.Commit)
	record.Set("module", contract.Module)
	record.Set("roots", contract.Roots)
	record.Set("contract_sha256", Digest(contract.Raw))
	record.Set("project_inputs", digestInputs(project.inputs()))
	record.Set("tool_inputs", tools.digests)
	record.Set("generated_manifest_sha256", Digest(manifest))
	// Metered evidence keeps its original fields; other modes are recorded.
	if mode != MeteredMode {
		record.Set("generated_mode", mode)
	}
	record.Set("claims", claims)
	record.Set("assurance", assurance)
	conditions.record(record)
	data, err := encodeEvidence(record)
	return data, contract, err
}

// CompositionEvidence freshly checks a v2 composition contract.
func CompositionEvidence(c *Composition, bindings map[string]string) ([]byte, error) {
	return CompositionEvidenceWith(c, bindings, EvidenceConditions{})
}

// CompositionEvidenceWith is CompositionEvidence recording conditions.
func CompositionEvidenceWith(c *Composition, bindings map[string]string, conditions EvidenceConditions) ([]byte, error) {
	conditions, err := conditions.normalized()
	if err != nil {
		return nil, err
	}
	compiler, err := SelectedCompiler()
	if err != nil {
		return nil, err
	}
	tools, err := proofTools()
	if err != nil {
		return nil, err
	}
	if tools.sandbox, err = conditions.newSandbox(); err != nil {
		return nil, err
	}
	project, components, err := compositionInputs(c, bindings, compiler, true)
	if err != nil {
		return nil, err
	}
	claims, err := proveClaims(c.Claims, project, tools, compiler)
	if err != nil {
		return nil, err
	}
	changed := exportError("composition inputs or generated packages changed during checking")
	fresh, err := LoadComposition(c.Path)
	if err != nil {
		return nil, err
	}
	if !fresh.equal(c) {
		return nil, changed
	}
	again, againComponents, err := compositionInputs(fresh, bindings, compiler, false)
	if err != nil {
		return nil, err
	}
	if !again.equal(project) || !reflect.DeepEqual(againComponents, components) {
		return nil, changed
	}
	record := NewObject()
	record.Set("schema", CompositionEvidenceSchema)
	record.Set("lean_version", compiler.Version)
	record.Set("lean_commit", compiler.Commit)
	record.Set("contract_sha256", Digest(c.Raw))
	record.Set("components", components)
	record.Set("claims", claims)
	record.Set("project_inputs", digestInputs(project.inputs()))
	record.Set("tool_inputs", tools.digests)
	record.Set("assurance", assurance)
	conditions.record(record)
	return encodeEvidence(record)
}

func validateEvidencePath(path string, c *Contract, manifest string) (string, error) {
	output, err := absolutePath(path)
	if err != nil {
		return "", err
	}
	resolved, err := resolvePath(output)
	if err != nil {
		return "", exportError("invalid evidence path")
	}
	if !SymlinkFree(output) || (exists(output) && !isFile(output)) {
		return "", exportError("evidence path must be a regular file without symlinks")
	}
	// Compare resolved forms with each other: on Windows the resolved form
	// also expands short names, so it can differ from a link-free path.
	if contractPath, err := resolvePath(c.Path); err == nil && resolved == contractPath {
		return "", exportError("evidence output must not overwrite proof or tool inputs")
	}
	manifestPath, err := absolutePath(manifest)
	if err != nil {
		return "", err
	}
	for _, directory := range []string{c.SourceDir, c.ProofDir, filepath.Dir(manifestPath)} {
		resolvedDir, err := resolvePath(directory)
		if err == nil && isRelativeTo(resolved, resolvedDir) {
			return "", exportError("evidence must stay outside source, proof and generated directories")
		}
	}
	return output, nil
}

func validateCompositionOutput(path string, c *Composition, bindings map[string]string) (string, error) {
	var output string
	for _, name := range sortedKeys(c.Components) {
		var err error
		output, err = validateEvidencePath(path, c.Components[name], bindings[name])
		if err != nil {
			return "", err
		}
	}
	if output == c.Path || isRelativeTo(output, c.ProofDir) {
		return "", exportError("evidence must stay outside the composition inputs")
	}
	return output, nil
}

// CheckProofsOptions selects a contract, its manifests and the evidence mode.
type CheckProofsOptions struct {
	Contract string
	// Manifest binds a v1 contract; ComponentManifests bind a v2 composition.
	Manifest           string
	ComponentManifests [][2]string
	// Exactly one of Output (write fresh evidence) or Evidence (verify).
	Output, Evidence string
	// Validation is what the caller established about translation
	// validation of the bound IR before this check (EvidenceValidationNone if
	// empty). It is recorded, not checked, here: the command line sets it
	// only after --require-validation (and --revalidate) succeeded.
	Validation string
	// Sandbox selects how the proof build runs: SandboxNone (or empty) or
	// SandboxBwrap, which fails when bubblewrap is not available.
	Sandbox string
}

// recordedConditions picks the conditions fresh evidence is built with when
// existing evidence is verified. Evidence may record a weaker condition than
// this run established (a stronger check also confirms it), never a stronger
// one. Evidence from an earlier schema is refused with a hint to regenerate.
func recordedConditions(path string, run EvidenceConditions) (EvidenceConditions, error) {
	data, err := readRegular(path, maxDocumentBytes)
	if err != nil {
		return run, err
	}
	value, err := ParseJSON(data)
	if err != nil {
		return run, exportError(err.Error())
	}
	tracked, ok := value.(*Object)
	if !ok {
		return run, nil
	}
	if schema, _ := tracked.Values["schema"].(string); earlierEvidenceSchemas[schema] {
		return run, exportErrorf("proof evidence uses %s from an earlier lean-go; regenerate it with --output", schema)
	}
	out := run
	if level, ok := tracked.Values["validation"].(string); ok {
		if rank, known := validationRank[level]; known {
			if rank > validationRank[run.Validation] {
				return run, exportErrorf("proof evidence records validation %q but this check established %q; pass the same validation options", level, run.Validation)
			}
			out.Validation = level
		}
	}
	if level, ok := tracked.Values["sandbox"].(string); ok {
		if rank, known := sandboxRank[level]; known {
			if rank > sandboxRank[run.Sandbox] {
				return run, exportErrorf("proof evidence records sandbox %q but this check ran with %q", level, run.Sandbox)
			}
			out.Sandbox = level
		}
	}
	return out, nil
}

// CheckProofs runs one check and returns its summary: one line, followed by
// what the evidence establishes and what remains trusted.
func CheckProofs(opts CheckProofsOptions) (string, error) {
	path := opts.Output
	if path == "" {
		path = opts.Evidence
	}
	conditions, err := EvidenceConditions{Validation: opts.Validation, Sandbox: opts.Sandbox}.normalized()
	if err != nil {
		return "", err
	}
	var output string
	var fresh []byte
	var claims int
	if len(opts.ComponentManifests) > 0 {
		contract, err := LoadComposition(opts.Contract)
		if err != nil {
			return "", err
		}
		bindings, err := ManifestBindings(contract, opts.ComponentManifests)
		if err != nil {
			return "", err
		}
		if output, err = validateCompositionOutput(path, contract, bindings); err != nil {
			return "", err
		}
		if opts.Evidence != "" {
			if conditions, err = recordedConditions(output, conditions); err != nil {
				return "", err
			}
		}
		if fresh, err = CompositionEvidenceWith(contract, bindings, conditions); err != nil {
			return "", err
		}
		again, err := LoadComposition(opts.Contract)
		if err != nil {
			return "", err
		}
		if !again.equal(contract) {
			return "", exportError("composition contract changed during checking")
		}
		if _, err = validateCompositionOutput(output, contract, bindings); err != nil {
			return "", err
		}
		claims = len(contract.Claims)
	} else {
		contract, err := LoadContract(opts.Contract)
		if err != nil {
			return "", err
		}
		if output, err = validateEvidencePath(path, contract, opts.Manifest); err != nil {
			return "", err
		}
		if opts.Evidence != "" {
			if conditions, err = recordedConditions(output, conditions); err != nil {
				return "", err
			}
		}
		if fresh, _, err = EvidenceWith(opts.Contract, opts.Manifest, conditions); err != nil {
			return "", err
		}
		again, err := LoadContract(opts.Contract)
		if err != nil {
			return "", err
		}
		if !again.equal(contract) {
			return "", exportError("proof contract changed during checking")
		}
		if _, err = validateEvidencePath(output, contract, opts.Manifest); err != nil {
			return "", err
		}
		claims = len(contract.Claims)
	}
	if opts.Output != "" {
		if err := PublishFile(output, fresh, false); err != nil {
			return "", err
		}
		return fmt.Sprintf("Checked %d source theorems and wrote bound proof evidence.\n%s", claims, conditions.Summary(claims)), nil
	}
	tracked, err := readRegular(output, maxDocumentBytes)
	if err != nil {
		return "", err
	}
	if _, err := ParseJSON(tracked); err != nil {
		return "", exportError(err.Error())
	}
	if string(tracked) != string(fresh) {
		return "", exportError("proof evidence is stale; regenerate with --output")
	}
	return fmt.Sprintf("Checked %d source theorems; evidence and generated files match.\n%s", claims, conditions.Summary(claims)), nil
}
