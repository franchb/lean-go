package nativegen

import (
	"fmt"
	"go/token"
	"strings"
)

// predeclared is the Go universe scope: the predeclared types, constants,
// the zero value nil and the built-in functions. A parameter with one of
// these names would hide it from the function body, which uses several of
// them (uint8 … uint64, bool, byte, true, false, nil).
var predeclared = func() map[string]bool {
	set := map[string]bool{}
	for _, name := range strings.Fields(`any bool byte comparable complex64 complex128 error float32 float64
		int int8 int16 int32 int64 rune string uint uint8 uint16 uint32 uint64 uintptr
		true false iota nil
		append cap clear close complex copy delete imag len make max min new panic print println real recover`) {
		set[name] = true
	}
	return set
}()

// Locals of the emitted forms of a root, besides the names matching
// localPattern (v<id> for parameters, lets and join parameters, n<id> for the
// node of a boxed scrutinee and the labels j<id>, all in body.go). Field
// selectors (f<i>_<j>, tag, p) and methods are not in scope as identifiers,
// so they need no entry.
var (
	// depthLocals are declared by the internal function behind the depth
	// wrapper of a recursive root: d is its depth parameter
	// (functions.go, signature) and err receives the error of a recursive
	// call (body.go, let of a "call" to a function that takes a depth).
	depthLocals = []string{"d", "err"}
	// foldLocals are declared by every byte-fold wrapper (functions.go,
	// emitFold): b is the loop variable.
	foldLocals = []string{"b"}
	// foldDepthLocals are also declared by a byte-fold wrapper whose step
	// takes a depth (functions.go, emitFold): next and err receive the
	// step's result and error.
	foldDepthLocals = []string{"next", "err"}
	// foldFallback names the two parameters of a byte-fold wrapper that has
	// no usable source name.
	foldFallback = [2]string{"state", "data"}
)

// assignParameters chooses the Go parameter names of every root from
// api.parameters (see docs/native-mode.md, "Names"). Embedded code and
// functions that are not roots keep v<id>. packageNames holds every
// package-level identifier of the generated package.
func (m *model) assignParameters(packageNames map[string]bool) {
	if m.prefix != "" || m.program.API == nil {
		return
	}
	for _, root := range m.roots {
		f := m.funcs[root]
		f.params = m.parameterNames(f, m.program.API.Parameters[root], packageNames)
	}
}

func (m *model) parameterNames(f *funcInfo, source []string, packageNames map[string]bool) []string {
	locals := map[string]bool{}
	var add []string
	switch {
	case f.fold != nil:
		add = append(add, foldLocals...)
		if m.foldFails(f) {
			add = append(add, foldDepthLocals...)
		}
	case f.depth:
		add = depthLocals
	}
	for _, name := range add {
		locals[name] = true
	}
	taken := func(name string) bool {
		return token.IsKeyword(name) || predeclared[name] || packageNames[name] || localPattern.MatchString(name) || locals[name] || !token.IsIdentifier(name)
	}
	fallback := func(i int) string {
		if f.fold != nil {
			return foldFallback[i]
		}
		return fmt.Sprintf("v%d", f.decl.Params[i].ID)
	}
	names := make([]string, len(f.decl.Params))
	for i := range names {
		names[i] = fallback(i)
		if i >= len(source) {
			continue
		}
		if name := usableName(source[i], taken); name != "" {
			names[i] = name
		}
	}
	// Parameters that end with the same name all fall back. A byte-fold
	// fallback (state, data) can meet a source name of the other parameter,
	// so repeat until the names are distinct; every round turns at least one
	// more parameter into its fallback, and the fallbacks are distinct.
	for {
		count := map[string]int{}
		for _, name := range names {
			count[name]++
		}
		changed := false
		for i, name := range names {
			if count[name] > 1 && name != fallback(i) {
				names[i] = fallback(i)
				changed = true
			}
		}
		if !changed {
			return names
		}
	}
}

// usableName returns the Go name for a source parameter name, or "" when the
// parameter keeps its fallback name: the source name is empty, "_", or
// neither a Go identifier nor a keyword, or both the name and the name with
// a trailing underscore are taken.
func usableName(source string, taken func(string) bool) string {
	if source == "" || source == "_" || !token.IsIdentifier(source) && !token.IsKeyword(source) {
		return ""
	}
	name := withInitialisms(source, true)
	if !taken(name) {
		return name
	}
	if !taken(name + "_") {
		return name + "_"
	}
	return ""
}
