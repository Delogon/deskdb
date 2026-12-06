package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
)

// TestBackgroundConversionUnderConcurrentWriters lets writers run the whole
// time, without any hold, and checks that no write was lost or left behind.
func TestBackgroundConversionUnderConcurrentWriters(t *testing.T) {
	b := startBackground(t, 3000)
	ids := make([]uuid.UUID, 0, 3000)
	rows, err := b.s.pool.Query(context.Background(), `SELECT id FROM `+b.sqlTable())
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var writes int
	var mu sync.Mutex
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				id := ids[(i*37+w*1009)%len(ids)]
				value := strconv.Itoa(1_000_000 + w*100_000 + i)
				if i%5 == 0 {
					b.admin.send(http.MethodPost, url("tables", b.table.ID.String(), "records"),
						api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{b.code.ID.String(): value}}}})
				} else {
					b.admin.send(http.MethodPatch, url("tables", b.table.ID.String(), "records"),
						api.RecordsUpdate{Records: []api.RecordPatch{{ID: id, Values: map[string]any{b.code.ID.String(): value}}}})
				}
				mu.Lock()
				writes++
				mu.Unlock()
			}
		}()
	}
	oldColumn := b.physicalOf(b.code)
	b.start(b.code)
	b.wait(b.code, "done")
	close(stop)
	wg.Wait()
	if writes < 20 {
		t.Fatalf("only %d writes ran during the conversion", writes)
	}
	newColumn := b.physicalOf(b.code)
	if n := b.s.count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %q IS NULL`, b.sqlTable(), newColumn)); n != 0 {
		t.Fatalf("%d rows have no value after the swap", n)
	}
	var written int
	_ = b.s.pool.QueryRow(context.Background(), fmt.Sprintf(`SELECT count(*) FROM %s WHERE %q >= 1000000`, b.sqlTable(), newColumn)).Scan(&written)
	if written == 0 {
		t.Fatal("none of the concurrent writes survived")
	}
	// Rows written before the swap hold their text in the old column, which
	// stays behind as the field in the trash, and the same number in the new.
	if n := b.s.count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s IS NOT NULL AND %q IS DISTINCT FROM %s::bigint`, b.sqlTable(), oldColumn, newColumn, oldColumn)); n != 0 {
		t.Fatalf("%d rows lost a write made during the backfill", n)
	}
}

// TestBackgroundConversionOfOtherTypes runs conversions with a value rewrite
// through the background path.
func TestBackgroundConversionOfOtherTypes(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.BackfillThreshold = 5
		cfg.Limits.JobWorkers = 4
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
	})
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Types")
	table := createTable(admin, base.ID, "Rows")
	day := addField(admin, table.ID, "Day", "text", nil)
	stage := addField(admin, table.ID, "Stage", "singleSelect", map[string]any{
		"options": []map[string]string{{"name": "Open", "color": "#2457e6"}},
	})
	choice := optionIDs(stage)["Open"]
	n := addField(admin, table.ID, "N", "number", map[string]any{"format": "decimal", "precision": 2})
	var inputs []api.RecordInput
	for i := 0; i < 8; i++ {
		v := map[string]any{day.ID.String(): fmt.Sprintf("2024-02-%02d", i+1), n.ID.String(): json.Number(fmt.Sprintf("%d.5", i))}
		if i%2 == 0 {
			v[stage.ID.String()] = choice
		}
		inputs = append(inputs, api.RecordInput{Values: v})
	}
	inputs = append(inputs, api.RecordInput{Values: map[string]any{day.ID.String(): "nonsense"}})
	addRecordsWith(admin, table.ID, inputs)

	b := bigSetup{s: s, admin: admin, ws: ws, table: getTable(admin, table.ID)}
	for _, c := range []struct {
		field  api.Field
		target string
	}{{day, "date"}, {stage, "multiSelect"}, {n, "text"}} {
		p := b.preview(c.field, c.target, nil)
		if !p.Background || p.BlockedReason != "" {
			t.Fatalf("%s: preview = %+v", c.target, p)
		}
		b.confirm(c.field, c.target, nil, p.Token).wantStatus(http.StatusOK)
		b.wait(c.field, "done")
	}
	page := query(admin, table.ID, api.RecordsQuery{})
	var dates, multi, texts, lost int
	for _, r := range page.Records {
		if r.Values[day.ID.String()] != nil {
			dates++
		} else {
			lost++
		}
		if sameJSON(r.Values[stage.ID.String()], []string{choice}) {
			multi++
		}
		if r.Values[n.ID.String()] == "0.50" || r.Values[n.ID.String()] == "3.50" {
			texts++
		}
	}
	if dates != 8 || lost != 1 || multi != 4 || texts != 2 {
		t.Fatalf("converted %d dates (%d lost), %d multi-selects, %d texts", dates, lost, multi, texts)
	}
}
