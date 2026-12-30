package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/trash"
)

// QueryChecker compiles filters and orders as views do. The records service
// provides it.
type QueryChecker interface {
	ValidateViewQuery(t tables.Table, sorts []api.Sort, filter *api.Filter) error
}

// Service stores the pages of bases.
type Service struct {
	pool   *pgxpool.Pool
	tables *tables.Service
	query  QueryChecker
}

// New creates the service.
func New(pool *pgxpool.Pool, tablesSvc *tables.Service, query QueryChecker) *Service {
	return &Service{pool: pool, tables: tablesSvc, query: query}
}

// ProblemsError refuses a write whose document has problems. It is a 422
// answer that lists all of them.
type ProblemsError struct {
	Problems []Problem
}

func (e *ProblemsError) Error() string {
	if len(e.Problems) == 1 {
		return "The page has a problem, so nothing was saved. " + e.Problems[0].Message
	}
	return fmt.Sprintf("The page has %d problems, so nothing was saved.", len(e.Problems))
}

// Summary is a page in the list of its base.
type Summary struct {
	ID        uuid.UUID  `json:"id"`
	BaseID    uuid.UUID  `json:"baseId"`
	Name      string     `json:"name"`
	Icon      string     `json:"icon"`
	Position  int        `json:"position"`
	Access    string     `json:"access" enum:"base,roles,draft"`
	Version   int        `json:"version"`
	CanEdit   bool       `json:"canEdit"`
	CreatedBy *uuid.UUID `json:"createdBy,omitempty"`
	// Problems are asked for with problems=true, and given to people who may
	// change the page.
	Problems []Problem `json:"problems,omitempty" nullable:"false"`
}

// ---------------------------------------------------------------- access

// reach is what a person may do with the pages of a base.
type reach struct {
	// role is the person's role in the base.
	role    authz.Role
	access  *tables.Access
	canEdit bool
}

// reachOf checks that the actor may read the pages of the base.
func (s *Service) reachOf(ctx context.Context, q db.Querier, actor auth.Actor, workspaceID, baseID uuid.UUID) (reach, error) {
	access, err := s.tables.AuthorizeBase(ctx, q, actor, workspaceID, baseID, authz.ActionPageRead, false)
	if err != nil {
		return reach{}, err
	}
	m, err := authz.New(q).MembershipIn(ctx, actor.UserID, workspaceID, baseID)
	if err != nil {
		return reach{}, err
	}
	r := reach{access: access, role: m.Role}
	if access.Narrows() {
		return r, nil
	}
	err = m.Allow(ctx, authz.ActionPageWrite)
	if err != nil && !kernel.AsForbidden(err) {
		return reach{}, err
	}
	r.canEdit = err == nil
	return r, nil
}

// authorizeWrite checks that the actor may change pages of the base now, and
// returns their role in it. A member whom a rule narrows may not, as for every
// other change to the structure of a base, so whoever may write a page sees
// all it can name.
func (s *Service) authorizeWrite(ctx context.Context, q db.Querier, actor auth.Actor, workspaceID, baseID uuid.UUID) (authz.Role, error) {
	if _, err := s.tables.AuthorizeBase(ctx, q, actor, workspaceID, baseID, authz.ActionPageWrite, true); err != nil {
		return "", err
	}
	m, err := authz.New(q).MembershipIn(ctx, actor.UserID, workspaceID, baseID)
	if err != nil {
		return "", err
	}
	return m.Role, tables.RefuseWhileRestoring(ctx, q, baseID)
}

// Open returns a page as it is stored to somebody who may open it, and what
// narrows them in its base. The caller shows nothing of the document that
// the access hides.
func (s *Service) Open(ctx context.Context, q db.Querier, actor auth.Actor, pageID uuid.UUID) (Stored, *tables.Access, error) {
	p, r, err := s.open(ctx, q, actor, pageID)
	return p, r.access, err
}

func (s *Service) open(ctx context.Context, q db.Querier, actor auth.Actor, pageID uuid.UUID) (Stored, reach, error) {
	p, err := loadPage(ctx, q, pageID, false)
	if err != nil {
		return Stored{}, reach{}, err
	}
	r, err := s.enter(ctx, q, actor, p)
	if err != nil {
		return Stored{}, reach{}, err
	}
	return p, r, nil
}

