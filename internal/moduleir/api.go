package moduleir

import (
	"fmt"
	"maps"
	"slices"
)

// checkAPIShape checks the JSON types of the api object: exactly the keys
// parameters and records, each an object of arrays of strings. Validate
// checks the contents.
func checkAPIShape(value any) error {
	api, ok := value.(map[string]any)
	if !ok || len(api) != 2 {
		return fmt.Errorf("api must contain exactly parameters and records")
	}
	for _, section := range []string{"parameters", "records"} {
		entries, ok := api[section].(map[string]any)
		if !ok {
			return fmt.Errorf("api.%s must be an object", section)
		}
		for name, value := range entries {
			names, ok := value.([]any)
			if !ok {
				return fmt.Errorf("api.%s[%q] must be an array", section, name)
			}
			for _, entry := range names {
				if _, ok := entry.(string); !ok {
					return fmt.Errorf("api.%s[%q] entries must be strings", section, name)
				}
			}
		}
	}
	return nil
}

func (v *validator) validateAPI(p *Program) error {
	if p.API == nil || p.API.Records == nil || len(p.API.Records) > MaxTypes {
		return fmt.Errorf("invalid api.records map")
	}
	for _, name := range slices.Sorted(maps.Keys(p.API.Records)) {
		fields := p.API.Records[name]
		constructors, exists := v.types[name]
		if !exists || len(constructors) != 1 {
			return fmt.Errorf("api record %q requires a known single-constructor type", name)
		}
		if fields == nil || len(fields) != len(constructors[0].Fields) {
			return fmt.Errorf("api record %q field arity mismatch", name)
		}
		seen := map[string]bool{}
		for _, field := range fields {
			if !validName(field) || seen[field] {
				return fmt.Errorf("api record %q has invalid or duplicate field %q", name, field)
			}
			seen[field] = true
		}
	}
	return nil
}

// validateParameters requires api.parameters to map exactly the roots, each
// to one name per parameter of the root function, in order. A name is ""
// (the source has no usable name) or a valid name. Names may repeat: they are
// presentation hints, and the emitters decide which ones they can use. It
// runs once the roots are known to be declared functions.
func (v *validator) validateParameters(p *Program) error {
	if p.API.Parameters == nil {
		return fmt.Errorf("invalid api.parameters map")
	}
	roots := RootNames(p)
	for _, name := range slices.Sorted(maps.Keys(p.API.Parameters)) {
		if !slices.Contains(roots, name) {
			return fmt.Errorf("api.parameters has entry %q, which is not a root", name)
		}
	}
	for _, root := range roots {
		names, listed := p.API.Parameters[root]
		if !listed {
			return fmt.Errorf("api.parameters lacks root %q", root)
		}
		params := v.functions[root].Params
		if names == nil || len(names) != len(params) {
			return fmt.Errorf("api.parameters[%q] has %d names for %d parameters", root, len(names), len(params))
		}
		for i, name := range names {
			if name != "" && !validName(name) {
				return fmt.Errorf("api.parameters[%q][%d] is not a valid name: %q", root, i, name)
			}
		}
	}
	return nil
}
