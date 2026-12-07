package integration

import (
	"net/http"
	"testing"
)

// A summary table is not duplicated: the copy would be a standard table
// holding the summary's reference fields, kept by nobody. The schema-edit
// check refuses it as any change of a summary.
func TestSummaryTableIsNotDuplicated(t *testing.T) {
	f := newSummaryFixture(t)
	made, _ := f.create("hour", "sum")
	before := f.s.count(`SELECT count(*) FROM deskdb.tables WHERE base_id = $1`, f.base.ID)
	f.c.send(http.MethodPost, url("tables", made.ID.String(), "duplicate"), map[string]any{"includeRecords": false}).
		refused(http.StatusConflict, "This is a summary table")
	if after := f.s.count(`SELECT count(*) FROM deskdb.tables WHERE base_id = $1`, f.base.ID); after != before {
		t.Fatalf("tables %d, then %d", before, after)
	}
}