// enter checks that the actor may open the page.
func (s *Service) enter(ctx context.Context, q db.Querier, actor auth.Actor, p Stored) (reach, error) {
	r, err := s.reachOf(ctx, q, actor, p.WorkspaceID, p.BaseID)
	if err != nil {
		return reach{}, err
	}
	if !p.visibleTo(actor, r.role) {
		return reach{}, kernel.NotFound("page")
	}
	return r, nil
}

// openToWrite is open for somebody who changes the page. lock holds the page
// until the transaction ends.
func (s *Service) openToWrite(ctx context.Context, q db.Querier, actor auth.Actor, pageID uuid.UUID, lock bool) (Stored, error) {
	p, err := loadPage(ctx, q, pageID, lock)
	if err != nil {
		return Stored{}, err
	}
	role, err := s.authorizeWrite(ctx, q, actor, p.WorkspaceID, p.BaseID)
	if err != nil {
		return Stored{}, err
	}
	if !p.visibleTo(actor, role) {
		return Stored{}, kernel.NotFound("page")
	}
	return p, nil
}

// workspaceOf finds the workspace of a live base.
func workspaceOf(ctx context.Context, q db.Querier, baseID uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, kernel.NotFound("base")
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("pages: read base: %w", err)
	}
	return id, nil
}

