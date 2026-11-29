package moduleir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestAPIRecordSchema(t *testing.T) {
	p := validProgram()
	p.Types[0].Constructors = p.Types[0].Constructors[:1]
	p.API.Records["Example.Tree"] = []string{"value"}
	raw, err := json.Marshal(declare(p))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(bytes.NewReader(raw)); err != nil {
		t.Fatal("valid record metadata rejected:", err)
	}
}

func apiProgram() *Program {
	p := validProgram()
	p.Types[0].Constructors = []Constructor{{Name: "Example.Tree.mk", Fields: []string{"UInt32", "UInt32"}}}
	p.API = &APIMetadata{Records: map[string][]string{"Example.Tree": {"left", "right"}}}
	return declare(p)
}

func TestAPIValidation(t *testing.T) {
	for name, change := range map[string]func(*Program){
		"record":             func(*Program) {},
		"empty map":          func(p *Program) { p.API.Records = map[string][]string{} },
		"presentation names": func(p *Program) { p.API.Records["Example.Tree"] = []string{"данные", "value-with punctuation"} },
		"maximum name":       func(p *Program) { p.API.Records["Example.Tree"][0] = strings.Repeat("x", MaxNameBytes) },
		"empty record": func(p *Program) {
			p.Types[0].Constructors[0].Fields = []string{}
			p.API.Records["Example.Tree"] = []string{}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := apiProgram()
			change(p)
			if err := check(p); err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := Decode(bytes.NewReader(raw))
			if err != nil || !reflect.DeepEqual(p, decoded) {
				t.Fatalf("metadata round trip: %v", err)
			}
		})
	}
}

func TestRejectInvalidAPI(t *testing.T) {
	for name, change := range map[string]func(*Program){
		"missing api":     func(p *Program) { p.API = nil },
		"missing records": func(p *Program) { p.API.Records = nil },
		"unknown type":    func(p *Program) { p.API.Records["Missing"] = []string{} },
		"scalar":          func(p *Program) { p.API.Records["UInt32"] = []string{} },
		"sum":             func(p *Program) { p.Types[0].Constructors = validProgram().Types[0].Constructors },
		"nil fields":      func(p *Program) { p.API.Records["Example.Tree"] = nil },
		"short arity":     func(p *Program) { p.API.Records["Example.Tree"] = []string{"left"} },
		"long arity":      func(p *Program) { p.API.Records["Example.Tree"] = []string{"left", "right", "extra"} },
		"empty name":      func(p *Program) { p.API.Records["Example.Tree"][0] = "" },
		"duplicate name":  func(p *Program) { p.API.Records["Example.Tree"][0] = "right" },
		"control name":    func(p *Program) { p.API.Records["Example.Tree"][0] = "line\nfeed" },
		"invalid UTF-8":   func(p *Program) { p.API.Records["Example.Tree"][0] = string([]byte{0xff}) },
		"long name":       func(p *Program) { p.API.Records["Example.Tree"][0] = strings.Repeat("x", MaxNameBytes+1) },
		"map bound": func(p *Program) {
			for i := 0; i < MaxTypes; i++ {
				p.API.Records[fmt.Sprintf("T%d", i)] = []string{}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := apiProgram()
			change(p)
			if err := check(p); err == nil {
				t.Fatal("accepted invalid API metadata")
			}
		})
	}
}

func TestStrictAPIDecode(t *testing.T) {
	raw, err := json.Marshal(apiProgram())
	if err != nil {
		t.Fatal(err)
	}
	const params = `"parameters":{"Example.root":[""]}`
	const valid = `"api":{` + params + `,"records":{"Example.Tree":["left","right"]}}`
	for _, metadata := range []string{
		`"api":null`, `"api":[]`, `"api":{}`, `"api":{` + params + `,"records":null}`,
		`"api":{"records":{"Example.Tree":["left","right"]}}`,
		`"api":{` + params + `,"records":[]}`, `"api":{` + params + `,"other":{}}`, `"api":{` + params + `,"records":{},"extra":0}`,
		`"api":{` + params + `,"records":{},"records":{}}`,
		`"api":{` + params + `,"records":{"Example.Tree":[],"Example.\u0054ree":[]}}`,
		`"api":{` + params + `,"records":{"Example.Tree":null}}`, `"api":{` + params + `,"records":{"Example.Tree":{}}}`,
		`"api":{` + params + `,"records":{"Example.Tree":[null,"right"]}}`,
		`"api":{` + params + `,"records":{"Example.Tree":[7,"right"]}}`,
		`"api":{` + params + `,"records":{"Example.Tree":["same","same"]}}`,
		`"api":{` + params + `,"records":{"Example.Tree":["left"]}}`,
		`"api":{` + params + `,"records":{"Missing":[]}}`,
		// api.parameters
		`"api":{"parameters":null,"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":[],"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":{},"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":{"Example.root":null},"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":{"Example.root":{}},"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":{"Example.root":"x"},"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":{"Example.root":[null]},"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":{"Example.root":[7]},"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":{"Example.root":[]},"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":{"Example.root":["a","b"]},"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":{"Example.root":["\n"]},"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":{"Example.root":[""],"Example.other":[]},"records":{"Example.Tree":["left","right"]}}`,
		`"api":{"parameters":{"Example.root":[""],"Example.root":[""]},"records":{"Example.Tree":["left","right"]}}`,
	} {
		t.Run(metadata, func(t *testing.T) {
			bad := bytes.Replace(raw, []byte(valid), []byte(metadata), 1)
			if bytes.Equal(bad, raw) {
				t.Fatal("test did not mutate metadata")
			}
			if _, err := Decode(bytes.NewReader(bad)); err == nil {
				t.Fatal("accepted malformed API JSON")
			}
		})
	}
	missing := bytes.Replace(raw, []byte(","+valid), nil, 1)
	if _, err := Decode(bytes.NewReader(missing)); err == nil {
		t.Fatal("accepted program without api metadata")
	}
}

