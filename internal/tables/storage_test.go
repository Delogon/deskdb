package tables

import (
	"testing"

	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// The system columns of a table are the same DDL as before they had one
// source: dumps and backups stay comparable.
func TestSystemColumnsDDLKeepsItsText(t *testing.T) {
	standard := `"id" uuid PRIMARY KEY DEFAULT uuidv7(),
	"created_at" timestamptz NOT NULL DEFAULT now(),
	"created_by" uuid,
	"updated_at" timestamptz NOT NULL DEFAULT now(),
	"updated_by" uuid`
	series := `"id" uuid PRIMARY KEY,
	"created_at" timestamptz NOT NULL DEFAULT now(),
	"created_by" uuid,
	"updated_at" timestamptz NOT NULL DEFAULT now(),
	"updated_by" uuid`
	for kind, want := range map[StorageKind]string{StorageStandard: standard, StorageSummary: standard, StorageTimeSeries: series} {
		if got := systemColumnsDDL(kind); got != want {
			t.Errorf("%s: %q", kind, got)
		}
	}
	if got := TouchTriggerSQL("b_s", "t_p"); got != `CREATE TRIGGER touch_updated BEFORE UPDATE ON "b_s"."t_p" FOR EACH ROW EXECUTE FUNCTION deskdb.touch_updated()` {
		t.Errorf("trigger: %q", got)
	}
}

// The API's readOnly comes from the registry and stays what it was: the
// computed and system types, and not an attachment (set by an upload).
func TestFieldReadOnlyFromTheRegistry(t *testing.T) {
	want := map[fieldtypes.ID]bool{
		fieldtypes.AutoNumber: true, fieldtypes.CreatedTime: true, fieldtypes.LastModifiedTime: true,
		fieldtypes.CreatedBy: true, fieldtypes.LastModifiedBy: true,
		fieldtypes.Lookup: true, fieldtypes.Rollup: true, fieldtypes.Formula: true,
	}
	for _, typ := range fieldtypes.NewRegistry().All() {
		if got := (Field{Type: typ.ID()}).IsReadOnly(); got != want[typ.ID()] {
			t.Errorf("%s: read-only %v", typ.ID(), got)
		}
	}
}

// One rule table says what a time series refuses, for a new field and for a
// conversion alike.
func TestTimeSeriesFieldBlockers(t *testing.T) {
	kinds := func(typ fieldtypes.ID, unique bool) []string {
		var out []string
		for _, b := range TimeSeriesFieldBlockers(typ, unique) {
			out = append(out, b.Kind)
		}
		return out
	}
	if got := kinds(fieldtypes.AutoNumber, true); len(got) != 2 || got[0] != "auto_number_field" || got[1] != "unique_field" {
		t.Fatalf("auto number, unique: %v", got)
	}
	if got := kinds(fieldtypes.Rollup, false); len(got) != 1 || got[0] != "lookup_field" {
		t.Fatalf("rollup: %v", got)
	}
	if got := kinds(fieldtypes.Text, false); len(got) != 0 {
		t.Fatalf("text: %v", got)
	}
	if err := refuseOnTimeSeries(fieldtypes.Link, false); err == nil {
		t.Fatal("a link field is allowed on a time series")
	}
}
