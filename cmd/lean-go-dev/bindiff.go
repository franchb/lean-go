package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"github.com/franchb/lean-go/internal/bindiff"
)

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

func binaryDifferentialCommand(args []string, stdout, stderr io.Writer) int {
	flags := newFlags("binary-differential", "Build a native Lean executable from each proof demo's sources and a Go consumer of\n"+
		"its tracked generated packages, cross-compiled with -trimpath -buildvcs=false\n"+
		"-ldflags=-buildid= and CGO_ENABLED=0 for each target. Run each binary on the host,\n"+
		"under qemu user-mode emulation, or not at all, and compare every Go API's result\n"+
		"with Lean's on boundary and seeded random cases. Prints a JSON report; exits 1 on\n"+
		"a mismatch, when no target ran, or when a --require-run target did not run.\n"+
		"Demos: "+strings.Join(bindiff.DemoNames(), ", ")+".", stderr)
	var demos, targets, require listFlag
	var cases, seed, timeout, jobs []uint64
	flags.Var(&demos, "demo", "repeatable demo name (default: all)")
	flags.Var(&targets, "target", "repeatable GOOS/GOARCH[,KEY=VALUE...] such as linux/amd64,GOAMD64=v3 (default: the host and, on Linux, eight Linux targets)")
	flags.Var(&require, "require-run", "repeatable target, as printed in the report, that must run (for CI with qemu)")
	flags.Var(bounded{1, 1000000, &cases}, "cases", "cases per function, boundaries included (default 2000)")
	flags.Var(bounded{0, math.MaxUint64, &seed}, "seed", "random seed (default 0)")
	flags.Var(bounded{1, 7200, &timeout}, "timeout", "per-command timeout in seconds (default 600)")
	flags.Var(bounded{1, 64, &jobs}, "jobs", "go build -p value (default 2)")
	goCommand := flags.String("go", "", "go command (default: the running toolchain's)")
	qemuDir := flags.String("qemu-dir", "", "directory with qemu-<arch> user-mode emulators, searched before PATH")
	reportPath := flags.String("report", "", "also write the JSON report to this file")
	work := flags.String("work", "", "parent of the temporary work directory")
	keep := flags.Bool("keep", false, "keep the work directory")
	repoValue := repoFlag(flags)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintf(stderr, "lean-go-dev binary-differential: unexpected arguments %v\n", flags.Args())
		return 2
	}
	selected, err := bindiff.FindDemos(demos)
	if err != nil {
		fmt.Fprintln(stderr, "lean-go-dev binary-differential:", err)
		return 2
	}
	var parsedTargets []bindiff.Target
	for _, text := range targets {
		t, err := bindiff.ParseTarget(text)
		if err != nil {
			fmt.Fprintln(stderr, "lean-go-dev binary-differential:", err)
			return 2
		}
		parsedTargets = append(parsedTargets, t)
	}
	repo, err := repository(*repoValue)
	if err != nil {
		fmt.Fprintln(stderr, "lean-go-dev binary-differential:", err)
		return 1
	}
	report, err := bindiff.Run(bindiff.Options{
		Repo: repo, Demos: selected, Targets: parsedTargets, Cases: int(last(cases, 2000)), Seed: last(seed, 0),
		Go: *goCommand, Jobs: int(last(jobs, 2)), QemuDir: *qemuDir, Timeout: time.Duration(last(timeout, 600)) * time.Second,
		Work: *work, Keep: *keep, RequireRun: require,
		Log: func(line string) { fmt.Fprintln(stderr, line) },
	})
	if err != nil {
		fmt.Fprintln(stderr, "binary differential check failed:", err)
		return 1
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	data = append(data, '\n')
	if *reportPath != "" {
		if err := os.WriteFile(*reportPath, data, 0o644); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	stdout.Write(data)
	for _, m := range report.Mismatches {
		fmt.Fprintf(stderr, "MISMATCH %s on %s, %s API: %s: Lean %s, Go %s\n", m.Demo, m.Target, m.Channel, m.Case, m.Lean, m.Go)
	}
	for _, p := range report.Problems {
		fmt.Fprintln(stderr, "PROBLEM", p)
	}
	ran := 0
	for _, t := range report.Targets {
		if t.Ran {
			ran++
		}
	}
	fmt.Fprintf(stderr, "binary differential %s: %d of %d demo binaries ran, %d mismatches listed\n", report.Status, ran, len(report.Targets), len(report.Mismatches))
	if report.Status != "passed" {
		return 1
	}
	return 0
}
