package integration

// M7-D13: batch ingest. Each body format, the limits, the validation report,
// retries, late and future rows, undo, the rate limit bucket, who may ingest.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
	"github.com/Delogon/deskdb/internal/timeseries"
)

const (
	ndjson = "application/x-ndjson"
	csvCT  = "text/csv"
	jsonCT = "application/json"
)

// ingestURL is the endpoint of a table.
func ingestURL(baseID, tableID uuid.UUID, query string) string {
	u := url("bases", baseID.String(), "tables", tableID.String(), "ingest")
	if query != "" {
		u += "?" + query
	}
	return u
}

// ingestRaw posts a body as it is.
func ingestRaw(c *client, baseID, tableID uuid.UUID, query, contentType, body string, extra map[string]string) response {
	c.t.Helper()
	req, err := http.NewRequest(http.MethodPost, c.base+ingestURL(baseID, tableID, query), strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Origin", testutil.PublicOrigin)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return response{t: c.t, status: resp.StatusCode, header: resp.Header, body: data}
}

type ingestAnswer struct {
	Written  int        `json:"written"`
	Updated  int        `json:"updated"`
	From     *time.Time `json:"from"`
	To       *time.Time `json:"to"`
	ChangeID uuid.UUID  `json:"changeId"`
	Undo     string     `json:"undo"`
	Replayed bool       `json:"replayed"`
}

func ingestOK(c *client, ts series, query, contentType, body string, extra map[string]string) ingestAnswer {
	c.t.Helper()
	r := ingestRaw(c, ts.table.BaseID, ts.table.ID, query, contentType, body, extra)
	r.wantStatus(http.StatusOK)
	var out ingestAnswer
	r.into(&out)
	return out
}

func readingCount(s *server, ts series) int {
	return s.count(`SELECT count(*) FROM ` + quoteIdent(ts.schema) + `.` + quoteIdent(ts.physical))
}

// lines makes an NDJSON body of n readings, one a minute going back from now.
func ingestLines(n int, device string) string {
	var sb strings.Builder
	now := time.Now().UTC().Truncate(time.Second)
	for i := range n {
		fmt.Fprintf(&sb, `{"At":%q,"Device":%q,"Value":%d}`+"\n", now.Add(-time.Duration(i)*time.Minute).Format(time.RFC3339), device, i)
	}
	return sb.String()
}

func TestIngestFormats(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)

	// NDJSON, fields by name.
	r := ingestOK(c, ts, "", ndjson, ingestLines(5, "a"), nil)
	if r.Written != 5 || r.Undo != "possible" || r.From == nil || r.ChangeID == uuid.Nil {
		t.Fatalf("ndjson: %+v", r)
	}
	if n := readingCount(s, ts); n != 5 {
		t.Fatalf("%d readings", n)
	}

	// CSV with a header, by name and by field id, in another order.
	csv := "Value,Device," + ts.time.ID.String() + "\n1.5,b,2026-01-05T10:00:00Z\n2.5,\"c,d\",2026-01-05T10:01:00.123456Z\n"
	if r := ingestOK(c, ts, "", csvCT, csv, nil); r.Written != 2 {
		t.Fatalf("csv: %+v", r)
	}
	// A semicolon delimiter.
	if r := ingestOK(c, ts, "delimiter=%3B", csvCT, "At;Device;Value\n2026-01-06T10:00:00Z;e;3\n", nil); r.Written != 1 {
		t.Fatalf("csv semicolon: %+v", r)
	}

	// A JSON array.
	arr := `[{"At":"2026-01-07T10:00:00Z","Device":"f","Value":1},
	{"At":"2026-01-07T10:01:00Z","Device":"f","Value":2}]`
	if r := ingestOK(c, ts, "", jsonCT, arr, nil); r.Written != 2 {
		t.Fatalf("json: %+v", r)
	}

	// Unix seconds and milliseconds, stated per request.
	if r := ingestOK(c, ts, "timeFormat=unix", ndjson, `{"At":1767607200.5,"Device":"g","Value":1}`+"\n", nil); r.Written != 1 {
		t.Fatalf("unix: %+v", r)
	}
	if r := ingestOK(c, ts, "timeFormat=unix_ms", csvCT, "At,Device,Value\n1767607200123,h,1\n", nil); r.Written != 1 {
		t.Fatalf("unix_ms: %+v", r)
	}
	var got []time.Time
	page := query(c, ts.table.ID, api.RecordsQuery{Limit: 100})
	for _, rec := range page.Records {
		got = append(got, timeseries.TimeOf(rec.ID))
	}
	want := []time.Time{time.Unix(1767607200, 500e6).UTC(), time.Unix(1767607200, 123e6).UTC()}
	for _, w := range want {
		found := false
		for _, g := range got {
			found = found || g.Equal(w)
		}
		if !found {
			t.Fatalf("no reading at %s in %v", w, got)
		}
	}
	// An ISO time is read as ISO when the request says so; a number is not.
	ingestRaw(c, ts.table.BaseID, ts.table.ID, "", ndjson, `{"At":1767607200,"Device":"g","Value":1}`+"\n", nil).
		refused(http.StatusUnprocessableEntity, "line 1")
	// An unknown content type.
	ingestRaw(c, ts.table.BaseID, ts.table.ID, "", "text/plain", "x", nil).wantStatus(http.StatusUnsupportedMediaType)
	// A table of the wrong base, and a standard table.
	other := createBase(c, base.WorkspaceID, "Other")
	ingestRaw(c, other.ID, ts.table.ID, "", ndjson, ingestLines(1, "a"), nil).wantStatus(http.StatusNotFound)
	plain := createTable(c, base.ID, "Plain")
	ingestRaw(c, base.ID, plain.ID, "", ndjson, `{"Name":"x"}`+"\n", nil).refused(http.StatusUnprocessableEntity, "time-series")

	// One records.ingested event per batch, and a change per batch.
	if n := s.count(`SELECT count(*) FROM deskdb.ingest_batches WHERE table_id = $1`, ts.table.ID); n != 6 {
		t.Fatalf("%d batches kept", n)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.changes WHERE table_id = $1 AND kind = 'create'`, ts.table.ID); n != 6 {
		t.Fatalf("%d changes", n)
	}
}

func TestIngestLimitsAndTheValidationReport(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	ctx := context.Background()
	admin := userID(s, "admin@example.org")
	if err := s.app.Settings.Update(ctx, admin, map[string]any{"timeseries.ingest_max_records": 50, "timeseries.ingest_max_bytes": 4096}); err != nil {
		t.Fatal(err)
	}

	// More readings than the limit, and more bytes than the limit.
	ingestRaw(c, base.ID, ts.table.ID, "", ndjson, ingestLines(51, "a"), nil).wantStatus(http.StatusRequestEntityTooLarge)
	ingestRaw(c, base.ID, ts.table.ID, "", ndjson, ingestLines(50, "a")+strings.Repeat(" ", 4096), nil).wantStatus(http.StatusRequestEntityTooLarge)
	if n := readingCount(s, ts); n != 0 {
		t.Fatalf("%d readings after refused batches", n)
	}
	if r := ingestOK(c, ts, "", ndjson, ingestLines(50, "a"), nil); r.Written != 50 {
		t.Fatalf("a batch at the limit: %+v", r)
	}

	// 30 bad lines among good ones: the first 20 are listed by line, and
	// nothing is written.
	var sb strings.Builder
	now := time.Now().UTC()
	for i := 1; i <= 100; i++ {
		switch {
		case i%4 == 0:
			sb.WriteString(`{"At":"` + now.Format(time.RFC3339) + `","Device":"a","Value":"not a number"}` + "\n")
		case i == 3:
			sb.WriteString("{broken\n")
		case i == 5:
			sb.WriteString(`{"Device":"a","Value":1}` + "\n")
		case i == 6:
			sb.WriteString(`{"At":"` + now.Format(time.RFC3339) + `","Nope":1}` + "\n")
		default:
			sb.WriteString(`{"At":"` + now.Format(time.RFC3339) + `","Device":"a","Value":1}` + "\n")
		}
	}
	before := readingCount(s, ts)
	r := ingestRaw(c, base.ID, ts.table.ID, "", ndjson, sb.String(), nil)
	r.refused(http.StatusUnprocessableEntity, "line 3")
	var problem struct {
		Errors []struct{ Message, Location string } `json:"errors"`
	}
	r.into(&problem)
	if len(problem.Errors) != 20 || problem.Errors[0].Location != "line 3" || !strings.Contains(problem.Errors[1].Location, "line 4 (Value)") {
		t.Fatalf("problems: %+v", problem.Errors)
	}
	if !strings.Contains(string(r.body), "At") || !strings.Contains(string(r.body), "Nope") {
		t.Fatalf("the report does not name the fields: %s", r.body)
	}
	if readingCount(s, ts) != before {
		t.Fatal("a refused batch wrote readings")
	}
	// CSV: a bad time names its line (the header is line 1).
	ingestRaw(c, base.ID, ts.table.ID, "", csvCT, "At,Device,Value\n2026-01-01T00:00:00Z,a,1\nyesterday,a,2\n", nil).refused(http.StatusUnprocessableEntity, "line 3")
	// An empty body.
	ingestRaw(c, base.ID, ts.table.ID, "", ndjson, "\n\n", nil).refused(http.StatusUnprocessableEntity, "no readings")
}

func TestIngestRetriesAreSafe(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	dedupe := createSeries(c, s, base.ID, "Deduped", map[string]any{"dedupe": true})
	plain := createSeries(c, s, base.ID, "Plain", nil)

	// With Dedupe the same batch twice changes nothing; a changed value of
	// the same time and series replaces the reading.
	batch := `{"At":"2026-02-01T10:00:00Z","Device":"a","Value":1}
{"At":"2026-02-01T10:00:00Z","Device":"b","Value":2}
{"At":"2026-02-01T10:01:00Z","Device":"a","Value":3}
{"At":"2026-02-01T10:01:00Z","Device":"a","Value":4}
`
	first := ingestOK(c, dedupe, "", ndjson, batch, nil)
	if first.Written != 2+1 || first.Updated != 0 || first.Undo != "possible" {
		t.Fatalf("first: %+v", first) // the last of two equal readings of one batch wins
	}
	second := ingestOK(c, dedupe, "", ndjson, batch, nil)
	if second.Written != 0 || second.Updated != 3 || second.Undo != "overwrote" {
		t.Fatalf("second: %+v", second)
	}
	if n := readingCount(s, dedupe); n != 3 {
		t.Fatalf("%d readings after sending twice", n)
	}
	var v float64
	if err := s.pool.QueryRow(context.Background(), `SELECT `+quoteIdent(fieldPhysical(s, dedupe.value.ID))+` FROM `+quoteIdent(dedupe.schema)+`.`+quoteIdent(dedupe.physical)+
		` WHERE `+quoteIdent(fieldPhysical(s, dedupe.time.ID))+` = '2026-02-01T10:01:00Z'`).Scan(&v); err != nil || v != 4 {
		t.Fatalf("the later reading did not win: %v %v", v, err)
	}

	// Without Dedupe a key makes a repeat answer with the first result.
	key := map[string]string{"Idempotency-Key": "run-1"}
	a := ingestOK(c, plain, "", ndjson, ingestLines(4, "a"), key)
	if a.Replayed || a.Written != 4 {
		t.Fatalf("first: %+v", a)
	}
	r := ingestRaw(c, base.ID, plain.table.ID, "", ndjson, ingestLines(4, "a"), key)
	r.wantStatus(http.StatusOK)
	var b ingestAnswer
	r.into(&b)
	if !b.Replayed || b.ChangeID != a.ChangeID || b.Written != 4 || r.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("repeat: %+v %v", b, r.header)
	}
	if n := readingCount(s, plain); n != 4 {
		t.Fatalf("%d readings after a repeat with the key", n)
	}
	// The same key with another body is refused; without a key a repeat adds.
	ingestRaw(c, base.ID, plain.table.ID, "", ndjson, ingestLines(5, "a"), key).refused(http.StatusUnprocessableEntity, "different batch")
	ingestOK(c, plain, "", ndjson, ingestLines(4, "a"), nil)
	if n := readingCount(s, plain); n != 8 {
		t.Fatalf("%d readings", n)
	}
	// A key is remembered for 24 hours only.
	if _, err := s.owner().Exec(context.Background(), `UPDATE deskdb.ingest_keys SET created_at = now() - interval '25 hours'`); err != nil {
		t.Fatal(err)
	}
	if r := ingestOK(c, plain, "", ndjson, ingestLines(4, "a"), key); r.Replayed {
		t.Fatal("an old key was remembered")
	}
	if n := readingCount(s, plain); n != 12 {
		t.Fatalf("%d readings", n)
	}
}

func fieldPhysical(s *server, fieldID uuid.UUID) string {
	var name string
	if err := s.pool.QueryRow(context.Background(), `SELECT physical_name FROM deskdb.fields WHERE id = $1`, fieldID).Scan(&name); err != nil {
		s.t.Fatal(err)
	}
	return name
}

func TestIngestLateAndFutureRows(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	now := time.Now().UTC()
	body := fmt.Sprintf(`{"At":%q,"Device":"a","Value":1}
{"At":%q,"Device":"a","Value":2}
{"At":%q,"Device":"a","Value":3}
`, now.AddDate(-3, 0, 0).Format(time.RFC3339), now.Format(time.RFC3339), now.AddDate(0, 0, 400).Format(time.RFC3339))
	r := ingestOK(c, ts, "", ndjson, body, nil)
	if r.Written != 3 || r.From.After(now.AddDate(-2, 0, 0)) || r.To.Before(now.AddDate(0, 0, 399)) {
		t.Fatalf("late and future: %+v", r)
	}
	// Before 1970 and too far ahead are problems of their line.
	bad := fmt.Sprintf(`{"At":"1969-12-31T00:00:00Z","Device":"a","Value":1}
{"At":%q,"Device":"a","Value":2}
`, now.AddDate(3, 0, 0).Format(time.RFC3339))
	rr := ingestRaw(c, base.ID, ts.table.ID, "", ndjson, bad, nil)
	rr.refused(http.StatusUnprocessableEntity, "line 2")
	if !strings.Contains(string(rr.body), "line 1") || readingCount(s, ts) != 3 {
		t.Fatalf("%s", rr.body)
	}
}

func TestIngestUndo(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)

	small := ingestOK(c, ts, "", ndjson, ingestLines(20, "a"), nil)
	if small.Undo != "possible" {
		t.Fatalf("%+v", small)
	}
	detail := readChange(c, small.ChangeID)
	if !detail.Change.CanUndo || detail.Change.RecordCount != 20 || detail.Change.Kind != "create" {
		t.Fatalf("change view: %+v", detail.Change)
	}
	res := undoOK(c, small.ChangeID, false)
	if res.State == "running" || readingCount(s, ts) != 0 {
		t.Fatalf("undo: %+v, %d readings left", res, readingCount(s, ts))
	}

	// A batch above 1,000 readings says it is too large to undo.
	big := ingestOK(c, ts, "", ndjson, ingestLines(1001, "b"), nil)
	if big.Undo != "too_large" || readingCount(s, ts) != 1001 {
		t.Fatalf("%+v", big)
	}
	detail = readChange(c, big.ChangeID)
	if detail.Change.CanUndo || !strings.Contains(detail.Change.WhyNot, "too large to undo") {
		t.Fatalf("change view of a large batch: %+v", detail.Change)
	}
	c.send(http.MethodPost, undoPath(big.ChangeID), api.UndoRequest{}).refused(http.StatusConflict, "too large to undo")

	// A batch that replaced readings through Dedupe cannot be undone either.
	dd := createSeries(c, s, base.ID, "Deduped", map[string]any{"dedupe": true})
	ingestOK(c, dd, "", ndjson, ingestLines(3, "a"), nil)
	again := ingestOK(c, dd, "", ndjson, ingestLines(3, "a"), nil)
	if again.Undo != "overwrote" {
		t.Fatalf("%+v", again)
	}
	c.send(http.MethodPost, undoPath(again.ChangeID), api.UndoRequest{}).refused(http.StatusConflict, "replaced")
}

func TestIngestWithPerRecordHistory(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", map[string]any{"historyPerRecord": true})
	ingestRaw(c, base.ID, ts.table.ID, "", ndjson, ingestLines(1001, "a"), nil).refused(http.StatusUnprocessableEntity, "1000")
	r := ingestOK(c, ts, "", ndjson, ingestLines(30, "a"), nil)
	if n := s.count(`SELECT count(*) FROM deskdb.record_history WHERE change_id = $1`, r.ChangeID); n != 30 {
		t.Fatalf("%d history entries", n)
	}
	undoOK(c, r.ChangeID, false)
	if readingCount(s, ts) != 0 {
		t.Fatal("undo left readings")
	}
}

func TestIngestReferencesByIdAndLabel(t *testing.T) {
	s, c, ws, base := timeSeriesStart(t)
	devices := createTable(c, base.ID, "Devices")
	label := primary(c, devices)
	recs := addRecordsWith(c, devices.ID, []api.RecordInput{
		{Values: map[string]any{label.ID.String(): "pump"}}, {Values: map[string]any{label.ID.String(): "fan"}},
		{Values: map[string]any{label.ID.String(): "twin"}}, {Values: map[string]any{label.ID.String(): "twin"}}})
	_ = ws
	ts := createSeries(c, s, base.ID, "Readings", map[string]any{"seriesFields": []map[string]any{
		{"name": "Device", "type": "reference", "options": map[string]any{"tableId": devices.ID}}}})
	body := fmt.Sprintf(`{"At":"2026-03-01T10:00:00Z","Device":"pump","Value":1}
{"At":"2026-03-01T10:01:00Z","Device":%q,"Value":2}
{"At":"2026-03-01T10:02:00Z","Device":"pump","Value":3}
`, recs[1].ID)
	if r := ingestOK(c, ts, "", ndjson, body, nil); r.Written != 3 {
		t.Fatalf("%+v", r)
	}
	page := query(c, ts.table.ID, api.RecordsQuery{})
	if len(page.Records) != 3 || page.Records[0].Values[ts.device.ID.String()] != recs[0].ID.String() {
		t.Fatalf("%+v", page.Records)
	}
	unknown := ingestRaw(c, base.ID, ts.table.ID, "", ndjson, `{"At":"2026-03-01T10:00:00Z","Device":"nobody","Value":1}`+"\n", nil)
	unknown.refused(http.StatusUnprocessableEntity, "No record is labelled")
	ambiguous := ingestRaw(c, base.ID, ts.table.ID, "", ndjson, `{"At":"2026-03-01T10:00:00Z","Device":"twin","Value":1}`+"\n", nil)
	ambiguous.refused(http.StatusUnprocessableEntity, "More than one record")
	ingestRaw(c, base.ID, ts.table.ID, "", ndjson, fmt.Sprintf(`{"At":"2026-03-01T10:00:00Z","Device":%q,"Value":1}`+"\n", uuid.New()), nil).
		refused(http.StatusUnprocessableEntity, "does not exist")
}

func TestIngestRateLimitBucketIsSeparate(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Limits.TokenRequestsPerMinute = 6 // a burst of one interactive request
		cfg.Limits.UserRequestsPerMinute = 6000
		cfg.Limits.RequestsPerMinute = 1_000_000
	})
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Sensors")
	ts := createSeries(ada, s, base.ID, "Readings", nil)
	bot := s.withToken(createToken(ada, "logger", accessWrite, ws.ID).Secret)

	// Ingest requests neither spend nor need the interactive bucket: many
	// pass although the token may make one interactive request a minute.
	for i := range 8 {
		r := ingestRaw(bot, base.ID, ts.table.ID, "", ndjson, ingestLines(2, fmt.Sprint("d", i)), nil)
		r.wantStatus(http.StatusOK)
	}
	// And the interactive bucket is still full.
	bot.send(http.MethodGet, url("workspaces"), nil).wantStatus(http.StatusOK)
	bot.send(http.MethodGet, url("workspaces"), nil).refused(http.StatusTooManyRequests, "this API token")
	// Interactive requests do not spend the ingest bucket: the ingest still answers while the interactive one is spent.
	ingestRaw(bot, base.ID, ts.table.ID, "", ndjson, ingestLines(1, "z"), nil).wantStatus(http.StatusOK)
}

func TestIngestRateLimitAnswers429WithoutTouchingInteractiveRequests(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Profile = kernel.ProfilePi // 120 ingest requests a minute, a burst of 20
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
	})
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Sensors")
	ts := createSeries(ada, s, base.ID, "Readings", nil)
	bot := s.withToken(createToken(ada, "logger", accessWrite, ws.ID).Secret)
	limited := 0
	for i := range 40 {
		r := ingestRaw(bot, base.ID, ts.table.ID, "", ndjson, ingestLines(1, fmt.Sprint("d", i)), nil)
		if r.status == http.StatusTooManyRequests {
			limited++
			if r.header.Get("Retry-After") == "" {
				t.Fatal("a limited request does not say when to retry")
			}
		}
	}
	if limited < 15 || limited > 25 {
		t.Fatalf("%d of 40 requests were limited, want about 20", limited)
	}
	// Interactive requests of the same token are not affected.
	for range 5 {
		bot.send(http.MethodGet, url("workspaces"), nil).wantStatus(http.StatusOK)
	}
}
