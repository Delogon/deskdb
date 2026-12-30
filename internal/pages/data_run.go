package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// The codes of a block that has no data.
const (
	DataNotAvailable = "not_available" // hidden or gone: the answer never says which
	DataTimeout      = "timeout"
	DataInvalid      = "invalid" // the block does not fit its table, or a variable its field
	DataFailed       = "error"
)

// DataLimits bound the work of one request for the data of a page.
type DataLimits struct {
	// Concurrency is how many blocks are read at the same time.
	Concurrency int
	// Total is the time for the whole page, and Block for one block.
	Total, Block time.Duration
}

// DefaultDataLimits are the limits for a profile. The server cuts a request
// after 30 seconds, so an answer with timeouts always arrives before that.
func DefaultDataLimits(profile kernel.Profile) DataLimits {
	limits := DataLimits{Concurrency: 4, Total: 12 * time.Second, Block: 6 * time.Second}
	if profile == kernel.ProfilePi {
		limits.Concurrency = 2
	}
	return limits
}

// closing is what a block gets on top of its time to be stopped by
// PostgreSQL, which keeps the connection, before its context ends.
const closing = 500 * time.Millisecond

// DataService answers with the data of the blocks of a page.
type DataService struct {
	pool    *pgxpool.Pool
	pages   *Service
	records *records.Service
	limits  DataLimits
	metrics *DataMetrics
	log     *slog.Logger
	// slots bounds the blocks that all requests read at the same time to half
	// of the connections, so that pages never keep the rest of the app waiting.
	slots chan struct{}
}

// NewData creates the service.
func NewData(pool *pgxpool.Pool, pagesSvc *Service, recordsSvc *records.Service, limits DataLimits, metrics *DataMetrics, log *slog.Logger) *DataService {
	return &DataService{pool: pool, pages: pagesSvc, records: recordsSvc, limits: limits, metrics: metrics, log: log,
		slots: make(chan struct{}, max(limits.Concurrency, int(pool.Config().MaxConns)/2))}
}

// SetLimits changes the limits. Tests use it before the first request.
func (d *DataService) SetLimits(limits DataLimits) { d.limits = limits }

// snapshot is what one request knows about the viewer, the base and the
// variables. It is read once, and every block is answered from it.
type snapshot struct {
	actor   auth.Actor
	page    Stored
	access  *tables.Access
	canEdit bool
	// tables are the live tables of the base, and mark their state when
	// access was resolved.
	tables map[uuid.UUID]bool
	mark   string
	zone   string
	binder binder
	// ignored are the variables whose given value was not used.
	ignored []string
	// broken says what is wrong with the properties of a block of a draft.
	broken map[string]string
}

// Data resolves the data blocks of a page for the actor.
func (d *DataService) Data(ctx context.Context, actor auth.Actor, pageID uuid.UUID, in api.PageDataRequest) (PageData, error) {
	return d.Preview(ctx, actor, pageID, nil, in)
}

// Preview is Data for a document that is not saved, to somebody who may change
// the page. It is read with the same rights and limits as a saved one. Without
// a draft it answers for the saved document.
func (d *DataService) Preview(ctx context.Context, actor auth.Actor, pageID uuid.UUID, draft *Document, in api.PageDataRequest) (PageData, error) {
	started := time.Now()
	defer func() { d.metrics.request(time.Since(started)) }()
	deadline := started.Add(d.limits.Total)
	ctx, cancel := context.WithDeadline(ctx, deadline.Add(closing))
	defer cancel()

	snap, err := d.look(ctx, actor, pageID, draft, in.Variables, deadline)
	if err != nil {
		return PageData{}, err
	}
	var blocks []Block
	for _, b := range snap.page.Document.Blocks {
		if t, ok := TypeOf(b.Type); ok && t.HasData() && (in.Blocks == nil || slices.Contains(in.Blocks, b.ID)) {
			blocks = append(blocks, b)
		}
	}

	out := PageData{Blocks: make(map[string]PageBlockData, len(blocks)), IgnoredVariables: snap.ignored}
	results := make([]PageBlockData, len(blocks))
	next := make(chan int)
	var workers sync.WaitGroup
	for range min(d.limits.Concurrency, len(blocks)) {
		workers.Go(func() {
			for i := range next {
				results[i] = d.block(ctx, snap, blocks[i], in.Cursors[blocks[i].ID], deadline)
			}
		})
	}
	for i := range blocks {
		next <- i
	}
	close(next)
	workers.Wait()
	for i, b := range blocks {
		out.Blocks[b.ID] = results[i]
	}
	return out, nil
}

