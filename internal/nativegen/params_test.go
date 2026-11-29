package nativegen

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/franchb/lean-go/internal/moduleir"
)

// The explicit list is the whole universe scope of go/types.
func TestPredeclaredIsTheUniverse(t *testing.T) {
	var want []string
	for _, name := range types.Universe.Names() {
		if token.IsIdentifier(name) {
			want = append(want, name)
		}
	}
	var got []string
	for name := range predeclared {
		got = append(got, name)
	}
	sort.Strings(got)
	if !slices.Equal(got, want) {
		t.Fatalf("predeclared %v\nuniverse %v", got, want)
	}
}

// paramProgram builds Ex with one record type Point, the helpers helper and
// helper_, and the root Ex.root over the given UInt64 parameters (ids 1..n),
// which calls both helpers and builds a Point. With recursive, the root also
// calls itself, so it gets a depth wrapper.
func paramProgram(t testing.TB, n int, recursive bool, names []string) *moduleir.Program {
	t.Helper()
	params := make([]moduleir.Param, n)
	for i := range params {
		params[i] = moduleir.Param{ID: i + 1, Type: "UInt64"}
	}
	last := n
	let := func(id int, typ, kind, name string, args []int, next *moduleir.Code) *moduleir.Code {
		return &moduleir.Code{Op: "let", Bind: &moduleir.Param{ID: id, Type: typ}, Value: &moduleir.Value{Kind: kind, Name: name, Args: args}, Next: next}
	}
	ret := func(id int) *moduleir.Code { return &moduleir.Code{Op: "return", Var: id} }
	sum := 22
	tail := func(next *moduleir.Code) *moduleir.Code {
		return let(20, "UInt64", "call", "Ex.helper", []int{1},
			let(21, "UInt64", "call", "Ex.helper_", []int{last},
				let(22, "UInt64", "primitive", "UInt64.add", []int{20, 21}, next)))
	}
	body := tail(let(23, "Ex.Point", "constructor", "Ex.Point.mk", []int{sum, 1}, ret(23)))
	rootDeps := []string{"Ex.Point", "Ex.helper", "Ex.helper_", "UInt64.add"}
	if recursive {
		// The recursive call's result is read, at the top level of the
		// body, so its error variable is declared in the parameters' scope.
		args := make([]int, n)
		for i := range args {
			args[i] = i + 1
		}
		body = let(30, "Ex.Point", "call", "Ex.root", args, &moduleir.Code{Op: "cases", Var: 30, Type: "Ex.Point", Result: "Ex.Point", Alts: []moduleir.Alt{{
			Constructor: "Ex.Point.mk", Params: []moduleir.Param{{ID: 31, Type: "UInt64"}, {ID: 32, Type: "UInt64"}},
			Body: tail(let(24, "UInt64", "primitive", "UInt64.add", []int{sum, 31},
				let(25, "Ex.Point", "constructor", "Ex.Point.mk", []int{24, 32}, ret(25)))),
		}}})
		rootDeps = append(rootDeps, "Ex.root")
		sort.Strings(rootDeps)
	}
	helper := func(name string) moduleir.Function {
		return moduleir.Function{Name: name, Params: []moduleir.Param{{ID: 1, Type: "UInt64"}}, Result: "UInt64", Body: ret(1)}
	}
	p := &moduleir.Program{
		Schema: moduleir.Schema, Profile: moduleir.Profile, Stage: moduleir.Stage, LeanVersion: moduleir.LeanVersion, LeanCommit: moduleir.LeanCommit,
		Module: "Ex", Roots: []string{"Ex.root"}, Inputs: map[string]string{"Ex.lean": strings.Repeat("0", 64)},
		Types:  []moduleir.TypeDecl{{Name: "Ex.Point", Constructors: []moduleir.Constructor{{Name: "Ex.Point.mk", Fields: []string{"UInt64", "UInt64"}}}}},
		Claims: []moduleir.Claim{}, Rewrites: []moduleir.Rewrite{},
		Functions: []moduleir.Function{helper("Ex.helper"), helper("Ex.helper_"), {Name: "Ex.root", Params: params, Result: "Ex.Point", Body: body}},
		Provenance: []moduleir.Provenance{
			{Name: "Ex.helper", Dependencies: []string{}, Rewrites: []moduleir.Rewrite{}},
			{Name: "Ex.helper_", Dependencies: []string{}, Rewrites: []moduleir.Rewrite{}},
			{Name: "Ex.root", Dependencies: rootDeps, Rewrites: []moduleir.Rewrite{}},
		},
		API: &moduleir.APIMetadata{Parameters: map[string][]string{"Ex.root": names}, Records: map[string][]string{"Ex.Point": {"x", "y"}}},
	}
	features, err := moduleir.UsedFeatures(p)
	if err != nil {
		t.Fatal(err)
	}
	p.Features = features
	return p
}

