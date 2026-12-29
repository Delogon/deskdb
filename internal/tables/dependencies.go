package tables

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
)

// This file is the dependency policy of docs/DEPENDENCIES.md §3. Every check
// runs inside the transaction of the schema change, after the base lock, so
// the graph it reads is complete and current.

// normalizeDeps deduplicates what a field reads and drops a zero id.
func normalizeDeps(deps fieldtypes.Dependencies) fieldtypes.Dependencies {
	out := fieldtypes.Dependencies{}
	for _, id := range deps.Fields {
		if id != uuid.Nil && !slices.Contains(out.Fields, id) {
			out.Fields = append(out.Fields, id)
		}
	}
	for _, id := range deps.Tables {
		if id != uuid.Nil && !slices.Contains(out.Tables, id) {
			out.Tables = append(out.Tables, id)
		}
	}
	return out
}

// checkNewField runs the dependency checks of a field about to be stored
// for the first time: its options are prepared against the live fields of
// the base, and everything it reads must be live. Nothing reads it yet, so
// there is nothing to refuse on that side. It returns the options to store.
func (s *Service) checkNewField(ctx context.Context, tx pgx.Tx, t Table, fieldID uuid.UUID, name string, typ fieldtypes.Type, options json.RawMessage) (json.RawMessage, error) {
	preparer, prepares := typ.(fieldtypes.Preparer)
	dependent, computed := typ.(fieldtypes.Dependent)
	if !prepares && !computed {
		return options, nil
	}
	g, err := s.loadGraph(ctx, tx, t.BaseID)
	if err != nil {
		return nil, err
	}
	if prepares {
		self := fieldtypes.FieldRef{ID: fieldID, TableID: t.ID, Name: name, Type: typ.ID()}
		if options, err = preparer.Prepare(options, self, g.refs(Field{ID: fieldID})); err != nil {
			return nil, err
		}
	}
	if computed {
		if err := s.checkReads(g, fieldID, name, dependent, options); err != nil {
			return nil, err
		}
	}
	return options, nil
}

// checkChangedField runs the dependency checks of a field whose type or
// options are about to change. The field's own new reads must be live and
// must not close a cycle. Then the policy for what reads the field: a
// change that would leave a reader computing with something it was not
// checked against is refused while the reader exists. It returns the
// options to store.
func (s *Service) checkChangedField(ctx context.Context, tx pgx.Tx, t Table, field Field, typ fieldtypes.Type, options json.RawMessage) (json.RawMessage, error) {
	preparer, prepares := typ.(fieldtypes.Preparer)
	dependent, computed := typ.(fieldtypes.Dependent)
	// A plain field with a change nothing reads needs no graph. Anything
	// else does: a computed field to check its own reads, and any field
	// whose definition changes to check what reads it, whatever its type.
	_, invalidating := s.changePhrase(field, typ.ID(), options)
	if !prepares && !computed && !invalidating {
		return options, nil
	}
	g, err := s.loadGraph(ctx, tx, t.BaseID)
	if err != nil {
		return nil, err
	}
	// The field's own new reads first: a request that is not valid is
	// refused as such, naming what is wrong with it, before the policy
	// for what reads the field.
	if prepares {
		self := fieldtypes.FieldRef{
			ID: field.ID, TableID: field.TableID, Name: field.Name, Type: typ.ID(), PhysicalName: field.PhysicalName,
		}
		if options, err = preparer.Prepare(options, self, g.refs(Field{ID: field.ID})); err != nil {
			return nil, err
		}
	}
	if computed {
		if err := s.checkReads(g, field.ID, field.Name, dependent, options); err != nil {
			return nil, err
		}
	}
	return options, s.checkReaders(g, field, typ.ID(), options)
}

// checkReads verifies what a field reads: every field and table must be live
// in the same base, and the field must not depend on itself.
func (s *Service) checkReads(g *Graph, fieldID uuid.UUID, name string, dependent fieldtypes.Dependent, options json.RawMessage) error {
	deps, err := dependent.Dependencies(options)
	if err != nil {
		return err
	}
	deps = normalizeDeps(deps)
	for _, id := range deps.Fields {
		if _, live := g.Field(id); !live {
			return kernel.Invalid("This field depends on a field that does not exist or is in the trash.")
		}
	}
	for _, id := range deps.Tables {
		if !g.HasTable(id) {
			return kernel.Invalid("This field depends on a table that does not exist or is in the trash.")
		}
	}
	if chain := g.cycle(fieldID, deps); chain != nil {
		return kernel.Invalid(cycleMessage(name, g, chain))
	}
	return nil
}

