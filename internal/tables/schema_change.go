package tables

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/outbox"
)

// SchemaChange is a batch of changes to one table: a new table name, field
// changes and new fields. ChangeSchema applies it all or nothing.
type SchemaChange struct {
	// Rename is the table's new name; nil keeps the name.
	Rename  *string
	Changes []FieldUpdate
	// Adds are new fields, appended in order after the changes.
	Adds []NewField
}

// FieldUpdate is one field's changes in a SchemaChange.
type FieldUpdate struct {
	FieldID uuid.UUID
	FieldChanges
}

// SchemaChangeResult is the table after a SchemaChange, with the fields it
// changed and added, in the order of the request.
type SchemaChangeResult struct {
	Table   api.Table
	Changed []api.Field
	Added   []api.Field
}

// The parts of a SchemaChange a step error or a name clash is about.
const (
	SchemaPartRename = "rename"
	SchemaPartChange = "change"
	SchemaPartAdd    = "add"
)

// SchemaStepError is a refusal of one part of a SchemaChange. Nothing of the
// change was written. Err is the refusal itself.
type SchemaStepError struct {
	Part string
	// Index is the position in Changes or Adds; 0 for the rename.
	Index int
	Err   error
}

func (e *SchemaStepError) Error() string { return e.Err.Error() }
func (e *SchemaStepError) Unwrap() error { return e.Err }

// SchemaClash is a name a SchemaChange asks for that another table or field
// has, or will have once the change is applied.
type SchemaClash struct {
	Part  string
	Index int
	// Name is the name asked for.
	Name string
	// TakenBy is the name of the table or field that has it.
	TakenBy string
	// TakenByAdd is the index in Adds of the new field that has it, or -1
	// when the name belongs to a table or existing field.
	TakenByAdd int
}

func (c SchemaClash) String() string {
	switch {
	case c.Part == SchemaPartRename:
		return fmt.Sprintf("The base already has a table called %q.", c.TakenBy)
	case c.TakenByAdd >= 0:
		return fmt.Sprintf("adds[%d]: the name %q is already used by adds[%d].", c.Index, c.Name, c.TakenByAdd)
	case c.Part == SchemaPartAdd:
		return fmt.Sprintf("adds[%d]: the table already has a field called %q.", c.Index, c.TakenBy)
	}
	return fmt.Sprintf("changes[%d]: the name %q is already used by the field %q.", c.Index, c.Name, c.TakenBy)
}

// SchemaClashError lists every name clash of a SchemaChange. It is a
// conflict; nothing was written.
type SchemaClashError struct {
	Clashes []SchemaClash
}

func (e *SchemaClashError) Error() string {
	parts := make([]string, len(e.Clashes))
	for i, c := range e.Clashes {
		parts[i] = c.String()
	}
	return strings.Join(parts, " ")
}

func (e *SchemaClashError) Unwrap() error { return kernel.Conflict(e.Error()) }

// ChangeSchema applies a SchemaChange in one transaction under the base's
// schema lock. Every name is checked before anything is written: names are
// compared without case, the old names of renamed fields are free (so two
// fields may swap names), and new fields must not take a name the table will
// have. A field's type is not changed here.
func (s *Service) ChangeSchema(ctx context.Context, actor auth.Actor, tableID uuid.UUID, change SchemaChange) (SchemaChangeResult, error) {
	var (
		out   SchemaChangeResult
		table Table
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.LockForSchemaChange(ctx, tx, actor, tableID)
		if err != nil {
			return err
		}
		tableNames, err := baseTableNames(ctx, tx, t)
		if err != nil {
			return err
		}
		rename, err := checkSchemaChange(t, tableNames, &change)
		if err != nil {
			return err
		}
		if rename != "" {
			if err := renameTableTx(ctx, tx, actor, t, rename); err != nil {
				return err
			}
			t.Name = rename
		}
		// The checks passed, so every field takes its new name at once: a
		// field renamed to the old name of another is no clash.
		t.Fields = append([]Field(nil), t.Fields...)
		for i := range t.Fields {
			for _, c := range change.Changes {
				if c.FieldID == t.Fields[i].ID && c.Name != nil {
					t.Fields[i].Name = *c.Name
				}
			}
		}
		for i, c := range change.Changes {
			var f api.Field
			if t, f, err = s.UpdateFieldInTx(ctx, tx, actor, t, c.FieldID, c.FieldChanges); err != nil {
				return &SchemaStepError{Part: SchemaPartChange, Index: i, Err: err}
			}
			out.Changed = append(out.Changed, f)
		}
		for i, nf := range change.Adds {
			var f api.Field
			if t, f, err = s.AddFieldInTx(ctx, tx, actor, t, nf); err != nil {
				return &SchemaStepError{Part: SchemaPartAdd, Index: i, Err: err}
			}
			out.Added = append(out.Added, f)
		}
		table = t
		return nil
	})
	if err != nil {
		return SchemaChangeResult{}, err
	}
	if out.Table, err = s.fullAPI(ctx, table, actor.UserID); err != nil {
		return SchemaChangeResult{}, err
	}
	return out, nil
}

