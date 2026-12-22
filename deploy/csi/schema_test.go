package csi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"testing"
)

// node is the part of OpenAPI v2 that testdata/extract_schema.py keeps.
type node struct {
	Type       string           `json:"type"`
	Format     string           `json:"format"`
	Properties map[string]*node `json:"properties"`
	Required   []string         `json:"required"`
	Items      *node            `json:"items"`
	Additional *node            `json:"additionalProperties"`
	Ref        string           `json:"$ref"`
	Enum       []any            `json:"enum"`
}

type schemas struct {
	Source       string            `json:"source"`
	SourceSHA256 string            `json:"source_sha256"`
	License      string            `json:"license"`
	Changes      string            `json:"changes"`
	Kinds        map[string]string `json:"kinds"`
	Definitions  map[string]*node  `json:"definitions"`
}

func loadSchemas(t *testing.T) *schemas {
	t.Helper()
	raw, err := os.ReadFile("testdata/k8s-schema.json")
	if err != nil {
		t.Fatal(err)
	}
	s := &schemas{}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields() // a keyword that check does not know would be ignored
	if err := d.Decode(s); err != nil {
		t.Fatal(err)
	}
	return s
}

// object checks a whole object by its apiVersion and kind.
func (s *schemas) object(o map[string]any) []string {
	kind := fmt.Sprint(o["apiVersion"], " ", o["kind"])
	name, ok := s.Kinds[kind]
	if !ok {
		return []string{kind + ": no schema is pinned for it"}
	}
	return s.check(s.Definitions[name], o, "")
}

// check returns what is wrong with v. A field that the schema does not name is
// wrong: the API server would drop it.
func (s *schemas) check(n *node, v any, path string) (bad []string) {
	if n.Ref != "" {
		d, ok := s.Definitions[n.Ref]
		if !ok {
			return []string{path + ": no definition " + n.Ref}
		}
		return s.check(d, v, path)
	}
	wrong := func() []string { return []string{fmt.Sprintf("%s: %v (%T) is no %s", path, v, v, n.Type)} }
	if len(n.Enum) != 0 && !slices.Contains(n.Enum, v) {
		return []string{fmt.Sprintf("%s: %v is not allowed", path, v)}
	}
	switch n.Type {
	case "string":
		_, text := v.(string)
		_, number := v.(float64)
		if !text && (n.Format != "int-or-string" || !number) {
			return wrong()
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return wrong()
		}
	case "integer":
		if f, ok := v.(float64); !ok || f != float64(int64(f)) {
			return wrong()
		}
	case "number":
		if _, ok := v.(float64); !ok {
			return wrong()
		}
	case "array":
		list, ok := v.([]any)
		if !ok {
			return wrong()
		}
		for i, x := range list {
			bad = append(bad, s.check(n.Items, x, fmt.Sprintf("%s[%d]", path, i))...)
		}
	case "object", "":
		m, ok := v.(map[string]any)
		if !ok {
			return wrong()
		}
		for _, k := range n.Required {
			if _, ok := m[k]; !ok {
				bad = append(bad, path+"."+k+": missing")
			}
		}
		for _, k := range slices.Sorted(maps.Keys(m)) {
			switch p := n.Properties[k]; {
			case p != nil:
				bad = append(bad, s.check(p, m[k], path+"."+k)...)
			case n.Additional != nil:
				bad = append(bad, s.check(n.Additional, m[k], path+"."+k)...)
			default:
				bad = append(bad, path+"."+k+": unknown field")
			}
		}
	default:
		return []string{path + ": schema type " + n.Type}
	}
	return bad
}

// The checker itself: it must refuse what an API server would.
func TestSchemaCheck(t *testing.T) {
	s := loadSchemas(t)
	if s.License != "Apache-2.0" || len(s.SourceSHA256) != 64 || s.Changes == "" {
		t.Errorf("origin of the schemas: %+v", s.Source)
	}
	if _, err := os.Stat("testdata/LICENSE-kubernetes"); err != nil {
		t.Error(err)
	}
	for _, c := range []struct {
		object string
		bad    int
	}{
		{`{"apiVersion":"v1","kind":"ServiceAccount","metadata":{"name":"a"},"automountServiceAccountToken":false}`, 0},
		{`{"apiVersion":"v1","kind":"ServiceAccount","automountServiceAccountToken":"false"}`, 1},
		{`{"apiVersion":"v1","kind":"ServiceAccount","automountToken":false}`, 1},
		{`{"apiVersion":"v1","kind":"ServiceAccount","metadata":{"labels":{"a":1}}}`, 1},
		{`{"apiVersion":"v1","kind":"Secret"}`, 1},
		{`{"apiVersion":"apps/v1","kind":"DaemonSet","spec":{"template":{"spec":{"containers":[{"image":"x"}]}}}}`, 2}, // selector, name
		{`{"apiVersion":"apps/v1","kind":"Deployment","spec":{"replicas":1.5,"selector":{},"template":{}}}`, 1},
		{`{"apiVersion":"storage.k8s.io/v1","kind":"CSIDriver"}`, 1},
	} {
		var o map[string]any
		if err := json.Unmarshal([]byte(c.object), &o); err != nil {
			t.Fatal(err)
		}
		if bad := s.object(o); len(bad) != c.bad {
			t.Errorf("%s: %q", c.object, bad)
		}
	}
}
