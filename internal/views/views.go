// Package views manages views: the saved ways of looking at a table. A view
// holds no data of its own, only how the table is shown.
package views

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"datenbank/internal/api"
	"datenbank/internal/audit"
	"datenbank/internal/auth"
	"datenbank/internal/authz"
	"datenbank/internal/db"
	"datenbank/internal/kernel"
	"datenbank/internal/naming"
	"datenbank/internal/outbox"
	"datenbank/internal/tables"
)

// KindGrid is the only kind of view in this version.
const KindGrid = "grid"

// Bounds of a view's saved configuration.
const (
	maxConfigBytes = 64 << 10
	minColumnWidth = 40
	maxColumnWidth = 2000
	maxSorts       = 8
)

// Service manages views.
type Service struct {
	pool   *pgxpool.Pool
	authz  *authz.Service
	tables *tables.Service
	query  queryValidator
}

type queryValidator interface {
	ValidateViewQuery(tables.Table, []api.Sort, *api.Filter) error
	ValidateSummaries(tables.Table, []api.ColumnSummary) error
	ValidateColorRules(tables.Table, *uuid.UUID, []api.GridColorRule) error
}

// New creates the service.
func New(pool *pgxpool.Pool, authzSvc *authz.Service, tablesSvc *tables.Service, query queryValidator) *Service {
	return &Service{pool: pool, authz: authzSvc, tables: tablesSvc, query: query}
}

type view struct {
	ID      uuid.UUID
	TableID uuid.UUID
	Name    string
	Kind    string
	// Owner is set for a personal view and nil for a shared one.
	Owner  *uuid.UUID
	Config json.RawMessage
}

const viewColumns = `id, table_id, name, kind, owner_user_id, config`

func scanView(sc pgx.Row) (view, error) {
	var v view
	err := sc.Scan(&v.ID, &v.TableID, &v.Name, &v.Kind, &v.Owner, &v.Config)
	if errors.Is(err, pgx.ErrNoRows) {
		return view{}, kernel.NotFound("view")
	}
	if err != nil {
		return view{}, fmt.Errorf("views: read view: %w", err)
	}
	return v, nil
}

func toAPI(v view) api.View {
	var config any
	if len(v.Config) > 0 {
		_ = kernel.Unmarshal(v.Config, &config)
	}
	if config == nil {
		config = map[string]any{}
	}
	return api.View{
		ID: v.ID, TableID: v.TableID, Name: v.Name, Kind: v.Kind,
		Personal: v.Owner != nil, Config: config,
	}
}

// CreateDefaultTx makes the first, shared view of a new table.
func (s *Service) CreateDefaultTx(ctx context.Context, tx pgx.Tx, tableID uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO datenbank.views (id, table_id, name, kind, owner_user_id, config)
		VALUES ($1, $2, 'Grid', $3, NULL, '{}'::jsonb)`, kernel.NewID(), tableID, KindGrid)
	if err != nil {
		return fmt.Errorf("views: create default view: %w", err)
	}
	return nil
}

// List returns the shared views of a table, oldest first.
func (s *Service) List(ctx context.Context, q db.Querier, tableID uuid.UUID) ([]api.View, error) {
	rows, err := q.Query(ctx, `
		SELECT `+viewColumns+` FROM datenbank.views
		WHERE table_id = $1 AND deleted_at IS NULL AND owner_user_id IS NULL
		ORDER BY created_at, id`, tableID)
	if err != nil {
		return nil, fmt.Errorf("views: list: %w", err)
	}
	defer rows.Close()

	out := make([]api.View, 0, 2)
	for rows.Next() {
		v, err := scanView(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, toAPI(v))
	}
	return out, rows.Err()
}

// Create adds a view to a table.
func (s *Service) Create(ctx context.Context, actor auth.Actor, tableID uuid.UUID, rawName string) (api.View, error) {
	name, err := cleanName(rawName)
	if err != nil {
		return api.View{}, err
	}
	id := kernel.NewID()
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.Load(ctx, tableID)
		if err != nil {
			return err
		}
		if err := s.authz.RequireWorkspace(ctx, actor.UserID, t.WorkspaceID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO datenbank.views (id, table_id, name, kind, owner_user_id, config)
			VALUES ($1, $2, $3, $4, NULL, '{}'::jsonb)`, id, tableID, name, KindGrid); err != nil {
			return fmt.Errorf("views: create: %w", err)
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: t.WorkspaceID, Topic: outbox.TopicTable, Key: t.ID, Name: outbox.EventViewsChanged,
		})
	})
	if err != nil {
		return api.View{}, err
	}
	return api.View{ID: id, TableID: tableID, Name: name, Kind: KindGrid, Config: map[string]any{}}, nil
}

