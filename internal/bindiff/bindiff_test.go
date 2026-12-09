package bindiff

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const repo = "../.."

// Every covered demo lists exactly the roots of its tracked manifests, and
// every Go package exists.
func TestDemosCoverTheManifestRoots(t *testing.T) {
	for _, d := range Demos {
		var functions []string
		for _, f := range d.Functions {
			functions = append(functions, f.Lean)
			if len(f.Channels) == 0 || len(f.Params) == 0 {
				t.Errorf("%s: %s has no channels or parameters", d.Name, f.Lean)
			}
		}
		for alias, pkg := range d.Packages {
			data, err := os.ReadFile(filepath.Join(repo, d.Dir, pkg, "manifest.json"))
			if err != nil {
				t.Fatalf("%s %s: %v", d.Name, alias, err)
			}
			var manifest struct {
				Program struct {
					Module string   `json:"module"`
					Roots  []string `json:"roots"`
				} `json:"program"`
			}
			if err := json.Unmarshal(data, &manifest); err != nil {
				t.Fatal(err)
			}
			if manifest.Program.Module != d.Library || !slices.Equal(manifest.Program.Roots, functions) {
				t.Errorf("%s/%s: manifest module %s roots %v, harness covers %s %v", d.Name, pkg, manifest.Program.Module, manifest.Program.Roots, d.Library, functions)
			}
		}
		if _, err := os.Stat(filepath.Join(repo, d.Dir, "source", d.Library+".lean")); err != nil {
			t.Errorf("%s: %v", d.Name, err)
		}
	}
}

func TestCasesAreDeterministicInRangeAndIncludeBoundaries(t *testing.T) {
	for _, d := range Demos {
		for _, f := range d.Functions {
			a, b := Generate(f, 500, 7), Generate(f, 500, 7)
			if len(a) != 500 {
				t.Fatalf("%s: %d cases", f.Lean, len(a))
			}
			for i := range a {
				if a[i].Line() != b[i].Line() {
					t.Fatalf("%s: case %d differs between runs", f.Lean, i)
				}
				for j, arg := range a[i].Args {
					checkArg(t, f.Params[j], arg)
				}
			}
			if Generate(f, 500, 8)[499].Line() == a[499].Line() {
				t.Errorf("%s: the seed does not change the random cases", f.Lean)
			}
			if a[0].Args[0] != boundaries(f.Params[0])[0] {
				t.Errorf("%s: cases do not start with boundaries", f.Lean)
			}
		}
	}
	max := Generate(Function{Lean: "X.f", Params: []Kind{UInt64, UInt64}}, 200, 0)
	found := false
	for _, c := range max {
		found = found || c.Args[0] == "18446744073709551615" && c.Args[1] == "18446744073709551615"
	}
	if !found {
		t.Error("UInt64 boundaries lack (max, max)")
	}
}

func checkArg(t *testing.T, k Kind, arg string) {
	t.Helper()
	switch k {
	case Bytes:
		if arg == "-" {
			return
		}
		for _, part := range strings.Split(arg, ",") {
			if _, err := strconv.ParseUint(part, 10, 8); err != nil {
				t.Fatalf("byte %q: %v", part, err)
			}
		}
	case Bool:
		if arg != "0" && arg != "1" {
			t.Fatalf("bool %q", arg)
		}
	default:
		if _, err := strconv.ParseUint(arg, 10, k.bits()); err != nil {
			t.Fatalf("%s %q: %v", k, arg, err)
		}
	}
}

func TestReferenceSourceDispatchesEveryRoot(t *testing.T) {
	for _, d := range Demos {
		source := ReferenceSource(d)
		if !strings.HasPrefix(source, "import "+d.Library+"\n") {
			t.Errorf("%s: reference does not import %s", d.Name, d.Library)
		}
		for _, f := range d.Functions {
			if !strings.Contains(source, strconv.Quote(f.Lean)) || !strings.Contains(source, "("+f.Lean+" x0") {
				t.Errorf("%s: reference does not evaluate %s", d.Name, f.Lean)
			}
		}
	}
}

