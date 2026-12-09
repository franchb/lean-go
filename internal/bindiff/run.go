package bindiff

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/franchb/lean-go/internal/pipeline"
)

// Schema is the report's schema.
const Schema = "lean-go-binary-differential/v1"

// BuildFlags are the reproducible go build flags of every consumer binary.
var BuildFlags = []string{"-trimpath", "-buildvcs=false", "-ldflags=-buildid="}

// Target is a GOOS/GOARCH pair with optional code-generation settings.
type Target struct {
	GOOS, GOARCH string
	Env          map[string]string
}

// String is "goos/goarch" followed by the settings, such as "linux/amd64 GOAMD64=v3".
func (t Target) String() string {
	s := t.GOOS + "/" + t.GOARCH
	for _, key := range sortedKeys(t.Env) {
		s += " " + key + "=" + t.Env[key]
	}
	return s
}

func (t Target) slug() string {
	s := t.GOOS + "-" + t.GOARCH
	for _, key := range sortedKeys(t.Env) {
		s += "-" + strings.ToLower(t.Env[key])
	}
	return strings.NewReplacer(".", "_", "/", "_", "=", "_").Replace(s)
}

// ParseTarget reads "goos/goarch" with optional ",KEY=VALUE" settings, such as
// "linux/amd64,GOAMD64=v3".
func ParseTarget(text string) (Target, error) {
	parts := strings.Split(text, ",")
	osArch := strings.Split(parts[0], "/")
	if len(osArch) != 2 || osArch[0] == "" || osArch[1] == "" {
		return Target{}, fmt.Errorf("target %q: expected GOOS/GOARCH[,KEY=VALUE...]", text)
	}
	t := Target{GOOS: osArch[0], GOARCH: osArch[1], Env: map[string]string{}}
	for _, setting := range parts[1:] {
		key, value, ok := strings.Cut(setting, "=")
		if !ok || !strings.HasPrefix(key, "GO") || key == "GOOS" || key == "GOARCH" || key == "GOFLAGS" || key == "GOTOOLCHAIN" {
			return Target{}, fmt.Errorf("target %q: %q is not a code-generation setting", text, setting)
		}
		t.Env[key] = value
	}
	return t, nil
}

// DefaultTargets are the host and, on a Linux host, the Linux targets that
// differ in word size, endianness or instruction set. Targets that cannot
// run here are built and reported as not run.
func DefaultTargets() []Target {
	if runtime.GOOS != "linux" {
		return []Target{{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Env: map[string]string{}}}
	}
	var out []Target
	for _, text := range []string{"linux/amd64,GOAMD64=v1", "linux/amd64,GOAMD64=v3", "linux/386,GO386=sse2", "linux/arm64",
		"linux/arm,GOARM=7", "linux/riscv64", "linux/ppc64le", "linux/s390x"} {
		t, _ := ParseTarget(text)
		out = append(out, t)
	}
	return out
}

// qemuNames maps GOARCH to the qemu user-mode emulator's architecture name.
var qemuNames = map[string]string{"amd64": "x86_64", "386": "i386", "arm64": "aarch64", "arm": "arm", "riscv64": "riscv64",
	"ppc64le": "ppc64le", "ppc64": "ppc64", "s390x": "s390x", "mips64le": "mips64el", "loong64": "loongarch64"}

// Runner says how a target's binary runs on this host.
type Runner struct {
	// Kind is "host", "qemu" or "binfmt"; empty when the binary cannot run.
	Kind    string
	Command []string
	Reason  string
}

// Environment abstracts the host for tests.
type Environment struct {
	GOOS, GOARCH string
	LookPath     func(string) (string, error)
	Exists       func(string) bool
	QemuDir      string
}

// HostEnvironment is the running host.
func HostEnvironment(qemuDir string) Environment {
	return Environment{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, LookPath: exec.LookPath, QemuDir: qemuDir,
		Exists: func(path string) bool { _, err := os.Stat(path); return err == nil }}
}