// Changes names what a view update may change. A nil value leaves it alone.
type Changes struct {
	Name *string
	// Config replaces the saved configuration when not nil.
	Config any
}

// Update renames a view or replaces its configuration.
func (s *Service) Update(ctx context.Context, actor auth.Actor, viewID uuid.UUID, changes Changes) (api.View, error) {
	var out api.View
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		v, err := scanView(tx.QueryRow(ctx, `
			SELECT `+viewColumns+` FROM datenbank.views
			WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, viewID))
		if err != nil {
			return err
		}
		t, err := s.tables.Load(ctx, v.TableID)
		if err != nil {
			return err
		}
		if err := s.authz.RequireWorkspace(ctx, actor.UserID, t.WorkspaceID); err != nil {
			return err
		}

		name := v.Name
		if changes.Name != nil {
			if name, err = cleanName(*changes.Name); err != nil {
				return err
			}
		}
		config := v.Config
		if changes.Config != nil {
			if config, err = s.normalizeConfig(t, changes.Config); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE datenbank.views SET name = $2, config = $3, updated_at = now() WHERE id = $1`,
			viewID, name, config); err != nil {
			return fmt.Errorf("views: update: %w", err)
		}
		v.Name, v.Config = name, config
		out = toAPI(v)

		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: "view.update",
			ObjectType: "view", ObjectID: viewID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: t.WorkspaceID, Topic: outbox.TopicTable, Key: t.ID, Name: outbox.EventViewsChanged,
		})
	})
	return out, err
}

// Trash removes a view. A table always keeps at least one view.
func (s *Service) Trash(ctx context.Context, actor auth.Actor, viewID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		v, err := scanView(tx.QueryRow(ctx, `
			SELECT `+viewColumns+` FROM datenbank.views
			WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, viewID))
		if err != nil {
			return err
		}
		t, err := s.tables.Load(ctx, v.TableID)
		if err != nil {
			return err
		}
		if err := s.authz.RequireWorkspace(ctx, actor.UserID, t.WorkspaceID); err != nil {
			return err
		}
		var remaining int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM datenbank.views
			WHERE table_id = $1 AND deleted_at IS NULL AND id <> $2`, v.TableID, viewID).Scan(&remaining); err != nil {
			return fmt.Errorf("views: count: %w", err)
		}
		if remaining == 0 {
			return kernel.Invalid("A table needs at least one view.")
		}
		if _, err := tx.Exec(ctx, `UPDATE datenbank.views SET deleted_at = now() WHERE id = $1`, viewID); err != nil {
			return fmt.Errorf("views: trash: %w", err)
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: "view.trash",
			ObjectType: "view", ObjectID: viewID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"name": v.Name},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: t.WorkspaceID, Topic: outbox.TopicTable, Key: t.ID, Name: outbox.EventViewsChanged,
		})
	})
}

func cleanName(raw string) (string, error) {
	return naming.Clean(raw)
}

// gridConfig is the saved configuration of a grid view. Only what it lists is
// saved; everything else follows the table.
type gridConfig struct {
	Columns struct {
		// Order lists field ids in display order. Fields not listed follow in
		// their own order.
		Order  []string `json:"order,omitempty"`
		Hidden []string `json:"hidden,omitempty"`
		// Sizes holds column widths in pixels by field id.
		Sizes map[string]int `json:"sizes,omitempty"`
		// Frozen counts leading columns. Nil gives the default and zero unpins all.
		Frozen *int `json:"frozen,omitempty"`
	} `json:"columns"`
	RowHeight      string              `json:"rowHeight,omitempty"`
	Search         string              `json:"search,omitempty"`
	Filter         *api.Filter         `json:"filter,omitempty"`
	Sorts          []gridSort          `json:"sorts,omitempty"`
	Groups         []gridSort          `json:"groups,omitempty"`
	Summaries      []api.ColumnSummary `json:"summaries,omitempty"`
	ColorByFieldID *uuid.UUID          `json:"colorByFieldId,omitempty"`
	ColorRules     []api.GridColorRule `json:"colorRules,omitempty"`
}

type gridSort struct {
	FieldID   string `json:"fieldId"`
	Direction string `json:"direction"`
}

