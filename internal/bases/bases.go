// Package bases manages bases. A base is one database: a named set of tables
// that lives in a PostgreSQL schema of its own, so its data stays reachable
// with any PostgreSQL tool.
package bases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/trash"
)

// schemaPrefix starts the name of every base's schema.
const schemaPrefix = "b_"

// schemaIDLength is the length of the random part of a schema name.
const schemaIDLength = 10

// maxIconRunes bounds the icon, which is an emoji or a short icon name.
const maxIconRunes = 32

// TableSeed names the first table of a new base.
type TableSeed struct {
	ID          uuid.UUID
	BaseID      uuid.UUID
	WorkspaceID uuid.UUID
	SchemaName  string
	Name        string
}

// TableStarter creates tables inside a transaction. The tables module
// provides it; the bases module needs it only to give a new base a first table.
type TableStarter interface {
	CreateTx(ctx context.Context, tx pgx.Tx, seed TableSeed) error
}

// TemplateStarter installs a built-in starter schema in the transaction that
// creates the base.
type TemplateStarter interface {
	CreateTemplateTx(ctx context.Context, tx pgx.Tx, seed TableSeed, template string) error
}

// TemplatePorter exports a base as a template document and installs an
// imported one in the transaction that creates its base. The tables module
// provides it. ImportTemplateTx returns how many records it stored.
type TemplatePorter interface {
	ExportTemplate(ctx context.Context, actor auth.Actor, baseID uuid.UUID, includeRecords bool) (api.Template, error)
	ImportTemplateTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, seed TableSeed, doc api.Template, includeRecords bool) (int, error)
}

// StarterPager gives a starter base its page, in the transaction that creates
// it (M8-P13). The page templates provide it.
type StarterPager interface {
	StarterPageTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, seed TableSeed, starter string) error
}

// SetStarterPages wires the page templates.
func (s *Service) SetStarterPages(p StarterPager) { s.starterPages = p }

// Service manages bases.
type Service struct {
	pool   *pgxpool.Pool
	authz  *authz.Service
	tables TableStarter
	porter TemplatePorter
	// starterPages is nil without pages.
	starterPages StarterPager
	limits       BaseLimiter

	purgeHooks []PurgeHook
}

// BaseLimiter refuses a new base when its workspace has reached an instance
// admin's limit (#77). internal/quota implements it.
type BaseLimiter interface {
	CheckNewBase(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) error
}

// SetLimiter wires the workspace limit on the number of bases.
func (s *Service) SetLimiter(l BaseLimiter) { s.limits = l }

// New creates the service. tables may be nil until the tables module exists,
// in which case a new base starts out empty.
func New(pool *pgxpool.Pool, authzSvc *authz.Service, tables TableStarter) *Service {
	return &Service{pool: pool, authz: authzSvc, tables: tables}
}

// SetTableStarter wires the tables module once it exists.
func (s *Service) SetTableStarter(tables TableStarter) { s.tables = tables }

// SetTemplatePorter wires the export and import of templates.
func (s *Service) SetTemplatePorter(porter TemplatePorter) { s.porter = porter }

type row struct {
	api.Base
	// SchemaName is the PostgreSQL schema that holds the base's tables.
	SchemaName string
}

const columns = `id, workspace_id, schema_name, name, icon, color, created_at`

func scanBase(scanner pgx.Row) (row, error) {
	var r row
	err := scanner.Scan(&r.ID, &r.WorkspaceID, &r.SchemaName, &r.Name, &r.Icon, &r.Color, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return row{}, kernel.NotFound("base")
	}
	if err != nil {
		return row{}, fmt.Errorf("bases: read base: %w", err)
	}
	// Timestamps are sent in UTC, whatever zone the server runs in.
	r.CreatedAt = r.CreatedAt.UTC()
	return r, nil
}