// cycleMessage names the chain that closes a cycle, from the field back to
// itself. The field being checked is not in the graph when it is new or in
// the trash, so its own name is given.
func cycleMessage(name string, g *Graph, chain []uuid.UUID) string {
	if len(chain) == 2 {
		return fmt.Sprintf("%q cannot depend on itself.", name)
	}
	names := make([]string, 0, len(chain))
	for _, id := range chain {
		n := name
		if f, ok := g.Field(id); ok {
			n = f.Name
		}
		names = append(names, fmt.Sprintf("%q", n))
	}
	return fmt.Sprintf("%q would depend on itself: %s.", name, strings.Join(names, " → "))
}

// checkReaders is the policy for a change to what a field is. A change that
// keeps the field's type and its definition is supported outright. A type
// change, a link pointed at another table, or a new definition of a computed
// field is refused while a reader cannot compute with it: a reader whose
// type implements Revalidator is asked, any other reader is invalidated.
func (s *Service) checkReaders(g *Graph, field Field, newType fieldtypes.ID, options json.RawMessage) error {
	phrase, invalidating := s.changePhrase(field, newType, options)
	if !invalidating {
		return nil
	}
	impact := g.impactOf(field.ID)
	if impact.Total == 0 {
		return nil
	}
	changed := Field{ID: field.ID, Type: newType, Options: options}
	for _, reader := range impact.Direct {
		node, _ := g.Field(reader.FieldID)
		revalidator, ok := s.mustType(node.Type).(fieldtypes.Revalidator)
		if !ok {
			return readerConflict(impact, "field", phrase)
		}
		self := fieldtypes.FieldRef{
			ID: node.ID, TableID: node.TableID, Name: node.Name, Type: node.Type, PhysicalName: node.PhysicalName,
		}
		if err := revalidator.Revalidate(node.Options, self, field.ID, g.refs(changed)); err != nil {
			return kernel.Conflict(fmt.Sprintf(
				"The field %q in %q cannot compute with this change: %s", node.Name, reader.TableName, err))
		}
	}
	return nil
}

// changePhrase says whether the change alters what the field is for a
// reader, and names the change for the refusal.
func (s *Service) changePhrase(field Field, newType fieldtypes.ID, options json.RawMessage) (string, bool) {
	if newType != field.Type {
		return "changing the type of this field", true
	}
	if isLink(newType) {
		if linkTarget(field.Options) != linkTarget(options) {
			return "pointing this link at another table", true
		}
		return "", false
	}
	if _, computed := s.mustType(newType).(fieldtypes.Dependent); computed && !bytes.Equal(field.Options, options) {
		return "changing the definition of this field", true
	}
	return "", false
}

func linkTarget(options json.RawMessage) string {
	var cfg struct {
		TargetTableID string `json:"targetTableId"`
	}
	_ = kernel.Unmarshal(options, &cfg)
	return cfg.TargetTableID
}

// refuseReadersOnTrash refuses to move a field to the trash while fields
// read it.
func (s *Service) refuseReadersOnTrash(ctx context.Context, tx pgx.Tx, t Table, field Field) error {
	g, err := s.loadGraph(ctx, tx, t.BaseID)
	if err != nil {
		return err
	}
	impact := g.impactOf(field.ID)
	if impact.Total == 0 {
		return nil
	}
	return readerConflict(impact, "field", "moving it to the trash")
}

// refuseReadersOnTableTrash refuses to move a table to the trash while live
// fields of other tables link to it or read its fields. The table's own
// links go with it and do not count.
func (s *Service) refuseReadersOnTableTrash(ctx context.Context, tx pgx.Tx, t Table) error {
	g, err := s.loadGraph(ctx, tx, t.BaseID)
	if err != nil {
		return err
	}
	impact := g.impactOfTable(t.ID)
	if impact.Total == 0 {
		return nil
	}
	return readerConflict(impact, "table", "moving it to the trash")
}

