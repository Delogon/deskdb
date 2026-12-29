package sqlaccess

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
)

// The view builder: LoadLayout reads what the views of a base would be, for
// everybody (deskdb_run_sql) or for what one member may see (the read
// connections of internal/pgconn), and Layout.DDL is the script that makes
// them.
//
// The views of deskdb_run_sql. For a base with SQL on there is one schema,
// sql_<suffix of the base schema>, owned by deskdb_bases. It holds one view
// per live table, named after the table as people see it, with the columns
// id, created_at, updated_at and one per live field that is stored and not
// personal data. Every view is a security-barrier view whose predicate is
// true only while the server holds a lease for this base on the backend that
// reads it, so a statement on another base's connection reads nothing.
//
// The views are built lazily, before a statement, when the fingerprint of
// what they would be differs from the one stored when they were last built,
// or when they are missing. A schema change that drops or retypes a column
// drops the schema first (tables.Service.OnStorageChange).

// viewsVersion changes when the way views are built changes, so that every
// base's views are built again after an upgrade.
const viewsVersion = "1"

// Layout is what the views of a base look like.
type Layout struct {
	BaseID      uuid.UUID
	WorkspaceID uuid.UUID
	// Schema is the schema of the views, such as sql_3k9x2m.
	Schema string
	// Views are the tables of the base, in their order.
	Views []View
	// LeftOut are the fields that have no column, with the reason.
	LeftOut []LeftOut
	// PersonalLeftOut counts the fields that are left out as personal data
	// and not named in LeftOut, because the reader may not know of them.
	PersonalLeftOut int
	// Deleted: the base is in the trash.
	Deleted bool

	baseSchema string
}

// Shown says what one reader may see of a base. *tables.Access is one.
type Shown interface {
	TableVisible(tableID uuid.UUID) bool
	// FieldVisible is false for what a rule hides and for personal data the
	// reader does not see in clear.
	FieldVisible(fieldID uuid.UUID) bool
	// IsPersonal reports personal data, seen or not.
	IsPersonal(fieldID uuid.UUID) bool
	// PersonalOnlyHidden reports a field that is not visible only because it
	// is personal data.
	PersonalOnlyHidden(fieldID uuid.UUID) bool
}

// Spec says which views to build.
type Spec struct {
	BaseID uuid.UUID
	// Schema is the schema of the views; empty is the base's schema for
	// deskdb_run_sql.
	Schema string
	// Personal includes personal data, as far as Shown shows it.
	Personal bool
	// Shown reads what the reader may see. It is called after the tables and
	// fields are read, so that a field that is created or flagged in between
	// is left out rather than shown. fieldIDs are the fields read.
	Shown func(ctx context.Context, fieldIDs []uuid.UUID) (Shown, error)
}

// everyone is what deskdb_run_sql shows: everything but personal data.
type everyone struct{ personal map[uuid.UUID]bool }

func (everyone) TableVisible(uuid.UUID) bool       { return true }
func (everyone) FieldVisible(uuid.UUID) bool       { return true }
func (e everyone) IsPersonal(id uuid.UUID) bool    { return e.personal[id] }
func (everyone) PersonalOnlyHidden(uuid.UUID) bool { return false }

// View is one table as a view.
type View struct {
	TableID uuid.UUID `json:"-"`
	Table   string    `json:"table"`
	// Name is the view's name; it differs from Table when the table's name is
	// too long or taken.
	Name    string   `json:"view"`
	Columns []Column `json:"columns"`

	physical string
}

// Column is one column of a view.
type Column struct {
	// Field is the field's name, empty for id, created_at and updated_at.
	Field  string `json:"field,omitempty"`
	Column string `json:"column"`
	// Type says what the column holds, such as "text", "uuid[] of linked record ids".
	Type string `json:"type"`

	expr string
}

// LeftOut is a field that has no column, and why.
type LeftOut struct {
	TableID uuid.UUID `json:"-"`
	FieldID uuid.UUID `json:"-"`
	Table   string    `json:"table"`
	Field   string    `json:"field"`
	Reason  string    `json:"reason"`
}

