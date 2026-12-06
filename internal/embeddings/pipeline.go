package embeddings

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

type backfillArgs struct {
	RowID uuid.UUID `json:"rowId"`
}

// updateArgs names records of a table whose vectors may be out of date. No
// ids: every record (a change too large to list).
type updateArgs struct {
	TableID uuid.UUID   `json:"tableId"`
	IDs     []uuid.UUID `json:"ids,omitempty"`
	All     bool        `json:"all,omitempty"`
}

// retryWait is the first wait before a failed provider call is sent again;
// it doubles with every try.
const retryWait = time.Second

// SetRetryWait changes the first wait before a failed provider call is sent
// again (tests make it short).
func (s *Service) SetRetryWait(d time.Duration) { s.retryWait.Store(int64(d)) }

// active reports whether a row's vectors are being made.
func active(r row) bool {
	return r.State == StateBackfilling || (r.State == StateReplacing && r.PausedReason == "")
}

// work is what a run needs about a row: its table, field and AI client.
type work struct {
	r  row
	t  tables.Table
	f  tables.Field
	cl *ai.Client
}

// errStop means the run ended because the row was paused or dropped; the
// state already says why.
var errStop = errors.New("embeddings: stopped")

// prepare loads what a run needs, and settles the row's state when the run
// cannot go on (a gone field, a lost extension, a provider problem).
func (s *Service) prepare(ctx context.Context, r row) (work, error) {
	w := work{r: r}
	t, err := s.tables.Load(ctx, r.TableID)
	if kernel.AsNotFound(err) || errors.Is(err, pgx.ErrNoRows) {
		return w, errStop // a trashed table keeps its vectors until it is purged
	}
	if err != nil {
		return w, err
	}
	f, ok := t.Field(r.FieldID)
	if !ok || !Embeddable(f) {
		reason := "field deleted"
		if ok {
			reason = "field type changed"
		}
		if err := s.drop(ctx, r, nil, reason); err != nil {
			return w, err
		}
		return w, errStop
	}
	if !s.ready() {
		return w, s.stop(ctx, r, ReasonExtension, "pgvector is not available.")
	}
	w.t, w.f = t, f
	if r.EnabledBy == nil {
		return w, s.stop(ctx, r, ReasonProvider, "The member who switched this on no longer exists. Switch search by meaning off and on again.")
	}
	cl, err := s.aiService().ForBase(ctx, auth.Actor{UserID: *r.EnabledBy}, r.WorkspaceID, r.BaseID, ai.FeatureEmbedding)
	if err == nil {
		cl, err = cl.Sends(sendsLine(f, t, s.maxChars(ctx))).WithFields(ctx, f.ID)
	}
	if err != nil {
		return w, s.fail(ctx, r, err)
	}
	if cl.Model() != r.Model {
		return w, s.stop(ctx, r, ReasonModel, "The instance's embedding model changed to "+cl.Model()+".")
	}
	w.cl = cl
	return w, nil
}

// stop pauses a row and ends the run.
func (s *Service) stop(ctx context.Context, r row, reason, msg string) error {
	if err := s.pause(context.WithoutCancel(ctx), r, reason, msg); err != nil {
		return err
	}
	return errStop
}

// fail settles a row after a provider or permission problem: the budget and
// the provider pause it, personal data that may not go to the provider drops
// it. Other errors are returned for the queue to retry.
func (s *Service) fail(ctx context.Context, r row, err error) error {
	switch {
	case errors.Is(err, ai.ErrBudget):
		return s.stop(ctx, r, ReasonBudget, err.Error())
	case errors.Is(err, ai.ErrPersonalData):
		if derr := s.drop(ctx, r, nil, "personal data"); derr != nil {
			return derr
		}
		return errStop
	case ai.IsProblem(err):
		return s.stop(ctx, r, ReasonProvider, err.Error())
	case kernel.AsForbidden(err) || kernel.AsNotFound(err):
		return s.stop(ctx, r, ReasonProvider, "The member who switched this on can no longer read this base. Switch search by meaning off and on again.")
	}
	return err
}

