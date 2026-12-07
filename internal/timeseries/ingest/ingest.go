// Package ingest is batch ingest for time series tables (M7-D13): one
// endpoint that takes a file-shaped body (NDJSON, CSV or a JSON array),
// validates it as a stream, and writes it all or nothing with COPY. It has a
// rate limit bucket of its own and is safe to retry.
package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/ratelimit"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tables"
)

// Setting keys (contracts section 14).
const (
	KeyMaxRecords = "timeseries.ingest_max_records"
	KeyMaxBytes   = "timeseries.ingest_max_bytes"
)

// DefineSettings declares the limits of one request.
func DefineSettings(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeyMaxRecords, Kind: settings.KindInt, Default: kernel.IngestMaxRecords, Min: 1, Max: kernel.IngestHardMaxRecords,
		Description: "The most readings one batch ingest request may hold.",
	})
	s.Define(settings.Def{
		Key: KeyMaxBytes, Kind: settings.KindInt, Default: kernel.IngestMaxBytes, Min: 1024, Max: kernel.IngestHardMaxBytes,
		Description: "The largest body of one batch ingest request, in bytes.",
	})
}

// maxProblems is how many problems an answer lists.
const maxProblems = 20

// keyTTL is how long an Idempotency-Key is remembered.
const keyTTL = 24 * time.Hour

// Series is what ingest needs of the time series module.
type Series interface {
	Check(ctx context.Context, t time.Time) error
}

// Options are the parts the service is made of.
type Options struct {
	Pool     *pgxpool.Pool
	Tables   *tables.Service
	Records  *records.Service
	Series   Series
	Settings *settings.Store
	Rates    kernel.IngestRates
}

// Service is the ingest endpoint.
type Service struct {
	o        Options
	requests *ratelimit.Limiter
	readings *ratelimit.Limiter
	// inFlight holds one token per batch being read or written, process
	// wide: it bounds the memory batches take together.
	inFlight chan struct{}
}

// New returns the service.
func New(o Options) *Service {
	r := o.Rates
	if r.RequestsPerMinute <= 0 || r.RecordsPerMinute <= 0 {
		r = kernel.IngestRateLimits(kernel.ProfileStandard)
	}
	if r.InFlight <= 0 {
		r.InFlight = kernel.IngestRateLimits(kernel.ProfileStandard).InFlight
	}
	return &Service{
		o:        o,
		inFlight: make(chan struct{}, r.InFlight),
		requests: ratelimit.New(r.RequestsPerMinute, max(r.RequestsPerMinute/6, 10)),
		// The burst holds the largest request, so that a full request can be
		// made again and again once the bucket is full.
		readings: ratelimit.New(r.RecordsPerMinute, max(r.RecordsPerMinute/6, int(kernel.IngestHardMaxRecords))),
	}
}

const route = httpx.APIPrefix + "/bases/{baseId}/tables/{tableId}/ingest"

// IsRequest reports a request to the ingest route: it is exempt from the
// interactive rate limits, which would otherwise count it (auth.RegisterSeparateLimit).
func IsRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	return len(parts) == 7 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "bases" && parts[4] == "tables" && parts[6] == "ingest"
}

// bodyReadTimeout bounds how long a client may take to send a batch, like an
// attachment upload.
const bodyReadTimeout = 5 * time.Minute

type bodyKey struct{}

// captureBody hands the request body to the handler as a stream: the
// operation declares no body type, so Huma does not read it.
func captureBody(ctx huma.Context, next func(huma.Context)) {
	// Huma sets the read deadline only for a body it reads itself, so the
	// bound of a slow sender is set here: the whole body within the time.
	_ = ctx.SetReadDeadline(time.Now().Add(bodyReadTimeout))
	next(huma.WithValue(ctx, bodyKey{}, ctx.BodyReader()))
}