func parametersProgram() *Program {
	p := validProgram()
	p.Functions[0].Params = []Param{{ID: 1, Type: "Example.Tree"}, {ID: 2, Type: "UInt32"}}
	p.API.Parameters = map[string][]string{"Example.root": {"value", "limit"}}
	return declare(p)
}

func TestAPIParameters(t *testing.T) {
	for name, names := range map[string][]string{
		"source names":   {"value", "limit"},
		"no names":       {"", ""},
		"one name":       {"", "limit"},
		"repeated names": {"x", "x"},
		"odd names":      {"x'", "my name"},
		"keyword":        {"type", "α₁"},
		"maximum name":   {strings.Repeat("x", MaxNameBytes), ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := parametersProgram()
			p.API.Parameters["Example.root"] = names
			if err := Validate(p); err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := Decode(bytes.NewReader(raw))
			if err != nil || !reflect.DeepEqual(p, decoded) {
				t.Fatalf("metadata round trip: %v", err)
			}
		})
	}
}

func TestRejectInvalidAPIParameters(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*Program)
		want   string
	}{
		"missing map":   {func(p *Program) { p.API.Parameters = nil }, "invalid api.parameters map"},
		"missing root":  {func(p *Program) { delete(p.API.Parameters, "Example.root") }, `api.parameters lacks root "Example.root"`},
		"not a root":    {func(p *Program) { p.API.Parameters["Example.other"] = []string{} }, `api.parameters has entry "Example.other", which is not a root`},
		"nil names":     {func(p *Program) { p.API.Parameters["Example.root"] = nil }, `api.parameters["Example.root"] has 0 names for 2 parameters`},
		"short arity":   {func(p *Program) { p.API.Parameters["Example.root"] = []string{"value"} }, `api.parameters["Example.root"] has 1 names for 2 parameters`},
		"long arity":    {func(p *Program) { p.API.Parameters["Example.root"] = []string{"a", "b", "c"} }, `api.parameters["Example.root"] has 3 names for 2 parameters`},
		"control name":  {func(p *Program) { p.API.Parameters["Example.root"][1] = "line\nfeed" }, `api.parameters["Example.root"][1] is not a valid name: "line\nfeed"`},
		"invalid UTF-8": {func(p *Program) { p.API.Parameters["Example.root"][0] = string([]byte{0xff}) }, `api.parameters["Example.root"][0] is not a valid name`},
		"long name":     {func(p *Program) { p.API.Parameters["Example.root"][0] = strings.Repeat("x", MaxNameBytes+1) }, `api.parameters["Example.root"][0] is not a valid name`},
	} {
		t.Run(name, func(t *testing.T) {
			p := parametersProgram()
			tc.change(p)
			err := Validate(p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// A module IR file of the previous schema, whose api object has no
// parameters, is reported as a stale schema rather than as a shape error.
func TestPreviousSchemaReported(t *testing.T) {
	raw, err := json.Marshal(apiProgram())
	if err != nil {
		t.Fatal(err)
	}
	old := bytes.Replace(raw, []byte(`"schema":"`+Schema+`"`), []byte(`"schema":"lean-go-ir/v24"`), 1)
	old = bytes.Replace(old, []byte(`"parameters":{"Example.root":[""]},`), nil, 1)
	if bytes.Count(old, []byte("parameters")) != 0 || !bytes.Contains(old, []byte(`"lean-go-ir/v24"`)) {
		t.Fatalf("test did not build a v24 document: %s", old)
	}
	_, err = Decode(bytes.NewReader(old))
	want := `unsupported module IR schema "lean-go-ir/v24"; regenerate it with the current lean-go tool (lean-go-ir/v25)`
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

// With several invalid entries the error names the first in key order, every
// time, not the one map iteration happens to reach first.
func TestAPIParametersErrorIsDeterministic(t *testing.T) {
	want := `api.parameters has entry "Example.a", which is not a root`
	for range 200 {
		p := parametersProgram()
		p.API.Parameters["Example.z"] = []string{}
		p.API.Parameters["Example.a"] = []string{}
		p.API.Parameters["Example.m"] = []string{"x"}
		if err := Validate(p); err == nil || err.Error() != want {
			t.Fatalf("got %v, want %q", err, want)
		}
	}
}

// The same holds for api.records.
func TestAPIRecordsErrorIsDeterministic(t *testing.T) {
	want := `api record "Example.A" requires a known single-constructor type`
	for range 200 {
		p := apiProgram()
		p.API.Records["Example.Z"] = []string{}
		p.API.Records["Example.A"] = []string{}
		p.API.Records["Example.M"] = []string{}
		if err := Validate(p); err == nil || err.Error() != want {
			t.Fatalf("got %v, want %q", err, want)
		}
	}
}
