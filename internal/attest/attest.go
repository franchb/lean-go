// Package attest builds a Go main package reproducibly and writes an in-toto
// statement that binds the binary to the module sources it was built from,
// to a generated lean-go package inside that module and to the proof
// evidence of that package.
//
// The statement records provenance: two independent builds from the recorded
// sources produced the recorded bytes. It does not establish that the Go
// compiler preserved the meaning of the checked source.
package attest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/franchb/lean-go/internal/moduleir"
	"github.com/franchb/lean-go/internal/nativegen"
	"github.com/franchb/lean-go/internal/pipeline"
)

const (
	// StatementType is the in-toto Statement v1 type.
	StatementType = "https://in-toto.io/Statement/v1"
	// PredicateType names the lean-go binary attestation predicate.
	PredicateType = "https://github.com/franchb/lean-go/blob/main/docs/binary-attestation.md#v1"
	// Schema is the predicate's schema field.
	Schema = "lean-go-binary-attestation/v1"

	maxFileBytes = 64 << 20
	maxFiles     = 10000
)

// BuildFlags are the fixed go build flags; the output path follows "-o".
var BuildFlags = []string{"-trimpath", "-buildvcs=false", "-ldflags=-buildid="}

// recordedEnv are the go env values that select code generation; they are
// recorded and, on verification, set to the recorded values.
var recordedEnv = []string{"GOOS", "GOARCH", "GOAMD64", "GOARM", "GOARM64", "GO386", "GOMIPS", "GOMIPS64", "GOPPC64", "GORISCV64", "GOWASM", "GOEXPERIMENT", "CGO_ENABLED"}

// Establishes and DoesNotEstablish are copied into every statement.
var (
	Establishes = []string{
		"two builds from copies of the recorded module files, each with a fresh Go build cache, produced byte-identical binaries with the recorded SHA-256",
		"the module contains the recorded generated package, whose files match its manifest, and the main package imports it",
		"the recorded proof evidence names that manifest by its SHA-256",
	}
	DoesNotEstablish = []string{
		"that the Go compiler, linker, runtime or CPU preserve the meaning of the generated Go (the Go toolchain remains trusted)",
		"that the proofs were rechecked: attest reads the evidence, it does not run Lean; run lean-go check-proofs --evidence for that",
		"anything about code outside the generated package, such as the main package or other dependencies",
		"who built the binary: sign the statement (docs/binary-attestation.md) to bind it to an identity",
	}
)

// Options select what to build and bind. Paths in Main, Package and Evidence
// are relative to Module and must stay inside it.
type Options struct {
	Module   string // module root (contains go.mod)
	Main     string // main package directory, default "."
	Package  string // generated package directory (contains manifest.json)
	Evidence string // proof evidence file
	GOOS     string // default: the go command's GOOS
	GOARCH   string // default: the go command's GOARCH
	Env      map[string]string
	Name     string // subject name, default <main import path base>-<goos>-<goarch>
	Go       string // go executable, default "go" on PATH
	// GoVersion, when set, must equal the go command's GOVERSION.
	GoVersion string
	// Work is the parent of the temporary build directories (default os.TempDir()).
	Work string
}

// Statement is an in-toto Statement v1 with the lean-go predicate.
type Statement struct {
	Type          string    `json:"_type"`
	Subject       []Subject `json:"subject"`
	PredicateType string    `json:"predicateType"`
	Predicate     Predicate `json:"predicate"`
}

// Subject is one attested artifact.
type Subject struct {
	Name   string            `json:"name"`
	Digest map[string]string `json:"digest"`
}

// Predicate is the lean-go binary attestation.
type Predicate struct {
	Schema           string     `json:"schema"`
	LeanGoVersion    string     `json:"lean_go_version"`
	Toolchain        Toolchain  `json:"toolchain"`
	Reproduced       Reproduced `json:"reproduced"`
	Module           Module     `json:"module"`
	Package          Package    `json:"package"`
	Evidence         Evidence   `json:"evidence"`
	Establishes      []string   `json:"establishes"`
	DoesNotEstablish []string   `json:"does_not_establish"`
}