// foldProgram is a byte fold Ex.fold whose step Ex.step recurses, so the
// exported loop declares next and err besides b.
func foldProgram(t testing.TB, names []string) *moduleir.Program {
	t.Helper()
	let := func(id int, typ, kind, name string, args []int, next *moduleir.Code) *moduleir.Code {
		return &moduleir.Code{Op: "let", Bind: &moduleir.Param{ID: id, Type: typ}, Value: &moduleir.Value{Kind: kind, Name: name, Args: args}, Next: next}
	}
	ret := func(id int) *moduleir.Code { return &moduleir.Code{Op: "return", Var: id} }
	list := moduleir.TypeDecl{Name: byteList, Constructors: []moduleir.Constructor{{Name: "List.nil", Fields: []string{}}, {Name: "List.cons", Tag: 1, Fields: []string{"UInt8", byteList}}}}
	fold := moduleir.Function{Name: "Ex.fold", Params: []moduleir.Param{{ID: 1, Type: "UInt64"}, {ID: 2, Type: byteList}}, Result: "UInt64",
		Body: &moduleir.Code{Op: "cases", Var: 2, Type: byteList, Result: "UInt64", Alts: []moduleir.Alt{
			{Constructor: "List.nil", Params: []moduleir.Param{}, Body: ret(1)},
			{Constructor: "List.cons", Params: []moduleir.Param{{ID: 3, Type: "UInt8"}, {ID: 4, Type: byteList}},
				Body: let(5, "UInt64", "call", "Ex.step", []int{1, 3}, let(6, "UInt64", "call", "Ex.fold", []int{5, 4}, ret(6)))},
		}}}
	step := moduleir.Function{Name: "Ex.step", Params: []moduleir.Param{{ID: 1, Type: "UInt64"}, {ID: 2, Type: "UInt8"}}, Result: "UInt64",
		Body: let(3, "UInt64", "primitive", "UInt8.toUInt64", []int{2},
			let(4, "UInt64", "primitive", "UInt64.add", []int{1, 3}, let(5, "UInt64", "call", "Ex.step", []int{4, 2}, ret(5))))}
	p := &moduleir.Program{
		Schema: moduleir.Schema, Profile: moduleir.Profile, Stage: moduleir.Stage, LeanVersion: moduleir.LeanVersion, LeanCommit: moduleir.LeanCommit,
		Module: "Ex", Roots: []string{"Ex.fold"}, Inputs: map[string]string{"Ex.lean": strings.Repeat("0", 64)},
		Types: []moduleir.TypeDecl{list}, Claims: []moduleir.Claim{}, Rewrites: []moduleir.Rewrite{},
		Functions: []moduleir.Function{fold, step},
		Provenance: []moduleir.Provenance{
			{Name: "Ex.fold", Dependencies: []string{"Ex.step", "List.foldl"}, Rewrites: []moduleir.Rewrite{}},
			{Name: "Ex.step", Dependencies: []string{"Ex.step", "UInt64.add", "UInt8.toUInt64"}, Rewrites: []moduleir.Rewrite{}},
		},
		API: &moduleir.APIMetadata{Parameters: map[string][]string{"Ex.fold": names}, Records: map[string][]string{}},
	}
	features, err := moduleir.UsedFeatures(p)
	if err != nil {
		t.Fatal(err)
	}
	p.Features = features
	return p
}

