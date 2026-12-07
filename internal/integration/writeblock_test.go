package integration

// M7 wave 3 contract: a table with a write block (a conversion running) can
// be read but not changed.

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/tables"
)

func TestWriteBlockedTableIsReadOnly(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Plant")
	table := createTable(ada, base.ID, "Readings")
	table = getTable(ada, table.ID)
	name := primary(ada, table)
	recs := addRecordsWith(ada, table.ID, []api.RecordInput{{Values: map[string]any{name.ID.String(): "one"}}})

	block := func(b *tables.WriteBlock) {
		t.Helper()
		ctx := context.Background()
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := s.app.Tables.SetWriteBlock(ctx, tx, table.ID, b); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	block(&tables.WriteBlock{Reason: tables.WriteBlockConvert, JobID: uuid.New()})

	ada.send(http.MethodPost, url("tables", table.ID.String(), "records"),
		api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{name.ID.String(): "two"}}}}).wantStatus(http.StatusConflict)
	ada.send(http.MethodPatch, url("tables", table.ID.String(), "records"),
		api.RecordsUpdate{Records: []api.RecordPatch{{ID: recs[0].ID, Values: map[string]any{name.ID.String(): "changed"}}}}).wantStatus(http.StatusConflict)
	ada.send(http.MethodPost, url("tables", table.ID.String(), "fields"), map[string]any{"name": "Extra", "type": "text"}).wantStatus(http.StatusConflict)
	ada.ok(http.MethodPost, url("tables", table.ID.String(), "records", "query"), api.RecordsQuery{}, nil)

	block(nil)
	addRecordsWith(ada, table.ID, []api.RecordInput{{Values: map[string]any{name.ID.String(): "two"}}})
}
