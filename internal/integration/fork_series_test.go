package integration

// M7 review S2: a fork of a base with time series. A reference field holds the
// id of a record of the base, which the fork changes, whichever table's rows
// load first; a Dedupe time series keeps ids that an ingest of the same
// reading into the copy finds again.

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/backup"
)

func TestForkRewritesReferencesAndKeepsDedupeIdsIngestable(t *testing.T) {
	s, c, ws, base := timeSeriesStart(t)
	ctx := context.Background()
	machines := createTable(c, base.ID, "Machines")
	label := primary(c, machines)
	addRecordsWith(c, machines.ID, []api.RecordInput{
		{Values: map[string]any{label.ID.String(): "pump"}}, {Values: map[string]any{label.ID.String(): "fan"}}})
	withRef := createSeries(c, s, base.ID, "Readings", map[string]any{"dedupe": true, "seriesFields": []map[string]any{
		{"name": "Device", "type": "text"},
		{"name": "Machine", "type": "reference", "options": map[string]any{"tableId": machines.ID}}}})
	machine := fieldNamed(c, withRef.table, "Machine")
	plain := createSeries(c, s, base.ID, "Plain", map[string]any{"dedupe": true})

	refBody := `{"At":"2026-03-01T10:00:00Z","Device":"a","Machine":"pump","Value":1}
{"At":"2026-03-01T10:01:00.250Z","Device":"a","Machine":"fan","Value":2}
{"At":"2026-04-02T08:00:00Z","Device":"b","Machine":"pump","Value":3}
{"At":"2026-04-02T08:00:00Z","Device":"b","Value":4}
`
	plainBody := `{"At":"2026-03-01T10:00:00Z","Device":"x","Value":1}
{"At":"2026-05-01T10:00:00Z","Device":"y","Value":2}
`
	if r := ingestOK(c, withRef, "", ndjson, refBody, nil); r.Written != 4 {
		t.Fatalf("ingest: %+v", r)
	}
	if r := ingestOK(c, plain, "", ndjson, plainBody, nil); r.Written != 2 {
		t.Fatalf("ingest: %+v", r)
	}
	plainIDs := idsOf(query(c, plain.table.ID, api.RecordsQuery{}).Records)

	path, _ := writeArchive(t, s.engine(t.TempDir()), backup.OneBase(base.ID))
	res, err := s.engine(t.TempDir()).Restore(ctx, openArchive(t, path), backup.RestoreOptions{
		Fork: &backup.ForkOptions{Workspace: ws.ID}, TargetSchema: "b_forkseries"})
	if err != nil {
		t.Fatalf("fork: %v", err)
	}
	tables := map[string]api.Table{}
	for _, sum := range listTables(c, res.BaseID) {
		tables[sum.Name] = getTable(c, sum.ID)
	}
	fMachines, fRef, fPlain := tables["Machines"], tables["Readings"], tables["Plain"]

	// Every reference of the copy names a machine of the copy, in every
	// partition the readings are in.
	forkMachines := map[string]bool{}
	for _, r := range query(c, fMachines.ID, api.RecordsQuery{}).Records {
		forkMachines[r.ID.String()] = true
	}
	fMachine := fieldNamed(c, fRef, "Machine")
	refs := 0
	for _, r := range query(c, fRef.ID, api.RecordsQuery{}).Records {
		v, _ := r.Values[fMachine.ID.String()].(string)
		if v == "" {
			continue
		}
		refs++
		if !forkMachines[v] {
			t.Errorf("reading %s refers to %s, not a machine of the fork %v", r.ID, v, forkMachines)
		}
	}
	if refs != 3 {
		t.Fatalf("%d references in the fork, want 3", refs)
	}
	for _, r := range query(c, withRef.table.ID, api.RecordsQuery{}).Records {
		if v, _ := r.Values[machine.ID.String()].(string); v != "" && forkMachines[v] {
			t.Fatalf("the source refers to a machine of the fork")
		}
	}

	// A Dedupe series without references keeps its ids; ingesting the same
	// readings into either copy finds them and adds nothing.
	if got := idsOf(query(c, fPlain.ID, api.RecordsQuery{}).Records); !slices.Equal(got, plainIDs) {
		t.Fatalf("the Dedupe ids changed in the fork: %v, source %v", got, plainIDs)
	}
	asSeries := func(tb api.Table) series {
		out := series{table: tb, time: fieldNamed(c, tb, "At"), device: fieldNamed(c, tb, "Device"), value: fieldNamed(c, tb, "Value")}
		out.schema, out.physical = s.physical(tb.ID)
		return out
	}
	for _, tc := range []struct {
		ts   series
		body string
		want int
	}{{asSeries(fRef), refBody, 4}, {asSeries(fPlain), plainBody, 2}, {withRef, refBody, 4}} {
		ingestOK(c, tc.ts, "", ndjson, tc.body, nil)
		if n := readingCount(s, tc.ts); n != tc.want {
			t.Errorf("%s.%s: %d readings after ingesting the same ones again, want %d", tc.ts.schema, tc.ts.physical, n, tc.want)
		}
	}
}

func idsOf(recs []api.Record) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.ID)
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	return out
}