// boolProgram is Ex.pick (flag : Bool) : Bool returning flag when it is true
// and the constant true otherwise: a parameter named true would capture the
// constant and still type-check.
func boolProgram(t testing.TB) *moduleir.Program {
	t.Helper()
	boolType := moduleir.TypeDecl{Name: "Bool", Constructors: []moduleir.Constructor{{Name: "Bool.false", Fields: []string{}}, {Name: "Bool.true", Tag: 1, Fields: []string{}}}}
	body := &moduleir.Code{Op: "cases", Var: 1, Type: "Bool", Result: "Bool", Alts: []moduleir.Alt{
		{Constructor: "Bool.false", Params: []moduleir.Param{}, Body: &moduleir.Code{Op: "let", Bind: &moduleir.Param{ID: 2, Type: "Bool"},
			Value: &moduleir.Value{Kind: "constructor", Name: "Bool.true", Args: []int{}}, Next: &moduleir.Code{Op: "return", Var: 2}}},
		{Constructor: "Bool.true", Params: []moduleir.Param{}, Body: &moduleir.Code{Op: "return", Var: 1}},
	}}
	p := &moduleir.Program{
		Schema: moduleir.Schema, Profile: moduleir.Profile, Stage: moduleir.Stage, LeanVersion: moduleir.LeanVersion, LeanCommit: moduleir.LeanCommit,
		Module: "Ex", Roots: []string{"Ex.pick"}, Inputs: map[string]string{"Ex.lean": strings.Repeat("0", 64)},
		Types: []moduleir.TypeDecl{boolType}, Claims: []moduleir.Claim{}, Rewrites: []moduleir.Rewrite{},
		Functions:  []moduleir.Function{{Name: "Ex.pick", Params: []moduleir.Param{{ID: 1, Type: "Bool"}}, Result: "Bool", Body: body}},
		Provenance: []moduleir.Provenance{{Name: "Ex.pick", Dependencies: []string{"Bool"}, Rewrites: []moduleir.Rewrite{}}},
		API:        &moduleir.APIMetadata{Parameters: map[string][]string{"Ex.pick": {""}}, Records: map[string][]string{}},
	}
	features, err := moduleir.UsedFeatures(p)
	if err != nil {
		t.Fatal(err)
	}
	p.Features = features
	return p
}

// funcLine returns the line of src that declares the function name.
func funcLine(t testing.TB, src, name string) string {
	t.Helper()
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(line, "func "+name+"(") {
			return line
		}
	}
	t.Fatalf("no function %s in:\n%s", name, src)
	return ""
}

func paramsOf(t testing.TB, files map[string][]byte, root string) []string {
	t.Helper()
	var api API
	manifestAPI(t, files, &api)
	return api.Functions[root].Params
}

func TestParameterNames(t *testing.T) {
	for _, c := range []struct {
		names []string
		want  string // the parameter list of Root
	}{
		{[]string{"value", "limit"}, "value uint64, limit uint64"},
		{[]string{"", ""}, "v1 uint64, v2 uint64"},
		{[]string{"value", ""}, "value uint64, v2 uint64"},
		{[]string{"α", "λ₀"}, "α uint64, v2 uint64"},
		{[]string{"userId", "id"}, "userID uint64, id uint64"},
		{[]string{"ID", "parseUrl"}, "ID uint64, parseURL uint64"},
		// Unusable source names.
		{[]string{"_", "x'"}, "v1 uint64, v2 uint64"},
		{[]string{"my name", "x₁"}, "v1 uint64, v2 uint64"},
		{[]string{"a.b", "1x"}, "v1 uint64, v2 uint64"},
		// Keywords and predeclared identifiers of every class take a trailing underscore.
		{[]string{"type", "func"}, "type_ uint64, func_ uint64"},
		{[]string{"uint64", "byte"}, "uint64_ uint64, byte_ uint64"},
		{[]string{"true", "nil"}, "true_ uint64, nil_ uint64"},
		{[]string{"iota", "len"}, "iota_ uint64, len_ uint64"},
		{[]string{"error", "any"}, "error_ uint64, any_ uint64"},
		{[]string{"append", "recover"}, "append_ uint64, recover_ uint64"},
		// Local names of generated bodies.
		{[]string{"v2", "n1"}, "v2_ uint64, n1_ uint64"},
		{[]string{"j3", "f0_1"}, "j3_ uint64, f0_1_ uint64"},
		// A plain root has no depth machinery, so d and err are free.
		{[]string{"d", "err"}, "d uint64, err uint64"},
		// Package-level names: a type, a helper, the root itself, MaxDepth.
		{[]string{"Point", "Root"}, "Point_ uint64, Root_ uint64"},
		{[]string{"MaxDepth", "ErrDepth"}, "MaxDepth_ uint64, ErrDepth_ uint64"},
		// helper and helper_ are both helper names: no name is left.
		{[]string{"helper", "helper_"}, "v1 uint64, helper__ uint64"},
		// Names used in types.go only are free in function bodies.
		{[]string{"state", "data"}, "state uint64, data uint64"},
		{[]string{"n", "p"}, "n uint64, p uint64"},
		// Equal names, also after the initialism rule, all fall back.
		{[]string{"x", "x"}, "v1 uint64, v2 uint64"},
		{[]string{"userId", "userID"}, "v1 uint64, v2 uint64"},
		{[]string{"len", "len_"}, "v1 uint64, v2 uint64"},
	} {
		t.Run(strings.Join(c.names, ","), func(t *testing.T) {
			files, err := Generate(paramProgram(t, 2, false, c.names), Options{})
			if err != nil {
				t.Fatal(err)
			}
			want := "func Root(" + c.want + ") Point {"
			if got := funcLine(t, string(files["functions.go"]), "Root"); got != want {
				t.Fatalf("got  %s\nwant %s", got, want)
			}
			if got := funcLine(t, string(files["functions.go"]), "helper"); got != "func helper(v1 uint64) uint64 {" {
				t.Fatalf("helper: %s", got)
			}
			var names []string
			for _, field := range strings.Split(c.want, ", ") {
				names = append(names, strings.Fields(field)[0])
			}
			if got := paramsOf(t, files, "Ex.root"); !slices.Equal(got, names) {
				t.Fatalf("manifest params %v, want %v", got, names)
			}
			typeCheck(t, files)
		})
	}
}