func TestCompareReportsEveryChannelAndMalformedOutput(t *testing.T) {
	d := Demos[0] // clamp: metered and native channels
	cases := []Case{{Function: "Clamp.clamp", Args: []string{"5", "3"}}, {Function: "Clamp.clamp", Args: []string{"1", "9"}}}
	lean := []string{"3", "1"}
	mismatches, compared, err := Compare(d, "linux/arm64", cases, lean, []byte("3 3\n1 2\n"))
	if err != nil || compared != 4 || len(mismatches) != 1 {
		t.Fatalf("%v %d %v", mismatches, compared, err)
	}
	if m := mismatches[0]; m.Channel != "native" || m.Case != "Clamp.clamp 1 9" || m.Lean != "1" || m.Go != "2" || m.Target != "linux/arm64" {
		t.Fatalf("%+v", m)
	}
	for _, output := range []string{"3 3\n", "3 3\n1\n", "3 3\n1 1 1\n"} {
		if _, _, err := Compare(d, "t", cases, lean, []byte(output)); err == nil {
			t.Errorf("accepted %q", output)
		}
	}
}

func TestRunnerSelection(t *testing.T) {
	exists := map[string]bool{"/opt/qemu/qemu-riscv64": true, "/proc/sys/fs/binfmt_misc/qemu-s390x": true}
	env := Environment{GOOS: "linux", GOARCH: "amd64", QemuDir: "/opt/qemu",
		Exists: func(p string) bool { return exists[filepath.ToSlash(p)] },
		LookPath: func(name string) (string, error) {
			if name == "qemu-aarch64-static" {
				return "/usr/bin/qemu-aarch64-static", nil
			}
			return "", errors.New("not found")
		}}
	for text, want := range map[string]string{
		"linux/amd64,GOAMD64=v3": "host", "linux/386": "host", "linux/arm64": "qemu /usr/bin/qemu-aarch64-static",
		"linux/riscv64": "qemu /opt/qemu/qemu-riscv64", "linux/s390x": "binfmt", "linux/ppc64le": "", "darwin/arm64": "",
	} {
		target, err := ParseTarget(text)
		if err != nil {
			t.Fatal(err)
		}
		r := env.RunnerFor(target)
		got := strings.TrimSpace(r.Kind + " " + filepath.ToSlash(strings.Join(r.Command, " ")))
		if got != want || (r.Kind == "" && r.Reason == "") {
			t.Errorf("%s: got %q (%s), want %q", text, got, r.Reason, want)
		}
	}
	if _, err := ParseTarget("linux/amd64,GOFLAGS=-race"); err == nil {
		t.Error("accepted GOFLAGS as a target setting")
	}
	if _, err := ParseTarget("linux"); err == nil {
		t.Error("accepted a target without GOARCH")
	}
}

// The consumer of every demo compiles against the tracked packages, and
// for one demo runs on the host and prints one result per channel.
func TestConsumersBuildAgainstTrackedPackages(t *testing.T) {
	cache := t.TempDir()
	for _, d := range Demos {
		dir := filepath.Join(t.TempDir(), d.Name)
		if err := copyTree(filepath.Join(repo, d.Dir), dir); err != nil {
			t.Fatal(err)
		}
		goMod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err != nil {
			t.Fatal(err)
		}
		module, err := modulePath(goMod)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "bindiffconsumer"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "bindiffconsumer", "main.go"), []byte(ConsumerSource(d, module)), 0o644); err != nil {
			t.Fatal(err)
		}
		binary := filepath.Join(dir, "consumer")
		if runtime.GOOS == "windows" {
			binary += ".exe"
		}
		build := exec.Command(defaultGo(), append(append([]string{"build", "-p", "2"}, BuildFlags...), "-o", binary, "./bindiffconsumer")...)
		build.Dir = dir
		build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "GOFLAGS=", "GOCACHE="+cache)
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", d.Name, err, out)
		}
		var input strings.Builder
		var cases []Case
		for _, f := range d.Functions {
			for _, c := range Generate(f, 20, 1) {
				cases = append(cases, c)
				input.WriteString(c.Line() + "\n")
			}
		}
		run := exec.Command(binary)
		run.Stdin = strings.NewReader(input.String())
		out, err := run.Output()
		if err != nil {
			t.Fatalf("%s consumer: %v", d.Name, err)
		}
		lines := splitLines(out)
		if len(lines) != len(cases) {
			t.Fatalf("%s: %d lines for %d cases", d.Name, len(lines), len(cases))
		}
		for i, line := range lines {
			if strings.Contains(line, "error:") {
				t.Fatalf("%s: case %q failed: %s", d.Name, cases[i].Line(), line)
			}
		}
	}
}
