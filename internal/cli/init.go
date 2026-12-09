package cli

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/franchb/lean-go/internal/pipeline"
)

// The scaffold is the clamp example's source, proofs and contract
// (examples/proofs/clamp); a test keeps the copies identical.
//
//go:embed scaffold
var scaffold embed.FS

const initUsage = `usage: lean-go init DIR

Write a starter proof project to DIR: a Lean function (source/), expected
statements and their proofs (proof/), and proof-contract.json, copied from
the clamp example. DIR must not exist or must be an empty directory; no file
is overwritten.
`

// ScaffoldFiles lists the files init writes, as slash paths relative to DIR.
func ScaffoldFiles() ([]string, error) {
	var files []string
	err := fs.WalkDir(scaffold, "scaffold", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		files = append(files, strings.TrimPrefix(name, "scaffold/"))
		return nil
	})
	sort.Strings(files)
	return files, err
}

func initCommand(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, initUsage)
		return 0
	}
	if len(args) != 1 || strings.HasPrefix(args[0], "-") || args[0] == "" {
		fmt.Fprintf(stderr, "lean-go init: expected one directory argument\n%s", initUsage)
		return 2
	}
	dir := args[0]
	files, err := writeScaffold(dir)
	if err != nil {
		fmt.Fprintf(stderr, "lean-go init: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Wrote a proof project to %s: %s.\n", dir, strings.Join(files, ", "))
	fmt.Fprintf(stdout, `Next, from %s:
  lean-go generate --source-dir source --module Clamp --root Clamp.clamp --out clampnative --ir-output clamp.ir.json --validate require
  lean-go check-proofs --contract proof-contract.json --manifest clampnative/manifest.json --output proof-evidence.json --require-validation clamp.validation.json --revalidate
`, dir)
	return 0
}

// writeScaffold creates dir (or uses it when empty) and writes every
// scaffold file exclusively.
func writeScaffold(dir string) ([]string, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if !pipeline.SymlinkFree(absolute) {
		return nil, fmt.Errorf("%s: path must not contain symlinks", dir)
	}
	info, err := os.Lstat(absolute)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(absolute, 0o755); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	case !info.IsDir():
		return nil, fmt.Errorf("%s exists and is not a directory", dir)
	default:
		entries, err := os.ReadDir(absolute)
		if err != nil {
			return nil, err
		}
		if len(entries) != 0 {
			return nil, fmt.Errorf("%s is not empty; init never overwrites files", dir)
		}
	}
	files, err := ScaffoldFiles()
	if err != nil {
		return nil, err
	}
	for _, name := range files {
		data, err := scaffold.ReadFile(path.Join("scaffold", name))
		if err != nil {
			return nil, err
		}
		target := filepath.Join(absolute, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return nil, err
		}
		file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return nil, err
		}
		if _, err := file.Write(data); err != nil {
			file.Close()
			return nil, err
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
	}
	return files, nil
}