// Toolchain records the Go release, the code-generation settings and the build command.
type Toolchain struct {
	GoVersion string            `json:"go_version"`
	Env       map[string]string `json:"env"`
	Command   []string          `json:"command"`
}

// Reproduced records the independent builds.
type Reproduced struct {
	Builds    int  `json:"builds"`
	Identical bool `json:"identical"`
}

// Module records the module files the binary was built from.
type Module struct {
	Path   string            `json:"path"`
	Main   string            `json:"main"`
	SHA256 string            `json:"sha256"`
	Files  map[string]string `json:"files"`
}

// Package records the generated package and its manifest.
type Package struct {
	Dir            string            `json:"dir"`
	ImportPath     string            `json:"import_path"`
	ManifestSchema string            `json:"manifest_schema"`
	ManifestSHA256 string            `json:"manifest_sha256"`
	Files          map[string]string `json:"files"`
}

// Evidence records the proof evidence that names the manifest.
type Evidence struct {
	Path       string   `json:"path"`
	SHA256     string   `json:"sha256"`
	Schema     string   `json:"schema"`
	Module     string   `json:"module"`
	Roots      []string `json:"roots"`
	Claims     []string `json:"claims"`
	Validation string   `json:"validation"`
	Sandbox    string   `json:"sandbox"`
	Trusted    []string `json:"trusted"`
}

// Result is a statement with the binary it describes.
type Result struct {
	Statement Statement
	Binary    []byte
}

// Marshal renders a statement as indented JSON with a final newline.
func Marshal(s Statement) ([]byte, error) {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// inside returns the slash path of rel below root, refusing paths that leave it.
func inside(root, rel, what string) (string, string, error) {
	if rel == "" {
		return "", "", fmt.Errorf("%s is required", what)
	}
	path := rel
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, rel)
	}
	path = filepath.Clean(path)
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return "", "", fmt.Errorf("%s %s must be inside the module %s", what, rel, root)
	}
	return path, filepath.ToSlash(relative), nil
}

// moduleFiles hashes every regular file of the module tree, skipping .git
// directories and nested modules. Symlinks and other special files are refused.
func moduleFiles(root string) (map[string]string, error) {
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root {
				if entry.Name() == ".git" {
					return filepath.SkipDir
				}
				if _, err := os.Lstat(filepath.Join(path, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("module file %s is not a regular file", filepath.ToSlash(relative))
		}
		if len(files) >= maxFiles {
			return fmt.Errorf("module has more than %d files", maxFiles)
		}
		data, err := readLimited(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(relative)] = digest(data)
		return nil
	})
	return files, err
}

// treeDigest is the SHA-256 of the sha256sum-style listing of files, sorted by path.
func treeDigest(files map[string]string) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		fmt.Fprintf(&b, "%s  %s\n", files[name], name)
	}
	return digest([]byte(b.String()))
}

func readLimited(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > maxFileBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, maxFileBytes)
	}
	return os.ReadFile(path)
}

func object(v any, what string) (*pipeline.Object, error) {
	o, ok := v.(*pipeline.Object)
	if !ok {
		return nil, fmt.Errorf("%s must be a JSON object", what)
	}
	return o, nil
}

func stringList(v any) ([]string, bool) {
	items, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, len(items))
	for i, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}