// A recursive root reserves the locals of its depth machinery, d and err,
// and uses its names in the wrapper and the internal function.
func TestRecursiveRootParameterNames(t *testing.T) {
	for _, c := range []struct {
		names               []string
		wrapper, internalFn string
	}{
		{[]string{"value", "limit"}, "func Root(value uint64, limit uint64) (Point, error) {", "func root(d int, value uint64, limit uint64) (Point, error) {"},
		{[]string{"d", "err"}, "func Root(d_ uint64, err_ uint64) (Point, error) {", "func root(d int, d_ uint64, err_ uint64) (Point, error) {"},
		{[]string{"", "root"}, "func Root(v1 uint64, root_ uint64) (Point, error) {", "func root(d int, v1 uint64, root_ uint64) (Point, error) {"},
	} {
		files, err := Generate(paramProgram(t, 2, true, c.names), Options{})
		if err != nil {
			t.Fatal(err)
		}
		src := string(files["functions.go"])
		if got := funcLine(t, src, "Root"); got != c.wrapper {
			t.Errorf("wrapper %s, want %s", got, c.wrapper)
		}
		if got := funcLine(t, src, "root"); got != c.internalFn {
			t.Errorf("internal %s, want %s", got, c.internalFn)
		}
		typeCheck(t, files)
	}
}

// A byte fold's wrapper uses its two binders, keeps state and data as the
// fallback, and never gets two equal names.
func TestByteFoldParameterNames(t *testing.T) {
	for _, c := range []struct {
		names []string
		want  string
	}{
		{[]string{"state", "bytes"}, "func Update(state uint16, bytes []byte) uint16 {"},
		{[]string{"", ""}, "func Update(state uint16, data []byte) uint16 {"},
		{[]string{"crc", "input"}, "func Update(crc uint16, input []byte) uint16 {"},
		{[]string{"b", "next"}, "func Update(b_ uint16, next []byte) uint16 {"},
		{[]string{"data", "x'"}, "func Update(state uint16, data []byte) uint16 {"},
		{[]string{"", "state"}, "func Update(state uint16, data []byte) uint16 {"},
		{[]string{"data", "state"}, "func Update(data uint16, state []byte) uint16 {"},
		{[]string{"seed", "seed"}, "func Update(state uint16, data []byte) uint16 {"},
	} {
		p := loadIR(t, filepath.Join(repoRoot(t), "examples/proofs/crc16/crc16.ir.json"))
		p.API.Parameters["Crc16.update"] = c.names
		files, err := Generate(p, Options{})
		if err != nil {
			t.Fatal(err)
		}
		src := string(files["functions.go"])
		if got := funcLine(t, src, "Update"); got != c.want {
			t.Errorf("%v: got %s, want %s", c.names, got, c.want)
		}
		data := strings.Fields(strings.TrimPrefix(c.want, "func Update("))[2]
		if !strings.Contains(src, "// over the byte slice "+data+", in order. "+data+" is only read") {
			t.Errorf("%v: doc comment does not name %s:\n%s", c.names, data, src)
		}
		typeCheck(t, files)
	}
}

