package embeddings

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// EmbeddingStatus is what the field settings show about search by meaning.
type EmbeddingStatus struct {
	FieldID uuid.UUID `json:"fieldId"`
	// Available: the field can be made searchable by meaning now.
	Available bool `json:"available"`
	// Missing names what is missing when it cannot, and MissingText says
	// what and who can change it.
	Missing     string `json:"missing,omitempty" enum:"type,storage,extension,provider,workspace,budget"`
	MissingText string `json:"missingText,omitempty"`
	// Enabled: the field has vectors (in any state).
	Enabled      bool   `json:"enabled"`
	State        string `json:"state,omitempty" enum:"backfilling,ready,paused,failed"`
	PausedReason string `json:"pausedReason,omitempty" enum:"budget,provider,extension,model,person"`
	// Model is the model the vectors were made with; CurrentModel is the
	// instance's embedding model now. When they differ, enabling again
	// embeds the field with the current model.
	Model        string `json:"model,omitempty"`
	CurrentModel string `json:"currentModel,omitempty"`
	Dimensions   int    `json:"dimensions,omitempty"`
	RecordsDone  int64  `json:"recordsDone"`
	RecordsTotal int64  `json:"recordsTotal"`
	CharsSent    int64  `json:"charsSent"`
	LastError    string `json:"lastError,omitempty"`
	// Replacing is the progress of embedding the field with another model.
	Replacing *EmbeddingReplacing `json:"replacing,omitempty"`
	// Personal: the field is personal data. PersonalAllowed: the workspace
	// lets personal values go to the AI provider.
	Personal        bool `json:"personal"`
	PersonalAllowed bool `json:"personalAllowed"`
	// Redaction: e-mail addresses and the like are replaced by placeholders
	// before sending; the vectors then describe the placeholders.
	Redaction bool `json:"redaction"`
}

// EmbeddingReplacing is a model change in progress.
type EmbeddingReplacing struct {
	Model        string `json:"model"`
	RecordsDone  int64  `json:"recordsDone"`
	RecordsTotal int64  `json:"recordsTotal"`
	PausedReason string `json:"pausedReason,omitempty" enum:"budget,provider,extension,model,person"`
}

// EmbeddingEstimate is what enabling would send, shown before a person confirms.
type EmbeddingEstimate struct {
	EmbeddingStatus
	// Records with text, and their characters after the cut at max_chars.
	Records    int64 `json:"records"`
	Characters int64 `json:"characters"`
	// Tokens is about a quarter of the characters.
	Tokens int64 `json:"tokens"`
	// Counted: the numbers were counted; otherwise they come from the
	// table's statistics (large tables).
	Counted  bool `json:"counted"`
	MaxChars int  `json:"maxChars"`
	// Cost in US dollars where the model's price is known.
	Cost *float64 `json:"cost,omitempty"`
	// The month's budget of the workspace in tokens (0: none), what it used,
	// and the share of the budget the estimate is.
	BudgetTokens int64    `json:"budgetTokens"`
	UsedTokens   int64    `json:"usedTokens"`
	BudgetShare  *float64 `json:"budgetShare,omitempty"`
	// Sends is the consent text: what is sent, where, and whether redaction applies.
	Sends []string `json:"sends"`
}

// EmbeddingInput is what a person confirms.
type EmbeddingInput struct {
	// Consent: the person read the consent text and agrees that the field's
	// text is sent to the provider.
	Consent bool `json:"consent"`
	// PersonalConfirmed: for a personal field, the extra confirmation.
	PersonalConfirmed bool `json:"personalConfirmed,omitempty"`
}

// prices are US dollars per million input tokens of models whose price is
// known (the provider's published list price).
var prices = map[string]float64{
	"text-embedding-3-small": 0.02,
	"text-embedding-3-large": 0.13,
	"text-embedding-ada-002": 0.10,
}

func priceOf(model string) (float64, bool) {
	if i := strings.LastIndex(model, "/"); i >= 0 {
		model = model[i+1:]
	}
	p, ok := prices[strings.ToLower(model)]
	return p, ok
}

