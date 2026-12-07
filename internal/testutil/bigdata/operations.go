package bigdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strconv"

	"github.com/Delogon/deskdb/internal/api"
)

// ----------------------------------------------------------- the operations

func (h *Harness) tablePath(suffix string) string { return "/api/v1/tables/" + h.main.ID + suffix }

func (h *Harness) query(ctx context.Context, q map[string]any) (answer, error) {
	if _, ok := q["limit"]; !ok {
		q["limit"] = h.opt.PageSize
	}
	return h.call(ctx, http.MethodPost, h.tablePath("/records/query"), q)
}

func (h *Harness) operations() []op {
	var ops []op
	add := func(o op) { ops = append(ops, o) }
	listing := func(name, detail string, q map[string]any) op {
		return op{name: name, detail: detail, run: func(ctx context.Context) (int64, error) {
			a, err := h.query(ctx, maps.Clone(q))
			return a.bytes, err
		}}
	}

	// Lists: the first page and a page in the middle, for the default order
	// and for three sorts. The middle page continues after a cursor made from
	// the data (SortPlan.Cursor), the way a client that scrolled halfway has.
	add(listing("list/default/first", "first page, default order", map[string]any{}))
	if mid := h.defaultMiddleCursor(); mid != "" {
		add(listing("list/default/deep", "page at the middle of the table, default order", map[string]any{"cursor": mid}))
	}
	for _, s := range h.m.Plan.Sorts {
		sorts := []map[string]string{{"fieldId": s.FieldID, "direction": s.Direction}}
		add(listing("list/"+s.Name+"/first", "first page sorted by "+s.Name, map[string]any{"sorts": sorts}))
		if s.Cursor != "" {
			add(listing("list/"+s.Name+"/deep", "page at the middle of the table sorted by "+s.Name, map[string]any{"sorts": sorts, "cursor": s.Cursor}))
		}
	}
	for _, f := range h.m.Plan.Filters {
		add(listing("filter/"+f.Name, "first page, filter matching "+f.Selectivity, map[string]any{"filter": f.Filter}))
	}
	add(op{name: "count/all", detail: "total of the table (includeCount)", run: func(ctx context.Context) (int64, error) {
		a, err := h.query(ctx, map[string]any{"limit": 1, "includeCount": true})
		return a.bytes, err
	}})
	for _, f := range h.m.Plan.Filters {
		add(op{name: "count/" + f.Name, detail: "total under a filter matching " + f.Selectivity, run: func(ctx context.Context) (int64, error) {
			a, err := h.query(ctx, map[string]any{"limit": 1, "includeCount": true, "filter": f.Filter})
			return a.bytes, err
		}})
	}
	for _, s := range h.m.Plan.Searches {
		text := s.Text
		add(op{name: "search/table/" + s.Name, detail: "search of the table's grid for " + strconv.Quote(text), run: func(ctx context.Context) (int64, error) {
			a, err := h.query(ctx, map[string]any{"search": text})
			return a.bytes, err
		}})
		add(op{name: "search/base/" + s.Name, detail: "search of the base for " + strconv.Quote(text), run: func(ctx context.Context) (int64, error) {
			a, err := h.call(ctx, http.MethodGet, "/api/v1/bases/"+h.m.BaseID+"/search?limit=20&q="+url.QueryEscape(text), nil)
			return a.bytes, err
		}})
	}
	add(op{name: "aggregate/groups", detail: "records grouped by a select, one field summed", run: func(ctx context.Context) (int64, error) {
		a, err := h.call(ctx, http.MethodPost, h.tablePath("/records/groups"), map[string]any{
			"groupFields": h.m.Plan.GroupFields, "summaryFields": h.m.Plan.SummaryFields,
		})
		return a.bytes, err
	}})
	add(op{name: "aggregate/summary", detail: "column summary of the grid's footer", run: func(ctx context.Context) (int64, error) {
		a, err := h.call(ctx, http.MethodPost, h.tablePath("/records/summaries"), map[string]any{"columns": h.m.Plan.Summary})
		return a.bytes, err
	}})

	// Writes. The harness changes only the records it made itself and removes
	// them again.
	add(op{name: "write/insert", detail: "one record", run: func(ctx context.Context) (int64, error) {
		ids, n, err := h.insert(ctx, 1)
		h.keep(ids)
		return n, err
	}})
	add(op{name: "write/insert batch", detail: "500 records in one request", run: func(ctx context.Context) (int64, error) {
		ids, n, err := h.insert(ctx, 500)
		h.keep(ids)
		return n, err
	}})
	add(op{name: "write/update", detail: "one record", run: func(ctx context.Context) (int64, error) {
		return h.update(ctx, 1)
	}})
	add(op{name: "write/update batch", detail: "100 records in one request", run: func(ctx context.Context) (int64, error) {
		return h.update(ctx, 100)
	}})
	add(op{name: "write/delete", detail: "one record (to the trash)", run: func(ctx context.Context) (int64, error) {
		return h.delete(ctx, 1)
	}})
	add(op{name: "write/delete batch", detail: "all records the harness made", once: true, run: func(ctx context.Context) (int64, error) {
		return h.delete(ctx, -1)
	}})

	if h.m.Plan.ByID != "" {
		add(op{name: "record/by id", detail: "one record, by its id", run: func(ctx context.Context) (int64, error) {
			a, err := h.call(ctx, http.MethodGet, h.tablePath("/records/"+h.m.Plan.ByID), nil)
			return a.bytes, err
		}})
	}

	add(op{name: "export/csv", detail: "the whole table as CSV", once: true, run: func(ctx context.Context) (int64, error) {
		a, err := h.send(ctx, request{method: http.MethodPost, path: h.tablePath("/export"), body: map[string]any{"format": "csv"}, discard: true})
		return a.bytes, err
	}})
	// The operations of M7 that leave the table as it is.
	for _, o := range h.m7Ops() {
		add(o)
	}
	add(op{name: "snapshot/take", detail: "a snapshot of the base, until it is done", once: true, locks: true, run: h.snapshot})
	add(op{name: "backup/run", detail: "an instance backup through the admin API, until it is done", once: true, locks: true, run: h.backup})
	if h.opt.Restore != nil {
		add(op{name: "restore/run", detail: "deskdb restore of that archive into an empty database", once: true, rssOf: "deskdb restore process", locks: true, runRSS: h.restore})
	}
	if h.opt.M7.Drill != nil {
		add(op{name: "drill/restore", detail: "the restore drill of the backup (deskdb backup verify --restore): a scratch database, row counts, no extra checks", once: true, locks: true, run: h.drill})
	}
	// What changes or removes records runs after the backups, which measure
	// the table whole.
	for _, o := range h.m7Late() {
		add(o)
	}
	if h.opt.PIDFile != "" {
		add(h.multi("memory/idle", "the server is stopped and started again (the supervisor does that); its memory ten seconds after it is healthy, with every table of the run present", h.idleMemory))
	}
	return ops
}

