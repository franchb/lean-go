// Package bindiff compares compiled Go binaries of the tracked proof demos
// with Lean's own evaluation of the same functions.
//
// For each demo it builds a native Lean executable from the demo's Lean
// sources, which reads cases on standard input and prints Lean's results,
// and a Go consumer of the demo's tracked generated packages, compiled with
// the reproducible flags for several GOOS/GOARCH targets. Each Go binary
// runs on the host, under qemu user-mode emulation, or not at all, and every
// result of every API is compared with Lean's.
//
// This tests the compiled code the Go toolchain produced for each target on
// the cases that were run; it is not a proof about the binary.
package bindiff

import (
	"fmt"
	"sort"
	"strings"
)

// Kind is a Lean parameter or result type the harness can encode.
type Kind string

const (
	UInt8  Kind = "UInt8"
	UInt16 Kind = "UInt16"
	UInt32 Kind = "UInt32"
	UInt64 Kind = "UInt64"
	Bool   Kind = "Bool"
	// Bytes is List UInt8 in Lean and []byte in Go, encoded as "-" (empty)
	// or comma-separated decimal bytes.
	Bytes Kind = "Bytes"
)

func (k Kind) bits() int {
	switch k {
	case UInt8:
		return 8
	case UInt16:
		return 16
	case UInt32:
		return 32
	case UInt64:
		return 64
	}
	return 0
}

// Channel is one Go API that computes a function. Call is a Go expression
// over a0, a1, ... and the package aliases; Fallible calls return (value, error).
type Channel struct {
	Name     string
	Call     string
	Fallible bool
}

// Function is one exported Lean root and the Go APIs that compute it.
type Function struct {
	Lean     string
	Params   []Kind
	Result   Kind
	Channels []Channel
}

// Demo is a tracked proof demo: a Go module under examples/proofs with its
// Lean sources in source/.
type Demo struct {
	Name string
	// Dir is the demo module, relative to the repository root.
	Dir string
	// Library is the Lean library (root module) the reference imports.
	Library string
	// Packages maps Go import aliases to package directories in the module.
	Packages  map[string]string
	Functions []Function
}

func metered(alias, function string, arity int) Channel {
	args := make([]string, arity)
	for i := range args {
		args[i] = fmt.Sprintf("a%d", i)
	}
	return Channel{Name: "metered", Call: fmt.Sprintf("%s.%s(%s, %s.DefaultLimits())", alias, function, strings.Join(args, ", "), alias), Fallible: true}
}

// Demos are the demos the harness covers.
var Demos = []Demo{
	{
		Name: "clamp", Dir: "examples/proofs/clamp", Library: "Clamp",
		Packages: map[string]string{"clamp": "clamp", "clampnative": "clampnative"},
		Functions: []Function{
			{Lean: "Clamp.clamp", Params: []Kind{UInt64, UInt64}, Result: UInt64, Channels: []Channel{
				metered("clamp", "RunTyped", 2),
				{Name: "native", Call: "clampnative.Clamp(a0, a1)"},
			}},
		},
	},
	{
		Name: "flags", Dir: "examples/proofs/flags", Library: "Flags",
		Packages: map[string]string{"flags": "flags"},
		Functions: []Function{
			{Lean: "Flags.clear", Params: []Kind{UInt32, UInt32}, Result: UInt32, Channels: []Channel{metered("flags", "RunClear", 2)}},
			{Lean: "Flags.contains", Params: []Kind{UInt32, UInt32}, Result: Bool, Channels: []Channel{metered("flags", "RunContains", 2)}},
			{Lean: "Flags.set", Params: []Kind{UInt32, UInt32}, Result: UInt32, Channels: []Channel{metered("flags", "RunSet", 2)}},
			{Lean: "Flags.toggle", Params: []Kind{UInt32, UInt32}, Result: UInt32, Channels: []Channel{metered("flags", "RunToggle", 2)}},
		},
	},
	{
		Name: "words", Dir: "examples/proofs/words", Library: "Words",
		Packages: map[string]string{"words": "words"},
		Functions: []Function{
			{Lean: "Words.high", Params: []Kind{UInt64}, Result: UInt32, Channels: []Channel{metered("words", "RunHigh", 1)}},
			{Lean: "Words.low", Params: []Kind{UInt64}, Result: UInt32, Channels: []Channel{metered("words", "RunLow", 1)}},
			{Lean: "Words.narrow", Params: []Kind{UInt64}, Result: UInt32, Channels: []Channel{metered("words", "RunNarrow", 1)}},
			{Lean: "Words.pack", Params: []Kind{UInt32, UInt32}, Result: UInt64, Channels: []Channel{metered("words", "RunPack", 2)}},
			{Lean: "Words.widen", Params: []Kind{UInt32}, Result: UInt64, Channels: []Channel{metered("words", "RunWiden", 1)}},
		},
	},
	{
		Name: "crc16", Dir: "examples/proofs/crc16", Library: "Crc16",
		Packages: map[string]string{"crc16": "crc16"},
		Functions: []Function{
			{Lean: "Crc16.update", Params: []Kind{UInt16, Bytes}, Result: UInt16, Channels: []Channel{metered("crc16", "RunUpdate", 2)}},
			{Lean: "Crc16.updateByte", Params: []Kind{UInt16, UInt8}, Result: UInt16, Channels: []Channel{metered("crc16", "RunUpdateByte", 2)}},
		},
	},
}