// loadLive returns a base that is not in the trash.
func loadLive(ctx context.Context, q db.Querier, baseID uuid.UUID) (row, error) {
	return scanBase(q.QueryRow(ctx,
		`SELECT `+columns+` FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID))
}

// Load returns a base for internal use, without checking who asks. Callers
// that serve a request must check membership of base.WorkspaceID themselves.
func (s *Service) Load(ctx context.Context, baseID uuid.UUID) (api.Base, error) {
	r, err := loadLive(ctx, s.pool, baseID)
	return r.Base, err
}

// SchemaOf returns the PostgreSQL schema name of a base.
func (s *Service) SchemaOf(ctx context.Context, baseID uuid.UUID) (string, error) {
	r, err := loadLive(ctx, s.pool, baseID)
	return r.SchemaName, err
}

// start creates what a new base starts with, inside the transaction that
// creates the base. It returns what the audit entry should say about that.
type start func(ctx context.Context, tx pgx.Tx, seed TableSeed) (map[string]any, error)

// Create makes a base with one table to start with.
func (s *Service) Create(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, rawName, icon, color, firstTable string) (api.Base, error) {
	first, err := naming.Clean(firstTable)
	if err != nil {
		return api.Base{}, err
	}
	return s.createBase(ctx, actor, workspaceID, rawName, icon, color, func(ctx context.Context, tx pgx.Tx, seed TableSeed) (map[string]any, error) {
		if s.tables == nil {
			return nil, nil
		}
		seed.Name = first
		return nil, s.tables.CreateTx(ctx, tx, seed)
	})
}

// CreateFromTemplate creates a base and its starter tables atomically.
func (s *Service) CreateFromTemplate(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, name, icon, color, template string) (api.Base, error) {
	switch template {
	case "project-tracker", "crm", "inventory", "content-calendar":
	default:
		return api.Base{}, kernel.Invalid("Unknown base template.")
	}
	return s.createBase(ctx, actor, workspaceID, name, icon, color, func(ctx context.Context, tx pgx.Tx, seed TableSeed) (map[string]any, error) {
		if s.tables == nil {
			return nil, fmt.Errorf("bases: template starter unavailable")
		}
		starter, ok := s.tables.(TemplateStarter)
		if !ok {
			return nil, fmt.Errorf("bases: template starter unavailable")
		}
		if err := starter.CreateTemplateTx(ctx, tx, seed, template); err != nil {
			return nil, err
		}
		if s.starterPages != nil {
			if err := s.starterPages.StarterPageTx(ctx, tx, actor, seed, template); err != nil {
				return nil, err
			}
		}
		return map[string]any{"template": template}, nil
	})
}

// Export returns a base as a template document, for a member of the base's
// workspace. With includeRecords the document also carries the records of
// every table, as far as a template may carry them.
func (s *Service) Export(ctx context.Context, actor auth.Actor, baseID uuid.UUID, includeRecords bool) (api.Template, error) {
	r, err := loadLive(ctx, s.pool, baseID)
	if err != nil {
		return api.Template{}, err
	}
	if err := s.requireWhole(ctx, s.authz, actor, r.Base, authz.ActionExport); err != nil {
		return api.Template{}, err
	}
	if s.porter == nil {
		return api.Template{}, fmt.Errorf("bases: template export unavailable")
	}
	doc, err := s.porter.ExportTemplate(ctx, actor, baseID, includeRecords)
	if err != nil {
		return api.Template{}, err
	}
	// The export is recorded before the document is handed over. A template
	// that holds personal fields says so (M6-A19).
	personal := 0
	for _, t := range doc.Tables {
		for _, f := range t.Fields {
			if t.PersonalData || f.PersonalData {
				personal++
			}
		}
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &r.WorkspaceID, ActorID: &actor.UserID, Action: audit.BaseExport,
			ObjectType: "base", ObjectID: baseID.String(),
			Details: map[string]any{"name": r.Name, "includeRecords": includeRecords, "tables": len(doc.Tables)},
		}); err != nil {
			return err
		}
		if personal == 0 {
			return nil
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &r.WorkspaceID, ActorID: &actor.UserID, Action: audit.PersonalExport,
			ObjectType: "base", ObjectID: baseID.String(),
			Details: map[string]any{"kind": "template", "fields": personal, "includeRecords": includeRecords},
		})
	})
	if err != nil {
		return api.Template{}, err
	}
	return doc, nil
}

// Import creates a base from a template document, atomically: the base, its
// tables, fields, views and, with includeRecords, records either all exist
// afterwards or nothing does. The base takes the name, icon and colour of
// the request, and those of the document where the request has none.
func (s *Service) Import(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, req api.ImportBaseRequest) (api.Base, error) {
	if req.Template.Version != api.TemplateVersion {
		return api.Base{}, kernel.Invalid(fmt.Sprintf(
			"The template is of version %d, and this server reads version %d.", req.Template.Version, api.TemplateVersion))
	}
	if s.porter == nil {
		return api.Base{}, fmt.Errorf("bases: template import unavailable")
	}
	name, icon, color := req.Name, req.Icon, req.Color
	if strings.TrimSpace(name) == "" {
		name = req.Template.Name
	}
	if strings.TrimSpace(icon) == "" {
		icon = req.Template.Icon
	}
	if strings.TrimSpace(color) == "" {
		color = req.Template.Color
	}
	porter := s.porter
	doc, includeRecords := req.Template, req.IncludeRecords
	return s.createBase(ctx, actor, workspaceID, name, icon, color, func(ctx context.Context, tx pgx.Tx, seed TableSeed) (map[string]any, error) {
		records, err := porter.ImportTemplateTx(ctx, tx, actor, seed, doc, includeRecords)
		if err != nil {
			return nil, err
		}
		return map[string]any{"imported": true, "tables": len(doc.Tables), "records": records}, nil
	})
}

func (s *Service) createBase(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, rawName, icon, color string, start start) (api.Base, error) {
	name, err := naming.Clean(rawName)
	if err != nil {
		return api.Base{}, err
	}
	icon, err = CleanIcon(icon)
	if err != nil {
		return api.Base{}, err
	}
	color, err = cleanColor(color)
	if err != nil {
		return api.Base{}, err
	}
	if err := s.authz.Check(ctx, actor.UserID, workspaceID, authz.ActionSchemaEdit); err != nil {
		return api.Base{}, err
	}

	// A collision between two random schema names is practically impossible,
	// but it is checked for, because the schema name must be unique.
	for range 5 {
		suffix, err := kernel.NewShortID(schemaIDLength)
		if err != nil {
			return api.Base{}, err
		}
		schemaName := schemaPrefix + suffix
		var taken bool
		if err := s.pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM deskdb.bases WHERE schema_name = $1)`, schemaName).Scan(&taken); err != nil {
			return api.Base{}, fmt.Errorf("bases: check schema name: %w", err)
		}
		if taken {
			continue
		}

		base := api.Base{ID: kernel.NewID(), WorkspaceID: workspaceID, Name: name, Icon: icon, Color: color}
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if s.limits != nil {
				if err := s.limits.CheckNewBase(ctx, tx, workspaceID); err != nil {
					return err
				}
			}
			_, err := tx.Exec(ctx, `
				INSERT INTO deskdb.bases (id, workspace_id, schema_name, name, icon, color)
				VALUES ($1, $2, $3, $4, $5, $6)`,
				base.ID, workspaceID, schemaName, name, icon, color)
			if err != nil {
				return fmt.Errorf("bases: create: %w", err)
			}
			createSchema, _ := sqlbuilder.New().SQL("CREATE SCHEMA ").Ident(schemaName).Build()
			// M5-S09: base schemas belong to deskdb_bases.
			if err := db.ExecAsBases(ctx, tx, createSchema); err != nil {
				return fmt.Errorf("bases: create schema: %w", err)
			}
			seed := TableSeed{ID: kernel.NewID(), BaseID: base.ID, WorkspaceID: workspaceID, SchemaName: schemaName}
			details, err := start(ctx, tx, seed)
			if err != nil {
				return err
			}
			if details == nil {
				details = map[string]any{}
			}
			details["name"] = name
			action := audit.BaseCreate
			if details["imported"] == true {
				action = audit.BaseImport
			}
			if err := audit.Add(ctx, tx, audit.Entry{
				WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: action,
				ObjectType: "base", ObjectID: base.ID.String(),
				IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx), Details: details,
			}); err != nil {
				return err
			}
			return outbox.Add(ctx, tx, outbox.Event{
				WorkspaceID: workspaceID, Topic: outbox.TopicWorkspace, Key: workspaceID,
				Name: outbox.EventWorkspaceChanged,
			})
		})
		if err != nil {
			return api.Base{}, err
		}
		if created, err := scanBase(s.pool.QueryRow(ctx,
			`SELECT `+columns+` FROM deskdb.bases WHERE id = $1`, base.ID)); err == nil {
			return created.Base, nil
		}
		return base, nil
	}
	return api.Base{}, kernel.Conflict("Could not find a free schema name for the base. Try again.")
}