// schemaOf reads what the documents of a base are checked against.
func (s *Service) schemaOf(ctx context.Context, q db.Querier, baseID uuid.UUID) (*Schema, error) {
	schema := &Schema{
		BaseID: baseID, Tables: map[uuid.UUID]tables.Table{}, Views: map[uuid.UUID]uuid.UUID{},
		Automations: map[uuid.UUID]bool{}, Pages: map[uuid.UUID]bool{}, CheckQuery: s.query.ValidateViewQuery,
	}
	list, err := s.tables.TablesWithFields(ctx, q, baseID)
	if err != nil {
		return nil, err
	}
	for _, t := range list {
		schema.Tables[t.ID] = t
	}
	rows, err := q.Query(ctx, `
		SELECT 'view', v.id, v.table_id FROM deskdb.views v JOIN deskdb.tables t ON t.id = v.table_id
		WHERE t.base_id = $1 AND t.deleted_at IS NULL AND v.deleted_at IS NULL AND v.owner_user_id IS NULL
		UNION ALL SELECT 'automation', id, base_id FROM deskdb.automations WHERE base_id = $1
		UNION ALL SELECT 'page', id, base_id FROM deskdb.pages WHERE base_id = $1 AND deleted_at IS NULL`, baseID)
	if err != nil {
		return nil, fmt.Errorf("pages: read schema: %w", err)
	}
	var kind string
	var id, parent uuid.UUID
	_, err = pgx.ForEachRow(rows, []any{&kind, &id, &parent}, func() error {
		switch kind {
		case "view":
			schema.Views[id] = parent
		case "automation":
			schema.Automations[id] = true
		case "page":
			schema.Pages[id] = true
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("pages: read schema: %w", err)
	}
	return schema, nil
}

// hiddenFrom lists the ids that the access hides.
func hiddenFrom(ctx context.Context, q db.Querier, access *tables.Access) (hiddenIDs, error) {
	hidden := hiddenIDs{fields: map[uuid.UUID]bool{}, sources: map[uuid.UUID]bool{}}
	for _, id := range access.HiddenFields() {
		hidden.fields[id] = true
	}
	hiddenTables := access.HiddenTables()
	if len(hiddenTables) == 0 {
		return hidden, nil
	}
	for _, id := range hiddenTables {
		hidden.sources[id] = true
	}
	rows, err := q.Query(ctx, `
		SELECT id FROM deskdb.views WHERE table_id = ANY($1)
		UNION ALL SELECT id FROM deskdb.fields WHERE table_id = ANY($1)`, hiddenTables)
	if err != nil {
		return hidden, fmt.Errorf("pages: read what is hidden: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return hidden, fmt.Errorf("pages: read what is hidden: %w", err)
	}
	for _, id := range ids {
		hidden.sources[id] = true
	}
	return hidden, nil
}

// ---------------------------------------------------------------- read

// page is a stored page as the API returns it to somebody with the reach.
func (s *Service) page(ctx context.Context, q db.Querier, p Stored, r reach) (Page, error) {
	out := Page{
		ID: p.ID, BaseID: p.BaseID, Name: p.Name, Icon: p.Icon, Position: p.Position, Access: p.Access,
		Roles: roleNames(p.Roles), Version: p.Version, Document: p.Document, CanEdit: r.canEdit,
		CreatedBy: p.CreatedBy, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
	if r.canEdit {
		schema, err := s.schemaOf(ctx, q, p.BaseID)
		if err != nil {
			return Page{}, err
		}
		out.Problems = Validate(p.Document, schema)
		return out, nil
	}
	if r.access.Narrows() {
		hidden, err := hiddenFrom(ctx, q, r.access)
		if err != nil {
			return Page{}, err
		}
		out.Document = narrowDocument(p.Document, hidden)
	}
	return out, nil
}

// Get returns a page. Somebody who may change it also gets what no longer
// fits the base.
func (s *Service) Get(ctx context.Context, actor auth.Actor, pageID uuid.UUID) (Page, error) {
	p, r, err := s.open(ctx, s.pool, actor, pageID)
	if err != nil {
		return Page{}, err
	}
	return s.page(ctx, s.pool, p, r)
}

// List returns the pages of a base that the actor sees, in order. With
// problems, people who may change pages also get what no longer fits the base.
func (s *Service) List(ctx context.Context, actor auth.Actor, baseID uuid.UUID, problems bool) ([]Summary, error) {
	workspaceID, err := workspaceOf(ctx, s.pool, baseID)
	if err != nil {
		return nil, err
	}
	r, err := s.reachOf(ctx, s.pool, actor, workspaceID, baseID)
	if err != nil {
		return nil, err
	}
	list, err := loadPages(ctx, s.pool, baseID)
	if err != nil {
		return nil, err
	}
	var schema *Schema
	if problems && r.canEdit && len(list) > 0 {
		if schema, err = s.schemaOf(ctx, s.pool, baseID); err != nil {
			return nil, err
		}
	}
	out := make([]Summary, 0, len(list))
	for _, p := range list {
		if !p.visibleTo(actor, r.role) {
			continue
		}
		item := Summary{ID: p.ID, BaseID: p.BaseID, Name: p.Name, Icon: p.Icon, Position: p.Position,
			Access: p.Access, Version: p.Version, CanEdit: r.canEdit, CreatedBy: p.CreatedBy}
		if schema != nil {
			item.Problems = Validate(p.Document, schema)
		}
		out = append(out, item)
	}
	return out, nil
}

// ---------------------------------------------------------------- write

// CreateInput describes a new page.
type CreateInput struct {
	Name string `json:"name" maxLength:"120" doc:"Name of the page."`
	Icon string `json:"icon,omitempty" maxLength:"32" doc:"An emoji or a short icon name."`
	// Access defaults to base.
	Access   string    `json:"access,omitempty" enum:"base,roles,draft" doc:"Who sees the page: base (the default) for everybody who may read the base, roles for the roles named in roles, or draft for you alone."`
	Roles    []string  `json:"roles,omitempty" enum:"editor,commenter,viewer" maxItems:"3" nullable:"false" doc:"With access roles: who sees the page, besides owners, admins and you."`
	Document *Document `json:"document,omitempty" doc:"What the page shows. Without it the page is empty."`
}

// UpdateInput changes a page. What it leaves out stays.
type UpdateInput struct {
	Name     *string   `json:"name,omitempty" maxLength:"120" doc:"New name of the page."`
	Icon     *string   `json:"icon,omitempty" maxLength:"32"`
	Access   *string   `json:"access,omitempty" enum:"base,roles,draft" doc:"Who sees the page: base, roles or draft. Only its creator can make a page a draft."`
	Roles    *[]string `json:"roles,omitempty" enum:"editor,commenter,viewer" maxItems:"3" nullable:"false" doc:"With access roles: who sees the page, besides owners, admins and its creator."`
	Document *Document `json:"document,omitempty" doc:"The whole new document. Give this or operations."`
	// Operations change the document step by step.
	Operations []Operation `json:"operations,omitempty" maxItems:"200" doc:"Steps that change the document, in order."`
	// BaseVersion refuses the update when somebody else changed the page.
	BaseVersion *int `json:"baseVersion,omitempty" doc:"The version the change was made from. The update is refused when the page has another one by now."`
}

// Create makes a page at the end of the base's pages. A dry run saves nothing
// and returns the page as it would be, with its problems; without one, a
// document with problems is refused with a *ProblemsError.
func (s *Service) Create(ctx context.Context, actor auth.Actor, baseID uuid.UUID, in CreateInput, dryRun bool) (Page, error) {
	p, err := prepare(actor, baseID, in)
	if err != nil {
		return Page{}, err
	}

	var out Page
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		out, err = s.createTx(ctx, tx, actor, &p, dryRun)
		return err
	})
	return out, err
}

// createTx is Create inside a transaction, for a page that prepare made.
func (s *Service) createTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, p *Stored, dryRun bool) (Page, error) {
	var err error
	if p.WorkspaceID, err = workspaceOf(ctx, tx, p.BaseID); err != nil {
		return Page{}, err
	}
	if _, err := s.authorizeWrite(ctx, tx, actor, p.WorkspaceID, p.BaseID); err != nil {
		return Page{}, err
	}
	// Work on the document only for somebody who may write it.
	p.Document = normalize(p.Document)
	schema, err := s.schemaOf(ctx, tx, p.BaseID)
	if err != nil {
		return Page{}, err
	}
	if len(schema.Pages) >= MaxPages {
		return Page{}, kernel.Invalid(fmt.Sprintf("A base can have at most %d pages.", MaxPages))
	}
	problems := Validate(p.Document, schema)
	if dryRun {
		return previewOf(*p, problems), nil
	}
	if len(problems) > 0 {
		return Page{}, &ProblemsError{Problems: problems}
	}
	if err := insertPage(ctx, tx, p); err != nil {
		return Page{}, err
	}
	if err := s.noteVersion(ctx, tx, actor, p, history.KindCreate); err != nil {
		return Page{}, err
	}
	if err := auditPage(ctx, tx, actor, *p, audit.PageCreate, map[string]any{"access": describeAccess(*p), "blocks": len(p.Document.Blocks)}); err != nil {
		return Page{}, err
	}
	return previewOf(*p, nil), announce(ctx, tx, *p, p.Access)
}

// prepare is the page that in describes, before it is checked against the base.
func prepare(actor auth.Actor, baseID uuid.UUID, in CreateInput) (Stored, error) {
	p := Stored{ID: kernel.NewID(), BaseID: baseID, Access: in.Access, Version: 1, CreatedBy: &actor.UserID,
		Document: Document{Version: DocumentVersion, Blocks: []Block{}}}
	var err error
	if p.Name, err = naming.Clean(in.Name); err != nil {
		return Stored{}, err
	}
	if p.Icon, err = bases.CleanIcon(in.Icon); err != nil {
		return Stored{}, err
	}
	if p.Access == "" {
		p.Access = AccessBase
	}
	if p.Roles, err = checkAccess(p.Access, in.Roles); err != nil {
		return Stored{}, err
	}
	if in.Document != nil {
		p.Document = *in.Document // createTx normalizes it
	}
	return p, nil
}

// previewOf is a page for the person who writes it, with problems that are
// already known.
func previewOf(p Stored, problems []Problem) Page {
	return Page{ID: p.ID, BaseID: p.BaseID, Name: p.Name, Icon: p.Icon, Position: p.Position, Access: p.Access,
		Roles: roleNames(p.Roles), Version: p.Version, Document: p.Document, CanEdit: true, Problems: problems,
		CreatedBy: p.CreatedBy, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
}

// Update changes a page's name, icon, access or document. A dry run saves
// nothing and returns the page as it would be, with its problems; without
// one, a new document with problems is refused with a *ProblemsError.
func (s *Service) Update(ctx context.Context, actor auth.Actor, pageID uuid.UUID, in UpdateInput, dryRun bool) (Page, error) {
	if in.Document != nil && len(in.Operations) > 0 {
		return Page{}, kernel.Invalid("Give the whole document or operations, not both.")
	}
	if len(in.Operations) > MaxOperations {
		return Page{}, kernel.Invalid(fmt.Sprintf("An update can have at most %d operations.", MaxOperations))
	}
	var out Page
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		old, err := s.openToWrite(ctx, tx, actor, pageID, !dryRun)
		if err != nil {
			return err
		}
		if in.BaseVersion != nil && *in.BaseVersion != old.Version {
			return kernel.Conflict(fmt.Sprintf("The page is at version %d now, not %d: somebody changed it. Read it again and repeat your change.", old.Version, *in.BaseVersion))
		}
		next := old
		if in.Name != nil {
			if next.Name, err = naming.Clean(*in.Name); err != nil {
				return err
			}
		}
		if in.Icon != nil {
			if next.Icon, err = bases.CleanIcon(*in.Icon); err != nil {
				return err
			}
		}
		if in.Access != nil || in.Roles != nil {
			m, err := authz.New(tx).MembershipIn(ctx, actor.UserID, old.WorkspaceID, old.BaseID)
			if err != nil {
				return err
			}
			changed, err := s.changedAccess(ctx, tx, actor, old, m.Role, in.Access, in.Roles)
			if err != nil {
				return err
			}
			next.Access, next.Roles = changed.Access, changed.Roles
		}
		var problems []Problem
		if in.Document != nil || len(in.Operations) > 0 {
			if in.Document != nil {
				next.Document = *in.Document
			} else {
				next.Document, problems = Apply(old.Document, in.Operations)
			}
			next.Document = normalize(next.Document)
			schema, err := s.schemaOf(ctx, tx, old.BaseID)
			if err != nil {
				return err
			}
			problems = append(problems, Validate(next.Document, schema)...)
		}
		if dryRun {
			out = previewOf(next, problems)
			return nil
		}
		if len(problems) > 0 {
			return &ProblemsError{Problems: problems}
		}
		if err := s.save(ctx, tx, actor, old, &next, 0); err != nil {
			return err
		}
		out, err = s.page(ctx, tx, next, reach{canEdit: true})
		return err
	})
	return out, err
}

