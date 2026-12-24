// Package contract holds the agreed shape of every API answer.
//
// Each JSON file is one endpoint's answer, exported from the web app's typed sample data.
// The API serves these files as stub answers until an endpoint is implemented, and the API
// tests check each real answer against its file with SameShape.
package contract

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

//go:embed *.json
var files embed.FS

// File returns one contract file, for example File("daily-report.json").
func File(name string) ([]byte, error) { return files.ReadFile(name) }

// SameShape reports how the JSON in got differs in shape from the contract file. Values may
// differ; keys and types may not.
//
// The shape of a contract file is read generously: a key that is missing from some elements
// of an array is optional, and a value that is null in some elements may be null.
func SameShape(got []byte, file string) error {
	want, err := File(file)
	if err != nil {
		return err
	}
	var wantValue, gotValue any
	if err := json.Unmarshal(want, &wantValue); err != nil {
		return fmt.Errorf("contract file %s: %w", file, err)
	}
	if err := json.Unmarshal(got, &gotValue); err != nil {
		return fmt.Errorf("the answer is not valid JSON: %w", err)
	}
	s := &shape{}
	s.learn(wantValue)
	var problems []string
	s.check(gotValue, "$", &problems)
	if len(problems) > 0 {
		sort.Strings(problems)
		return fmt.Errorf("does not match %s:\n  %s", file, strings.Join(problems, "\n  "))
	}
	return nil
}

// shape is what a contract file allows at one position.
type shape struct {
	kinds    map[string]bool   // "string", "number", "bool", "null", "object", "array"
	fields   map[string]*shape // for objects
	optional map[string]bool   // object keys missing from at least one example
	seen     int               // how many objects were learned at this position
	elem     *shape            // for arrays
}

func kindOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "bool"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	}
	return "unknown"
}

func (s *shape) learn(v any) {
	if s.kinds == nil {
		s.kinds = map[string]bool{}
	}
	s.kinds[kindOf(v)] = true
	switch value := v.(type) {
	case map[string]any:
		if s.fields == nil {
			s.fields = map[string]*shape{}
			s.optional = map[string]bool{}
		}
		for key := range s.fields {
			if _, present := value[key]; !present {
				s.optional[key] = true
			}
		}
		for key, child := range value {
			if s.fields[key] == nil {
				s.fields[key] = &shape{}
				if s.seen > 0 {
					s.optional[key] = true
				}
			}
			s.fields[key].learn(child)
		}
		s.seen++
	case []any:
		if s.elem == nil {
			s.elem = &shape{}
		}
		for _, child := range value {
			s.elem.learn(child)
		}
	}
}

func (s *shape) check(v any, path string, problems *[]string) {
	kind := kindOf(v)
	if !s.kinds[kind] {
		// An empty array in the contract file says nothing about its elements.
		if len(s.kinds) == 0 {
			return
		}
		*problems = append(*problems, fmt.Sprintf("%s: is %s, the contract has %s", path, kind, kindList(s.kinds)))
		return
	}
	switch value := v.(type) {
	case map[string]any:
		for key, child := range value {
			field, known := s.fields[key]
			if !known {
				*problems = append(*problems, fmt.Sprintf("%s.%s: not in the contract", path, key))
				continue
			}
			field.check(child, path+"."+key, problems)
		}
		for key := range s.fields {
			if _, present := value[key]; !present && !s.optional[key] {
				*problems = append(*problems, fmt.Sprintf("%s.%s: missing", path, key))
			}
		}
	case []any:
		if s.elem == nil {
			return
		}
		for i, child := range value {
			s.elem.check(child, fmt.Sprintf("%s[%d]", path, i), problems)
		}
	}
}

func kindList(kinds map[string]bool) string {
	var out []string
	for k := range kinds {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, " or ")
}