// normalizeConfig checks a grid configuration against the table's fields and
// returns it in normal form. Anything that names a field the table does not
// have is refused, so a stale view cannot make the client misbehave.
func (s *Service) normalizeConfig(t tables.Table, raw any) (json.RawMessage, error) {
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, kernel.Invalid("The view configuration is not valid.")
	}
	if len(data) > maxConfigBytes {
		return nil, kernel.Invalid("The view configuration is too large.")
	}
	var cfg gridConfig
	if string(data) != "null" {
		if err := kernel.Unmarshal(data, &cfg); err != nil {
			return nil, kernel.Invalid("The view configuration is not valid.")
		}
	}

	if cfg.Columns.Frozen != nil && *cfg.Columns.Frozen < 0 {
		return nil, kernel.Invalid("The frozen column count must be zero or more.")
	}
	switch cfg.RowHeight {
	case "", "short", "medium", "tall", "extraTall":
	default:
		return nil, kernel.Invalid("Choose a row height: short, medium, tall or extra tall.")
	}

	cfg.Search = strings.TrimSpace(cfg.Search)
	if utf8.RuneCountInString(cfg.Search) > 200 {
		return nil, kernel.Invalid("The search text must have at most 200 characters.")
	}

	byID := make(map[uuid.UUID]tables.Field, len(t.Fields))
	for _, f := range t.Fields {
		byID[f.ID] = f
	}
	lookup := func(id string) (tables.Field, bool) {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return tables.Field{}, false
		}
		f, ok := byID[parsed]
		return f, ok
	}

	if cfg.Columns.Order, err = uniqueFieldIDs(cfg.Columns.Order, lookup); err != nil {
		return nil, err
	}
	if cfg.Columns.Hidden, err = uniqueFieldIDs(cfg.Columns.Hidden, lookup); err != nil {
		return nil, err
	}

	for id, width := range cfg.Columns.Sizes {
		if _, ok := lookup(id); !ok {
			return nil, kernel.Invalid("The view sets a width for a field that the table does not have.")
		}
		if width < minColumnWidth || width > maxColumnWidth {
			return nil, kernel.Invalid(fmt.Sprintf("Column widths must be between %d and %d pixels.", minColumnWidth, maxColumnWidth))
		}
	}
	if len(cfg.Columns.Sizes) == 0 {
		cfg.Columns.Sizes = nil
	}

	sorts, err := normalizeOrder(cfg.Sorts, maxSorts, "sort", lookup)
	if err != nil {
		return nil, err
	}
	groups, err := normalizeOrder(cfg.Groups, 3, "group", lookup)
	if err != nil {
		return nil, err
	}
	if err := s.query.ValidateViewQuery(t, sorts, cfg.Filter); err != nil {
		return nil, err
	}
	if err := s.query.ValidateViewQuery(t, groups, nil); err != nil {
		return nil, err
	}
	if err := s.query.ValidateSummaries(t, cfg.Summaries); err != nil {
		return nil, err
	}
	if err := s.query.ValidateColorRules(t, cfg.ColorByFieldID, cfg.ColorRules); err != nil {
		return nil, err
	}

	return json.Marshal(cfg)
}

func normalizeOrder(spec []gridSort, max int, action string, lookup func(string) (tables.Field, bool)) ([]api.Sort, error) {
	if len(spec) > max {
		return nil, kernel.Invalid(fmt.Sprintf("A view can %s by at most %d fields.", action, max))
	}
	seen := make(map[uuid.UUID]bool, len(spec))
	items := make([]api.Sort, 0, len(spec))
	for i := range spec {
		f, ok := lookup(spec[i].FieldID)
		if !ok {
			return nil, kernel.Invalid(fmt.Sprintf("The view uses a %s field that the table does not have.", action))
		}
		if seen[f.ID] {
			return nil, kernel.Invalid(fmt.Sprintf("The view uses a field to %s twice.", action))
		}
		seen[f.ID] = true
		switch spec[i].Direction {
		case "":
			spec[i].Direction = api.Ascending
		case api.Ascending, api.Descending:
		default:
			return nil, kernel.Invalid("The direction is either \"asc\" or \"desc\".")
		}
		items = append(items, api.Sort{FieldID: f.ID, Direction: spec[i].Direction})
	}
	return items, nil
}

// uniqueFieldIDs keeps the field ids the table has, once each. Fields the
// table no longer has are dropped rather than refused: a deleted field must
// not make the whole view unusable.
func uniqueFieldIDs(ids []string, lookup func(string) (tables.Field, bool)) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := lookup(id); !ok || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}