// fieldFor loads the field's table for actor with the given right.
func (s *Service) fieldFor(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, action authz.Action) (tables.Table, tables.Field, error) {
	var tableID uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT table_id FROM deskdb.fields WHERE id = $1 AND deleted_at IS NULL`, fieldID).Scan(&tableID)
	if errors.Is(err, pgx.ErrNoRows) {
		return tables.Table{}, tables.Field{}, kernel.NotFound("field")
	}
	if err != nil {
		return tables.Table{}, tables.Field{}, err
	}
	t, err := s.tables.Get(ctx, actor, tableID, action)
	if err != nil {
		return t, tables.Field{}, err
	}
	f, ok := t.Field(fieldID)
	if !ok {
		return t, f, kernel.NotFound("field")
	}
	return t, f, nil
}

func sendsLine(f tables.Field, t tables.Table, maxChars int) string {
	return fmt.Sprintf("the text of the field %q of every record of the table %q (cut after %d characters), to make it searchable by meaning; again whenever it changes", f.Name, t.Name, maxChars)
}

// personalState says whether the field is personal and whether the workspace
// lets personal values go to the AI provider.
func (s *Service) personalState(ctx context.Context, t tables.Table, f tables.Field) (personal, allowed bool, err error) {
	ids, err := s.tables.Personal(ctx, []uuid.UUID{f.ID})
	if err != nil {
		return false, false, err
	}
	if err := s.pool.QueryRow(ctx, `SELECT ai_personal_data FROM deskdb.workspaces WHERE id = $1`, t.WorkspaceID).Scan(&allowed); err != nil {
		return false, false, err
	}
	return len(ids) > 0, allowed, nil
}

// status fills an EmbeddingStatus, and returns the AI client when the provider is usable.
func (s *Service) status(ctx context.Context, actor auth.Actor, t tables.Table, f tables.Field) (EmbeddingStatus, *ai.Client, error) {
	st := EmbeddingStatus{FieldID: f.ID}
	var err error
	if st.Personal, st.PersonalAllowed, err = s.personalState(ctx, t, f); err != nil {
		return st, nil, err
	}
	if st.Redaction, err = s.settings.Bool(ctx, ai.KeyRedact); err != nil {
		return st, nil, err
	}
	if st.CurrentModel, err = s.settings.String(ctx, ai.KeyEmbed); err != nil {
		return st, nil, err
	}
	rows, err := s.rowsOfField(ctx, s.pool, f.ID)
	if err != nil {
		return st, nil, err
	}
	for _, r := range rows {
		if r.State == StateReplacing {
			st.Replacing = &EmbeddingReplacing{Model: r.Model, RecordsDone: r.Done, RecordsTotal: r.Total, PausedReason: r.PausedReason}
			continue
		}
		st.Enabled, st.State, st.PausedReason, st.Model, st.Dimensions = true, r.State, r.PausedReason, r.Model, r.Dims
		st.RecordsDone, st.RecordsTotal, st.CharsSent, st.LastError = r.Done, r.Total, r.Chars, r.LastError
	}
	missing := func(kind, text string) (EmbeddingStatus, *ai.Client, error) {
		st.Missing, st.MissingText = kind, text
		return st, nil, nil
	}
	switch {
	case !Embeddable(f):
		return missing("type", "Only text and long text fields can be searched by meaning.")
	case t.IsTimeSeries():
		return missing("storage", "Fields of a time-series table cannot be searched by meaning.")
	case !s.ready():
		return missing("extension", "Search by meaning needs the PostgreSQL extension pgvector. An instance admin can see what is missing on the Extensions page of the admin panel.")
	}
	cl, err := s.aiService().ForBase(ctx, actor, t.WorkspaceID, t.BaseID, ai.FeatureEmbedding)
	switch {
	case errors.Is(err, ai.ErrNotEnabled):
		return missing("workspace", err.Error())
	case errors.Is(err, ai.ErrBudget):
		return missing("budget", err.Error())
	case ai.IsProblem(err):
		return missing("provider", err.Error())
	case err != nil:
		return st, nil, err
	}
	st.Available = true
	return st, cl.Sends(sendsLine(f, t, s.maxChars(ctx))), nil
}

// Status says whether the field can be or is searchable by meaning. Anyone
// who may read the table may ask.
func (s *Service) Status(ctx context.Context, actor auth.Actor, fieldID uuid.UUID) (EmbeddingStatus, error) {
	t, f, err := s.fieldFor(ctx, actor, fieldID, authz.ActionRead)
	if err != nil {
		return EmbeddingStatus{}, err
	}
	st, _, err := s.status(ctx, actor, t, f)
	return st, err
}

// Estimate says what enabling would send and cost. It needs the schema right.
func (s *Service) Estimate(ctx context.Context, actor auth.Actor, fieldID uuid.UUID) (EmbeddingEstimate, error) {
	t, f, err := s.fieldFor(ctx, actor, fieldID, authz.ActionSchemaEdit)
	if err != nil {
		return EmbeddingEstimate{}, err
	}
	st, cl, err := s.status(ctx, actor, t, f)
	if err != nil {
		return EmbeddingEstimate{}, err
	}
	est := EmbeddingEstimate{EmbeddingStatus: st, MaxChars: s.maxChars(ctx), Sends: []string{}}
	if Embeddable(f) {
		if err := s.count(ctx, t, f, &est); err != nil {
			return est, err
		}
	}
	est.Tokens = (est.Characters + 3) / 4
	model := st.CurrentModel
	if cl != nil {
		est.Sends = cl.Describe()
		model = cl.Model()
	}
	if p, ok := priceOf(model); ok {
		c := math.Round(float64(est.Tokens)*p/1e6*10000) / 10000
		est.Cost = &c
	}
	if est.BudgetTokens, err = s.budget(ctx, t.WorkspaceID); err != nil {
		return est, err
	}
	if est.UsedTokens, err = s.aiService().MonthTokens(ctx, t.WorkspaceID); err != nil {
		return est, err
	}
	if est.BudgetTokens > 0 {
		share := float64(est.Tokens) / float64(est.BudgetTokens)
		est.BudgetShare = &share
	}
	return est, nil
}

// budget is the workspace's monthly token budget: the lower of the instance's
// and its own, 0 when neither is set.
func (s *Service) budget(ctx context.Context, workspaceID uuid.UUID) (int64, error) {
	instance, err := s.settings.Int(ctx, ai.KeyBudget)
	if err != nil {
		return 0, err
	}
	var own *int64
	if err := s.pool.QueryRow(ctx, `SELECT ai_monthly_token_budget FROM deskdb.workspaces WHERE id = $1`, workspaceID).Scan(&own); err != nil {
		return 0, err
	}
	w := int64(0)
	if own != nil {
		w = *own
	}
	switch {
	case instance <= 0:
		return max(w, 0), nil
	case w <= 0:
		return instance, nil
	}
	return min(instance, w), nil
}

// largeEstimate is the row count above which the estimate reads the
// statistics instead of counting.
const largeEstimate = 200_000

// count fills the records and characters of an estimate: counted on a small
// table, from the statistics (no values) on a large one.
func (s *Service) count(ctx context.Context, t tables.Table, f tables.Field, est *EmbeddingEstimate) error {
	table := qualified(t.SchemaName, t.PhysicalName)
	var rows float64
	if err := s.pool.QueryRow(ctx, `SELECT coalesce((SELECT reltuples FROM pg_class WHERE oid = to_regclass($1)), 0)`, table).Scan(&rows); err != nil {
		return err
	}
	if rows > largeEstimate {
		var nullFrac float64
		var width int64
		err := s.pool.QueryRow(ctx, `SELECT coalesce(null_frac, 0), coalesce(avg_width, 0) FROM pg_stats
			WHERE schemaname = $1 AND tablename = $2 AND attname = $3`, t.SchemaName, t.PhysicalName, f.PhysicalName).Scan(&nullFrac, &width)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		est.Records = int64(rows * (1 - nullFrac))
		est.Characters = est.Records * min(width, int64(est.MaxChars))
		return nil
	}
	col := sqlbuilder.New().Ident(f.PhysicalName).Text()
	est.Counted = true
	return s.pool.QueryRow(ctx, `SELECT count(*), coalesce(sum(least(char_length(`+col+`), $1)), 0)::bigint FROM `+table+
		` WHERE `+col+` IS NOT NULL AND `+col+` <> ''`, est.MaxChars).Scan(&est.Records, &est.Characters)
}

// Enable makes a field searchable by meaning, or, when it already is with
// another model than the instance's current one, embeds it again with the
// current model (the old vectors stay in use until the new ones are complete).
func (s *Service) Enable(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, in EmbeddingInput) (EmbeddingStatus, error) {
	t, f, err := s.fieldFor(ctx, actor, fieldID, authz.ActionSchemaEdit)
	if err != nil {
		return EmbeddingStatus{}, err
	}
	st, cl, err := s.status(ctx, actor, t, f)
	if err != nil {
		return st, err
	}
	if !st.Available {
		return st, kernel.Conflict(st.MissingText)
	}
	if !in.Consent {
		return st, kernel.Invalid("Confirm that the text of this field may be sent to the AI provider.")
	}
	if st.Personal {
		if !st.PersonalAllowed {
			return st, kernel.Conflict("This field is personal data, and this workspace does not let personal values go to the AI provider. An owner can allow it in the workspace's AI settings.")
		}
		if !in.PersonalConfirmed {
			return st, kernel.Invalid("This field is personal data: confirm that its values may be sent to the AI provider.")
		}
	}
	if cl, err = cl.WithFields(ctx, f.ID); err != nil {
		return st, err
	}
	rows, err := s.rowsOfField(ctx, s.pool, f.ID)
	if err != nil {
		return st, err
	}
	state, generation := StateBackfilling, 1
	for _, r := range rows {
		generation = max(generation, r.Generation+1)
		switch {
		case r.State == StateReplacing:
			return st, kernel.Conflict("This field is already being embedded with the new model.")
		case r.Model == cl.Model():
			return st, kernel.Conflict("This field is already searchable by meaning with this model.")
		default:
			state = StateReplacing
		}
	}
	typ, _, err := s.extension(ctx)
	if err != nil {
		return st, err
	}

	// One call with a real text tells the length of the model's vectors.
	probe, err := s.probeText(ctx, t, f)
	if err != nil {
		return st, err
	}
	resp, err := cl.Embed(ctx, ai.EmbedRequest{Texts: []string{probe}})
	if err != nil {
		return st, err
	}
	if len(resp.Vectors) != 1 || len(resp.Vectors[0]) == 0 {
		return st, kernel.Conflict("The embedding model returned no vector.")
	}
	dims := len(resp.Vectors[0])
	if dims > MaxDims {
		return st, kernel.Conflict(fmt.Sprintf("This model's vectors are too long to search quickly (%d dimensions; at most 4,000).", dims))
	}

	id := kernel.NewID()
	side := sideTableName(t, generation)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.embedding_fields (id, field_id, table_id, base_id, workspace_id, generation, side_table, model, dims,
				state, enabled_by, personal_confirmed)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			id, f.ID, t.ID, t.BaseID, t.WorkspaceID, generation, side, cl.Model(), dims, state, actor.UserID, st.Personal && in.PersonalConfirmed); err != nil {
			return err
		}
		if err := dropSideTable(ctx, tx, t.SchemaName, side); err != nil { // left by a crash of an earlier generation
			return err
		}
		if err := createSideTable(ctx, tx, t.SchemaName, side, typ, dims); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.EmbeddingEnabled,
			ObjectType: "field", ObjectID: f.ID.String(),
			Details: map[string]any{"tableId": t.ID, "model": cl.Model(), "dimensions": dims, "personal": st.Personal,
				"modelChange": state == StateReplacing},
		}); err != nil {
			return err
		}
		_, err := s.backfill.Enqueue(ctx, tx, backfillArgs{RowID: id})
		return err
	})
	if err != nil {
		return st, err
	}
	st, _, err = s.status(ctx, actor, t, f)
	return st, err
}

// probeText is the first non-empty text of the field, or the field's name
// when no record has one.
func (s *Service) probeText(ctx context.Context, t tables.Table, f tables.Field) (string, error) {
	col := sqlbuilder.New().Ident(f.PhysicalName).Text()
	rows, err := s.pool.Query(ctx, `SELECT `+col+` FROM `+qualified(t.SchemaName, t.PhysicalName)+
		` WHERE `+col+` IS NOT NULL AND `+col+` <> '' ORDER BY id LIMIT 20`)
	if err != nil {
		return "", err
	}
	values, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	limit := s.maxChars(ctx)
	for _, v := range values {
		if text := PlainText(f, v, limit); text != "" {
			return text, nil
		}
	}
	return f.Name, nil
}

// Disable switches search by meaning off for a field: the vectors are dropped.
func (s *Service) Disable(ctx context.Context, actor auth.Actor, fieldID uuid.UUID) error {
	if _, _, err := s.fieldFor(ctx, actor, fieldID, authz.ActionSchemaEdit); err != nil {
		return err
	}
	rows, err := s.rowsOfField(ctx, s.pool, fieldID)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return kernel.NotFound("embedding")
	}
	s.cancelJobs(ctx, rows[0].TableID)
	for _, r := range rows {
		if err := s.drop(ctx, r, &actor.UserID, "switched off"); err != nil {
			return err
		}
	}
	return nil
}

// Pause stops the backfill of a field until a person resumes it.
func (s *Service) Pause(ctx context.Context, actor auth.Actor, fieldID uuid.UUID) (EmbeddingStatus, error) {
	t, f, err := s.fieldFor(ctx, actor, fieldID, authz.ActionSchemaEdit)
	if err != nil {
		return EmbeddingStatus{}, err
	}
	rows, err := s.rowsOfField(ctx, s.pool, fieldID)
	if err != nil {
		return EmbeddingStatus{}, err
	}
	if len(rows) == 0 {
		return EmbeddingStatus{}, kernel.NotFound("embedding")
	}
	for _, r := range rows {
		if r.State == StateBackfilling || r.State == StateReplacing || r.State == StateReady {
			if err := s.pause(ctx, r, ReasonPerson, ""); err != nil {
				return EmbeddingStatus{}, err
			}
		}
	}
	s.cancelJobs(ctx, t.ID)
	st, _, err := s.status(ctx, actor, t, f)
	return st, err
}

// Resume goes on with a paused or failed field where it stopped.
func (s *Service) Resume(ctx context.Context, actor auth.Actor, fieldID uuid.UUID) (EmbeddingStatus, error) {
	t, f, err := s.fieldFor(ctx, actor, fieldID, authz.ActionSchemaEdit)
	if err != nil {
		return EmbeddingStatus{}, err
	}
	st, cl, err := s.status(ctx, actor, t, f)
	if err != nil {
		return st, err
	}
	if !st.Available {
		return st, kernel.Conflict(st.MissingText)
	}
	if _, err := cl.WithFields(ctx, f.ID); err != nil {
		return st, err
	}
	rows, err := s.rowsOfField(ctx, s.pool, fieldID)
	if err != nil {
		return st, err
	}
	resumed := false
	for _, r := range rows {
		paused := r.State == StatePaused || r.State == StateFailed || (r.State == StateReplacing && r.PausedReason != "")
		if !paused {
			continue
		}
		if r.Model != cl.Model() && r.State != StateReplacing {
			return st, kernel.Conflict("The instance's embedding model changed. Switch search by meaning on again to embed this field with the new model.")
		}
		if err := s.resume(ctx, r); err != nil {
			return st, err
		}
		resumed = true
	}
	if !resumed {
		return st, kernel.Conflict("Search by meaning is not paused for this field.")
	}
	st, _, err = s.status(ctx, actor, t, f)
	return st, err
}

// resume puts a paused row back to work and queues its backfill. A side table
// that a restore without pgvector left out is created again, empty.
func (s *Service) resume(ctx context.Context, r row) error {
	schema, err := schemaOf(ctx, s.pool, r.BaseID)
	if err != nil {
		return err
	}
	typ, _, err := s.extension(ctx)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		exists, err := sideExists(ctx, tx, schema, r.SideTable)
		if err != nil {
			return err
		}
		reset := ""
		if !exists {
			if r.Dims == 0 {
				return kernel.Conflict("Switch search by meaning off and on again for this field.")
			}
			if err := createSideTable(ctx, tx, schema, r.SideTable, typ, r.Dims); err != nil {
				return err
			}
			reset = ", cursor_id = NULL, records_done = 0"
		}
		state := StateBackfilling
		if r.State == StateReplacing {
			state = StateReplacing
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.embedding_fields SET state = $2, paused_reason = NULL, paused_at = NULL, last_error = NULL`+reset+`
			WHERE id = $1`, r.ID, state); err != nil {
			return err
		}
		_, err = s.backfill.Enqueue(ctx, tx, backfillArgs{RowID: r.ID})
		return err
	})
}

