package records

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestReduceRollup(t *testing.T) {
	for _, tc := range []struct {
		mode   string
		values []any
		want   string
	}{
		{"sum", []any{json.Number("0.10"), json.Number("0.20"), nil}, "0.30"},
		{"average", []any{json.Number("1"), json.Number("0"), json.Number("0")}, "0.3333333333"},
		{"min", []any{json.Number("-2.75"), json.Number("1.10")}, "-2.75"},
		{"max", []any{json.Number("-2.75"), json.Number("1.10")}, "1.10"},
		{"sum", []any{2, 3}, "5"},
		{"uniqueCount", []any{json.Number("1.0"), json.Number("1.00"), nil}, "1"},
		{"concat", []any{"", nil, "A"}, ", A"},
		{"all", nil, "<nil>"},
		{"any", []any{false, true}, "true"},
	} {
		got, err := reduceRollup(tc.mode, tc.values)
		if err != nil || fmt.Sprint(got) != tc.want {
			t.Errorf("%s: got %v, %v; want %s", tc.mode, got, err, tc.want)
		}
	}
}