// checkSchemaChange cleans the names of a change in place and returns the
// table's new name ("" for none). A malformed name or field is a
// SchemaStepError; the name clashes come all together as a
// SchemaClashError.
func checkSchemaChange(t Table, tableNames []string, c *SchemaChange) (string, error) {
	rename := ""
	if c.Rename != nil {
		name, err := naming.Clean(*c.Rename)
		if err != nil {
			return "", &SchemaStepError{Part: SchemaPartRename, Err: err}
		}
		if name != t.Name {
			rename = name
		}
	}
	seen := map[uuid.UUID]int{}
	for i := range c.Changes {
		ch := &c.Changes[i]
		if _, ok := t.Field(ch.FieldID); !ok {
			return "", &SchemaStepError{Part: SchemaPartChange, Index: i, Err: kernel.NotFound("field")}
		}
		if prev, dup := seen[ch.FieldID]; dup {
			return "", &SchemaStepError{Part: SchemaPartChange, Index: i,
				Err: kernel.Invalid(fmt.Sprintf("The field is already in changes[%d]. Give each field once.", prev))}
		}
		seen[ch.FieldID] = i
		if ch.Type != nil {
			return "", &SchemaStepError{Part: SchemaPartChange, Index: i,
				Err: kernel.Invalid("A batch change does not change a field's type: change it on its own.")}
		}
		if ch.Name != nil {
			name, err := naming.Clean(*ch.Name)
			if err != nil {
				return "", &SchemaStepError{Part: SchemaPartChange, Index: i, Err: err}
			}
			ch.Name = &name
		}
	}
	for i := range c.Adds {
		name, err := naming.Clean(c.Adds[i].Name)
		if err != nil {
			return "", &SchemaStepError{Part: SchemaPartAdd, Index: i, Err: err}
		}
		c.Adds[i].Name = name
	}

	type holder struct {
		name string
		add  int
	}
	final := map[string]holder{}
	for _, f := range t.Fields {
		final[strings.ToLower(f.Name)] = holder{name: f.Name, add: -1}
	}
	// Free the old names first, so that two fields may swap names.
	for _, ch := range c.Changes {
		if ch.Name != nil {
			f, _ := t.Field(ch.FieldID)
			delete(final, strings.ToLower(f.Name))
		}
	}
	var clashes []SchemaClash
	for i, ch := range c.Changes {
		if ch.Name == nil {
			continue
		}
		key := strings.ToLower(*ch.Name)
		if other, taken := final[key]; taken {
			clashes = append(clashes, SchemaClash{Part: SchemaPartChange, Index: i, Name: *ch.Name, TakenBy: other.name, TakenByAdd: -1})
			continue
		}
		final[key] = holder{name: *ch.Name, add: -1}
	}
	if rename != "" {
		for _, other := range tableNames {
			if !strings.EqualFold(other, t.Name) && strings.EqualFold(other, rename) {
				clashes = append(clashes, SchemaClash{Part: SchemaPartRename, Name: rename, TakenBy: other, TakenByAdd: -1})
			}
		}
	}
	for i, nf := range c.Adds {
		key := strings.ToLower(nf.Name)
		if other, taken := final[key]; taken {
			clashes = append(clashes, SchemaClash{Part: SchemaPartAdd, Index: i, Name: nf.Name, TakenBy: other.name, TakenByAdd: other.add})
			continue
		}
		final[key] = holder{name: nf.Name, add: i}
	}
	if len(clashes) > 0 {
		return "", &SchemaClashError{Clashes: clashes}
	}
	return rename, nil
}

// baseTableNames lists the names of the live tables of t's base.
func baseTableNames(ctx context.Context, tx pgx.Tx, t Table) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT name FROM deskdb.tables WHERE base_id = $1 AND deleted_at IS NULL`, t.BaseID)
	if err != nil {
		return nil, fmt.Errorf("tables: list table names: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("tables: list table names: %w", err)
	}
	return names, nil
}

// renameTableTx renames a locked table and records it, as Rename does.
func renameTableTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t Table, name string) error {
	if _, err := tx.Exec(ctx,
		`UPDATE deskdb.tables SET name = $2, updated_at = now() WHERE id = $1`, t.ID, name); err != nil {
		return fmt.Errorf("tables: rename: %w", err)
	}
	if err := audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.TableRename,
		ObjectType: "table", ObjectID: t.ID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		Details: map[string]any{"name": name},
	}); err != nil {
		return err
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: t.WorkspaceID, Topic: outbox.TopicBase, Key: t.BaseID, Name: outbox.EventBaseChanged,
	})
}