// pause marks a row paused. A row that replaces another keeps its state and
// carries the reason, so that the field's current vectors stay searchable.
func (s *Service) pause(ctx context.Context, r row, reason, msg string) error {
	var msgArg *string
	if msg != "" {
		msgArg = &msg
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE deskdb.embedding_fields SET
			state = CASE WHEN state = 'replacing' THEN 'replacing' ELSE 'paused' END,
			paused_reason = $2, paused_at = now(), last_error = coalesce($3, last_error)
		WHERE id = $1`, r.ID, reason, msgArg)
	return err
}

// cancelJobs asks a running backfill of the table to stop.
func (s *Service) cancelJobs(ctx context.Context, tableID uuid.UUID) {
	if s.heavy == nil {
		return
	}
	open, err := s.heavy.Open(ctx, nil)
	if err != nil {
		return
	}
	for _, j := range open {
		if j.Kind == KindBackfill && j.TableID != nil && *j.TableID == tableID {
			_, _ = s.heavy.Cancel(ctx, j.ID)
		}
	}
}

// drop removes a row, its side table and the record of the side table's
// managed index, and records embedding.disabled. by is nil when DeskDB
// decided (a deleted or converted field, personal data).
func (s *Service) drop(ctx context.Context, r row, by *uuid.UUID, reason string) error {
	schema, err := schemaOf(ctx, s.pool, r.BaseID)
	if err != nil && !kernel.AsNotFound(err) {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM deskdb.embedding_fields WHERE id = $1`, r.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if schema != "" {
			if err := dropSideTable(ctx, tx, schema, r.SideTable); err != nil {
				return err
			}
		}
		// The index went with the side table; its record goes too.
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.managed_indexes WHERE table_id = $1 AND kind = 'vector'
			AND left(index_name, length($2) + 1) = $2 || '_'`, r.TableID, r.SideTable); err != nil {
			return err
		}
		if r.State == StateReplacing && reason != "switched off" {
			return nil // the field's current vectors are what is switched on
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &r.WorkspaceID, ActorID: by, Action: audit.EmbeddingDisabled,
			ObjectType: "field", ObjectID: r.FieldID.String(),
			Details: map[string]any{"tableId": r.TableID, "model": r.Model, "reason": reason, "by": byWho(by)},
		})
	})
}

func byWho(by *uuid.UUID) string {
	if by == nil {
		return "system"
	}
	return "member"
}