// FindDemos selects demos by name; no names selects all.
func FindDemos(names []string) ([]Demo, error) {
	if len(names) == 0 {
		return Demos, nil
	}
	var out []Demo
	for _, name := range names {
		found := false
		for _, d := range Demos {
			if d.Name == name {
				out = append(out, d)
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown demo %q (known: %s)", name, strings.Join(DemoNames(), ", "))
		}
	}
	return out, nil
}

// DemoNames lists the covered demos.
func DemoNames() []string {
	var names []string
	for _, d := range Demos {
		names = append(names, d.Name)
	}
	return names
}

func leanType(k Kind) string {
	if k == Bytes {
		return "List UInt8"
	}
	return string(k)
}

// ReferenceSource is the Lean program that evaluates every case of the demo
// with Lean's compiled code: one case per input line ("<root> <arg>..."),
// one result per output line. It refuses unknown roots and out-of-range
// arguments instead of wrapping them.
func ReferenceSource(d Demo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "import %s\n\n", d.Library)
	b.WriteString(`def bindiffNat (bound : Nat) (s : String) : Except String Nat :=
  match s.toNat? with
  | some n => if n < bound then .ok n else .error s!"argument out of range: {s}"
  | none => .error s!"argument is not a natural number: {s}"

def bindiffBytes (s : String) : Except String (List UInt8) :=
  if s == "-" then .ok [] else
  (s.splitOn ",").mapM fun w => do
    let n ← bindiffNat 256 w
    return UInt8.ofNat n

def bindiffEval : List String → Except String String
`)
	for _, f := range d.Functions {
		names := make([]string, len(f.Params))
		for i := range names {
			names[i] = fmt.Sprintf("a%d", i)
		}
		fmt.Fprintf(&b, "  | [%q, %s] => do\n", f.Lean, strings.Join(names, ", "))
		for i, k := range f.Params {
			if k == Bytes {
				fmt.Fprintf(&b, "      let x%d ← bindiffBytes a%d\n", i, i)
			} else if k == Bool {
				fmt.Fprintf(&b, "      let x%d := (← bindiffNat 2 a%d) == 1\n", i, i)
			} else {
				fmt.Fprintf(&b, "      let x%d : %s := %s.ofNat (← bindiffNat %s.size a%d)\n", i, leanType(k), k, k, i)
			}
		}
		args := make([]string, len(f.Params))
		for i := range args {
			args[i] = fmt.Sprintf("x%d", i)
		}
		call := fmt.Sprintf("(%s %s)", f.Lean, strings.Join(args, " "))
		if f.Result == Bool {
			fmt.Fprintf(&b, "      return toString %s\n", call)
		} else {
			fmt.Fprintf(&b, "      return toString %s.toNat\n", call)
		}
	}
	b.WriteString(`  | words => .error s!"unknown case: {words}"

partial def bindiffLoop (stdin stdout : IO.FS.Stream) : IO Unit := do
  let line ← stdin.getLine
  if line.isEmpty then return
  match bindiffEval ((line.replace "\n" "").splitOn " ") with
  | .ok out => stdout.putStrLn out
  | .error e => throw (IO.userError e)
  bindiffLoop stdin stdout

def main : IO Unit := do
  let stdout ← IO.getStdout
  bindiffLoop (← IO.getStdin) stdout
  stdout.flush
`)
	return b.String()
}