// save stores what differs between old and next, with a new version when the
// name, the icon or the document does. restored is the version that next comes
// from, or 0. The caller has checked both.
func (s *Service) save(ctx context.Context, tx pgx.Tx, actor auth.Actor, old Stored, next *Stored, restored int) error {
	var changed []string
	if next.Name != old.Name {
		changed = append(changed, "name")
	}
	if next.Icon != old.Icon {
		changed = append(changed, "icon")
	}
	if !sameDocument(next.Document, old.Document) {
		changed = append(changed, "document")
	}
	if len(changed) == 0 && sameAccess(*next, old) {
		return nil
	}
	if len(changed) > 0 {
		next.Version = old.Version + 1
	}
	if err := updatePage(ctx, tx, next); err != nil {
		return err
	}
	if len(changed) > 0 {
		if err := s.noteVersion(ctx, tx, actor, next, history.KindUpdate); err != nil {
			return err
		}
		action, details := audit.PageUpdate, map[string]any{"changed": changed, "version": next.Version}
		if restored > 0 {
			action, details = audit.PageRestore, map[string]any{"restored": restored, "version": next.Version}
		}
		if err := auditPage(ctx, tx, actor, *next, action, details); err != nil {
			return err
		}
	}
	if !sameAccess(*next, old) {
		if err := auditPage(ctx, tx, actor, *next, audit.PageAccessUpdate, map[string]any{"from": describeAccess(old), "to": describeAccess(*next)}); err != nil {
			return err
		}
	}
	return announce(ctx, tx, *next, old.Access)
}

