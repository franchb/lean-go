package pipeline

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// SandboxBwrap: the proof build and the checker ran under bubblewrap.
const SandboxBwrap = "bwrap"

// proofSandbox runs the proof workspace's Lean and Lake processes and the
// checker under bubblewrap (bwrap) on Linux: in new user, mount, PID, IPC,
// UTS, cgroup and network namespaces, with the host file system mounted
// read-only, the caller's home and temporary directories replaced by empty
// in-memory ones, the Lean toolchain mounted read-only again, and only the
// private proof workspace writable. Processes the build starts end with it.
// Files elsewhere on the host that the caller can read stay readable.
type proofSandbox struct {
	bwrap string
	// toolchain lists directories mounted read-only on top of the hidden
	// home and temporary directories, so the toolchain stays reachable.
	toolchain []string
	// hidden lists directories replaced by empty in-memory ones.
	hidden []string
}

// newProofSandbox finds bwrap; it fails closed when it cannot.
func newProofSandbox() (*proofSandbox, error) {
	if runtime.GOOS != "linux" {
		return nil, exportError("--sandbox needs Linux and bubblewrap (bwrap)")
	}
	bwrap, ok := lookPath("bwrap")
	if !ok {
		return nil, exportError("--sandbox needs bubblewrap (bwrap) on PATH")
	}
	return &proofSandbox{bwrap: bwrap}, nil
}

// prepare records the toolchain directories from the resolved Lean and Lake
// executables and the toolchain prefix that Lean reports, and the
// directories to hide, then checks that the sandbox starts and runs Lean.
func (s *proofSandbox) prepare(lean, lake, prefix string, env []string) error {
	seen := map[string]bool{}
	add := func(list *[]string, dir string) {
		if dir == "" || !filepath.IsAbs(dir) {
			return
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
		}
		if dir == "/" || seen[dir] {
			return
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return
		}
		seen[dir] = true
		*list = append(*list, dir)
	}
	for _, name := range []string{"HOME", "TMPDIR"} {
		add(&s.hidden, envValue(env, name))
	}
	add(&s.hidden, os.TempDir())
	add(&s.hidden, "/tmp")
	seen = map[string]bool{}
	for _, executable := range []string{lean, lake} {
		if resolved, err := filepath.EvalSymlinks(executable); err == nil {
			executable = resolved
		}
		// bin/lean: the installation is the directory above bin (an elan
		// home, or an unpacked Lean release).
		add(&s.toolchain, filepath.Dir(filepath.Dir(executable)))
	}
	add(&s.toolchain, envValue(env, "ELAN_HOME"))
	add(&s.toolchain, strings.TrimSpace(prefix))
	probe, err := os.MkdirTemp("", "lean-go-sandbox-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(probe)
	if _, err := run(s.wrap([]string{lean, "--version"}, probe, nil), probe, env); err != nil {
		return exportErrorf("--sandbox: bubblewrap could not run Lean: %v", err)
	}
	return nil
}

func envValue(env []string, name string) string {
	value := ""
	for _, pair := range env {
		if key, v, ok := strings.Cut(pair, "="); ok && key == name {
			value = v
		}
	}
	return value
}

// wrap returns command run under bwrap with dir writable and readOnly
// directories mounted read-only, or command itself without a sandbox.
func (s *proofSandbox) wrap(command []string, dir string, readOnly []string) []string {
	if s == nil {
		return command
	}
	args := []string{s.bwrap, "--unshare-all", "--die-with-parent", "--new-session", "--ro-bind", "/", "/"}
	for _, hidden := range s.hidden {
		args = append(args, "--tmpfs", hidden)
	}
	for _, toolchain := range s.toolchain {
		args = append(args, "--ro-bind", toolchain, toolchain)
	}
	args = append(args, "--bind", dir, dir)
	for _, path := range readOnly {
		args = append(args, "--ro-bind", path, path)
	}
	args = append(args, "--dev", "/dev", "--proc", "/proc", "--chdir", dir, "--")
	return append(args, command...)
}
