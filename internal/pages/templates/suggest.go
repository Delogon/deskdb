package templates

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// Suggestions is the table health source that proposes a built-in page for
// tables that fit one (Fit.Meant) and that no page shows that way yet. It
// reads names, types and the documents of pages, never a record. Who is told
// is table health's business: only people who may create pages, whom no rule
// narrows, so everything it reads is theirs to see.
type Suggestions struct {
	pool   *pgxpool.Pool
	tables *tables.Service
}

var _ tablehealth.StoredSource = (*Suggestions)(nil)

// NewSuggestions creates the source.
func NewSuggestions(pool *pgxpool.Pool, tablesSvc *tables.Service) *Suggestions {
	return &Suggestions{pool: pool, tables: tablesSvc}
}

// Kind is the prefix of the finding kinds, such as "page.task_tracker".
func (*Suggestions) Kind() string { return "page" }

// Apply has nothing to do: the person creates the page in the "New page"
// dialog, through the endpoint of the templates.
func (*Suggestions) Apply(context.Context, auth.Actor, tablehealth.Finding) error {
	return kernel.Invalid("This finding has nothing to apply.")
}

// Findings are the pages suggested for the table: those whose first table it
// is.
func (s *Suggestions) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	// Most tables cannot be the first table of any template: the rest of the
	// base is not read for them.
	if !slices.ContainsFunc(all, func(t template) bool {
		_, _, ok := matchSlot(t.slots[0], snap.Table, nil)
		return !t.hidden && ok
	}) {
		return nil
	}
	found, err := s.of(ctx, snap.Table.BaseID)
	if err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "page suggestions", "table", snap.Table.ID, "err", err)
		}
		return nil
	}
	return found[snap.Table.ID]
}

// Stored names the tables that have a suggestion now, so that the count of
// open suggestions follows a new table or page at once.
func (s *Suggestions) Stored(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT base_id FROM deskdb.tables WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("templates: suggestions: %w", err)
	}
	baseIDs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("templates: suggestions: %w", err)
	}
	var out []uuid.UUID
	for _, baseID := range baseIDs {
		found, err := s.of(ctx, baseID)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if len(found[id]) > 0 {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

// of are the suggestions of a base, by table.
func (s *Suggestions) of(ctx context.Context, baseID uuid.UUID) (map[uuid.UUID][]tablehealth.Finding, error) {
	list, err := s.tables.TablesWithFields(ctx, s.pool, baseID)
	if err != nil {
		return nil, err
	}
	fits := slices.DeleteFunc(Match(list), func(f Fit) bool { return !f.Meant })
	if len(fits) == 0 {
		return nil, nil
	}
	// Drafts count too: the page made from a suggestion starts as one.
	rows, err := s.pool.Query(ctx, `SELECT document FROM deskdb.pages WHERE base_id = $1 AND deleted_at IS NULL`, baseID)
	if err != nil {
		return nil, fmt.Errorf("templates: suggestions: %w", err)
	}
	docs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (pages.Document, error) {
		var raw []byte
		var doc pages.Document
		if err := r.Scan(&raw); err != nil {
			return doc, err
		}
		return doc, json.Unmarshal(raw, &doc)
	})
	if err != nil {
		return nil, fmt.Errorf("templates: suggestions: %w", err)
	}
	out := map[uuid.UUID][]tablehealth.Finding{}
	for _, fit := range fits {
		t, _ := find(fit.Template)
		id := fit.Tables[t.slots[0].key]
		if shown(document(t, fit, list, English), id, docs) {
			continue
		}
		// The fields of the table that the page would use, in the order of the
		// template: the first is what a dismissal is kept under.
		var fields []uuid.UUID
		for _, want := range t.slots[0].fields {
			if f, ok := fit.Fields[t.slots[0].key+"."+want.key]; ok {
				fields = append(fields, f)
			}
		}
		var names []string
		for _, slot := range t.slots {
			i := slices.IndexFunc(list, func(x tables.Table) bool { return x.ID == fit.Tables[slot.key] })
			names = append(names, list[i].Name)
		}
		out[id] = append(out[id], tablehealth.Finding{
			Kind: "page." + t.id, Severity: tablehealth.Advice, FieldIDs: fields,
			Evidence: map[string]any{"template": t.id, "tables": names},
		})
	}
	return out, nil
}

// shown says that one of the pages has a similar set of blocks over the table
// already: at least half of the kinds of block the template would put there.
func shown(want pages.Document, tableID uuid.UUID, have []pages.Document) bool {
	kinds := blockKinds(want, tableID)
	return slices.ContainsFunc(have, func(doc pages.Document) bool {
		same, got := 0, blockKinds(doc, tableID)
		for kind := range kinds {
			if got[kind] {
				same++
			}
		}
		return same > 0 && same*2 >= len(kinds)
	})
}

// blockKinds are the types of the blocks of doc that are about the table.
func blockKinds(doc pages.Document, tableID uuid.UUID) map[string]bool {
	out := map[string]bool{}
	for _, b := range doc.Blocks {
		var props struct {
			TableID uuid.UUID `json:"tableId"`
		}
		if json.Unmarshal(b.Props, &props) == nil && props.TableID == tableID {
			out[b.Type] = true
		}
	}
	return out
}