// RunnerFor chooses how to run a binary of t: natively for the host
// architecture (and 386 on linux/amd64), else under a qemu user-mode
// emulator from QemuDir or PATH, else through a registered binfmt_misc
// handler.
func (e Environment) RunnerFor(t Target) Runner {
	if t.GOOS != e.GOOS {
		return Runner{Reason: fmt.Sprintf("host is %s", e.GOOS)}
	}
	if t.GOARCH == e.GOARCH || e.GOOS == "linux" && e.GOARCH == "amd64" && t.GOARCH == "386" {
		return Runner{Kind: "host"}
	}
	name, ok := qemuNames[t.GOARCH]
	if e.GOOS != "linux" || !ok {
		return Runner{Reason: "no emulator for " + t.GOARCH}
	}
	for _, candidate := range []string{"qemu-" + name + "-static", "qemu-" + name} {
		if e.QemuDir != "" {
			path := filepath.Join(e.QemuDir, candidate)
			if e.Exists(path) {
				return Runner{Kind: "qemu", Command: []string{path}}
			}
		}
		if path, err := e.LookPath(candidate); err == nil && path != "" {
			return Runner{Kind: "qemu", Command: []string{path}}
		}
	}
	if e.Exists("/proc/sys/fs/binfmt_misc/qemu-" + name) {
		return Runner{Kind: "binfmt"}
	}
	return Runner{Reason: fmt.Sprintf("qemu-%s not found (install qemu-user or qemu-user-static)", name)}
}

// Options configure a run.
type Options struct {
	Repo    string
	Demos   []Demo
	Targets []Target
	// Cases is the number of cases per function, boundaries included.
	Cases int
	Seed  uint64
	// Go is the go command (default: the running toolchain's, else PATH).
	Go string
	// Jobs is passed to go build -p.
	Jobs    int
	QemuDir string
	Timeout time.Duration
	// Work is the parent of the temporary work directory; Keep retains it.
	Work string
	Keep bool
	// RequireRun lists targets that must run; otherwise not running is reported, not failed.
	RequireRun []string
	// Consumer renders the Go consumer; fault-injection tests replace it.
	Consumer func(d Demo, modulePath string) string
	// Environment chooses runners (default HostEnvironment(QemuDir)).
	Environment *Environment
	// Log receives progress lines.
	Log func(string)
}

// Mismatch is one case where a Go channel on a target disagrees with Lean.
type Mismatch struct {
	Demo    string `json:"demo"`
	Target  string `json:"target"`
	Channel string `json:"channel"`
	Case    string `json:"case"`
	Lean    string `json:"lean"`
	Go      string `json:"go"`
}

// TargetResult is one demo's binary for one target.
type TargetResult struct {
	Demo       string `json:"demo"`
	Target     string `json:"target"`
	SHA256     string `json:"binary_sha256"`
	Runner     string `json:"runner"`
	Ran        bool   `json:"ran"`
	Reason     string `json:"not_run_reason,omitempty"`
	Compared   int    `json:"compared_results"`
	Mismatches int    `json:"mismatches"`
}

// DemoResult summarizes one demo.
type DemoResult struct {
	Name      string            `json:"name"`
	Functions map[string]int    `json:"cases"`
	Packages  map[string]string `json:"package_manifest_sha256"`
	Reference string            `json:"lean_reference_sha256"`
}

// Report is the outcome of a run.
type Report struct {
	Schema     string         `json:"schema"`
	Status     string         `json:"status"`
	Seed       uint64         `json:"seed"`
	Cases      int            `json:"cases_per_function"`
	Lean       string         `json:"lean_version"`
	Go         string         `json:"go_version"`
	BuildFlags []string       `json:"build_flags"`
	Demos      []DemoResult   `json:"demos"`
	Targets    []TargetResult `json:"targets"`
	// Mismatches holds at most MaxReported entries per demo and target.
	Mismatches []Mismatch `json:"mismatches"`
	Problems   []string   `json:"problems,omitempty"`
	Note       string     `json:"note"`
}

// MaxReported bounds the mismatches listed per demo and target.
const MaxReported = 20