// embed sends texts, trying a failing provider again with growing waits.
func (s *Service) embed(ctx context.Context, w work, texts []string) ([][]float32, error) {
	wait := time.Duration(s.retryWait.Load())
	for try := 1; ; try++ {
		resp, err := w.cl.Embed(ctx, ai.EmbedRequest{Texts: texts})
		if err == nil {
			if len(resp.Vectors) != len(texts) {
				err = fmt.Errorf("%w", errBadAnswer)
			}
			for _, v := range resp.Vectors {
				if len(v) != w.r.Dims {
					err = errBadAnswer
				}
			}
			if err == nil {
				return resp.Vectors, nil
			}
		}
		retry := errors.Is(err, ai.ErrProvider) || errors.Is(err, ai.ErrBadAnswer) || errors.Is(err, errBadAnswer)
		if !retry || try >= providerTries || ctx.Err() != nil {
			if errors.Is(err, errBadAnswer) {
				err = errBadAnswerProblem
			}
			return nil, err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		wait *= 2
	}
}

var (
	errBadAnswer        = errors.New("embeddings: the model returned vectors of another length")
	errBadAnswerProblem = providerProblem("The embedding model returned vectors of another length than before. Switch search by meaning off and on again.")
)

// providerProblem is an ai.ErrProvider with a message of this package.
func providerProblem(msg string) error {
	return fmt.Errorf("%s: %w", msg, ai.ErrProvider)
}

// item is one record's text.
type item struct {
	id   uuid.UUID
	text string
	hash []byte
}

// page reads up to n records of the field after the cursor (nil: from the
// start), or the records in ids, with the hash of their current vector.
func (s *Service) page(ctx context.Context, w work, after *uuid.UUID, ids []uuid.UUID, n int) (todo, empty []item, scanned int, last uuid.UUID, missing []uuid.UUID, err error) {
	table := qualified(w.t.SchemaName, w.t.PhysicalName)
	side := qualified(w.t.SchemaName, w.r.SideTable)
	col := "t." + sqlbuilder.New().Ident(w.f.PhysicalName).Text()
	var rows pgx.Rows
	if ids != nil {
		rows, err = s.pool.Query(ctx, `SELECT t.id, `+col+`, s.content_hash FROM `+table+` t LEFT JOIN `+side+` s ON s.id = t.id
			WHERE t.id = ANY($1) ORDER BY t.id`, ids)
	} else {
		rows, err = s.pool.Query(ctx, `SELECT t.id, `+col+`, s.content_hash FROM `+table+` t LEFT JOIN `+side+` s ON s.id = t.id
			WHERE ($1::uuid IS NULL OR t.id > $1) AND (`+col+` IS NOT NULL OR s.id IS NOT NULL) ORDER BY t.id LIMIT $2`, after, n)
	}
	if err != nil {
		return
	}
	maxChars := s.maxChars(ctx)
	seen := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		var value *string
		var hash []byte
		if err = rows.Scan(&id, &value, &hash); err != nil {
			rows.Close()
			return
		}
		scanned++
		last = id
		seen[id] = true
		text := ""
		if value != nil {
			text = PlainText(w.f, *value, maxChars)
		}
		switch {
		case text == "" && hash != nil:
			empty = append(empty, item{id: id})
		case text == "":
		default:
			h := contentHash(text)
			if string(h) != string(hash) {
				todo = append(todo, item{id: id, text: text, hash: h})
			}
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return
	}
	for _, id := range ids {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	return
}

// store embeds items in batches and writes the vectors; empty and missing
// records lose theirs. It returns the characters sent.
func (s *Service) store(ctx context.Context, w work, todo, empty []item, missing []uuid.UUID) (int64, error) {
	side := qualified(w.t.SchemaName, w.r.SideTable)
	var gone []uuid.UUID
	for _, it := range empty {
		gone = append(gone, it.id)
	}
	gone = append(gone, missing...)
	if len(gone) > 0 {
		if _, err := s.pool.Exec(ctx, `DELETE FROM `+side+` WHERE id = ANY($1)`, gone); err != nil {
			return 0, err
		}
	}
	typ, _, err := s.extension(ctx)
	if err != nil {
		return 0, err
	}
	var chars int64
	for start := 0; start < len(todo); start += BatchSize {
		batch := todo[start:min(start+BatchSize, len(todo))]
		texts := make([]string, len(batch))
		for i, it := range batch {
			texts[i] = it.text
		}
		vecs, err := s.embed(ctx, w, texts)
		if err != nil {
			return chars, err
		}
		ids := make([]uuid.UUID, len(batch))
		hashes := make([][]byte, len(batch))
		lits := make([]string, len(batch))
		for i, it := range batch {
			ids[i], hashes[i], lits[i] = it.id, it.hash, vectorLiteral(vecs[i])
			chars += int64(len([]rune(it.text)))
		}
		// A record deleted meanwhile gets no vector.
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO `+side+` (id, content_hash, model, vec)
			SELECT u.id, u.h, $4, u.v::deskdb_ext.`+typ+` FROM unnest($1::uuid[], $2::bytea[], $3::text[]) AS u(id, h, v)
			WHERE EXISTS (SELECT 1 FROM `+qualified(w.t.SchemaName, w.t.PhysicalName)+` t WHERE t.id = u.id)
			ON CONFLICT (id) DO UPDATE SET content_hash = EXCLUDED.content_hash, model = EXCLUDED.model,
				vec = EXCLUDED.vec, embedded_at = now()`, ids, hashes, lits, w.r.Model); err != nil {
			return chars, err
		}
	}
	return chars, nil
}

// pageSize is how many records the backfill reads at a time.
const pageSize = BatchSize

// runBackfill is the queue job of a backfill: it takes its turn in the heavy lane.
func (s *Service) runBackfill(ctx context.Context, rowID uuid.UUID) error {
	r, err := s.rowByID(ctx, s.pool, rowID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !active(r) {
		return nil
	}
	w, err := s.prepare(ctx, r)
	if errors.Is(err, errStop) {
		return nil
	}
	if err != nil {
		return err
	}
	run := func(ctx context.Context, p jobs.Progress) error { return s.backfillRun(ctx, p, w) }
	if s.heavy == nil {
		err = run(ctx, noProgress{})
	} else {
		err = s.heavy.Heavy(ctx, jobs.HeavyJob{
			Kind: jobs.HeavyEmbeddingBackfill, BaseID: &r.BaseID, TableID: &r.TableID,
			// The vectors and their index: about 2 bytes per dimension and 100 bytes of overhead per record.
			Need: max(r.Total, 1000) * int64(2*r.Dims+100),
			Run:  run,
		})
	}
	switch {
	case err == nil, errors.Is(err, errStop):
		return nil
	case errors.Is(err, jobs.ErrCancelled):
		if cur, gerr := s.rowByID(ctx, s.pool, rowID); gerr == nil && active(cur) {
			_ = s.pause(context.WithoutCancel(ctx), cur, ReasonPerson, "")
		}
		return nil
	case errors.Is(err, jobs.ErrDiskGuard), ctx.Err() != nil:
		return err // tried again later; the cursor keeps what is done
	}
	s.noteError(rowID, err)
	return err
}

type noProgress struct{}

func (noProgress) Set(int64, int64, string)             {}
func (noProgress) Checkpoint(ctx context.Context) error { return ctx.Err() }

func (s *Service) noteError(id uuid.UUID, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	msg := err.Error()
	if len(msg) > 500 {
		msg = msg[:500]
	}
	_, _ = s.pool.Exec(ctx, `UPDATE deskdb.embedding_fields SET last_error = $2 WHERE id = $1`, id, msg)
}

// backfillRun walks the table's records by id from the cursor, sends what has
// no current vector, and records its position after every page, so a run that
// stops (cancel, disk, shutdown, budget) goes on where it stopped.
func (s *Service) backfillRun(ctx context.Context, p jobs.Progress, w work) error {
	r := w.r
	cursor := r.Cursor
	if r.Stale {
		cursor = nil
	}
	if cursor == nil {
		total, err := s.countValues(ctx, w)
		if err != nil {
			return err
		}
		if _, err := s.pool.Exec(ctx, `UPDATE deskdb.embedding_fields SET records_total = $2, records_done = 0, cursor_id = NULL, stale = false WHERE id = $1`,
			r.ID, total); err != nil {
			return err
		}
		r.Total, r.Done = total, 0
	}
	done := r.Done
	for {
		if err := p.Checkpoint(ctx); err != nil {
			return err
		}
		cur, err := s.rowByID(ctx, s.pool, r.ID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !active(cur)) {
			return errStop // switched off or paused meanwhile
		}
		if err != nil {
			return err
		}
		todo, empty, scanned, last, _, err := s.page(ctx, w, cursor, nil, pageSize)
		if err != nil {
			return err
		}
		if scanned == 0 {
			return s.finish(ctx, w)
		}
		chars, err := s.store(ctx, w, todo, empty, nil)
		if chars > 0 {
			_, _ = s.pool.Exec(context.WithoutCancel(ctx), `UPDATE deskdb.embedding_fields SET chars_sent = chars_sent + $2 WHERE id = $1`, r.ID, chars)
		}
		if err != nil {
			if ferr := s.fail(ctx, r, err); ferr != nil {
				return ferr
			}
			return nil
		}
		done += int64(scanned)
		cursor = &last
		if _, err := s.pool.Exec(ctx, `UPDATE deskdb.embedding_fields SET cursor_id = $2, records_done = $3 WHERE id = $1`,
			r.ID, last, done); err != nil {
			return err
		}
		p.Set(done, max(r.Total, done), "embedding")
	}
}

// countValues counts the records whose field holds something.
func (s *Service) countValues(ctx context.Context, w work) (int64, error) {
	col := sqlbuilder.New().Ident(w.f.PhysicalName).Text()
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM `+qualified(w.t.SchemaName, w.t.PhysicalName)+` WHERE `+col+` IS NOT NULL`).Scan(&n)
	return n, err
}

// finish ends a backfill: vectors of records that are gone are removed, the
// row becomes ready (a replacing row takes the place of the old one), and
// embedding.backfill.finished is recorded.
func (s *Service) finish(ctx context.Context, w work) error {
	ctx = context.WithoutCancel(ctx)
	r := w.r
	side := qualified(w.t.SchemaName, r.SideTable)
	if _, err := s.pool.Exec(ctx, `DELETE FROM `+side+` s WHERE NOT EXISTS (SELECT 1 FROM `+
		qualified(w.t.SchemaName, w.t.PhysicalName)+` t WHERE t.id = s.id)`); err != nil {
		return err
	}
	var vectors int64
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM `+side).Scan(&vectors); err != nil {
		return err
	}
	var old []row
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		cur, err := scanRow(tx.QueryRow(ctx, `SELECT `+rowColumns+` FROM deskdb.embedding_fields WHERE id = $1 FOR UPDATE`, r.ID))
		if errors.Is(err, pgx.ErrNoRows) {
			return errStop
		}
		if err != nil {
			return err
		}
		if !active(cur) {
			return errStop
		}
		if cur.State == StateReplacing {
			old, err = collectRows(tx.Query(ctx, `SELECT `+rowColumns+` FROM deskdb.embedding_fields WHERE field_id = $1 AND state <> 'replacing' FOR UPDATE`, r.FieldID))
			if err != nil {
				return err
			}
			for _, o := range old {
				if _, err := tx.Exec(ctx, `DELETE FROM deskdb.embedding_fields WHERE id = $1`, o.ID); err != nil {
					return err
				}
				if err := dropSideTable(ctx, tx, w.t.SchemaName, o.SideTable); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `DELETE FROM deskdb.managed_indexes WHERE table_id = $1 AND kind = 'vector'
					AND left(index_name, length($2) + 1) = $2 || '_'`, o.TableID, o.SideTable); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.embedding_fields SET state = 'ready', cursor_id = NULL, paused_reason = NULL,
			paused_at = NULL, last_error = NULL, records_done = records_total WHERE id = $1`, r.ID); err != nil {
			return err
		}
		details := map[string]any{"tableId": r.TableID, "model": r.Model, "records": cur.Total, "vectors": vectors,
			"characters": cur.Chars, "tokens": (cur.Chars + 3) / 4, "modelChange": cur.State == StateReplacing}
		if p, ok := priceOf(r.Model); ok {
			details["cost"] = float64((cur.Chars+3)/4) * p / 1e6
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &r.WorkspaceID, Action: audit.EmbeddingBackfillFinished,
			ObjectType: "field", ObjectID: r.FieldID.String(), Details: details,
		})
	})
	if err != nil {
		return err
	}
	r.State = StateReady
	s.ensureIndex(ctx, r, w.t, vectors)
	return nil
}

