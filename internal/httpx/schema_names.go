package httpx

import (
	"reflect"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// schemaName names the schema of a type in the API description. The types of
// a page have short names in Go, where the package says what they belong to;
// the description has no packages, so there they are PageDocument, PageBlock
// and so on.
func schemaName(t reflect.Type, hint string) string {
	name := huma.DefaultSchemaNamer(t, hint)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Name() != "" && strings.HasSuffix(t.PkgPath(), "/internal/pages") && !strings.HasPrefix(name, "Page") {
		return "Page" + name
	}
	return name
}