// ReferenceLakefile builds the demo's Lean library and the reference executable.
func ReferenceLakefile(d Demo) string {
	return fmt.Sprintf("name = \"bindiff_reference\"\nversion = \"0.0.0\"\n[[lean_lib]]\nname = %q\n[[lean_exe]]\nname = \"reference\"\nroot = \"Reference\"\n", d.Library)
}

func goType(k Kind) string {
	switch k {
	case Bytes:
		return "[]byte"
	case Bool:
		return "bool"
	}
	return "uint" + fmt.Sprint(k.bits())
}

// ConsumerSource is the Go program compiled for every target: it reads the
// same cases and prints, per case, the result of every channel separated by
// spaces. A failing call prints "error:<message>" in its place.
func ConsumerSource(d Demo, modulePath string) string {
	var b strings.Builder
	b.WriteString("// Command bindiffconsumer is written by lean-go-dev binary-differential.\npackage main\n\nimport (\n\t\"bufio\"\n\t\"fmt\"\n\t\"os\"\n\t\"strconv\"\n\t\"strings\"\n\n")
	aliases := make([]string, 0, len(d.Packages))
	for alias := range d.Packages {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	for _, alias := range aliases {
		fmt.Fprintf(&b, "\t%s %q\n", alias, modulePath+"/"+d.Packages[alias])
	}
	b.WriteString(`)

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "bindiffconsumer: "+format+"\n", args...)
	os.Exit(2)
}

func number(s string, bits int) uint64 {
	v, err := strconv.ParseUint(s, 10, bits)
	if err != nil {
		fail("argument %q: %v", s, err)
	}
	return v
}

func bytesArg(s string) []byte {
	if s == "-" {
		return []byte{}
	}
	parts := strings.Split(s, ",")
	out := make([]byte, len(parts))
	for i, p := range parts {
		out[i] = byte(number(p, 8))
	}
	return out
}

func boolArg(s string) bool { return number(s, 1) == 1 }

func main() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<24)
	out := bufio.NewWriter(os.Stdout)
	for in.Scan() {
		fields := strings.Split(in.Text(), " ")
		switch fields[0] {
`)
	for _, f := range d.Functions {
		fmt.Fprintf(&b, "\t\tcase %q:\n", f.Lean)
		fmt.Fprintf(&b, "\t\t\tif len(fields) != %d {\n\t\t\t\tfail(\"%s takes %d arguments\")\n\t\t\t}\n", len(f.Params)+1, f.Lean, len(f.Params))
		for i, k := range f.Params {
			switch k {
			case Bytes:
				fmt.Fprintf(&b, "\t\t\ta%d := bytesArg(fields[%d])\n", i, i+1)
			case Bool:
				fmt.Fprintf(&b, "\t\t\ta%d := boolArg(fields[%d])\n", i, i+1)
			default:
				fmt.Fprintf(&b, "\t\t\ta%d := %s(number(fields[%d], %d))\n", i, goType(k), i+1, k.bits())
			}
		}
		for i, c := range f.Channels {
			if i > 0 {
				b.WriteString("\t\t\tout.WriteByte(' ')\n")
			}
			if c.Fallible {
				fmt.Fprintf(&b, "\t\t\tif r, err := %s; err != nil {\n\t\t\t\tfmt.Fprint(out, \"error:\"+strings.ReplaceAll(err.Error(), \" \", \"_\"))\n\t\t\t} else {\n\t\t\t\tfmt.Fprint(out, r)\n\t\t\t}\n", c.Call)
			} else {
				fmt.Fprintf(&b, "\t\t\tfmt.Fprint(out, %s)\n", c.Call)
			}
		}
		b.WriteString("\t\t\tout.WriteByte('\\n')\n")
	}
	b.WriteString(`		default:
			fail("unknown case %q", fields[0])
		}
	}
	if err := in.Err(); err != nil {
		fail("%v", err)
	}
	if err := out.Flush(); err != nil {
		fail("%v", err)
	}
}
`)
	return b.String()
}
