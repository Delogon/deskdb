package views

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// ImportTx installs the views of a template on a table that was created in
// tx.
//
// Each view gets a new id and keeps its name, kind and locked flag. Its
// configuration is remapped through ids, so it names the fields the import
// gave the table, and is then checked as a saved configuration is. One
// difference to saving: a column order or hidden list that names a field the
// table does not have is refused here, where saving drops it. A template that
// is broken should not quietly become a different view.
//
// Only shared views are imported, in the order of the template: a personal
// view belongs to one user and is never in a template. A table whose template
// has no views gets the default view, as a new table does.
func (s *Service) ImportTx(ctx context.Context, tx pgx.Tx, t tables.Table, defs []api.TemplateView, ids tables.CopyIDs) error {
	if len(defs) == 0 {
		return s.CreateDefaultTx(ctx, tx, t.ID)
	}
	for i, def := range defs {
		name, err := cleanName(def.Name)
		if err != nil {
			return fmt.Errorf("views: import view %d: %w", i+1, err)
		}
		switch def.Kind {
		case KindGrid, KindKanban, KindCalendar, KindGallery, KindForm, KindList, KindChart, KindTree, KindNetwork:
		default:
			return kernel.Invalid(fmt.Sprintf("The view %q is of an unknown kind.", name))
		}
		config, err := remapConfig(def.Config, ids)
		if err != nil {
			return fmt.Errorf("views: import view %q: %w", name, err)
		}
		if err := checkColumnReferences(t, config); err != nil {
			return fmt.Errorf("views: import view %q: %w", name, err)
		}
		if config, err = dropDerivedUses(t, config); err != nil {
			return fmt.Errorf("views: import view %q: %w", name, err)
		}
		if config, err = s.normalizeConfig(ctx, t, def.Kind, config); err != nil {
			return fmt.Errorf("views: import view %q: %w", name, err)
		}
		id := kernel.NewID()
		if ids.Views != nil && def.ID != uuid.Nil {
			ids.Views[def.ID] = id
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.views (id, table_id, name, kind, owner_user_id, locked, config, ordinal)
			VALUES ($1, $2, $3, $4, NULL, $5, $6, $7)`,
			id, t.ID, name, def.Kind, def.Locked, config, i); err != nil {
			return fmt.Errorf("views: import: %w", err)
		}
	}
	return nil
}

// checkColumnReferences refuses a configuration whose column order or hidden
// list names a field the table does not have. Saving a view drops such an
// entry, because a field that was deleted must not make the view unusable;
// an import has no such history to honour.
func checkColumnReferences(t tables.Table, config json.RawMessage) error {
	var cfg gridConfig
	if err := kernel.Unmarshal(config, &cfg); err != nil {
		return kernel.Invalid("The view configuration is not valid.")
	}
	for _, list := range [][]string{cfg.Columns.Order, cfg.Columns.Hidden} {
		for _, id := range list {
			parsed, err := uuid.Parse(id)
			if err != nil {
				return kernel.Invalid("The view lists a column that is not a field id.")
			}
			if _, ok := t.Field(parsed); !ok {
				return kernel.Invalid("The view lists a field that the table does not have.")
			}
		}
	}
	return nil
}