// ensureIndex asks the advisor for an HNSW index once a ready field holds
// more vectors than embeddings.exact_rows. The advisor builds it in the heavy
// lane; until then search stays exact (and the health source says so).
func (s *Service) ensureIndex(ctx context.Context, r row, t tables.Table, vectors int64) {
	if s.advisor == nil || r.State != StateReady || vectors <= s.exactRows(ctx) {
		return
	}
	if r.IndexID != nil {
		if x, err := s.advisor.Get(ctx, *r.IndexID); err == nil && x.State != advisor.StateFailed {
			return
		}
	}
	typ, _, err := s.extension(ctx)
	if err != nil {
		return
	}
	def := fmt.Sprintf("CREATE INDEX ON %s.%s USING hnsw (vec deskdb_ext.%s_cosine_ops) WITH (m = 16, ef_construction = 64)",
		t.SchemaName, r.SideTable, typ)
	id, err := s.advisor.Ensure(ctx, advisor.IndexSpec{
		Table: t, Kind: advisor.KindVector, FieldIDs: []uuid.UUID{r.FieldID}, Definition: def, On: r.SideTable,
		Reason: fmt.Sprintf("search by meaning over %d vectors", vectors),
	})
	if err != nil {
		s.log.Warn("embeddings: ask for a vector index", "field", r.FieldID, "err", err)
		return
	}
	_, _ = s.pool.Exec(ctx, `UPDATE deskdb.embedding_fields SET index_id = $2 WHERE id = $1`, r.ID, id)
}

