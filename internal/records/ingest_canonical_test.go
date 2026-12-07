package records

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

// M7 review C9: a reading of a batch keeps its values in canonical JSON only
// where they are used: all of them for per-record history, the series fields
// for the ids of a Dedupe table, none otherwise.
func TestIngestPrepareKeepsCanonicalValuesOnlyWhereNeeded(t *testing.T) {
	svc, tbl := testService(t)
	values := map[string]any{
		nameID.String():   json.RawMessage(`"Pump"`),
		priceID.String():  json.RawMessage(`3`),
		statusID.String(): json.RawMessage(`"` + doneID + `"`),
	}
	keys := func(history, dedupe bool) map[uuid.UUID]bool {
		t.Helper()
		x := tbl
		x.Storage.HistoryPerRecord, x.Storage.Dedupe = history, dedupe
		if dedupe {
			x.Storage.SeriesFieldIDs = []uuid.UUID{statusID}
		}
		r, err := svc.IngestPrepare(x, values)
		if err != nil {
			t.Fatal(err)
		}
		out := map[uuid.UUID]bool{}
		for id := range r.p.canonical {
			out[id] = true
		}
		return out
	}
	if got := keys(false, false); len(got) != 0 {
		t.Errorf("no history, no dedupe: %v", got)
	}
	if got := keys(false, true); len(got) != 1 || !got[statusID] {
		t.Errorf("dedupe: %v, want the series field only", got)
	}
	if got := keys(true, false); !got[nameID] || !got[priceID] || !got[statusID] {
		t.Errorf("per-record history: %v, want every value", got)
	}
}
