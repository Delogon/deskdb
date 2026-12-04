package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func doc(t *testing.T, s string) obj {
	t.Helper()
	var d obj
	if err := json.Unmarshal([]byte(s), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

const base = `{
 "paths": {
  "/things": {
   "get": {"parameters": [{"name":"sort","in":"query","schema":{"type":"string","enum":["a","b"]}}],
    "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Thing"}}}}}},
   "post": {"requestBody": {"required": true, "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ThingInput"}}}},
    "responses": {"201": {}}}
  }
 },
 "components": {"schemas": {
  "Thing": {"type":"object","properties":{"id":{"type":"string"},"kind":{"type":"string","enum":["x","y"]}}},
  "ThingInput": {"type":"object","required":["name"],"properties":{"name":{"type":"string"},"note":{"type":"string"}}}
 }}}`

func TestCompare(t *testing.T) {
	cases := []struct {
		name, from, to string // to is a replacement applied to base
		want           string // substring of a reported problem; empty means none
	}{
		{"identical", "", "", ""},
		{"removed path", `"/things": {`, `"/other": {`, "path /things was removed"},
		{"removed method", `"post": {"requestBody"`, `"put": {"requestBody"`, "POST /things was removed"},
		{"removed response property", `"id":{"type":"string"},`, ``, "property id was removed"},
		{"removed enum value", `"enum":["x","y"]`, `"enum":["x"]`, "enum value y was removed"},
		{"new required property", `"required":["name"]`, `"required":["name","note"]`, "property note became required"},
		{"new required parameter", `"parameters": [`, `"parameters": [{"name":"must","in":"query","required":true,"schema":{"type":"string"}},`, "new required parameter"},
		{"type change", `"note":{"type":"string"}`, `"note":{"type":"integer"}`, "type changed"},
		{"removed response", `"201": {}`, `"202": {}`, "response 201 was removed"},
		// Additive changes are allowed.
		{"new enum value", `"enum":["x","y"]`, `"enum":["x","y","z"]`, ""},
		{"new optional property", `"id":{"type":"string"},`, `"id":{"type":"string"},"extra":{"type":"string"},`, ""},
		{"new response property", `"kind":{"type":"string","enum":["x","y"]}`, `"kind":{"type":"string","enum":["x","y"]},"added":{"type":"string"}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := base
			if tc.from != "" {
				if !strings.Contains(base, tc.from) {
					t.Fatalf("the base lacks %q", tc.from)
				}
				next = strings.Replace(base, tc.from, tc.to, 1)
			}
			got := Compare(doc(t, base), doc(t, next))
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("unexpected problems: %v", got)
				}
				return
			}
			if !strings.Contains(strings.Join(got, "\n"), tc.want) {
				t.Fatalf("problems %v, want one containing %q", got, tc.want)
			}
		})
	}
}

func TestCompareHandlesRecursiveSchemas(t *testing.T) {
	d := `{"paths":{"/t":{"get":{"responses":{"200":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Node"}}}}}}}},
	 "components":{"schemas":{"Node":{"type":"object","properties":{"child":{"$ref":"#/components/schemas/Node"}}}}}}`
	if got := Compare(doc(t, d), doc(t, d)); len(got) != 0 {
		t.Fatal(got)
	}
}
