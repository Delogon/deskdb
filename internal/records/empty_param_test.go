package records

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// TestEmptyParamIsTheColumnDefault holds copyReadings to what insertStatement
// does: a reading that does not set a column gets its default there and its
// empty value here, so the two must be the same. A column without a default
// is nullable and gets NULL.
func TestEmptyParamIsTheColumnDefault(t *testing.T) {
	for _, typ := range fieldtypes.NewRegistry().All() {
		if typ.ReadOnly() || typ.IsSystem() || typ.Virtual() {
			continue
		}
		def := typ.ColumnDefinition(nil)
		param, err := typ.Param(nil, json.RawMessage("null"))
		if err != nil {
			t.Errorf("%s: empty value: %v", typ.ID(), err)
			continue
		}
		isNil := param == nil || (reflect.ValueOf(param).Kind() == reflect.Pointer && reflect.ValueOf(param).IsNil())
		_, withDefault, _ := strings.Cut(def, " DEFAULT ")
		switch {
		case withDefault != "" && isNil:
			t.Errorf("%s: column %q has a default, but the empty value is NULL", typ.ID(), def)
		case withDefault == "" && !isNil:
			t.Errorf("%s: column %q has no default, but the empty value is %#v", typ.ID(), def, param)
		}
	}
}