// Note states what a passing report shows.
const Note = "Compiled Go binaries agreed with Lean's compiled evaluation on the listed cases for the targets that ran. " +
	"This is testing, not proof: other inputs, targets and Go releases are not covered, and both compilers remain trusted."

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type runner struct {
	o    Options
	env  []string
	log  func(string)
	lake string
}

func (r *runner) command(ctx context.Context, dir string, extra []string, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(slices.Clone(r.env), extra...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s: timed out", filepath.Base(name))
	}
	if err != nil {
		return stdout.Bytes(), fmt.Errorf("%s %s: %v\n%s", filepath.Base(name), strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func (r *runner) run(dir string, extra []string, stdin []byte, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), r.o.Timeout)
	defer cancel()
	return r.command(ctx, dir, extra, stdin, name, args...)
}

// baseEnvironment pins a local, offline, cgo-free Go and the selected Lean.
func baseEnvironment(c pipeline.Compiler) []string {
	pinned := map[string]string{"CGO_ENABLED": "0", "GOTOOLCHAIN": "local", "GOWORK": "off", "GOPROXY": "off", "GOFLAGS": "",
		"ELAN_TOOLCHAIN": c.Toolchain(), "LEAN_GO_TOOLCHAIN": c.Version}
	var env []string
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		if _, ok := pinned[key]; ok || strings.HasPrefix(key, "LEAN_") || strings.HasPrefix(key, "LAKE_") ||
			key == "GOOS" || key == "GOARCH" || strings.HasPrefix(key, "GOAMD64") || key == "GOARM" || key == "GOARM64" || key == "GO386" {
			continue
		}
		env = append(env, pair)
	}
	for _, key := range sortedKeys(pinned) {
		env = append(env, key+"="+pinned[key])
	}
	return env
}

func defaultGo() string {
	name := "go"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if root := runtime.GOROOT(); root != "" {
		if _, err := os.Stat(filepath.Join(root, "bin", name)); err == nil {
			return filepath.Join(root, "bin", name)
		}
	}
	if path, err := exec.LookPath("go"); err == nil {
		return path
	}
	return "go"
}