// defaultMiddleCursor is the cursor of the default order (by id) at the
// middle of the table: no sort key, the id of the record there. The ids of
// the generated records are a function of their index.
func (h *Harness) defaultMiddleCursor() string {
	id, keys := "", []json.RawMessage{}
	if h.m.Plan.MidID != "" {
		// A time series is listed newest first, by its id: one sort key, whose
		// value the server does not read.
		id, keys = h.m.Plan.MidID, []json.RawMessage{json.RawMessage("null")}
	} else if salt, ok := mainSalt(h.m); ok {
		id = idString(h.m.Seed, salt, h.main.Records/2)
	} else {
		return ""
	}
	cursor, _ := encodeCursor(id, keys...)
	return cursor
}

func mainSalt(m *Manifest) (uint64, bool) {
	switch m.Shape {
	case Orders:
		return saltOrders, true
	case Readings:
		return saltReadings, true
	case Organisation:
		return saltNodes, true
	case Articles:
		return saltArticles, true
	case Events:
		return saltEvents, true
	}
	return 0, false
}

func (h *Harness) keep(ids []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.inserted = append(h.inserted, ids...)
}

// take removes up to n of the ids the harness inserted (all for n < 0).
func (h *Harness) take(n int) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n < 0 || n > len(h.inserted) {
		n = len(h.inserted)
	}
	out := h.inserted[len(h.inserted)-n:]
	h.inserted = h.inserted[:len(h.inserted)-n]
	return out
}

func (h *Harness) peek(n int) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n > len(h.inserted) {
		n = len(h.inserted)
	}
	return append([]string(nil), h.inserted[len(h.inserted)-n:]...)
}

func (h *Harness) insert(ctx context.Context, n int) ([]string, int64, error) {
	records := make([]map[string]any, n)
	for i := range records {
		records[i] = map[string]any{"values": h.m.Plan.Insert}
	}
	a, err := h.call(ctx, http.MethodPost, h.tablePath("/records"), map[string]any{"records": records}, 201)
	if err != nil {
		return nil, a.bytes, err
	}
	var created []api.Record
	if err := json.Unmarshal(a.body, &created); err != nil {
		return nil, a.bytes, fmt.Errorf("read the created records: %w", err)
	}
	ids := make([]string, len(created))
	for i, r := range created {
		ids[i] = r.ID.String()
	}
	return ids, a.bytes, nil
}

func (h *Harness) update(ctx context.Context, n int) (int64, error) {
	ids := h.peek(n)
	if len(ids) == 0 {
		return 0, errors.New("nothing to update: the inserts did not run")
	}
	records := make([]map[string]any, len(ids))
	for i, id := range ids {
		records[i] = map[string]any{"id": id, "values": h.m.Plan.Update}
	}
	a, err := h.call(ctx, http.MethodPatch, h.tablePath("/records"), map[string]any{"records": records})
	return a.bytes, err
}

func (h *Harness) delete(ctx context.Context, n int) (int64, error) {
	ids := h.take(n)
	if len(ids) == 0 {
		return 0, errors.New("nothing to delete: the inserts did not run")
	}
	var total int64
	for len(ids) > 0 {
		chunk := ids[:min(len(ids), 5000)]
		ids = ids[len(chunk):]
		a, err := h.call(ctx, http.MethodPost, h.tablePath("/records/delete"), map[string]any{"ids": chunk})
		total += a.bytes
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