// Register mounts the endpoint.
func (s *Service) Register(srv *httpx.Server) {
	auth.RegisterSeparateLimit(IsRequest)
	op := httpx.ProtectedOperation(http.MethodPost, route, "ingestRecords",
		"Add a batch of readings to a time series table: NDJSON, CSV or a JSON array, all or nothing")
	op.Errors = append(op.Errors, http.StatusNotFound, http.StatusForbidden, http.StatusConflict,
		http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusServiceUnavailable)
	bin := &huma.MediaType{Schema: &huma.Schema{Type: "string", Format: "binary"}}
	op.Middlewares = huma.Middlewares{captureBody}
	op.MaxBodyBytes = kernel.IngestHardMaxBytes + 1<<20
	op.BodyReadTimeout = bodyReadTimeout
	srv.StreamOperation(op, op.MaxBodyBytes)
	httpx.Register(srv, op, auth.Protected(s.ingest))
	// The body is documented after the registration: an operation that
	// declares one makes Huma read and validate it.
	if item := srv.API().OpenAPI().Paths[route]; item != nil && item.Post != nil {
		item.Post.RequestBody = &huma.RequestBody{Required: true, Content: map[string]*huma.MediaType{
			"application/x-ndjson": bin, "text/csv": bin, "application/json": bin,
		}}
	}
}

type input struct {
	BaseID         uuid.UUID `path:"baseId"`
	TableID        uuid.UUID `path:"tableId"`
	ContentType    string    `header:"Content-Type" doc:"application/x-ndjson, text/csv (first line names the columns) or application/json (an array of objects)."`
	IdempotencyKey string    `header:"Idempotency-Key" doc:"Remembered for 24 hours: a repeat of the request answers with the first result. Not needed on a table with Dedupe."`
	TimeFormat     string    `query:"timeFormat" enum:"iso8601,unix,unix_ms" default:"iso8601" doc:"How the time of a reading is written: ISO 8601 text, Unix seconds or Unix milliseconds."`
	Delimiter      string    `query:"delimiter" default:"," doc:"The CSV delimiter: one character."`
}

// BatchResult is the answer of a batch.
type BatchResult struct {
	Written  int        `json:"written" doc:"Readings added."`
	Updated  int        `json:"updated" doc:"Readings that existed and were replaced (a table with Dedupe)."`
	From     *time.Time `json:"from,omitempty" doc:"The earliest time of the batch."`
	To       *time.Time `json:"to,omitempty" doc:"The latest time of the batch."`
	ChangeID uuid.UUID  `json:"changeId" doc:"The change set of the batch."`
	Undo     string     `json:"undo" enum:"possible,too_large,overwrote" doc:"Whether the change view can undo the batch, and if not why."`
	Replayed bool       `json:"replayed,omitempty" doc:"True when this is the answer to an earlier request with the same Idempotency-Key."`
}

type output struct {
	Change   string `header:"DeskDB-Change"`
	Warning  string `header:"DeskDB-Warning"`
	Replayed string `header:"Idempotent-Replayed"`
	Body     BatchResult
}

func toResult(r records.IngestResult) BatchResult {
	out := BatchResult{Written: r.Written, Updated: r.Updated, ChangeID: r.ChangeID, Undo: "possible"}
	if !r.From.IsZero() {
		f, t := r.From.UTC(), r.To.UTC()
		out.From, out.To = &f, &t
	}
	switch r.Note {
	case records.IngestNoteTooLarge:
		out.Undo = "too_large"
	case records.IngestNoteOverwrote:
		out.Undo = "overwrote"
	}
	return out
}

func problemf(status int, format string, a ...any) error {
	return &huma.ErrorModel{Status: status, Title: http.StatusText(status), Detail: fmt.Sprintf(format, a...)}
}

func tooMany(retry time.Duration, what string) error {
	secs := max(1, int((retry+time.Second-1)/time.Second))
	return huma.ErrorWithHeaders(&huma.ErrorModel{Status: http.StatusTooManyRequests, Title: http.StatusText(http.StatusTooManyRequests),
		Detail: "Too many " + what + " for this token. Try again later."}, http.Header{"Retry-After": {fmt.Sprint(secs)}})
}

// busyRetry is the Retry-After of a request refused because the process
// already takes as many batches as it may.
const busyRetry = 2 * time.Second

func busy() error {
	return huma.ErrorWithHeaders(&huma.ErrorModel{Status: http.StatusServiceUnavailable, Title: http.StatusText(http.StatusServiceUnavailable),
		Detail: "The server is busy with other batches. Try again in a moment."},
		http.Header{"Retry-After": {fmt.Sprint(int(busyRetry / time.Second))}})
}