// A fold whose step can fail also reserves next and err.
func TestFailingByteFoldParameterNames(t *testing.T) {
	for _, c := range []struct {
		names []string
		want  string
	}{
		{[]string{"acc", "input"}, "func Fold(acc uint64, input []byte) (uint64, error) {"},
		{[]string{"next", "err"}, "func Fold(next_ uint64, err_ []byte) (uint64, error) {"},
		{[]string{"b", "d"}, "func Fold(b_ uint64, d []byte) (uint64, error) {"},
		{[]string{"step", ""}, "func Fold(step_ uint64, data []byte) (uint64, error) {"},
	} {
		files, err := Generate(foldProgram(t, c.names), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := funcLine(t, string(files["functions.go"]), "Fold"); got != c.want {
			t.Errorf("%v: got %s, want %s", c.names, got, c.want)
		}
		typeCheck(t, files)
	}
}

// Embedded code keeps v<id> parameters whatever the source names.
func TestEmbeddedKeepsNumberedParameters(t *testing.T) {
	e, err := GenerateEmbedded(paramProgram(t, 2, false, []string{"value", "limit"}), []string{"Ex.root"}, "nat")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(e.Source), "func natRoot(v1 uint64, v2 uint64) natPoint {") {
		t.Fatalf("embedded source:\n%s", e.Source)
	}
}

// typeCheck type-checks a generated package in process.
func typeCheck(t testing.TB, files map[string][]byte) *types.Package {
	t.Helper()
	c, err := checkPackage(files)
	if err != nil {
		t.Fatalf("%v\n%s", err, files["functions.go"])
	}
	return c.pkg
}

// checked is a type-checked generated package.
type checked struct {
	pkg   *types.Package
	info  *types.Info
	files []*ast.File // in file name order
}

var sourceImporter = importer.ForCompiler(token.NewFileSet(), "source", nil)

func checkPackage(files map[string][]byte) (*checked, error) {
	fset := token.NewFileSet()
	var parsed []*ast.File
	var names []string
	for name := range files {
		if strings.HasSuffix(name, ".go") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		f, err := parser.ParseFile(fset, name, files[name], 0)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, f)
	}
	conf := types.Config{Importer: sourceImporter}
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
	pkg, err := conf.Check("extracted", fset, parsed, info)
	if err != nil {
		return nil, err
	}
	// A local that shadows a parameter can compile and still change what
	// the function computes (a loop that assigns the shadow instead of the
	// parameter), so no variable declared in a body may have a parameter's
	// name.
	for _, f := range parsed {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			params := map[string]bool{}
			for _, field := range fn.Type.Params.List {
				for _, name := range field.Names {
					params[name.Name] = true
				}
			}
			var shadow error
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && shadow == nil {
					if _, isVar := info.Defs[id].(*types.Var); isVar && params[id.Name] {
						shadow = fmt.Errorf("%s: local %s shadows a parameter of %s", fset.Position(id.Pos()), id.Name, fn.Name.Name)
					}
				}
				return true
			})
			if shadow != nil {
				return nil, shadow
			}
		}
	}
	return &checked{pkg, info, parsed}, nil
}

