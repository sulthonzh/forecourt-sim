// Package jsonschema validates documents against the small JSON Schema
// subset that contracts/v1 uses (draft 2020-12 keywords only). Anything
// outside the subset is an error at load time.
package jsonschema

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

var allowed = map[string]bool{
	"$defs": true, "$ref": true, "type": true, "enum": true, "const": true,
	"pattern": true, "minLength": true, "maxLength": true, "minimum": true,
	"maximum": true, "items": true, "minItems": true, "required": true,
	"properties": true, "additionalProperties": true, "title": true,
	"description": true, "$schema": true, "$id": true,
}

// Compile checks that schema uses only supported keywords with
// well-formed values. It walks $defs, properties and items recursively.
func Compile(schema map[string]any) error { return compile(schema) }

func compile(schema map[string]any) error {
	for k, val := range schema {
		if !allowed[k] {
			return fmt.Errorf("unsupported schema keyword %q", k)
		}
		switch k {
		case "$defs", "properties":
			m, ok := val.(map[string]any)
			if !ok {
				return fmt.Errorf("keyword %q wants an object", k)
			}
			for name, sub := range m {
				sm, ok := sub.(map[string]any)
				if !ok {
					return fmt.Errorf("%s.%s wants a schema object", k, name)
				}
				if err := compile(sm); err != nil {
					return fmt.Errorf("%s.%s: %w", k, name, err)
				}
			}
		case "items":
			m, ok := val.(map[string]any)
			if !ok {
				return fmt.Errorf("keyword %q wants a schema object", k)
			}
			if err := compile(m); err != nil {
				return fmt.Errorf("items: %w", err)
			}
		case "additionalProperties":
			b, ok := val.(bool)
			if !ok || b {
				return fmt.Errorf("additionalProperties supports only false")
			}
		case "$ref", "type", "pattern":
			if _, ok := val.(string); !ok {
				return fmt.Errorf("keyword %q wants a string", k)
			}
		case "required":
			arr, ok := val.([]any)
			if !ok {
				return fmt.Errorf("keyword %q wants an array of strings", k)
			}
			for _, e := range arr {
				if _, ok := e.(string); !ok {
					return fmt.Errorf("required wants strings")
				}
			}
		case "enum":
			if _, ok := val.([]any); !ok {
				return fmt.Errorf("keyword %q wants an array", k)
			}
		case "minLength", "maxLength", "minItems", "minimum", "maximum":
			if _, ok := toFloat(val); !ok {
				return fmt.Errorf("keyword %q wants a number", k)
			}
		case "const", "title", "description", "$schema", "$id":
			// any JSON value / ignored
		}
	}
	return nil
}

// Set holds parsed schema documents for cross file $ref resolution.
type Set struct {
	docs map[string]map[string]any
}

// NewSet returns an empty document set.
func NewSet() *Set { return &Set{docs: map[string]map[string]any{}} }

// Add parses one document and checks it against the supported subset.
func (s *Set) Add(name string, raw []byte) error {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("document %s: %w", name, err)
	}
	if err := compile(doc); err != nil {
		return fmt.Errorf("document %s: %w", name, err)
	}
	s.docs[name] = doc
	return nil
}

// UniqueDef finds the one document whose $defs carry name; it errors
// when the name is defined in two files (a dispatch table then cannot
// resolve it) or in none.
func (s *Set) UniqueDef(name string) (string, map[string]any, error) {
	var found string
	var schema map[string]any
	for f, doc := range s.docs {
		defs, _ := doc["$defs"].(map[string]any)
		if def, ok := defs[name].(map[string]any); ok {
			if found != "" {
				return "", nil, fmt.Errorf("def %q defined in both %s and %s", name, found, f)
			}
			found, schema = f, def
		}
	}
	if found == "" {
		return "", nil, fmt.Errorf("def %q not found", name)
	}
	return found, schema, nil
}

// ValidateAt validates v against "file.json#/$defs/name".
func (s *Set) ValidateAt(ref string, v any) []string {
	file, defName, err := parseRef(ref)
	if err != nil {
		return []string{err.Error()}
	}
	if file == "" {
		return []string{fmt.Sprintf("ref %q names no document", ref)}
	}
	doc := s.docs[file]
	if doc == nil {
		return []string{fmt.Sprintf("document %s is not loaded", file)}
	}
	defs, _ := doc["$defs"].(map[string]any)
	target, _ := defs[defName].(map[string]any)
	if target == nil {
		return []string{fmt.Sprintf("document %s has no $defs entry %q", file, defName)}
	}
	return validate(doc, target, s, v, "", 0)
}

// ValidateSchema validates v against an inline schema; set resolves
// cross file refs. Relative refs resolve inside schema itself.
func ValidateSchema(schema map[string]any, set *Set, v any) []string {
	if err := compile(schema); err != nil {
		return []string{err.Error()}
	}
	return validate(schema, schema, set, v, "", 0)
}