func (s *Service) limit(ctx context.Context, key string, def int64) int64 {
	if s.o.Settings == nil {
		return def
	}
	n, err := s.o.Settings.Int(ctx, key)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// capReader fails with errTooLarge once more than max bytes are read.
type capReader struct {
	r    io.Reader
	left int64
}

var errTooLarge = errors.New("ingest: body too large")

func (c *capReader) Read(p []byte) (int, error) {
	if c.left < 0 {
		return 0, errTooLarge
	}
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if c.left < 0 {
		return n, errTooLarge
	}
	return n, err
}

func (s *Service) ingest(ctx context.Context, in *input, actor auth.Actor) (*output, error) {
	body, _ := ctx.Value(bodyKey{}).(io.Reader)
	if body == nil {
		return nil, httpx.Err(kernel.Invalid("The request has no body."))
	}
	// The rate limits of the endpoint: requests first, so that a request
	// that fails later is counted too; readings when the batch has been
	// counted.
	principal := actor.UserID
	if actor.TokenID != uuid.Nil {
		principal = actor.TokenID
	}
	if st := s.requests.Take(principal.String()); !st.OK {
		return nil, tooMany(st.RetryAfter, "ingest requests")
	}
	t, err := s.o.Tables.Get(ctx, actor, in.TableID, authz.ActionRecordWrite)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if t.BaseID != in.BaseID {
		return nil, httpx.Err(kernel.NotFound("table"))
	}
	if !t.IsTimeSeries() {
		return nil, httpx.Err(kernel.Invalid("Batch ingest is for time series tables. Add records to this table with the records endpoint."))
	}
	if err := s.o.Tables.CheckWritable(ctx, t); err != nil {
		return nil, httpx.Err(err)
	}
	format, ok := formatOf(in.ContentType)
	if !ok {
		return nil, problemf(http.StatusUnsupportedMediaType, "Send application/x-ndjson, text/csv or application/json.")
	}
	delim := ','
	if in.Delimiter != "" {
		r := []rune(in.Delimiter)
		if len(r) != 1 || r[0] == '"' || r[0] == '\n' || r[0] == '\r' {
			return nil, httpx.Err(kernel.Invalid("The delimiter is one character."))
		}
		delim = r[0]
	}
	unit := TimeFormat(in.TimeFormat)
	if unit == "" {
		unit = TimeISO
	}

	// The memory bound of the process: a batch holds its readings until it
	// is written, so only a few are read and written at once.
	select {
	case s.inFlight <- struct{}{}:
		defer func() { <-s.inFlight }()
	default:
		return nil, busy()
	}

	maxRecords := s.limit(ctx, KeyMaxRecords, kernel.IngestMaxRecords)
	maxBytes := s.limit(ctx, KeyMaxBytes, kernel.IngestMaxBytes)

	// The key also covers how the body is read: the same bytes read as
	// another format, time unit or delimiter are another batch.
	hash := sha256.New()
	_, _ = fmt.Fprintf(hash, "%v\x00%s\x00%c\x00", format, unit, delim)
	stream := io.TeeReader(&capReader{r: body, left: maxBytes}, hash)
	rd, err := newReader(format, stream, delim)
	if err != nil {
		return nil, httpx.Err(err)
	}
	rows, problems, err := s.read(ctx, actor, t, rd, unit, int(maxRecords))
	if err != nil {
		if errors.Is(err, errTooLarge) {
			return nil, problemf(http.StatusRequestEntityTooLarge, "The request is larger than %d bytes. Send smaller batches.", maxBytes)
		}
		var many tooManyRecords
		if errors.As(err, &many) {
			return nil, problemf(http.StatusRequestEntityTooLarge, "The request holds more than %d readings. Send smaller batches.", maxRecords)
		}
		return nil, httpx.Err(err)
	}
	if len(problems) > 0 {
		return nil, validationError(problems)
	}
	if len(rows) == 0 {
		return nil, httpx.Err(kernel.Invalid("The request holds no readings."))
	}
	if t.Storage.HistoryPerRecord && len(rows) > records.IngestUndoLimit {
		return nil, httpx.Err(kernel.Invalid(fmt.Sprintf("This table keeps the history of each reading, so a request holds at most %d readings.", records.IngestUndoLimit)))
	}
	if int64(len(rows)) > s.readings.Burst64() {
		return nil, httpx.Err(kernel.Invalid("The batch is larger than the rate limit allows at once."))
	}
	if st := s.readings.TakeN(principal.String(), len(rows)); !st.OK {
		return nil, tooMany(st.RetryAfter, "readings")
	}

	ctx, _ = history.NewChange(ctx, history.KindCreate, t.ID)
	var opt records.IngestOptions
	if key := strings.TrimSpace(in.IdempotencyKey); key != "" {
		if len(key) > 255 {
			return nil, httpx.Err(kernel.Invalid("The Idempotency-Key is at most 255 characters."))
		}
		opt = s.keyHooks(t.ID, principal, key, hash.Sum(nil))
	}
	res, replayed, err := s.o.Records.IngestCommit(ctx, actor, t.ID, records.IngestShape(t), rows, opt)
	if err != nil {
		var ce *keyConflict
		if errors.As(err, &ce) {
			return nil, problemf(http.StatusUnprocessableEntity, "This Idempotency-Key was used for a different batch. Use a new key for new readings.")
		}
		return nil, httpx.Err(err)
	}
	out := &output{Body: toResult(res), Warning: res.Warning}
	out.Change = res.ChangeID.String()
	if replayed {
		out.Body.Replayed, out.Replayed = true, "true"
	}
	return out, nil
}

type tooManyRecords struct{}

func (tooManyRecords) Error() string { return "ingest: too many records" }

// read validates the body row by row. It returns the readings, or the first
// problems by line.
func (s *Service) read(ctx context.Context, actor auth.Actor, t tables.Table, rd reader, unit TimeFormat, maxRecords int) ([]records.IngestRow, []problem, error) {
	pl := newPlan(t, unit)
	lb := &labels{actor: actor, tables: s.o.Tables, records: s.o.Records, resolved: map[string]refAnswer{}}
	var out []records.IngestRow
	var problems []problem
	add := func(line int, field, msg string) bool {
		problems = append(problems, problem{Line: line, Field: field, Message: msg})
		return len(problems) >= maxProblems
	}
	for {
		row, err := rd.Next()
		if errors.Is(err, io.EOF) {
			return out, problems, nil
		}
		var pe *problemError
		if errors.As(err, &pe) {
			if add(pe.line, "", pe.msg) || !pe.skip {
				return out, problems, nil
			}
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if len(out)+len(problems) >= maxRecords && len(out) >= maxRecords {
			return nil, nil, tooManyRecords{}
		}
		r, issues := s.row(ctx, pl, lb, t, row)
		if len(issues) > 0 {
			for _, is := range issues {
				if is.fatal != nil {
					return nil, nil, is.fatal
				}
				if add(row.Line, is.field, is.msg) {
					return out, problems, nil
				}
			}
			continue
		}
		out = append(out, r)
	}
}

type issue struct {
	field string
	msg   string
	fatal error
}

// row validates one reading.
func (s *Service) row(ctx context.Context, pl *plan, lb *labels, t tables.Table, row Row) (records.IngestRow, []issue) {
	values := make(map[string]any, len(row.Keys))
	var issues []issue
	for i, key := range row.Keys {
		c := pl.column(key)
		if c == nil {
			issues = append(issues, issue{field: key, msg: "The table has no field \"" + key + "\"."})
			continue
		}
		var raw json.RawMessage
		var text string
		if row.CSV {
			text = row.Text[i]
		} else {
			raw = row.Raw[i]
		}
		v, why := pl.value(ctx, lb, c, raw, text, row.CSV)
		if why != "" {
			issues = append(issues, issue{field: key, msg: why})
			continue
		}
		values[c.id] = v
	}
	if len(issues) > 0 {
		return records.IngestRow{}, issues
	}
	// The time first: its own message, and the range of the table.
	if tf, ok := t.TimeField(); ok {
		v, set := values[tf.ID.String()]
		if !set || isNull(v.(json.RawMessage)) {
			return records.IngestRow{}, []issue{{field: tf.Name, msg: "Every reading needs its time."}}
		}
	}
	r, err := s.o.Records.IngestPrepare(t, values)
	if err != nil {
		var inv *kernel.InvalidError
		if errors.As(err, &inv) {
			return records.IngestRow{}, []issue{{field: inv.Field, msg: inv.Reason}}
		}
		return records.IngestRow{}, []issue{{fatal: err}}
	}
	if at, ok := records.IngestTime(t, r); ok && s.o.Series != nil {
		if err := s.o.Series.Check(ctx, at); err != nil {
			var inv *kernel.InvalidError
			if errors.As(err, &inv) {
				return records.IngestRow{}, []issue{{msg: inv.Reason}}
			}
			return records.IngestRow{}, []issue{{fatal: err}}
		}
	}
	return r, nil
}

type problem struct {
	Line    int
	Field   string
	Message string
}

// validationError is the 422 that lists the first problems by line.
func validationError(ps []problem) error {
	out := &huma.ErrorModel{
		Status: http.StatusUnprocessableEntity, Title: http.StatusText(http.StatusUnprocessableEntity),
		Detail: fmt.Sprintf("The batch has problems, so nothing was written. The first %d are listed by line.", len(ps)),
	}
	if len(ps) < maxProblems {
		out.Detail = "The batch has problems, so nothing was written. They are listed by line."
	}
	for _, p := range ps {
		loc := fmt.Sprintf("line %d", p.Line)
		if p.Field != "" {
			loc += " (" + p.Field + ")"
		}
		out.Errors = append(out.Errors, &huma.ErrorDetail{Message: p.Message, Location: loc})
	}
	return out
}

// ------------------------------------------------------------- idempotency

type keyConflict struct{}

func (*keyConflict) Error() string { return "ingest: the key was used for another batch" }

type storedResult struct {
	Written  int       `json:"written"`
	Updated  int       `json:"updated"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	ChangeID uuid.UUID `json:"changeId"`
	Note     string    `json:"note"`
}

func (s *Service) keyHooks(tableID, principal uuid.UUID, key string, hash []byte) records.IngestOptions {
	return records.IngestOptions{
		Claim: func(ctx context.Context, tx pgx.Tx) (*records.IngestResult, error) {
			if _, err := tx.Exec(ctx, `DELETE FROM deskdb.ingest_keys WHERE created_at < now() - $1::interval`, fmt.Sprintf("%d seconds", int(keyTTL.Seconds()))); err != nil {
				return nil, err
			}
			tag, err := tx.Exec(ctx, `
				INSERT INTO deskdb.ingest_keys (table_id, principal, key, request_hash, result)
				VALUES ($1, $2, $3, $4, '{}') ON CONFLICT DO NOTHING`, tableID, principal, key, hash)
			if err != nil {
				return nil, err
			}
			if tag.RowsAffected() == 1 {
				return nil, nil
			}
			var stored []byte
			var have []byte
			if err := tx.QueryRow(ctx, `SELECT request_hash, result FROM deskdb.ingest_keys WHERE table_id = $1 AND principal = $2 AND key = $3`,
				tableID, principal, key).Scan(&have, &stored); err != nil {
				return nil, err
			}
			if string(have) != string(hash) {
				return nil, &keyConflict{}
			}
			var r storedResult
			if err := json.Unmarshal(stored, &r); err != nil {
				return nil, err
			}
			return &records.IngestResult{Written: r.Written, Updated: r.Updated, From: r.From, To: r.To, ChangeID: r.ChangeID, Note: r.Note}, nil
		},
		Done: func(ctx context.Context, tx pgx.Tx, r records.IngestResult) error {
			raw, err := json.Marshal(storedResult{Written: r.Written, Updated: r.Updated, From: r.From, To: r.To, ChangeID: r.ChangeID, Note: r.Note})
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE deskdb.ingest_keys SET result = $4 WHERE table_id = $1 AND principal = $2 AND key = $3`, tableID, principal, key, raw)
			return err
		},
	}
}
