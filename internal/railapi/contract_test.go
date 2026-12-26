package railapi

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// The page's types come from api/rail.yaml, so an answer that differs from it
// is a mistake the type checker cannot see. Every call of these tests is
// checked: each field must be described, and each required field must be there.

type object = map[string]any

var contract = sync.OnceValue(func() object {
	body, err := os.ReadFile("../../api/rail.yaml")
	if err != nil {
		panic(err)
	}
	var doc object
	if err := yaml.Unmarshal(body, &doc); err != nil {
		panic(err)
	}
	return doc
})

func in(v any, path ...string) any {
	for _, p := range path {
		v = v.(object)[p]
		if v == nil {
			return nil
		}
	}
	return v
}

var pathParameter = regexp.MustCompile(`\{\w+\}`)

// followsContract compares one answer with its description.
func followsContract(t *testing.T, method, path string, r reply) {
	t.Helper()
	path, _, _ = strings.Cut(path, "?")
	for pattern, item := range in(contract(), "paths").(object) {
		if !regexp.MustCompile("^" + pathParameter.ReplaceAllString(pattern, "[^/]+") + "$").MatchString(path) {
			continue
		}
		operation := in(item, strings.ToLower(method))
		if operation == nil {
			return
		}
		name := fmt.Sprintf("%s %s answers %d", method, pattern, r.status)
		answer := in(operation, "responses", fmt.Sprint(r.status))
		require.NotNil(t, answer, "%s, which api/rail.yaml does not list: %s", name, r.body)
		content := in(resolve(answer), "content")
		if content == nil {
			require.False(t, strings.HasPrefix(r.header.Get("Content-Type"), "application/json"), "%s with JSON that api/rail.yaml does not describe", name)
			return
		}
		schema := in(content, strings.TrimSpace(strings.Split(r.header.Get("Content-Type"), ";")[0]), "schema")
		if schema == nil || strings.HasPrefix(r.header.Get("Content-Type"), "text/") {
			return
		}
		var body any
		require.NoError(t, json.Unmarshal([]byte(r.body), &body), name)
		require.Empty(t, differences("", schema, body), "%s, and it differs from api/rail.yaml: %s", name, r.body)
		return
	}
}

func resolve(v any) object {
	schema := v.(object)
	for schema["$ref"] != nil {
		schema = in(contract(), strings.Split(strings.TrimPrefix(schema["$ref"].(string), "#/"), "/")...).(object)
	}
	return schema
}

// flat joins the parts of an allOf.
func flat(v any) (schema, properties object, required []any) {
	schema, properties = resolve(v), object{}
	for _, part := range append([]any{object{"properties": schema["properties"], "required": schema["required"]}}, list(schema["allOf"])...) {
		p := resolve(part)
		if p["allOf"] != nil {
			_, props, req := flat(p)
			p = object{"properties": props, "required": req}
		}
		if props, ok := p["properties"].(object); ok {
			for k, v := range props {
				properties[k] = v
			}
		}
		required = append(required, list(p["required"])...)
	}
	return schema, properties, required
}

func list(v any) []any { l, _ := v.([]any); return l }

func differences(at string, described, value any) []string {
	schema, properties, required := flat(described)
	if value == nil {
		if schema["nullable"] == true {
			return nil
		}
		return []string{at + " is null"}
	}
	var out []string
	switch v := value.(type) {
	case object:
		if len(properties) == 0 {
			return []string{at + " is an object, but no fields are described"}
		}
		for _, name := range required {
			if _, ok := v[name.(string)]; !ok {
				out = append(out, at+"/"+name.(string)+" is missing")
			}
		}
		for name, field := range v {
			if properties[name] == nil {
				out = append(out, at+"/"+name+" is not described")
				continue
			}
			out = append(out, differences(at+"/"+name, properties[name], field)...)
		}
	case []any:
		if schema["type"] != "array" {
			return []string{at + " is a list"}
		}
		for i, item := range v {
			out = append(out, differences(fmt.Sprintf("%s/%d", at, i), schema["items"], item)...)
		}
	default:
		kind := map[string]string{"string": "string", "bool": "boolean", "float64": "integer"}[fmt.Sprintf("%T", value)]
		if schema["type"] != kind {
			out = append(out, fmt.Sprintf("%s is %v, not of type %v", at, value, schema["type"]))
		}
		if allowed := list(schema["enum"]); allowed != nil && !slices.ContainsFunc(allowed, func(a any) bool { return fmt.Sprint(a) == value }) {
			out = append(out, fmt.Sprintf("%s is %q, which is not listed", at, value))
		}
	}
	return out
}