// Reasons a field has no column.
const (
	ReasonComputed = "computed (formula, lookup or rollup): ask deskdb_query_records for its values"
	ReasonPersonal = "personal data: personal fields are never in the SQL views of this base"
	ReasonType     = "a field type the SQL views do not show"
	ReasonLink     = "a link to a table that is not available"
)

// PersonalFields returns those of fieldIDs that are personal data
// (tables.Service.Personal).
type PersonalFields func(ctx context.Context, fieldIDs []uuid.UUID) ([]uuid.UUID, error)

// viewSchema is the schema of a base's views.
func viewSchema(baseSchema string) string {
	return "sql_" + strings.TrimPrefix(baseSchema, "b_")
}

type fieldRow struct {
	id, tableID         uuid.UUID
	name, typ, physical string
	options             json.RawMessage
}

// loadLayout is the layout for deskdb_run_sql. withPersonal is the option of
// M6-A21 (personal fields in the views).
func loadLayout(ctx context.Context, q db.Querier, personal PersonalFields, baseID uuid.UUID, withPersonal bool) (*Layout, error) {
	return LoadLayout(ctx, q, Spec{BaseID: baseID, Personal: withPersonal, Shown: func(ctx context.Context, ids []uuid.UUID) (Shown, error) {
		e := everyone{personal: map[uuid.UUID]bool{}}
		if withPersonal || personal == nil {
			return e, nil
		}
		list, err := personal(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, id := range list {
			e.personal[id] = true
		}
		return e, nil
	}})
}

// LoadLayout reads what the views of a base would be. What a rule hides from
// the reader is not in the layout at all, not even in LeftOut.
func LoadLayout(ctx context.Context, q db.Querier, spec Spec) (*Layout, error) {
	baseID := spec.BaseID
	l := &Layout{BaseID: baseID}
	err := q.QueryRow(ctx, `SELECT workspace_id, schema_name, deleted_at IS NOT NULL FROM deskdb.bases WHERE id = $1`, baseID).
		Scan(&l.WorkspaceID, &l.baseSchema, &l.Deleted)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kernel.NotFound("base")
	}
	if err != nil {
		return nil, fmt.Errorf("sqlaccess: read the base: %w", err)
	}
	if l.Schema = spec.Schema; l.Schema == "" {
		l.Schema = viewSchema(l.baseSchema)
	}

	rows, err := q.Query(ctx, `
		SELECT id, name, physical_name FROM deskdb.tables
		WHERE base_id = $1 AND deleted_at IS NULL ORDER BY ordinal, created_at, id`, baseID)
	if err != nil {
		return nil, fmt.Errorf("sqlaccess: read the tables: %w", err)
	}
	var all []View
	for rows.Next() {
		var v View
		if err := rows.Scan(&v.TableID, &v.Table, &v.physical); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlaccess: read the tables: %w", err)
	}

	rows, err = q.Query(ctx, `
		SELECT f.id, f.table_id, f.name, f.type, f.physical_name, f.options
		FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id
		WHERE t.base_id = $1 AND t.deleted_at IS NULL AND f.deleted_at IS NULL
		ORDER BY f.table_id, f.ordinal, f.created_at, f.id`, baseID)
	if err != nil {
		return nil, fmt.Errorf("sqlaccess: read the fields: %w", err)
	}
	var fields []fieldRow
	var ids []uuid.UUID
	for rows.Next() {
		var f fieldRow
		if err := rows.Scan(&f.id, &f.tableID, &f.name, &f.typ, &f.physical, &f.options); err != nil {
			rows.Close()
			return nil, err
		}
		fields = append(fields, f)
		ids = append(ids, f.id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlaccess: read the fields: %w", err)
	}
	shown, err := spec.Shown(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]int{}
	for _, v := range all {
		if shown.TableVisible(v.TableID) {
			byID[v.TableID] = len(l.Views)
			l.Views = append(l.Views, v)
		}
	}

	for i := range l.Views {
		v := &l.Views[i]
		v.Columns = []Column{
			{Column: "id", Type: "uuid", expr: "t.id"},
			{Column: "created_at", Type: "timestamptz", expr: "t.created_at"},
			{Column: "updated_at", Type: "timestamptz", expr: "t.updated_at"},
		}
	}
	for _, f := range fields {
		vi, ok := byID[f.tableID]
		if !ok {
			continue
		}
		v := &l.Views[vi]
		leave := func(reason string) {
			l.LeftOut = append(l.LeftOut, LeftOut{TableID: v.TableID, FieldID: f.id, Table: v.Table, Field: f.name, Reason: reason})
		}
		switch {
		case !shown.FieldVisible(f.id):
			if shown.PersonalOnlyHidden(f.id) {
				l.PersonalLeftOut++
			}
			continue
		case !spec.Personal && shown.IsPersonal(f.id):
			leave(ReasonPersonal)
			continue
		}
		typ, expr, reason := l.columnOf(f, byID)
		if reason != "" {
			leave(reason)
			continue
		}
		v.Columns = append(v.Columns, Column{Field: f.name, Type: typ, expr: expr})
	}

	// Names as people see them, cut to what PostgreSQL keeps and made unique.
	taken := map[string]bool{}
	for i := range l.Views {
		v := &l.Views[i]
		v.Name = uniqueName(v.Table, taken)
		cols := map[string]bool{}
		for j := range v.Columns {
			c := &v.Columns[j]
			if c.Field == "" {
				cols[c.Column] = true
			}
		}
		for j := range v.Columns {
			c := &v.Columns[j]
			if c.Field != "" {
				c.Column = uniqueName(c.Field, cols)
			}
		}
	}
	return l, nil
}

// columnOf is the expression of a field's column, or the reason it has none.
func (l *Layout) columnOf(f fieldRow, tables map[uuid.UUID]int) (typ, expr, reason string) {
	col := "t." + sqlbuilder.Ident(f.physical)
	switch fieldtypes.ID(f.typ) {
	case fieldtypes.Text, fieldtypes.LongText, fieldtypes.URL, fieldtypes.Email, fieldtypes.Phone:
		return "text", col, ""
	case fieldtypes.Number:
		return "number", col, ""
	case fieldtypes.Rating:
		return "smallint", col, ""
	case fieldtypes.AutoNumber:
		return "bigint", col, ""
	case fieldtypes.Checkbox:
		return "boolean", col, ""
	case fieldtypes.Date:
		return "date", col, ""
	case fieldtypes.DateTime:
		return "timestamptz", col, ""
	case fieldtypes.Collaborator:
		return "uuid of a user", col, ""
	case fieldtypes.Reference: // M7-D18: the id of the record it points at, stored in the row
		return "uuid (id of the referenced record)", col, ""
	case fieldtypes.CreatedTime:
		return "timestamptz", "t.created_at", ""
	case fieldtypes.LastModifiedTime:
		return "timestamptz", "t.updated_at", ""
	case fieldtypes.CreatedBy:
		return "uuid of a user", "t.created_by", ""
	case fieldtypes.LastModifiedBy:
		return "uuid of a user", "t.updated_by", ""
	case fieldtypes.SingleSelect:
		return "text (option name)", "(" + optionCase(f.options, col) + ")", ""
	case fieldtypes.MultiSelect:
		return "text[] (option names)", "ARRAY(SELECT " + optionCase(f.options, "o.v") +
			" FROM unnest(" + col + ") WITH ORDINALITY AS o(v, n) ORDER BY o.n)", ""
	case fieldtypes.Attachment:
		return "text[] (file names)", "ARRAY(SELECT a.e->>'name' FROM jsonb_array_elements(CASE WHEN jsonb_typeof(" + col +
			") = 'array' THEN " + col + " ELSE '[]'::jsonb END) WITH ORDINALITY AS a(e, n) ORDER BY a.n)", ""
	case fieldtypes.Link:
		var o struct {
			Target uuid.UUID `json:"targetTableId"`
		}
		_ = json.Unmarshal(f.options, &o)
		ti, ok := tables[o.Target]
		if !ok {
			return "", "", ReasonLink
		}
		target := l.Views[ti]
		// The ids of the linked records in the order they were linked; a
		// record in the trash is no longer in its table and is left out.
		return "uuid[] (linked record ids, table " + target.Table + ")",
			"ARRAY(SELECT k.target_record_id FROM deskdb.links k WHERE k.field_id = " + sqlbuilder.Literal(f.id.String()) +
				"::uuid AND k.source_record_id = t.id AND EXISTS (SELECT 1 FROM " +
				sqlbuilder.Ident(l.baseSchema) + "." + sqlbuilder.Ident(target.physical) + " AS r WHERE r.id = k.target_record_id)" +
				" ORDER BY k.ordinal, k.created_at)", ""
	case fieldtypes.Formula, fieldtypes.Lookup, fieldtypes.Rollup:
		return "", "", ReasonComputed
	}
	return "", "", ReasonType
}

// optionCase turns stored option ids into option names.
func optionCase(options json.RawMessage, expr string) string {
	opts, _ := fieldtypes.SelectOptionsOf(options)
	if len(opts) == 0 {
		return "NULL::text"
	}
	var b strings.Builder
	b.WriteString("CASE " + expr)
	for _, opt := range opts {
		b.WriteString(" WHEN " + sqlbuilder.Literal(opt.ID) + " THEN " + sqlbuilder.Literal(opt.Name))
	}
	b.WriteString(" END")
	return b.String()
}

// ddl is the script for deskdb_run_sql.
func (l *Layout) ddl() []string {
	return l.DDL("EXISTS (SELECT 1 FROM deskdb.sql_leases l WHERE l.pid = pg_catalog.pg_backend_pid() AND l.base_id = "+
		sqlbuilder.Literal(l.BaseID.String())+"::uuid AND l.expires_at > pg_catalog.clock_timestamp())", db.RoleSQL)
}

// DDL is the script that builds the views: the schema is dropped and made
// again, so nothing of an earlier build is left. Run it in one transaction
// (db.ExecAsBases). condition is the SQL condition of every view, which
// decides at each statement whether it answers; reader is the role that may
// read them.
func (l *Layout) DDL(condition, reader string) []string {
	schema := sqlbuilder.Ident(l.Schema)
	out := []string{
		"SET LOCAL standard_conforming_strings = on",
		"DROP SCHEMA IF EXISTS " + schema + " CASCADE",
		"CREATE SCHEMA " + schema,
		"REVOKE ALL ON SCHEMA " + schema + " FROM PUBLIC",
	}
	for _, v := range l.Views {
		cols := make([]string, len(v.Columns))
		for i, c := range v.Columns {
			cols[i] = c.expr + " AS " + sqlbuilder.Ident(c.Column)
		}
		out = append(out, "CREATE VIEW "+schema+"."+sqlbuilder.Ident(v.Name)+" WITH (security_barrier) AS SELECT "+
			strings.Join(cols, ", ")+" FROM "+sqlbuilder.Ident(l.baseSchema)+"."+sqlbuilder.Ident(v.physical)+" AS t WHERE "+condition)
		out = append(out, "REVOKE ALL ON "+schema+"."+sqlbuilder.Ident(v.Name)+" FROM PUBLIC")
	}
	out = append(out,
		"GRANT USAGE ON SCHEMA "+schema+" TO "+sqlbuilder.Ident(reader),
		"GRANT SELECT ON ALL TABLES IN SCHEMA "+schema+" TO "+sqlbuilder.Ident(reader),
	)
	return out
}

// Fingerprint identifies the views a script builds.
func Fingerprint(ddl []string) string { return fingerprint(ddl) }

func fingerprint(ddl []string) string {
	h := sha256.New()
	h.Write([]byte(viewsVersion + "\x00"))
	for _, s := range ddl {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// maxIdent is the longest name PostgreSQL keeps, in bytes.
const maxIdent = 63

// uniqueName cuts a name to what PostgreSQL keeps and adds " (2)", " (3)"...
// while it is taken. It marks the result as taken.
func uniqueName(name string, taken map[string]bool) string {
	name = strings.ReplaceAll(name, "\x00", "")
	if name == "" {
		name = "unnamed"
	}
	for n := 1; ; n++ {
		suffix := ""
		if n > 1 {
			suffix = fmt.Sprintf(" (%d)", n)
		}
		candidate := kernel.ClipBytes(name, maxIdent-len(suffix)) + suffix
		if !taken[candidate] {
			taken[candidate] = true
			return candidate
		}
	}
}
