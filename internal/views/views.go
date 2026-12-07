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

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/ratelimit"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/workspaces"
)

const (
	KindGrid     = "grid"
	KindKanban   = "kanban"
	KindCalendar = "calendar"
	KindGallery  = "gallery"
	KindForm     = "form"
	KindList     = "list"
	// M7 view kinds: their configuration is filled by M7-D10 (chart) and
	// M7-D11 (tree, network).
	KindChart   = "chart"
	KindTree    = "tree"
	KindNetwork = "network"
)

// Bounds of a view's saved configuration.
const (
	maxConfigBytes = 64 << 10
	minColumnWidth = 40
	maxColumnWidth = 2000
	maxSorts       = 8
)

// Service manages views.
type Service struct {
	pool         *pgxpool.Pool
	tables       *tables.Service
	query        queryValidator
	linkAttempts *ratelimit.Limiter
}

type queryValidator interface {
	SubmitPublished(context.Context, auth.Actor, []byte, map[string]any) error
	QueryShared(context.Context, pgx.Tx, tables.Table, records.Query) (api.RecordsPage, error)
	AggregateShared(context.Context, pgx.Tx, tables.Table, tables.Table, records.AggregateSpec) (records.AggregateResult, error) // M7-D10
	ValidateViewQuery(tables.Table, []api.Sort, *api.Filter) error
	ValidateSummaries(tables.Table, []api.ColumnSummary) error
	ValidateColorRules(tables.Table, *uuid.UUID, []api.GridColorRule) error
}

// New creates the service.
func New(pool *pgxpool.Pool, tablesSvc *tables.Service, query queryValidator) *Service {
	return &Service{pool: pool, tables: tablesSvc, query: query, linkAttempts: ratelimit.New(20, 5)}
}

type view struct {
	ID      uuid.UUID
	TableID uuid.UUID
	Name    string
	Kind    string
	// Owner is set for a personal view and nil for a shared one.
	Owner  *uuid.UUID
	Locked bool
	Config json.RawMessage
}

const viewColumns = `id, table_id, name, kind, owner_user_id, locked, config`

func scanView(sc pgx.Row) (view, error) {
	var v view
	err := sc.Scan(&v.ID, &v.TableID, &v.Name, &v.Kind, &v.Owner, &v.Locked, &v.Config)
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
		Personal: v.Owner != nil, Locked: v.Locked, Config: config,
	}
}

// ExportConfig holds the parts of a saved view that affect data export.
type ExportConfig struct {
	Name   string
	Order  []uuid.UUID
	Hidden map[uuid.UUID]bool
	Filter *api.Filter
	Sorts  []api.Sort
	Search string
}

// GetExportConfig loads a view's saved query and visible column settings after
// verifying table and personal-view access.
func (s *Service) GetExportConfig(ctx context.Context, actor auth.Actor, tableID, viewID uuid.UUID) (ExportConfig, error) {
	var out ExportConfig
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionExport); err != nil {
			return err
		}
		v, err := scanView(tx.QueryRow(ctx, `
			SELECT `+viewColumns+` FROM deskdb.views
			WHERE id = $1 AND table_id = $2 AND deleted_at IS NULL
			  AND (owner_user_id IS NULL OR owner_user_id = $3)`,
			viewID, tableID, actor.UserID))
		if err != nil {
			return err
		}
		out.Name = v.Name
		var cfg gridConfig
		if len(v.Config) > 0 {
			if err := kernel.Unmarshal(v.Config, &cfg); err != nil {
				return err
			}
		}
		out.Filter = cfg.Filter
		out.Search = cfg.Search
		for _, idStr := range cfg.Columns.Order {
			if id, err := uuid.Parse(idStr); err == nil {
				out.Order = append(out.Order, id)
			}
		}
		if len(cfg.Columns.Hidden) > 0 {
			out.Hidden = make(map[uuid.UUID]bool, len(cfg.Columns.Hidden))
			for _, idStr := range cfg.Columns.Hidden {
				if id, err := uuid.Parse(idStr); err == nil {
					out.Hidden[id] = true
				}
			}
		}
		for _, srt := range cfg.Sorts {
			if id, err := uuid.Parse(srt.FieldID); err == nil {
				out.Sorts = append(out.Sorts, api.Sort{FieldID: id, Direction: srt.Direction})
			}
		}
		return nil
	})
	return out, err
}