// bindPackage checks that dir holds exactly manifest.json and the files it
// lists, each with its recorded SHA-256, and returns the manifest bytes,
// schema, module and roots.
func bindPackage(dir string) ([]byte, string, string, []string, error) {
	manifestPath := filepath.Join(dir, "manifest.json")
	raw, err := readLimited(manifestPath)
	if err != nil {
		return nil, "", "", nil, fmt.Errorf("generated package: %w", err)
	}
	value, err := pipeline.ParseJSON(raw)
	if err != nil {
		return nil, "", "", nil, fmt.Errorf("generated package manifest: %w", err)
	}
	manifest, err := object(value, "generated package manifest")
	if err != nil {
		return nil, "", "", nil, err
	}
	schema, _ := manifest.Values["schema"].(string)
	if schema != moduleir.ManifestSchema && schema != nativegen.ManifestSchema {
		return nil, "", "", nil, fmt.Errorf("unsupported generated manifest schema %q; regenerate the package with this lean-go (%s or %s)",
			schema, moduleir.ManifestSchema, nativegen.ManifestSchema)
	}
	files, err := object(manifest.Values["generated_files"], "manifest generated_files")
	if err != nil {
		return nil, "", "", nil, err
	}
	expected := map[string]bool{"manifest.json": true}
	for _, name := range files.Keys {
		if strings.ContainsAny(name, `/\`) || name == "manifest.json" {
			return nil, "", "", nil, fmt.Errorf("manifest lists an invalid file name %q", name)
		}
		expected[name] = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, "", "", nil, err
	}
	for _, entry := range entries {
		if !expected[entry.Name()] {
			return nil, "", "", nil, fmt.Errorf("generated package directory holds %s, which its manifest does not list", entry.Name())
		}
	}
	for _, name := range files.Keys {
		data, err := readLimited(filepath.Join(dir, name))
		if err != nil {
			return nil, "", "", nil, fmt.Errorf("generated package: %w", err)
		}
		if files.Values[name] != digest(data) {
			return nil, "", "", nil, fmt.Errorf("generated file hash differs from the manifest: %s", name)
		}
	}
	program, err := object(manifest.Values["program"], "manifest program")
	if err != nil {
		return nil, "", "", nil, err
	}
	module, _ := program.Values["module"].(string)
	roots, ok := stringList(program.Values["roots"])
	if module == "" || !ok || len(roots) == 0 {
		return nil, "", "", nil, errors.New("manifest program must record its module and roots")
	}
	return raw, schema, module, roots, nil
}

// bindEvidence checks that the evidence is current single-package evidence
// for the manifest and returns its record.
func bindEvidence(path string, manifest []byte, module string, roots []string) (Evidence, []byte, error) {
	raw, err := readLimited(path)
	if err != nil {
		return Evidence{}, nil, fmt.Errorf("proof evidence: %w", err)
	}
	value, err := pipeline.ParseJSON(raw)
	if err != nil {
		return Evidence{}, nil, fmt.Errorf("proof evidence: %w", err)
	}
	evidence, err := object(value, "proof evidence")
	if err != nil {
		return Evidence{}, nil, err
	}
	out := Evidence{SHA256: digest(raw)}
	out.Schema, _ = evidence.Values["schema"].(string)
	if out.Schema != pipeline.EvidenceSchema {
		return Evidence{}, nil, fmt.Errorf("proof evidence schema %q is not %s; attest binds single-package evidence of this lean-go, regenerate it with check-proofs --output",
			out.Schema, pipeline.EvidenceSchema)
	}
	if evidence.Values["generated_manifest_sha256"] != digest(manifest) {
		return Evidence{}, nil, errors.New("proof evidence names a different generated manifest (generated_manifest_sha256 differs)")
	}
	out.Module, _ = evidence.Values["module"].(string)
	var ok bool
	out.Roots, ok = stringList(evidence.Values["roots"])
	if out.Module != module || !ok || !slices.Equal(out.Roots, roots) {
		return Evidence{}, nil, errors.New("proof evidence module or roots differ from the generated manifest")
	}
	claims, ok := evidence.Values["claims"].([]any)
	if !ok || len(claims) == 0 {
		return Evidence{}, nil, errors.New("proof evidence records no claims")
	}
	for _, item := range claims {
		claim, err := object(item, "proof evidence claim")
		if err != nil {
			return Evidence{}, nil, err
		}
		name, _ := claim.Values["name"].(string)
		if name == "" {
			return Evidence{}, nil, errors.New("proof evidence claim has no name")
		}
		out.Claims = append(out.Claims, name)
	}
	out.Validation, _ = evidence.Values["validation"].(string)
	out.Sandbox, _ = evidence.Values["sandbox"].(string)
	out.Trusted, ok = stringList(evidence.Values["trusted"])
	if out.Validation == "" || out.Sandbox == "" || !ok {
		return Evidence{}, nil, errors.New("proof evidence lacks validation, sandbox or trusted")
	}
	return out, raw, nil
}

// goCommand runs the go command with a pinned environment.
type goCommand struct {
	path string
	env  []string
}

func (g goCommand) run(dir string, extra map[string]string, args ...string) (string, error) {
	cmd := exec.Command(g.path, args...)
	cmd.Dir = dir
	env := slices.Clone(g.env)
	for _, key := range sortedKeys(extra) {
		env = append(env, key+"="+extra[key])
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go %s: %v\n%s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// baseEnv drops the variables that change a build and pins an offline,
// local-toolchain, cgo-free build; codegen values come from settings.
func baseEnv(settings map[string]string) []string {
	pinned := map[string]string{
		"CGO_ENABLED": "0", "GOTOOLCHAIN": "local", "GOWORK": "off", "GOFLAGS": "-mod=readonly",
		"GOPROXY": "off", "GOENV": "off", "GOTELEMETRY": "off",
	}
	for key, value := range settings {
		pinned[key] = value
	}
	var env []string
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		if _, ok := pinned[key]; ok || slices.Contains(recordedEnv, key) || key == "GOCACHE" || key == "GOROOT" ||
			strings.HasPrefix(key, "CGO_") || key == "CC" || key == "CXX" || key == "GOEXE" || key == "GOHOSTOS" || key == "GOHOSTARCH" {
			continue
		}
		env = append(env, pair)
	}
	for _, key := range sortedKeys(pinned) {
		env = append(env, key+"="+pinned[key])
	}
	return env
}

// Build checks the bindings, builds the main package twice and returns the
// statement and the binary.
func Build(o Options) (*Result, error) {
	module, err := filepath.Abs(o.Module)
	if err != nil {
		return nil, err
	}
	if !pipeline.SymlinkFree(module) {
		return nil, fmt.Errorf("module path %s must not contain symlinks", o.Module)
	}
	if _, err := os.Stat(filepath.Join(module, "go.mod")); err != nil {
		return nil, fmt.Errorf("module %s has no go.mod", o.Module)
	}
	if o.Main == "" {
		o.Main = "."
	}
	_, mainRel, err := inside(module, o.Main, "main package")
	if err != nil {
		return nil, err
	}
	packageDir, packageRel, err := inside(module, o.Package, "generated package")
	if err != nil {
		return nil, err
	}
	evidencePath, evidenceRel, err := inside(module, o.Evidence, "proof evidence")
	if err != nil {
		return nil, err
	}
	files, err := moduleFiles(module)
	if err != nil {
		return nil, err
	}
	if _, ok := files[evidenceRel]; !ok {
		return nil, fmt.Errorf("proof evidence %s is not a module file", evidenceRel)
	}
	manifest, manifestSchema, leanModule, roots, err := bindPackage(packageDir)
	if err != nil {
		return nil, err
	}
	evidence, _, err := bindEvidence(evidencePath, manifest, leanModule, roots)
	if err != nil {
		return nil, err
	}
	evidence.Path = evidenceRel
	packageFiles := map[string]string{}
	prefix := packageRel + "/"
	if packageRel == "." {
		prefix = ""
	}
	for name, sum := range files {
		if rest, ok := strings.CutPrefix(name, prefix); ok && !strings.Contains(rest, "/") {
			packageFiles[rest] = sum
		}
	}

	goPath := o.Go
	if goPath == "" {
		if goPath, err = exec.LookPath("go"); err != nil {
			return nil, errors.New("go executable is unavailable")
		}
	}
	settings := map[string]string{}
	for key, value := range o.Env {
		if !slices.Contains(recordedEnv, key) {
			return nil, fmt.Errorf("environment %s is not a recorded code-generation setting", key)
		}
		settings[key] = value
	}
	if o.GOOS != "" {
		settings["GOOS"] = o.GOOS
	}
	if o.GOARCH != "" {
		settings["GOARCH"] = o.GOARCH
	}
	if value, ok := settings["CGO_ENABLED"]; ok && value != "0" {
		return nil, errors.New("attest builds with CGO_ENABLED=0 only")
	}
	work, err := os.MkdirTemp(o.Work, "lean-go-attest-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	g := goCommand{path: goPath, env: baseEnv(settings)}
	g.env = append(g.env, "GOCACHE="+filepath.Join(work, "probe-cache"))
	envJSON, err := g.run(module, nil, append([]string{"env", "-json", "GOVERSION"}, recordedEnv...)...)
	if err != nil {
		return nil, err
	}
	var goEnv map[string]string
	if err := json.Unmarshal([]byte(envJSON), &goEnv); err != nil {
		return nil, fmt.Errorf("go env: %v", err)
	}
	goVersion := goEnv["GOVERSION"]
	if o.GoVersion != "" && goVersion != o.GoVersion {
		return nil, fmt.Errorf("go command is %s, expected %s", goVersion, o.GoVersion)
	}
	recorded := map[string]string{}
	for _, key := range recordedEnv {
		if value := goEnv[key]; value != "" || key == "GOOS" || key == "GOARCH" || key == "CGO_ENABLED" {
			recorded[key] = value
		}
	}
	g.env = baseEnv(recorded)

	// The main package must import the generated package.
	probe := map[string]string{"GOCACHE": filepath.Join(work, "probe-cache")}
	mainPath, err := g.run(module, probe, "list", "-f", "{{.ImportPath}}\t{{.Name}}\t{{if .Module}}{{.Module.Path}}{{end}}", "./"+mainRel)
	if err != nil {
		return nil, err
	}
	mainFields := strings.Split(strings.TrimSpace(mainPath), "\t")
	if len(mainFields) != 3 || mainFields[1] != "main" || mainFields[2] == "" {
		return nil, fmt.Errorf("%s is not a main package of a module", mainRel)
	}
	importPath := mainFields[2]
	if packageRel != "." {
		importPath += "/" + packageRel
	}
	listed, err := g.run(module, probe, "list", "-deps", "-f", "{{.ImportPath}}", "./"+mainRel)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(strings.Fields(listed), importPath) {
		return nil, fmt.Errorf("main package %s does not import the generated package %s (%s)", mainRel, packageRel, importPath)
	}

	name := o.Name
	if name == "" {
		base := mainFields[0]
		if i := strings.LastIndex(base, "/"); i >= 0 {
			base = base[i+1:]
		}
		name = base + "-" + recorded["GOOS"] + "-" + recorded["GOARCH"]
	}
	if name == "" || strings.ContainsAny(name, `/\`) {
		return nil, fmt.Errorf("invalid subject name %q", name)
	}
	if recorded["GOOS"] == "windows" && !strings.HasSuffix(name, ".exe") {
		name += ".exe"
	}

	target := "./" + mainRel
	if mainRel == "." {
		target = "."
	}
	var binaries [2][]byte
	// The second copy has a longer, different path so that leaked paths change the bytes.
	for i, parent := range []string{"a", filepath.Join("second", "independent", "build")} {
		copyRoot := filepath.Join(work, parent, "module")
		if err := copyFiles(module, copyRoot, files); err != nil {
			return nil, err
		}
		output := filepath.Join(work, parent, "out", name)
		args := append(append([]string{"build"}, BuildFlags...), "-o", output, target)
		if _, err := g.run(copyRoot, map[string]string{"GOCACHE": filepath.Join(work, parent, "cache")}, args...); err != nil {
			return nil, err
		}
		if binaries[i], err = os.ReadFile(output); err != nil {
			return nil, err
		}
	}
	if !bytes.Equal(binaries[0], binaries[1]) {
		return nil, fmt.Errorf("the two builds differ (sha256 %s and %s); the build is not reproducible", digest(binaries[0]), digest(binaries[1]))
	}
	command := append(append([]string{"go", "build"}, BuildFlags...), "-o", name, target)
	statement := Statement{
		Type:          StatementType,
		Subject:       []Subject{{Name: name, Digest: map[string]string{"sha256": digest(binaries[0])}}},
		PredicateType: PredicateType,
		Predicate: Predicate{
			Schema:        Schema,
			LeanGoVersion: LeanGoVersion,
			Toolchain:     Toolchain{GoVersion: goVersion, Env: recorded, Command: command},
			Reproduced:    Reproduced{Builds: 2, Identical: true},
			Module:        Module{Path: mainFields[2], Main: mainRel, SHA256: treeDigest(files), Files: files},
			Package: Package{Dir: packageRel, ImportPath: importPath, ManifestSchema: manifestSchema,
				ManifestSHA256: digest(manifest), Files: packageFiles},
			Evidence:         evidence,
			Establishes:      Establishes,
			DoesNotEstablish: DoesNotEstablish,
		},
	}
	return &Result{Statement: statement, Binary: binaries[0]}, nil
}

// LeanGoVersion is set by the command line to its version.
var LeanGoVersion = "unknown"

func copyFiles(from, to string, files map[string]string) error {
	for name, sum := range files {
		source := filepath.Join(from, filepath.FromSlash(name))
		target := filepath.Join(to, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		data, err := readLimited(source)
		if err != nil {
			return err
		}
		if digest(data) != sum {
			return fmt.Errorf("module file %s changed during the build", name)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Read parses a statement written by Marshal.
func Read(r io.Reader) (*Statement, error) {
	decoder := json.NewDecoder(io.LimitReader(r, maxFileBytes))
	decoder.DisallowUnknownFields()
	var s Statement
	if err := decoder.Decode(&s); err != nil {
		return nil, fmt.Errorf("attestation: %v", err)
	}
	if s.Type != StatementType || s.PredicateType != PredicateType || s.Predicate.Schema != Schema {
		return nil, fmt.Errorf("attestation is not a %s statement", Schema)
	}
	if len(s.Subject) != 1 || s.Subject[0].Digest["sha256"] == "" {
		return nil, errors.New("attestation must have one subject with a sha256 digest")
	}
	return &s, nil
}

// VerifyOptions select the module to rebuild and an optional binary to compare.
type VerifyOptions struct {
	Module string
	Binary string
	Go     string
	Work   string
}

// Verify rebuilds the statement's main package from the module with the
// recorded settings and requires an identical statement, and, when a binary
// is given, that its SHA-256 is the subject's.
func Verify(s *Statement, o VerifyOptions) error {
	p := s.Predicate
	if o.Binary != "" {
		data, err := readLimited(o.Binary)
		if err != nil {
			return err
		}
		if got := digest(data); got != s.Subject[0].Digest["sha256"] {
			return fmt.Errorf("binary sha256 %s differs from the attested %s", got, s.Subject[0].Digest["sha256"])
		}
	}
	env := map[string]string{}
	for key, value := range p.Toolchain.Env {
		if !slices.Contains(recordedEnv, key) {
			return fmt.Errorf("attestation records unknown environment %s", key)
		}
		if value != "" {
			env[key] = value
		}
	}
	result, err := Build(Options{Module: o.Module, Main: p.Module.Main, Package: p.Package.Dir, Evidence: p.Evidence.Path,
		Env: env, Name: s.Subject[0].Name, Go: o.Go, GoVersion: p.Toolchain.GoVersion, Work: o.Work})
	if err != nil {
		return err
	}
	return Compare(s, &result.Statement)
}

// Compare reports the first difference between an attested and a rebuilt statement.
func Compare(want, got *Statement) error {
	wp, gp := want.Predicate, got.Predicate
	checks := []struct {
		what      string
		want, got any
	}{
		{"toolchain", wp.Toolchain, gp.Toolchain},
		{"module files", wp.Module, gp.Module},
		{"generated package", wp.Package, gp.Package},
		{"proof evidence", wp.Evidence, gp.Evidence},
		{"binary sha256", want.Subject, got.Subject},
		{"statement", want, got},
	}
	for _, check := range checks {
		a, _ := json.Marshal(check.want)
		b, _ := json.Marshal(check.got)
		if !bytes.Equal(a, b) {
			if check.what == "module files" {
				return fmt.Errorf("module files differ from the attestation: %s", fileDiff(wp.Module.Files, gp.Module.Files))
			}
			return fmt.Errorf("%s differs from the attestation", check.what)
		}
	}
	return nil
}

func fileDiff(want, got map[string]string) string {
	var out []string
	for _, name := range sortedKeys(want) {
		switch sum, ok := got[name]; {
		case !ok:
			out = append(out, "missing "+name)
		case sum != want[name]:
			out = append(out, "changed "+name)
		}
	}
	for _, name := range sortedKeys(got) {
		if _, ok := want[name]; !ok {
			out = append(out, "added "+name)
		}
	}
	if len(out) == 0 {
		return "module path or main package differ"
	}
	return strings.Join(out, ", ")
}