// runUpdate keeps the vectors of some records current: a changed text is
// sent again, an emptied or deleted record loses its vector. A paused field
// only notes that its vectors are stale.
func (s *Service) runUpdate(ctx context.Context, a updateArgs) error {
	rows, err := collectRows(s.pool.Query(ctx, `SELECT `+rowColumns+` FROM deskdb.embedding_fields WHERE table_id = $1`, a.TableID))
	if err != nil {
		return err
	}
	var first error
	for _, r := range rows {
		if err := s.updateRow(ctx, r, a); err != nil && !errors.Is(err, errStop) && first == nil {
			first = err
		}
	}
	return first
}

func (s *Service) updateRow(ctx context.Context, r row, a updateArgs) error {
	usable := r.State == StateReady || active(r)
	if !usable {
		_, err := s.pool.Exec(ctx, `UPDATE deskdb.embedding_fields SET stale = true WHERE id = $1`, r.ID)
		return err
	}
	if a.All || len(a.IDs) == 0 {
		// Too many records to list: the backfill looks at every one and
		// sends only what changed.
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE deskdb.embedding_fields SET stale = true,
				state = CASE WHEN state = 'ready' THEN 'backfilling' ELSE state END WHERE id = $1`, r.ID); err != nil {
				return err
			}
			_, err := s.backfill.Enqueue(ctx, tx, backfillArgs{RowID: r.ID})
			return err
		})
	}
	w, err := s.prepare(ctx, r)
	if err != nil {
		return err
	}
	todo, empty, _, _, missing, err := s.page(ctx, w, nil, a.IDs, 0)
	if err != nil {
		return err
	}
	chars, err := s.store(ctx, w, todo, empty, missing)
	if chars > 0 {
		_, _ = s.pool.Exec(context.WithoutCancel(ctx), `UPDATE deskdb.embedding_fields SET chars_sent = chars_sent + $2 WHERE id = $1`, r.ID, chars)
	}
	if err != nil {
		if ferr := s.fail(ctx, r, err); ferr != nil && !errors.Is(ferr, errStop) {
			return ferr
		}
		_, _ = s.pool.Exec(context.WithoutCancel(ctx), `UPDATE deskdb.embedding_fields SET stale = true WHERE id = $1`, r.ID)
		return errStop
	}
	return nil
}