// CreateDefaultTx makes the first, shared view of a new table.
func (s *Service) CreateDefaultTx(ctx context.Context, tx pgx.Tx, tableID uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.views (id, table_id, name, kind, owner_user_id, config)
		VALUES ($1, $2, 'Grid', $3, NULL, '{}'::jsonb)`, kernel.NewID(), tableID, KindGrid)
	if err != nil {
		return fmt.Errorf("views: create default view: %w", err)
	}
	return nil
}

// List returns shared views and the current user's personal views in order.
func (s *Service) List(ctx context.Context, q db.Querier, tableID, userID uuid.UUID) ([]api.View, error) {
	rows, err := q.Query(ctx, `
		SELECT `+viewColumns+` FROM deskdb.views
		WHERE table_id = $1 AND deleted_at IS NULL
		  AND (owner_user_id IS NULL OR owner_user_id = $2)
		ORDER BY owner_user_id IS NOT NULL, ordinal, created_at, id`, tableID, userID)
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return s.narrowViews(ctx, q, tableID, userID, out)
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
	Kanban         *kanbanConfig       `json:"kanban,omitempty"`
	Calendar       *calendarConfig     `json:"calendar,omitempty"`
	Gallery        *galleryConfig      `json:"gallery,omitempty"`
	Form           *formConfig         `json:"form,omitempty"`
	Chart          *chartConfig        `json:"chart,omitempty"`   // M7-D10: chart.go
	Tree           *treeConfig         `json:"tree,omitempty"`    // M7-D11: tree.go
	Network        *networkConfig      `json:"network,omitempty"` // M7-D11: network.go
}

type kanbanConfig struct {
	StackFieldID uuid.UUID  `json:"stackFieldId"`
	CoverFieldID *uuid.UUID `json:"coverFieldId,omitempty"`
}

type calendarConfig struct {
	StartFieldID uuid.UUID  `json:"startFieldId"`
	EndFieldID   *uuid.UUID `json:"endFieldId,omitempty"`
	Layout       string     `json:"layout"`
}

type galleryConfig struct {
	Fit          string     `json:"fit"`
	CoverFieldID *uuid.UUID `json:"coverFieldId,omitempty"`
}

type gridSort struct {
	FieldID   string `json:"fieldId"`
	Direction string `json:"direction"`
}

// normalizeConfig checks a grid configuration against the table's fields and
// returns it in normal form. Anything that names a field the table does not
// have is refused, so a stale view cannot make the client misbehave.
func (s *Service) normalizeConfig(ctx context.Context, t tables.Table, kind string, raw any) (json.RawMessage, error) {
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
	if err := checkTimeSeriesView(t, kind, cfg.Kanban); err != nil { // M7-D07
		return nil, err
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
	if cfg.Kanban != nil {
		field := byID[cfg.Kanban.StackFieldID]
		if kind != KindKanban || (field.Type != fieldtypes.SingleSelect && field.Type != fieldtypes.Collaborator) {
			return nil, kernel.Invalid("Choose a single select or collaborator field from the table for Kanban stacks.")
		}
		if id := cfg.Kanban.CoverFieldID; id != nil && byID[*id].Type != fieldtypes.Attachment {
			return nil, kernel.Invalid("Choose an attachment field from this table for Kanban covers.")
		}
	}
	if cal := cfg.Calendar; cal != nil {
		isDate := func(id uuid.UUID) bool {
			kind := byID[id].Type
			return kind == fieldtypes.Date || kind == fieldtypes.DateTime
		}
		if kind != KindCalendar || !isDate(cal.StartFieldID) ||
			(cal.EndFieldID != nil && (*cal.EndFieldID == cal.StartFieldID || !isDate(*cal.EndFieldID))) {
			return nil, kernel.Invalid("Choose distinct date or date and time fields from this table for the calendar.")
		}
		switch cal.Layout {
		case "month", "week", "agenda":
		default:
			return nil, kernel.Invalid("Choose month, week, or agenda for the calendar layout.")
		}
	}
	if gallery := cfg.Gallery; gallery != nil {
		if kind != KindGallery || (gallery.Fit != "cover" && gallery.Fit != "contain") {
			return nil, kernel.Invalid("Choose fill or contain for gallery images.")
		}
		if id := gallery.CoverFieldID; id != nil && byID[*id].Type != fieldtypes.Attachment {
			return nil, kernel.Invalid("Choose an attachment field from this table for gallery covers.")
		}
	}
	if cfg.Form != nil {
		if kind != KindForm {
			return nil, kernel.Invalid("Form settings belong to a form view.")
		}
		if err := s.normalizeForm(t, cfg.Form); err != nil {
			return nil, err
		}
	}
	if cfg.Chart != nil {
		if kind != KindChart {
			return nil, kernel.Invalid("Chart settings belong to a chart view.")
		}
		if err := normalizeChart(t, cfg.Chart); err != nil {
			return nil, err
		}
		// A chart stores the zone it was saved with (C7): the workspace's
		// zone when the person chose none, so a later change of the
		// workspace zone moves no saved chart.
		if cfg.Chart.X.TimeZone == "" {
			if x, ok := t.Field(cfg.Chart.X.FieldID); ok && chartDateField(x) {
				cfg.Chart.X.TimeZone = workspaces.Zone(ctx, s.pool, t.WorkspaceID)
			}
		}
	}
	if cfg.Tree != nil {
		if kind != KindTree {
			return nil, kernel.Invalid("Tree settings belong to a tree view.")
		}
		if err := normalizeTree(t, cfg.Tree); err != nil {
			return nil, err
		}
	}
	if cfg.Network != nil {
		if kind != KindNetwork {
			return nil, kernel.Invalid("Network settings belong to a network view.")
		}
		if err := normalizeNetwork(t, cfg.Network); err != nil {
			return nil, err
		}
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