func copyTree(from, to string) error {
	return filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

func modulePath(goMod []byte) (string, error) {
	for _, line := range strings.Split(string(goMod), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`), nil
		}
	}
	return "", errors.New("go.mod has no module line")
}

func splitLines(out []byte) []string {
	text := strings.TrimSuffix(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// Compare checks one binary's output against Lean's results and returns
// every mismatch; a malformed output is an error.
func Compare(d Demo, target string, cases []Case, lean []string, output []byte) ([]Mismatch, int, error) {
	lines := splitLines(output)
	if len(lines) != len(cases) {
		return nil, 0, fmt.Errorf("%s on %s printed %d results for %d cases", d.Name, target, len(lines), len(cases))
	}
	channels := map[string][]Channel{}
	for _, f := range d.Functions {
		channels[f.Lean] = f.Channels
	}
	var out []Mismatch
	compared := 0
	for i, c := range cases {
		values := strings.Split(lines[i], " ")
		chs := channels[c.Function]
		if len(values) != len(chs) {
			return nil, 0, fmt.Errorf("%s on %s: case %q printed %d values for %d channels", d.Name, target, c.Line(), len(values), len(chs))
		}
		for j, ch := range chs {
			compared++
			if values[j] != lean[i] {
				out = append(out, Mismatch{Demo: d.Name, Target: target, Channel: ch.Name, Case: c.Line(), Lean: lean[i], Go: values[j]})
			}
		}
	}
	return out, compared, nil
}

// Run builds and compares every demo for every target.
func Run(o Options) (*Report, error) {
	if o.Cases <= 0 {
		return nil, errors.New("cases must be positive")
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Minute
	}
	if o.Jobs <= 0 {
		o.Jobs = 2
	}
	if o.Go == "" {
		o.Go = defaultGo()
	}
	if o.Consumer == nil {
		o.Consumer = ConsumerSource
	}
	if len(o.Targets) == 0 {
		o.Targets = DefaultTargets()
	}
	if o.Log == nil {
		o.Log = func(string) {}
	}
	env := HostEnvironment(o.QemuDir)
	if o.Environment != nil {
		env = *o.Environment
	}
	compiler, err := pipeline.SelectedCompiler()
	if err != nil {
		return nil, err
	}
	r := &runner{o: o, env: baseEnvironment(compiler), log: o.Log}
	work, err := os.MkdirTemp(o.Work, "lean-go-binary-differential-")
	if err != nil {
		return nil, err
	}
	if o.Keep {
		o.Log("keeping " + work)
	} else {
		defer os.RemoveAll(work)
	}
	report := &Report{Schema: Schema, Seed: o.Seed, Cases: o.Cases, BuildFlags: BuildFlags, Note: Note, Mismatches: []Mismatch{}}

	lake, err := exec.LookPath("lake")
	if err != nil {
		return nil, errors.New("lake executable is unavailable")
	}
	lean, err := exec.LookPath("lean")
	if err != nil {
		return nil, errors.New("lean executable is unavailable")
	}
	version, err := r.run(work, nil, nil, lean, "--version")
	if err != nil {
		return nil, err
	}
	if err := compiler.CheckVersion(string(version)); err != nil {
		return nil, err
	}
	r.lake = lake
	report.Lean = strings.TrimSpace(string(version))
	goVersion, err := r.run(work, nil, nil, o.Go, "env", "GOVERSION")
	if err != nil {
		return nil, err
	}
	report.Go = strings.TrimSpace(string(goVersion))

	ran := map[string]bool{}
	for _, d := range o.Demos {
		result, err := r.demo(d, work, env, report)
		if err != nil {
			return nil, err
		}
		report.Demos = append(report.Demos, *result)
	}
	for _, t := range report.Targets {
		if t.Ran {
			ran[t.Target] = true
		}
	}
	for _, want := range o.RequireRun {
		if !ran[want] {
			report.Problems = append(report.Problems, "required target did not run: "+want)
		}
	}
	if len(ran) == 0 {
		report.Problems = append(report.Problems, "no target ran")
	}
	report.Status = "passed"
	for _, t := range report.Targets {
		if t.Mismatches > 0 {
			report.Status = "failed"
		}
	}
	if len(report.Problems) > 0 {
		report.Status = "failed"
	}
	return report, nil
}

func (r *runner) demo(d Demo, work string, env Environment, report *Report) (*DemoResult, error) {
	source := filepath.Join(r.o.Repo, filepath.FromSlash(d.Dir))
	dir := filepath.Join(work, d.Name)
	result := &DemoResult{Name: d.Name, Functions: map[string]int{}, Packages: map[string]string{}}

	// Cases, in function order.
	var cases []Case
	for _, f := range d.Functions {
		generated := Generate(f, r.o.Cases, r.o.Seed)
		result.Functions[f.Lean] = len(generated)
		cases = append(cases, generated...)
	}
	var input bytes.Buffer
	for _, c := range cases {
		input.WriteString(c.Line())
		input.WriteByte('\n')
	}

	// Lean's results, from a native executable built from the demo's own sources.
	leanDir := filepath.Join(dir, "lean")
	if err := copyTree(filepath.Join(source, "source"), leanDir); err != nil {
		return nil, err
	}
	reference := ReferenceSource(d)
	result.Reference = digest([]byte(reference))
	if err := os.WriteFile(filepath.Join(leanDir, "Reference.lean"), []byte(reference), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(leanDir, "lakefile.toml"), []byte(ReferenceLakefile(d)), 0o644); err != nil {
		return nil, err
	}
	r.log(fmt.Sprintf("%s: building the Lean reference", d.Name))
	if _, err := r.run(leanDir, nil, nil, r.lake, "build", "reference"); err != nil {
		return nil, fmt.Errorf("%s: Lean reference: %w", d.Name, err)
	}
	binary := filepath.Join(leanDir, ".lake", "build", "bin", "reference")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	leanOut, err := r.run(leanDir, nil, input.Bytes(), binary)
	if err != nil {
		return nil, fmt.Errorf("%s: Lean reference: %w", d.Name, err)
	}
	lean := splitLines(leanOut)
	if len(lean) != len(cases) {
		return nil, fmt.Errorf("%s: Lean reference printed %d results for %d cases", d.Name, len(lean), len(cases))
	}

	// The Go consumer of the tracked packages, compiled for every target.
	goDir := filepath.Join(dir, "go")
	if err := copyTree(source, goDir); err != nil {
		return nil, err
	}
	goMod, err := os.ReadFile(filepath.Join(goDir, "go.mod"))
	if err != nil {
		return nil, err
	}
	module, err := modulePath(goMod)
	if err != nil {
		return nil, err
	}
	for alias, pkg := range d.Packages {
		manifest, err := os.ReadFile(filepath.Join(goDir, pkg, "manifest.json"))
		if err != nil {
			return nil, fmt.Errorf("%s: package %s: %w", d.Name, alias, err)
		}
		result.Packages[pkg] = digest(manifest)
	}
	consumer := filepath.Join(goDir, "bindiffconsumer")
	if err := os.MkdirAll(consumer, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(consumer, "main.go"), []byte(r.o.Consumer(d, module)), 0o644); err != nil {
		return nil, err
	}
	cache := []string{"GOCACHE=" + filepath.Join(work, "gocache")}
	for _, t := range r.o.Targets {
		name := t.String()
		output := filepath.Join(dir, "bin", "consumer-"+t.slug())
		if t.GOOS == "windows" {
			output += ".exe"
		}
		extra := append([]string{"GOOS=" + t.GOOS, "GOARCH=" + t.GOARCH}, cache...)
		for _, key := range sortedKeys(t.Env) {
			extra = append(extra, key+"="+t.Env[key])
		}
		args := append(append([]string{"build", "-p", fmt.Sprint(r.o.Jobs)}, BuildFlags...), "-o", output, "./bindiffconsumer")
		if _, err := r.run(goDir, extra, nil, r.o.Go, args...); err != nil {
			return nil, fmt.Errorf("%s: build for %s: %w", d.Name, name, err)
		}
		data, err := os.ReadFile(output)
		if err != nil {
			return nil, err
		}
		tr := TargetResult{Demo: d.Name, Target: name, SHA256: digest(data)}
		runner := env.RunnerFor(t)
		tr.Runner = runner.Kind
		if runner.Kind == "" {
			tr.Reason = runner.Reason
			r.log(fmt.Sprintf("%s: %s built, not run: %s", d.Name, name, runner.Reason))
			report.Targets = append(report.Targets, tr)
			continue
		}
		command := append(slices.Clone(runner.Command), output)
		out, err := r.run(goDir, nil, input.Bytes(), command[0], command[1:]...)
		if err != nil {
			if reason := notRunnable(err); reason != "" {
				tr.Runner, tr.Reason = "", reason
				r.log(fmt.Sprintf("%s: %s built, not run: %s", d.Name, name, reason))
				report.Targets = append(report.Targets, tr)
				continue
			}
			return nil, fmt.Errorf("%s on %s: %w", d.Name, name, err)
		}
		mismatches, compared, err := Compare(d, name, cases, lean, out)
		if err != nil {
			return nil, err
		}
		tr.Ran, tr.Compared, tr.Mismatches = true, compared, len(mismatches)
		if len(mismatches) > MaxReported {
			mismatches = mismatches[:MaxReported]
		}
		report.Mismatches = append(report.Mismatches, mismatches...)
		r.log(fmt.Sprintf("%s: %s via %s: %d results compared, %d mismatches", d.Name, name, runner.Kind, compared, tr.Mismatches))
		report.Targets = append(report.Targets, tr)
	}
	return result, nil
}

// notRunnable recognizes a binary the host cannot execute, as opposed to a
// failing one: a CPU without the selected GOAMD64 level, or a kernel
// without support for the format.
func notRunnable(err error) string {
	text := err.Error()
	switch {
	case strings.Contains(text, "can only be run on") && strings.Contains(text, "microarchitecture"):
		return "host CPU lacks the selected microarchitecture level"
	case strings.Contains(text, "exec format error"):
		return "host kernel cannot execute this format"
	}
	return ""
}