func parseRef(ref string) (file, defName string, err error) {
	parts := strings.SplitN(ref, "#", 2)
	if len(parts) != 2 {
		return "", "", fmt.Errorf("ref %q has no fragment", ref)
	}
	file = parts[0]
	frag := parts[1]
	if !strings.HasPrefix(frag, "/$defs/") {
		return "", "", fmt.Errorf("ref %q is not /$defs/<name>", ref)
	}
	defName = strings.TrimPrefix(frag, "/$defs/")
	if defName == "" || strings.Contains(defName, "/") {
		return "", "", fmt.Errorf("ref %q is not /$defs/<name>", ref)
	}
	return file, defName, nil
}

func validate(doc, schema map[string]any, set *Set, v any, path string, depth int) []string {
	if schema == nil {
		return nil
	}
	var errs []string
	fail := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		if path != "" {
			msg = path + ": " + msg
		}
		errs = append(errs, msg)
	}
	if depth > 32 {
		fail("schema depth exceeded (ref cycle)")
		return errs
	}
	if ref, ok := schema["$ref"].(string); ok {
		file, defName, err := parseRef(ref)
		if err != nil {
			fail("%v", err)
			return errs
		}
		target, nextDoc := map[string]any(nil), map[string]any(nil)
		if file == "" {
			nextDoc = doc
			defs, _ := doc["$defs"].(map[string]any)
			target, _ = defs[defName].(map[string]any)
		} else {
			if set == nil {
				fail("$ref %q needs loaded documents", ref)
				return errs
			}
			nextDoc = set.docs[file]
			if nextDoc == nil {
				fail("document %s is not loaded", file)
				return errs
			}
			defs, _ := nextDoc["$defs"].(map[string]any)
			target, _ = defs[defName].(map[string]any)
		}
		if target == nil {
			fail("ref %q resolves to nothing", ref)
			return errs
		}
		errs = append(errs, validate(nextDoc, target, set, v, path, depth+1)...)
		return errs
	}
	if t, ok := schema["type"].(string); ok && !checkType(t, v) {
		fail("value is not of type %s", t)
		return errs
	}
	if c, ok := schema["const"]; ok && !equalJSON(c, v) {
		fail("value does not equal const")
	}
	if en, ok := schema["enum"].([]any); ok && !containsJSON(en, v) {
		fail("value is not in enum")
	}
	if s, ok := v.(string); ok {
		if p, ok := schema["pattern"].(string); ok {
			re, cerr := regexp.Compile(p)
			if cerr != nil {
				fail("pattern does not compile: %v", cerr)
			} else if !re.MatchString(s) {
				fail("string does not match pattern %s", p)
			}
		}
		if n, ok := schema["minLength"]; ok {
			f, _ := toFloat(n)
			if utf8.RuneCountInString(s) < int(f) {
				fail("string is shorter than minLength %v", n)
			}
		}
		if n, ok := schema["maxLength"]; ok {
			f, _ := toFloat(n)
			if utf8.RuneCountInString(s) > int(f) {
				fail("string is longer than maxLength %v", n)
			}
		}
	}
	if f, ok := toFloat(v); ok {
		if n, ok := schema["minimum"]; ok {
			mf, _ := toFloat(n)
			if f < mf {
				fail("value %v is below minimum %v", v, n)
			}
		}
		if n, ok := schema["maximum"]; ok {
			mf, _ := toFloat(n)
			if f > mf {
				fail("value %v is above maximum %v", v, n)
			}
		}
	}
	switch tv := v.(type) {
	case []any:
		if n, ok := schema["minItems"]; ok {
			mf, _ := toFloat(n)
			if len(tv) < int(mf) {
				fail("array has fewer than minItems %v", n)
			}
		}
		if it, ok := schema["items"].(map[string]any); ok {
			for i, el := range tv {
				errs = append(errs, validate(doc, it, set, el, fmt.Sprintf("%s[%d]", path, i), depth+1)...)
			}
		}
	case map[string]any:
		if req, ok := schema["required"].([]any); ok {
			for _, r := range req {
				name, _ := r.(string)
				if _, present := tv[name]; !present {
					fail("missing required property %q", name)
				}
			}
		}
		props, _ := schema["properties"].(map[string]any)
		for pk, pv := range props {
			child, present := tv[pk]
			if !present {
				continue
			}
			pm, ok := pv.(map[string]any)
			if !ok {
				continue
			}
			key := pk
			if path != "" {
				key = path + "." + pk
			}
			errs = append(errs, validate(doc, pm, set, child, key, depth+1)...)
		}
		if ap, ok := schema["additionalProperties"].(bool); ok && !ap {
			for k := range tv {
				if _, declared := props[k]; !declared {
					fail("additional property %q not allowed (additionalProperties false)", k)
				}
			}
		}
	}
	return errs
}

func checkType(t string, v any) bool {
	switch t {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "integer":
		f, ok := toFloat(v)
		return ok && f == math.Trunc(f)
	case "number":
		_, ok := toFloat(v)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	}
	return false
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func equalJSON(a, b any) bool {
	ab, aerr := json.Marshal(a)
	bb, berr := json.Marshal(b)
	return aerr == nil && berr == nil && string(ab) == string(bb)
}

func containsJSON(list []any, v any) bool {
	for _, e := range list {
		if equalJSON(e, v) {
			return true
		}
	}
	return false
}