// noteVersion keeps the page as its newest version, under the change set of
// the request.
func (s *Service) noteVersion(ctx context.Context, tx pgx.Tx, actor auth.Actor, p *Stored, kind string) error {
	changeID, source, err := records.NotePageChange(ctx, tx, actor, p.WorkspaceID, p.BaseID, p.ID, kind)
	if err != nil {
		return err
	}
	return addVersion(ctx, tx, p, &actor.UserID, source, &changeID)
}

// sameDocument compares documents by what they say, not by how their props
// are written.
func sameDocument(a, b Document) bool {
	plain := func(doc Document) (v any) {
		raw, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		_ = kernel.Unmarshal(raw, &v)
		return v
	}
	return reflect.DeepEqual(plain(a), plain(b))
}

func errOrder() error { return kernel.Invalid("The order must contain every item exactly once.") }

// Reorder sets the order of the pages the actor sees; ids names each of them
// once. The drafts of others keep their places between them.
func (s *Service) Reorder(ctx context.Context, actor auth.Actor, baseID uuid.UUID, ids []uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		workspaceID, err := workspaceOf(ctx, tx, baseID)
		if err != nil {
			return err
		}
		role, err := s.authorizeWrite(ctx, tx, actor, workspaceID, baseID)
		if err != nil {
			return err
		}
		list, err := loadPages(ctx, tx, baseID)
		if err != nil {
			return err
		}
		seen := map[uuid.UUID]bool{}
		var slots []int
		order := make([]uuid.UUID, len(list))
		for i, p := range list {
			order[i] = p.ID
			if p.visibleTo(actor, role) {
				slots = append(slots, i)
				seen[p.ID] = true
			}
		}
		for _, id := range ids {
			if !seen[id] {
				return errOrder()
			}
			delete(seen, id)
		}
		if len(seen) > 0 {
			return errOrder()
		}
		for i, slot := range slots {
			order[slot] = ids[i]
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.pages p SET position = o.position - 1
			FROM unnest($1::uuid[]) WITH ORDINALITY AS o(id, position)
			WHERE p.id = o.id`, order); err != nil {
			return fmt.Errorf("pages: reorder: %w", err)
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.PageUpdate,
			ObjectType: "base", ObjectID: baseID.String(),
			Details: map[string]any{"changed": []string{"order"}, "pages": len(ids)},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: workspaceID, Topic: outbox.TopicBase, Key: baseID, Name: outbox.EventPageChanged,
		})
	})
}

// Delete moves a page to the trash.
func (s *Service) Delete(ctx context.Context, actor auth.Actor, pageID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := s.openToWrite(ctx, tx, actor, pageID, true)
		if err != nil {
			return err
		}
		return s.trashPage(ctx, tx, actor, p)
	})
}

func (s *Service) trashPage(ctx context.Context, tx pgx.Tx, actor auth.Actor, p Stored) error {
	if _, err := tx.Exec(ctx, `UPDATE deskdb.pages SET deleted_at = now(), deleted_by = $2 WHERE id = $1`, p.ID, actor.UserID); err != nil {
		return fmt.Errorf("pages: trash: %w", err)
	}
	entry := trash.Entry{Kind: trash.KindPage, ObjectID: p.ID, ParentID: &p.BaseID, Label: p.Name}
	if p.Access == AccessDraft {
		entry.OwnerID = p.CreatedBy
	}
	if err := trash.Add(ctx, tx, p.WorkspaceID, actor, entry); err != nil {
		return err
	}
	if _, _, err := records.NotePageChange(ctx, tx, actor, p.WorkspaceID, p.BaseID, p.ID, history.KindDelete); err != nil {
		return err
	}
	if err := auditPage(ctx, tx, actor, p, audit.PageDelete, nil); err != nil {
		return err
	}
	return announce(ctx, tx, p, p.Access)
}

// auditPage records an event about a page. The admins who read the audit log do
// not see a draft of somebody else, so its name is left out.
func auditPage(ctx context.Context, tx pgx.Tx, actor auth.Actor, p Stored, action audit.Action, extra map[string]any) error {
	details := map[string]any{"baseId": p.BaseID.String()}
	if p.Access != AccessDraft {
		details["name"] = p.Name
	}
	for k, v := range extra {
		details[k] = v
	}
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &p.WorkspaceID, ActorID: &actor.UserID, Action: action,
		ObjectType: "page", ObjectID: p.ID.String(), Details: details,
	})
}

// announce tells the clients of the base that the page changed. A page that
// is a draft, and was one, tells only its creator.
func announce(ctx context.Context, tx pgx.Tx, p Stored, was string) error {
	ev := outbox.Event{
		WorkspaceID: p.WorkspaceID, Topic: outbox.TopicBase, Key: p.BaseID, Name: outbox.EventPageChanged,
		Payload: map[string]any{"pageId": p.ID.String()},
	}
	if p.Access == AccessDraft && was == AccessDraft {
		if p.CreatedBy == nil {
			return nil
		}
		ev.Topic, ev.Key = outbox.TopicUser, *p.CreatedBy
		ev.Payload["baseId"] = p.BaseID.String()
	}
	return outbox.Add(ctx, tx, ev)
}