// List returns the bases of a workspace that are not in the trash.
func (s *Service) List(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID) ([]api.Base, error) {
	// The base list is part of the workspace shell: a token limited to some
	// bases sees the ones it reaches and no others.
	if _, err := s.authz.RequireShell(ctx, actor.UserID, workspaceID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+columns+` FROM deskdb.bases
		WHERE workspace_id = $1 AND deleted_at IS NULL
		ORDER BY name`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("bases: list: %w", err)
	}
	defer rows.Close()

	out := make([]api.Base, 0, 8)
	for rows.Next() {
		r, err := scanBase(rows)
		if err != nil {
			return nil, err
		}
		if authz.BaseVisible(ctx, workspaceID, r.ID) {
			out = append(out, r.Base)
		}
	}
	return out, rows.Err()
}

// Get returns one base.
func (s *Service) Get(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (api.Base, error) {
	r, err := loadLive(ctx, s.pool, baseID)
	if err != nil {
		return api.Base{}, err
	}
	m, err := s.authz.RequireIn(ctx, actor.UserID, r.WorkspaceID, baseID, authz.ActionRead)
	if err != nil {
		return api.Base{}, err
	}
	// Whoever may not act on the base as a whole may not change its structure.
	err = refuseNarrowed(ctx, s.authz, m, baseID)
	if err != nil && !kernel.AsForbidden(err) {
		return api.Base{}, err
	}
	narrowed := err != nil
	out := r.Base
	out.Role = string(m.Role)
	for _, c := range authz.CapabilitiesInBase(ctx, r.WorkspaceID, baseID, m.Role) {
		if narrowed && authz.Structural(authz.Action(c)) {
			continue
		}
		out.Capabilities = append(out.Capabilities, c)
	}
	return out, nil
}

// requireWhole checks an action on the base as a whole, such as exporting
// it as a template or moving it to the trash: the member's role in the base
// must allow it, and nothing may narrow that role in the base
// (docs/PERMISSIONS.md), because the action reaches every table and field.
func (s *Service) requireWhole(ctx context.Context, az *authz.Service, actor auth.Actor, b api.Base, action authz.Action) error {
	m, err := az.RequireIn(ctx, actor.UserID, b.WorkspaceID, b.ID, action)
	if err != nil {
		return err
	}
	return refuseNarrowed(ctx, az, m, b.ID)
}

// refuseNarrowed is the refusal for a member whom a granular permission or
// personal data narrows in the base, or nil.
func refuseNarrowed(ctx context.Context, az *authz.Service, m authz.Membership, baseID uuid.UUID) error {
	rules, err := az.RulesIn(ctx, baseID, m.Role)
	if err != nil {
		return err
	}
	if !rules.Empty() {
		return authz.RestrictedForbidden()
	}
	// A template or any other whole-base action holds every personal field,
	// so it is for those who see them (M6-A19).
	if !authz.SeesPersonal(ctx, m) {
		flagged, err := az.PersonalFlagged(ctx, baseID)
		if err != nil {
			return err
		}
		if flagged {
			return authz.PersonalStructureForbidden(ctx, m)
		}
	}
	return nil
}

// Changes names what an update may set. A nil pointer leaves the value alone.
type Changes struct {
	Name  *string
	Icon  *string
	Color *string
}

// Update changes a base's name, icon or color.
func (s *Service) Update(ctx context.Context, actor auth.Actor, baseID uuid.UUID, changes Changes) (api.Base, error) {
	var name, icon, color *string
	var err error
	if changes.Name != nil {
		clean, err := naming.Clean(*changes.Name)
		if err != nil {
			return api.Base{}, err
		}
		name = &clean
	}
	if changes.Icon != nil {
		clean, err := CleanIcon(*changes.Icon)
		if err != nil {
			return api.Base{}, err
		}
		icon = &clean
	}
	if changes.Color != nil {
		clean, err := cleanColor(*changes.Color)
		if err != nil {
			return api.Base{}, err
		}
		color = &clean
	}

	var out api.Base
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := loadLive(ctx, tx, baseID)
		if err != nil {
			return err
		}
		if err := s.requireWhole(ctx, authz.New(tx), actor, r.Base, authz.ActionSchemaEdit); err != nil {
			return err
		}
		updated, err := scanBase(tx.QueryRow(ctx, `
			UPDATE deskdb.bases
			SET name = COALESCE($2, name), icon = COALESCE($3, icon), color = COALESCE($4, color), updated_at = now()
			WHERE id = $1
			RETURNING `+columns, baseID, name, icon, color))
		if err != nil {
			return err
		}
		out = updated.Base
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &r.WorkspaceID, ActorID: &actor.UserID, Action: audit.BaseUpdate,
			ObjectType: "base", ObjectID: baseID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"name": out.Name, "icon": out.Icon, "color": out.Color},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: r.WorkspaceID, Topic: outbox.TopicWorkspace, Key: r.WorkspaceID,
			Name: outbox.EventWorkspaceChanged,
		})
	})
	return out, err
}