// listWords joins words with commas and "and" before the last one.
func listWords(words []string) string {
	switch len(words) {
	case 0:
		return ""
	case 1:
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// describeReaders renders readers as `"Name" in "Table"`, at most limit of
// them, and counts the rest as "N more" at the end of the list.
func describeReaders(items []api.DependencyImpact, limit int) string {
	words := make([]string, 0, min(len(items), limit)+1)
	for _, it := range items[:min(len(items), limit)] {
		words = append(words, fmt.Sprintf("%q in %q", it.Name, it.TableName))
	}
	if hidden := len(items) - limit; hidden > 0 {
		words = append(words, fmt.Sprintf("%d more", hidden))
	}
	return listWords(words)
}

// readerConflict is the refusal of a change because of what reads it. The
// direct readers are named; the rest are counted. A table whose readers are
// all links is "linked to", which is what a client explains for a link.
func readerConflict(impact api.Impact, what, phrase string) error {
	subject, reads, read := "this field", "depends on", "depend on"
	if what == "table" {
		subject = "this table"
		if len(impact.Direct) > 0 && !slices.ContainsFunc(impact.Direct, func(d api.DependencyImpact) bool {
			return d.Type != string(fieldtypes.Link)
		}) {
			reads, read = "links to", "link to"
		}
	}
	direct := describeReaders(impact.Direct, 3)
	var msg string
	switch {
	case len(impact.Direct) == 1 && impact.Total == 1:
		msg = fmt.Sprintf("The field %s %s %s. Remove or change it before %s.", direct, reads, subject, phrase)
	case len(impact.Direct) == 1:
		rest := impact.Total - 1
		msg = fmt.Sprintf("The field %s %s %s, and %d more field%s depend%s on it in turn. Remove or change them before %s.",
			direct, reads, subject, rest, plural(rest), verbEnding(rest), phrase)
	default:
		msg = fmt.Sprintf("%d fields %s %s: %s", len(impact.Direct), read, subject, direct)
		if len(impact.Transitive) > 0 {
			msg += fmt.Sprintf(", and %d more fields depend on them in turn", len(impact.Transitive))
		}
		msg += fmt.Sprintf(". Remove or change them before %s.", phrase)
	}
	return kernel.Conflict(msg)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// verbEnding ends "depend" for n fields: "depends" for one, "depend" else.
func verbEnding(n int) string {
	if n == 1 {
		return "s"
	}
	return ""
}

// FieldImpact is what a change to a field touches.
func (s *Service) FieldImpact(ctx context.Context, actor auth.Actor, fieldID uuid.UUID) (api.Impact, error) {
	var baseID, workspaceID uuid.UUID
	err := s.pool.QueryRow(ctx, `
		SELECT t.base_id, b.workspace_id FROM deskdb.fields f
		JOIN deskdb.tables t ON t.id = f.table_id
		JOIN deskdb.bases b ON b.id = t.base_id
		WHERE f.id = $1 AND f.deleted_at IS NULL AND t.deleted_at IS NULL AND b.deleted_at IS NULL`, fieldID).
		Scan(&baseID, &workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.Impact{}, kernel.NotFound("field")
	}
	if err != nil {
		return api.Impact{}, fmt.Errorf("tables: read field for impact: %w", err)
	}
	access, err := s.authorizeBase(ctx, s.pool, actor, workspaceID, baseID, authz.ActionRead, false)
	if err != nil {
		return api.Impact{}, err
	}
	if !access.FieldVisible(fieldID) {
		return api.Impact{}, kernel.NotFound("field")
	}
	impact, err := s.impactInSnapshot(ctx, baseID, func(g *Graph) api.Impact { return g.impactOf(fieldID) })
	return access.impact(impact), err
}

// TableImpact is what moving a table away touches.
func (s *Service) TableImpact(ctx context.Context, actor auth.Actor, tableID uuid.UUID) (api.Impact, error) {
	var baseID, workspaceID uuid.UUID
	err := s.pool.QueryRow(ctx, `
		SELECT t.base_id, b.workspace_id FROM deskdb.tables t
		JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.id = $1 AND t.deleted_at IS NULL AND b.deleted_at IS NULL`, tableID).
		Scan(&baseID, &workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.Impact{}, kernel.NotFound("table")
	}
	if err != nil {
		return api.Impact{}, fmt.Errorf("tables: read table for impact: %w", err)
	}
	access, err := s.authorizeBase(ctx, s.pool, actor, workspaceID, baseID, authz.ActionRead, false)
	if err != nil {
		return api.Impact{}, err
	}
	if !access.TableVisible(tableID) {
		return api.Impact{}, kernel.NotFound("table")
	}
	impact, err := s.impactInSnapshot(ctx, baseID, func(g *Graph) api.Impact { return g.impactOfTable(tableID) })
	return access.impact(impact), err
}

// impactInSnapshot reads the graph of a base in one snapshot, so a preview
// never mixes the tables of one moment with the fields of another. It takes
// no schema lock: a preview may be stale, which is why every write checks
// the policy again.
func (s *Service) impactInSnapshot(ctx context.Context, baseID uuid.UUID, read func(*Graph) api.Impact) (api.Impact, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return api.Impact{}, fmt.Errorf("tables: read impact: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	g, err := s.loadGraph(ctx, tx, baseID)
	if err != nil {
		return api.Impact{}, err
	}
	return read(g), nil
}

// checkRestorableField verifies that a computed field in the trash can come
// back: everything it reads must be live. The field itself is not in the
// graph yet, so a cycle through its stored reads would be one it closes by
// coming back.
func (s *Service) checkRestorableField(ctx context.Context, q db.Querier, g *Graph, f Field) error {
	deps, computed, err := s.dependenciesOf(f)
	if err != nil || !computed {
		return err
	}
	deps = normalizeDeps(deps)
	for _, id := range deps.Fields {
		if _, live := g.Field(id); !live {
			return kernel.Invalid(fmt.Sprintf("Restore the %s before restoring %q.", fieldSomewhere(ctx, q, id), f.Name))
		}
	}
	for _, id := range deps.Tables {
		if !g.HasTable(id) {
			return kernel.Invalid(fmt.Sprintf("Restore the %s before restoring %q: it reads it.", tableSomewhere(ctx, q, id), f.Name))
		}
	}
	if chain := g.cycle(f.ID, deps); chain != nil {
		return kernel.Invalid(cycleMessage(f.Name, g, chain))
	}
	if f.Type != fieldtypes.Formula {
		return nil
	}
	// What a formula reads may have changed while nothing live read it.
	self := fieldtypes.FieldRef{ID: f.ID, TableID: f.TableID, Name: f.Name, Type: f.Type}
	if err := fieldtypes.RevalidateFormula(f.Options, self, g.refs(Field{ID: f.ID})); err != nil {
		return kernel.Invalid(fmt.Sprintf("%q cannot come back, because a field it reads has changed: %s", f.Name, err))
	}
	return nil
}

// checkRestorableTable verifies that the computed fields of a table that is
// coming back can come back with it.
func (s *Service) checkRestorableTable(ctx context.Context, q db.Querier, g *Graph, tableID uuid.UUID) error {
	for _, id := range g.fieldsOf(tableID) {
		f, _ := g.Field(id)
		if err := s.checkRestorableField(ctx, q, g, f); err != nil {
			return err
		}
	}
	return nil
}

// fieldSomewhere names a field for a message, including one in the trash.
func fieldSomewhere(ctx context.Context, q db.Querier, id uuid.UUID) string {
	var name, tableName string
	err := q.QueryRow(ctx, `
		SELECT f.name, t.name FROM deskdb.fields f
		JOIN deskdb.tables t ON t.id = f.table_id WHERE f.id = $1`, id).Scan(&name, &tableName)
	if errors.Is(err, pgx.ErrNoRows) {
		return "field that was deleted for good"
	}
	if err != nil {
		return "field this one reads"
	}
	return fmt.Sprintf("field %q in %q", name, tableName)
}

// tableSomewhere names a table for a message, including one in the trash.
func tableSomewhere(ctx context.Context, q db.Querier, id uuid.UUID) string {
	var name string
	err := q.QueryRow(ctx, `SELECT name FROM deskdb.tables WHERE id = $1`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "table that was deleted for good"
	}
	if err != nil {
		return "table this field reads"
	}
	return fmt.Sprintf("table %q", name)
}