// look opens the page and reads what all its blocks share.
func (d *DataService) look(ctx context.Context, actor auth.Actor, pageID uuid.UUID, draft *Document, given map[string]json.RawMessage, deadline time.Time) (*snapshot, error) {
	snap := &snapshot{actor: actor}
	r := &reader{data: d, snap: snap, deadline: deadline}
	defer r.close(ctx)
	if err := r.ready(ctx); err != nil {
		return nil, err
	}
	var err error
	if snap.page, err = loadPage(ctx, r.tx, pageID, false); err != nil {
		return nil, err
	}
	// The mark comes first: what changes after it is noticed by every block.
	ids, mark, err := d.pages.tables.SchemaMark(ctx, r.tx, snap.page.BaseID)
	if err != nil {
		return nil, err
	}
	snap.mark, snap.tables = mark, make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		snap.tables[id] = true
	}
	reached, err := d.pages.enter(ctx, r.tx, actor, snap.page)
	if err != nil {
		return nil, err
	}
	snap.access, snap.canEdit = reached.access, reached.canEdit
	if draft != nil {
		if err := snap.useDraft(ctx, r, *draft); err != nil {
			return nil, err
		}
	}
	if err := snap.readVariables(ctx, r, given); err != nil {
		return nil, err
	}
	return snap, nil
}

// useDraft puts a document that is not saved in the place of the page's own.
// What a save would refuse as too large is refused here too, and a block with
// wrong properties is answered with the reason instead of being read.
func (s *snapshot) useDraft(ctx context.Context, r *reader, draft Document) error {
	if !s.canEdit {
		return kernel.Forbidden("Only people who may change the page can preview a document.")
	}
	schema, err := r.data.pages.schemaOf(ctx, r.tx, s.page.BaseID)
	if err != nil {
		return err
	}
	s.page.Document = normalize(draft)
	s.broken = map[string]string{}
	for _, p := range Validate(s.page.Document, schema) {
		switch {
		case p.Code == CodeTooLarge, p.Code == CodeTooManyBlocks, p.Code == CodeTooManyVariables, p.BlockID == "" && p.Code == CodeInvalid:
			return kernel.Invalid(p.Message)
		case strings.HasPrefix(p.Path, "props") && s.broken[p.BlockID] == "":
			s.broken[p.BlockID] = p.Message
		}
	}
	return nil
}

// accessNow is the access of the snapshot, or a fresh one when the schema of
// the base changed since. r holds the lock on the table it is about to read.
func (s *snapshot) accessNow(ctx context.Context, r *reader) (*tables.Access, error) {
	svc := r.data.pages.tables
	_, mark, err := svc.SchemaMark(ctx, r.tx, s.page.BaseID)
	if err != nil {
		return nil, err
	}
	if mark == s.mark {
		return s.access, nil
	}
	return svc.AuthorizeBase(ctx, r.tx, s.actor, s.page.WorkspaceID, s.page.BaseID, authz.ActionPageRead, false)
}

// readVariables checks the given values of the page's variables, and fills
// in the defaults and the built-in ones. A value that does not fit its
// variable, or that the viewer could not have chosen, is as good as none.
func (s *snapshot) readVariables(ctx context.Context, r *reader, given map[string]json.RawMessage) error {
	var today, now string
	err := r.tx.QueryRow(ctx, `
		SELECT time_zone, to_char(now() AT TIME ZONE time_zone, 'YYYY-MM-DD'),
			to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
		FROM deskdb.workspaces WHERE id = $1`, s.page.WorkspaceID).Scan(&s.zone, &today, &now)
	if err != nil {
		return fmt.Errorf("pages: read the time: %w", err)
	}
	s.binder = binder{vars: Values{}, types: map[string]string{}, days: map[string]daySpan{}}
	for _, v := range s.page.Document.Variables {
		s.binder.types[v.Name] = v.Type
		raw, isGiven := given[v.Name]
		if !isGiven {
			raw = v.Default
		}
		value, ok := variableValue(v.Type, raw)
		if ok && value != nil {
			if ok, err = r.chosen(ctx, v, value); err != nil {
				return err
			}
		}
		// A person variable may stand for whoever looks.
		if v.Type == VarPerson && string(value) == `"`+VarMe+`"` {
			value, ok = encode(s.actor.UserID.String())
		}
		switch {
		case ok && value != nil:
			s.binder.vars[v.Name] = value
		case !ok && isGiven:
			s.ignored = append(s.ignored, v.Name)
		}
	}
	// Last, so that no value given can stand in for them.
	for name, value := range map[string]string{VarMe: s.actor.UserID.String(), VarToday: today, VarNow: now} {
		s.binder.types[name] = BuiltinVariables[name]
		s.binder.vars[name], _ = encode(value)
	}
	return s.readDays(ctx, r)
}

// chosen reports whether the viewer could have chosen the value: a record of
// a table, or an option of a field, that they see. A person is not checked:
// former members stay in records, and an id says nothing about anybody.
func (r *reader) chosen(ctx context.Context, v Variable, value json.RawMessage) (bool, error) {
	if v.Type != VarSelect && v.Type != VarRecord {
		return true, nil
	}
	if v.TableID == nil {
		return false, nil
	}
	t, err := r.table(ctx, *v.TableID)
	if errors.Is(err, ErrNotAvailable) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if v.Type == VarSelect {
		if v.FieldID == nil {
			return false, nil
		}
		field, ok := t.t.Field(*v.FieldID)
		return ok && areOptions(field, value), nil
	}
	var id uuid.UUID
	if json.Unmarshal(value, &id) != nil {
		return false, nil
	}
	if err := r.ready(ctx); err != nil {
		return false, err
	}
	found, err := r.data.records.Labels(ctx, r.tx, t.t, []uuid.UUID{id})
	if err != nil {
		return false, err
	}
	_, ok := found[id]
	return ok, nil
}