// alphaEquivalent requires that named differs from unnamed, the same program
// generated without parameter names, only in the names of root parameters.
// The two syntax trees must have the same shape; an identifier must denote
// parameter k of its function in one package exactly when it does in the
// other, and every other identifier must have the same name and denote the
// object declared at the corresponding place (or the same package-level or
// universe object). This does not rely on the rule that chooses the names:
// it catches a parameter that captures a use of another object.
func alphaEquivalent(unnamed, named *checked) error {
	type ref struct {
		param   string // "function/k" for a parameter
		key     string // the object otherwise
		name    string
		pos     token.Pos
		nodeIdx int
	}
	refs := func(c *checked) ([]ref, []string) {
		var nodes []ast.Node
		var shapes []string
		for _, f := range c.files {
			ast.Inspect(f, func(n ast.Node) bool {
				if n != nil {
					nodes = append(nodes, n)
					shapes = append(shapes, fmt.Sprintf("%T", n))
				}
				return true
			})
		}
		index := map[token.Pos]int{} // declaring identifier -> node index
		params := map[types.Object]string{}
		for i, n := range nodes {
			if id, ok := n.(*ast.Ident); ok {
				if obj := c.info.Defs[id]; obj != nil {
					index[obj.Pos()] = i
				}
			}
			if fn, ok := n.(*ast.FuncDecl); ok {
				k := 0
				for _, field := range fn.Type.Params.List {
					for _, name := range field.Names {
						params[c.info.Defs[name]] = fmt.Sprintf("%s/%d", fn.Name.Name, k)
						k++
					}
				}
			}
		}
		var out []ref
		for i, n := range nodes {
			id, ok := n.(*ast.Ident)
			if !ok {
				continue
			}
			obj := c.info.Defs[id]
			if obj == nil {
				obj = c.info.Uses[id]
			}
			r := ref{name: id.Name, pos: id.Pos(), nodeIdx: i}
			switch {
			case obj == nil:
				r.key = "none"
			case params[obj] != "":
				r.param = params[obj]
			case obj.Parent() == types.Universe:
				r.key = "universe " + obj.Name()
			case obj.Parent() == c.pkg.Scope():
				r.key = "package " + obj.Name()
			case obj.Pkg() != c.pkg:
				// An imported object (errors.New): its position belongs to
				// the importer's file set, not to this package's.
				r.key = fmt.Sprintf("%T %s.%s", obj, obj.Pkg().Path(), obj.Name())
			default:
				if at, ok := index[obj.Pos()]; ok {
					r.key = fmt.Sprintf("%T at node %d", obj, at)
				} else {
					r.key = fmt.Sprintf("%T %s", obj, obj.Name())
				}
			}
			out = append(out, r)
		}
		return out, shapes
	}
	a, shapeA := refs(unnamed)
	b, shapeB := refs(named)
	if !slices.Equal(shapeA, shapeB) || len(a) != len(b) {
		return fmt.Errorf("syntax trees differ in shape")
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.param != y.param || x.param == "" && (x.name != y.name || x.key != y.key) {
			return fmt.Errorf("identifier %d: unnamed %q (%s%s) at %v, named %q (%s%s) at %v",
				i, x.name, x.param, x.key, x.pos, y.name, y.param, y.key, y.pos)
		}
	}
	return nil
}

