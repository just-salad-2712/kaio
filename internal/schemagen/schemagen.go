// Package schemagen generates the published JSON Schema for kaio.yaml from
// the Go types in api/v1alpha1 (spec 100 §4.8).
package schemagen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/config"
)

// SchemaID is the published location of the generated schema.
const SchemaID = "https://raw.githubusercontent.com/just-salad-2712/kaio/main/schemas/v1alpha1/platform.json"

// Generate returns the JSON Schema (draft 2020-12) for v1alpha1.Platform.
// apiDir is the source directory of package v1alpha1; its doc comments
// become descriptions.
func Generate(apiDir string) ([]byte, error) {
	docs, err := fieldDocs(apiDir)
	if err != nil {
		return nil, err
	}
	g := &generator{docs: docs, defs: map[string]any{}}
	root := g.object(reflect.TypeFor[v1alpha1.Platform]())
	root["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	root["$id"] = SchemaID
	root["title"] = "KAIO Platform (" + v1alpha1.APIVersion + ")"
	root["$defs"] = g.defs
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		return nil, fmt.Errorf("encode schema: %w", err)
	}
	return buf.Bytes(), nil
}

type generator struct {
	docs map[string]string // "Type" or "Type.Field" -> comment
	defs map[string]any
}

// schemaFor returns the schema of a field type.
func (g *generator) schemaFor(t reflect.Type, tags config.FieldTags) map[string]any {
	if tags.Free {
		return map[string]any{"type": "object", "description": "Helm values (escape hatch); see spec 100 §4.4."}
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		name := t.Name()
		if _, ok := g.defs[name]; !ok {
			g.defs[name] = nil // reserve against recursion
			g.defs[name] = g.object(t)
		}
		ref := map[string]any{"$ref": "#/$defs/" + name}
		if tags.EmptyIsUnset {
			return map[string]any{"anyOf": []any{map[string]any{"type": "object", "maxProperties": 0}, ref}}
		}
		return ref
	case reflect.String:
		s := map[string]any{"type": "string"}
		if len(tags.Enum) > 0 {
			s["enum"] = tags.Enum
		}
		if tags.Required && len(tags.Enum) == 0 {
			s["minLength"] = 1
		}
		if tags.Format != "" {
			pattern, maxLen, desc, ok := config.FormatPattern(tags.Format)
			switch {
			case ok && tags.Required:
				s["pattern"], s["maxLength"] = pattern, maxLen
			case ok:
				// Empty strings mean "unset" and skip format checks.
				s["anyOf"] = []any{
					map[string]any{"const": ""},
					map[string]any{"pattern": pattern, "maxLength": maxLen, "description": desc},
				}
			}
			if tags.Format == "decimal" {
				// Prices may be written as YAML numbers (pattern applies to strings only).
				s["type"] = []any{"string", "number"}
				s["minimum"] = 0
				delete(s, "anyOf")
				s["pattern"], s["maxLength"] = pattern, maxLen
			}
		}
		return s
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int:
		s := map[string]any{"type": "integer"}
		if tags.HasMin {
			s["minimum"] = tags.Min
		}
		if tags.HasMax {
			s["maximum"] = tags.Max
		}
		return s
	case reflect.Slice:
		return map[string]any{"type": "array", "items": g.schemaFor(t.Elem(), config.FieldTags{Enum: tags.Enum, Format: tags.Format})}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": g.schemaFor(t.Elem(), config.FieldTags{Enum: tags.Enum, Format: tags.Format})}
	default:
		panic("schemagen: unsupported kind " + t.Kind().String())
	}
}

func (g *generator) object(t reflect.Type) map[string]any {
	props := map[string]any{}
	required := []string{}
	g.fields(t, props, &required)
	o := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties":           props,
	}
	if len(required) > 0 {
		o["required"] = required
	}
	if d := g.docs[t.Name()]; d != "" {
		o["description"] = d
	}
	return o
}

func (g *generator) fields(t reflect.Type, props map[string]any, required *[]string) {
	for i := range t.NumField() {
		sf := t.Field(i)
		name, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if sf.Anonymous && strings.Contains(opts, "inline") {
			g.fields(sf.Type, props, required)
			continue
		}
		if !sf.IsExported() || name == "" || name == "-" {
			continue
		}
		tags := config.ParseFieldTags(sf.Tag.Get("kaio"))
		s := g.schemaFor(sf.Type, tags)
		if d := g.docs[t.Name()+"."+sf.Name]; d != "" {
			if _, isRef := s["$ref"]; isRef {
				s = map[string]any{"$ref": s["$ref"], "description": d}
			} else {
				s["description"] = d
			}
		}
		props[name] = s
		if tags.Required {
			*required = append(*required, name)
		}
	}
}

// fieldDocs extracts type and field doc comments from the API package.
func fieldDocs(dir string) (map[string]string, error) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	var files []*ast.File
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, n), nil, parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", n, err)
		}
		files = append(files, f)
	}
	out := map[string]string{}
	{
		p, err := doc.NewFromFiles(fset, files, "github.com/just-salad-2712/kaio/api/v1alpha1")
		if err != nil {
			return nil, fmt.Errorf("read docs: %w", err)
		}
		for _, ty := range p.Types {
			out[ty.Name] = clean(ty.Doc)
			for _, spec := range ty.Decl.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok {
					continue
				}
				for _, f := range st.Fields.List {
					if f.Doc == nil {
						continue
					}
					for _, n := range f.Names {
						out[ty.Name+"."+n.Name] = clean(f.Doc.Text())
					}
				}
			}
		}
	}
	return out, nil
}

func clean(s string) string { return strings.Join(strings.Fields(s), " ") }