// readDays asks PostgreSQL when the days in the variables begin and end in
// the time zone of the workspace. Its zones are the ones charts use.
func (s *snapshot) readDays(ctx context.Context, r *reader) error {
	var days []string
	for name, raw := range s.binder.vars {
		switch {
		case name == VarNow:
		case s.binder.types[name] == VarDate:
			var day string
			_ = json.Unmarshal(raw, &day)
			days = append(days, day)
		case s.binder.types[name] == VarDateRange:
			var span dateRange
			_ = json.Unmarshal(raw, &span)
			days = append(days, span.From, span.To)
		}
	}
	days = slices.DeleteFunc(days, func(day string) bool { return day == "" })
	rows, err := r.tx.Query(ctx, `
		SELECT day, day::date::timestamp AT TIME ZONE $2, (day::date + 1)::timestamp AT TIME ZONE $2
		FROM unnest($1::text[]) day`, days, s.zone)
	if err != nil {
		return fmt.Errorf("pages: read the days: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var day string
		var start, end time.Time
		if err := rows.Scan(&day, &start, &end); err != nil {
			return fmt.Errorf("pages: read the days: %w", err)
		}
		s.binder.days[day] = daySpan{start: start.UTC().Format(time.RFC3339Nano), end: end.UTC().Format(time.RFC3339Nano)}
	}
	return rows.Err()
}

// block resolves one block. Whatever goes wrong stays in its own answer.
func (d *DataService) block(ctx context.Context, snap *snapshot, b Block, cursor string, deadline time.Time) (out PageBlockData) {
	if reason, ok := snap.broken[b.ID]; ok {
		return PageBlockData{Code: DataInvalid, Message: reason}
	}
	r := &reader{data: d, snap: snap}
	defer func() {
		if cause := recover(); cause != nil {
			d.log.Error("a page block panicked", "page", snap.page.ID, "block", b.Type, "cause", cause, "stack", string(debug.Stack()))
			out = PageBlockData{Code: DataFailed}
		}
		r.close(ctx)
		if snap.canEdit {
			for _, part := range r.dropped {
				out.Dropped = append(out.Dropped, PageDroppedPart(part))
			}
		}
		outcome := out.Code
		if out.OK {
			outcome = "ok"
		}
		d.metrics.block(b.Type, outcome)
	}()

	wait, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	select {
	case d.slots <- struct{}{}:
		defer func() { <-d.slots }()
	case <-wait.Done():
		return PageBlockData{Code: DataTimeout}
	}
	r.deadline = time.Now().Add(d.limits.Block)
	if deadline.Before(r.deadline) {
		r.deadline = deadline
	}
	blockCtx, stop := context.WithDeadline(ctx, r.deadline.Add(closing))
	defer stop()

	data, err := d.resolve(blockCtx, r, b, cursor)
	if err != nil {
		return d.failure(blockCtx, snap, b, err)
	}
	return PageBlockData{OK: true, Data: data}
}

// resolve runs the block's own function and writes its answer as JSON.
func (d *DataService) resolve(ctx context.Context, r *reader, b Block, cursor string) (map[string]json.RawMessage, error) {
	t, _ := TypeOf(b.Type)
	props, err := t.Decode(b.Props)
	if err != nil {
		return nil, kernel.Invalid("Its properties cannot be read.")
	}
	answer, err := t.data(ctx, DataRequest{Block: b, Vars: r.snap.binder.vars, Cursor: cursor, read: r}, props)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(answer)
	if err != nil {
		return nil, fmt.Errorf("pages: write the data of a block: %w", err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("pages: the data of a block is not an object: %w", err)
	}
	return data, nil
}

// failure is the answer of a block that could not be read. Why it does not
// fit its table is told only to people who may edit the page.
func (d *DataService) failure(ctx context.Context, snap *snapshot, b Block, err error) PageBlockData {
	var slow *records.SlowListError
	switch {
	case errors.Is(err, ErrNotAvailable), kernel.AsNotFound(err), kernel.AsForbidden(err):
		return PageBlockData{Code: DataNotAvailable}
	case errors.As(err, &slow), errors.Is(err, context.DeadlineExceeded), ctx.Err() != nil, db.IsStatementTimeout(err):
		return PageBlockData{Code: DataTimeout}
	}
	if reason, ok := kernel.Refusal(err); ok {
		out := PageBlockData{Code: DataInvalid}
		if snap.canEdit {
			out.Message = reason
		}
		return out
	}
	d.log.Error("a page block could not be read", "page", snap.page.ID, "block", b.Type, "cause", err)
	return PageBlockData{Code: DataFailed}
}