// identifierTokens collects every identifier in the generated Go files.
func identifierTokens(files map[string][]byte) []string {
	set := map[string]bool{}
	for name, data := range files {
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		var s scanner.Scanner
		fset := token.NewFileSet()
		s.Init(fset.AddFile(name, -1, len(data)), data, nil, 0)
		for {
			_, tok, lit := s.Scan()
			if tok == token.EOF {
				break
			}
			if tok == token.IDENT {
				set[lit] = true
			}
		}
	}
	var out []string
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// signatures renders the types of every exported function, without parameter
// names, with types qualified by package-relative names.
func signatures(pkg *types.Package) map[string]string {
	out := map[string]string{}
	qualifier := func(*types.Package) string { return "" }
	for _, name := range pkg.Scope().Names() {
		fn, ok := pkg.Scope().Lookup(name).(*types.Func)
		if !ok || !fn.Exported() {
			continue
		}
		sig := fn.Type().(*types.Signature)
		var params, results []string
		for i := range sig.Params().Len() {
			params = append(params, types.TypeString(sig.Params().At(i).Type(), qualifier))
		}
		for i := range sig.Results().Len() {
			results = append(results, types.TypeString(sig.Results().At(i).Type(), qualifier))
		}
		out[name] = "(" + strings.Join(params, ", ") + ") (" + strings.Join(results, ", ") + ")"
	}
	return out
}

// TestAdversarialParameterNames gives the roots of several programs source
// names drawn from every identifier of their own generated package, every
// keyword and predeclared identifier and some odd strings, each name in every
// parameter position, and requires that each package type-checks with the
// exported signatures of the package generated without names.
func TestAdversarialParameterNames(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks many generated packages")
	}
	odd := []string{"", "_", "__", "x'", "my name", "x₁", "α", "userId", "ID", "id", "v", "n", "j", "f", "v0", "d_", "err_", "b_",
		"state", "data", "b", "next", "len_", "MaxDepth_", "Ü", "\u00e9t\u00e9", "0", "a-b", "init", "main", "errors", "extracted"}
	for name := range predeclared {
		odd = append(odd, name)
	}
	for _, keyword := range strings.Fields(`break case chan const continue default defer else fallthrough for func go goto if
		import interface map package range return select struct switch type var`) {
		odd = append(odd, keyword)
	}
	programs := map[string]*moduleir.Program{
		"scalar":    loadIR(t, filepath.Join(repoRoot(t), "examples/proofs/clamp/clamp.ir.json")),
		"records":   loadIR(t, filepath.Join(repoRoot(t), "testdata/counters.ir.json")),
		"sums":      loadIR(t, filepath.Join(repoRoot(t), "examples/formats/header/header.ir.json")),
		"joins":     loadIR(t, filepath.Join(repoRoot(t), "testdata/reduced.ir.json")),
		"recursive": loadIR(t, filepath.Join(repoRoot(t), "testdata/trees.ir.json")),
		"fold":      loadIR(t, filepath.Join(repoRoot(t), "examples/proofs/adler32/adler32.ir.json")),
		"fold2":     loadIR(t, filepath.Join(repoRoot(t), "examples/proofs/crc16/crc16.ir.json")),
		"own":       paramProgram(t, 3, true, []string{"", "", ""}),
		"plain":     paramProgram(t, 2, false, []string{"", ""}),
		"failing":   foldProgram(t, []string{"", ""}),
		"boolean":   boolProgram(t),
	}
	programs["reversed"] = reversedConstructors(loadIR(t, filepath.Join(repoRoot(t), "testdata/trees.ir.json")))
	for name, base := range programs {
		t.Run(name, func(t *testing.T) {
			for root, names := range base.API.Parameters {
				base.API.Parameters[root] = make([]string, len(names))
			}
			unnamed, err := Generate(clone(t, base), Options{})
			if err != nil {
				t.Fatal(err)
			}
			base0, err := checkPackage(unnamed)
			if err != nil {
				t.Fatal(err)
			}
			want := signatures(base0.pkg)
			pool := slices.Clone(odd)
			pool = append(pool, identifierTokens(unnamed)...)
			slices.Sort(pool)
			pool = slices.Compact(pool)
			var positions [][2]any
			for _, root := range base.Roots {
				for i := range base.API.Parameters[root] {
					positions = append(positions, [2]any{root, i})
				}
			}
			if len(positions) == 0 {
				t.Fatal("no parameters")
			}
			// Round k gives position j the name pool[(k+j) % len(pool)], so
			// every name reaches every position; the last round gives every
			// position the same name.
			for k := range len(pool) + 1 {
				p := clone(t, base)
				for j, pos := range positions {
					name := pool[(k+j)%len(pool)]
					if k == len(pool) {
						name = "same"
					}
					p.API.Parameters[pos[0].(string)][pos[1].(int)] = name
				}
				files, err := Generate(p, Options{})
				if err != nil {
					t.Fatalf("round %d: %v", k, err)
				}
				c, err := checkPackage(files)
				if err != nil {
					t.Fatalf("round %d (%v): %v\n%s", k, p.API.Parameters, err, files["functions.go"])
				}
				if got := signatures(c.pkg); fmt.Sprint(got) != fmt.Sprint(want) {
					t.Fatalf("round %d: signatures %v, want %v", k, got, want)
				}
				if err := alphaEquivalent(base0, c); err != nil {
					t.Fatalf("round %d (%v): %v\n%s", k, p.API.Parameters, err, files["functions.go"])
				}
			}
		})
	}
}

// The alpha-equivalence check catches a parameter that captures a use of
// another object of the same type, which type-checks and shadows no local.
func TestAlphaEquivalenceDetectsCapture(t *testing.T) {
	pkg := func(body string) *checked {
		c, err := checkPackage(map[string][]byte{"functions.go": []byte("package extracted\n\nvar on = true\n\n" + body)})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	unnamed := pkg("func F(v1 bool, v2 bool) bool {\n\treturn v1 && true && on\n}\n")
	for body, ok := range map[string]bool{
		"func F(a bool, b bool) bool {\n\treturn a && true && on\n}\n":       true,
		"func F(true bool, b bool) bool {\n\treturn true && true && on\n}\n": false, // a use of true is captured
		"func F(a bool, on bool) bool {\n\treturn a && true && on\n}\n":      false, // a use of on is captured
		"func F(a bool, b bool) bool {\n\treturn b && true && on\n}\n":       false, // parameter 1 instead of 0
	} {
		if err := alphaEquivalent(unnamed, pkg(body)); (err == nil) != ok {
			t.Errorf("%s: %v", body, err)
		}
	}
}