// Trash moves a base to the trash. Its tables and records stay in place
// until the trash entry is purged.
func (s *Service) Trash(ctx context.Context, actor auth.Actor, baseID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := loadLive(ctx, tx, baseID)
		if err != nil {
			return err
		}
		if err := s.requireWhole(ctx, authz.New(tx), actor, r.Base, authz.ActionSchemaDelete); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE deskdb.bases SET deleted_at = now(), deleted_by = $2 WHERE id = $1`,
			baseID, actor.UserID); err != nil {
			return fmt.Errorf("bases: trash: %w", err)
		}
		if err := trash.Add(ctx, tx, r.WorkspaceID, actor, trash.Entry{
			Kind: trash.KindBase, ObjectID: baseID, ParentID: &r.WorkspaceID,
			Label: r.Name, Data: json.RawMessage(`{}`),
		}); err != nil {
			return err
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &r.WorkspaceID, ActorID: &actor.UserID, Action: audit.BaseTrash,
			ObjectType: "base", ObjectID: baseID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"name": r.Name},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: r.WorkspaceID, Topic: outbox.TopicWorkspace, Key: r.WorkspaceID,
			Name: outbox.EventWorkspaceChanged,
		})
	})
}

// RegisterTrash wires restore and purge of bases into the trash service.
func (s *Service) RegisterTrash(t *trash.Service) {
	t.RegisterKind(trash.KindBase, trash.Hooks{Restore: s.restore, Purge: s.purge})
}

// PurgeHook runs when a base is purged, in the purging transaction, before
// the base is deleted. Snapshots (#84) remove their stored archives here.
type PurgeHook func(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error

// OnPurge adds a hook that runs when a base is purged.
func (s *Service) OnPurge(h PurgeHook) { s.purgeHooks = append(s.purgeHooks, h) }

func (s *Service) restore(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	// A restored base counts against the workspace's base limit like a new one.
	if s.limits != nil {
		if err := s.limits.CheckNewBase(ctx, tx, snap.WorkspaceID); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx,
		`UPDATE deskdb.bases SET deleted_at = NULL, deleted_by = NULL WHERE id = $1`, snap.ObjectID)
	if err != nil {
		return fmt.Errorf("bases: restore: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return kernel.Invalid("The base no longer exists and cannot be restored.")
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: snap.WorkspaceID, Topic: outbox.TopicWorkspace, Key: snap.WorkspaceID,
		Name: outbox.EventWorkspaceChanged,
	})
}

func (s *Service) purge(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	for _, h := range s.purgeHooks {
		if err := h(ctx, tx, snap.ObjectID); err != nil {
			return err
		}
	}
	var schemaName string
	err := tx.QueryRow(ctx, `SELECT schema_name FROM deskdb.bases WHERE id = $1`, snap.ObjectID).Scan(&schemaName)
	if errors.Is(err, pgx.ErrNoRows) {
		// Already gone; nothing left to drop.
		return nil
	}
	if err != nil {
		return fmt.Errorf("bases: purge: %w", err)
	}
	drop, _ := sqlbuilder.New().SQL("DROP SCHEMA ").Ident(schemaName).SQL(" CASCADE").Build()
	if _, err := tx.Exec(ctx, drop); err != nil {
		return fmt.Errorf("bases: purge: drop schema: %w", err)
	}
	// The base's tables, fields and views go with it, and so do the trash
	// entries of its tables and pages and of the fields and records inside them.
	tables, err := tableIDs(ctx, tx, snap.ObjectID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM deskdb.trash
		WHERE (kind IN ('table', 'page') AND parent_id = $1)
		   OR (kind IN ('field', 'record', 'view') AND parent_id = ANY($2::uuid[]))`,
		snap.ObjectID, tables); err != nil {
		return fmt.Errorf("bases: purge: trash: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.bases WHERE id = $1`, snap.ObjectID); err != nil {
		return fmt.Errorf("bases: purge: %w", err)
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: snap.WorkspaceID, Topic: outbox.TopicWorkspace, Key: snap.WorkspaceID,
		Name: outbox.EventWorkspaceChanged,
	})
}

// tableIDs lists a base's tables, including those in the trash.
func tableIDs(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM deskdb.tables WHERE base_id = $1`, baseID)
	if err != nil {
		return nil, fmt.Errorf("bases: purge: list tables: %w", err)
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// CleanIcon checks an icon: a short piece of text without control characters.
func CleanIcon(raw string) (string, error) {
	icon := strings.TrimSpace(raw)
	if utf8.RuneCountInString(icon) > maxIconRunes || strings.ContainsFunc(icon, unicode.IsControl) {
		return "", kernel.Invalid("The icon must be a short piece of text.")
	}
	return icon, nil
}

func cleanColor(raw string) (string, error) {
	color := strings.ToLower(strings.TrimSpace(raw))
	if !naming.IsColor(color) {
		return "", kernel.Invalid("Choose a colour in the form #rrggbb, or none.")
	}
	return color, nil
}
