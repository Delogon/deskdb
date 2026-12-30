package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/tables"
)

// Pages in templates (tables.Pages). A template names no member of the
// workspace, so an export leaves out drafts and what compares with a chosen
// person. An import gives everything a document names its new id.
//
// Snapshots and forks do not come through here: they copy the rows of
// deskdb.pages, and the fork rewrites every id in them (internal/backup).

const sourceImport = "import"

// ExportTx returns the pages of a base as a template carries them: those of
// everybody, and those of chosen roles that the person exporting sees.
func (s *Service) ExportTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, baseID uuid.UUID) ([]api.TemplatePage, error) {
	workspaceID, err := workspaceOf(ctx, tx, baseID)
	if err != nil {
		return nil, err
	}
	m, err := authz.New(tx).MembershipIn(ctx, actor.UserID, workspaceID, baseID)
	if err != nil {
		return nil, err
	}
	list, err := loadPages(ctx, tx, baseID)
	if err != nil {
		return nil, err
	}
	schema, err := s.schemaOf(ctx, tx, baseID)
	if err != nil {
		return nil, err
	}
	var out []api.TemplatePage
	for _, p := range list {
		if p.Access == AccessDraft || !p.visibleTo(actor, m.Role) {
			continue
		}
		raw, err := json.Marshal(withoutPeople(p.Document, schema))
		if err != nil {
			return nil, fmt.Errorf("pages: export: %w", err)
		}
		out = append(out, api.TemplatePage{ID: p.ID, Name: p.Name, Icon: p.Icon, Document: raw, Roles: roleNames(p.Roles)})
	}
	return out, nil
}

// withoutPeople is the document without the conditions and variable defaults
// that name a chosen person. "The person who looks" stays.
func withoutPeople(doc Document, schema *Schema) Document {
	doc = eachBlock(doc, func(t Type, props any) {
		withoutFixedPeople(doc, schema, props, t)
		WalkFilters(props, func(_ string, tableID uuid.UUID, f *api.Filter) *api.Filter {
			return pruneFilter(f, func(leaf *api.Filter) bool {
				if leaf.FieldID == nil || leaf.Value == nil {
					return true
				}
				if _, isVar := VarName(leaf.Value); isVar {
					return true
				}
				field, ok := schema.Tables[tableID].Field(*leaf.FieldID)
				if !ok {
					return false // nobody can tell any longer what it compares
				}
				switch field.Type {
				case fieldtypes.Collaborator, fieldtypes.CreatedBy, fieldtypes.LastModifiedBy:
					return false
				}
				return true
			})
		})
	})
	for i := range doc.Variables {
		if doc.Variables[i].Type == VarPerson {
			doc.Variables[i].Default = nil
		}
	}
	return doc
}

// eachBlock returns a copy of the document in which change has seen the props
// of every block that can be read.
func eachBlock(doc Document, change func(t Type, props any)) Document {
	doc.Blocks = append([]Block{}, doc.Blocks...)
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		t, ok := TypeOf(b.Type)
		if !ok {
			continue
		}
		props, err := t.Decode(b.Props)
		if err != nil {
			continue
		}
		change(t, props)
		if raw, err := json.Marshal(props); err == nil {
			b.Props = raw
		}
	}
	doc.Variables = append([]Variable(nil), doc.Variables...)
	return doc
}

// ImportTx installs the pages of a template in a new base.
func (s *Service) ImportTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, seed bases.TableSeed, list []api.TemplatePage, ids tables.PageIDs) error {
	if len(list) == 0 {
		return nil
	}
	if len(list) > MaxPages {
		return kernel.Invalid(fmt.Sprintf("A base can have at most %d pages.", MaxPages))
	}
	pageIDs := make(map[uuid.UUID]uuid.UUID, len(list))
	for _, def := range list {
		if _, dup := pageIDs[def.ID]; dup || def.ID == uuid.Nil {
			return kernel.Invalid("Every page of a template needs an id of its own.")
		}
		pageIDs[def.ID] = kernel.NewID()
	}
	schema, err := s.schemaOf(ctx, tx, seed.BaseID)
	if err != nil {
		return err
	}
	for _, id := range pageIDs {
		schema.Pages[id] = true
	}
	for i, def := range list {
		p := Stored{ID: pageIDs[def.ID], BaseID: seed.BaseID, WorkspaceID: seed.WorkspaceID, Access: AccessBase, Version: 1, CreatedBy: &actor.UserID}
		if p.Name, err = naming.Clean(def.Name); err != nil {
			return kernel.Invalid(fmt.Sprintf("Page %d of the template has no usable name.", i+1))
		}
		if p.Icon, err = bases.CleanIcon(def.Icon); err != nil {
			return err
		}
		if len(def.Roles) > 0 {
			p.Access = AccessRoles
			if p.Roles, err = checkAccess(p.Access, def.Roles); err != nil {
				return err
			}
		}
		doc, err := decodeDocument(def.Document)
		if err != nil {
			return kernel.Invalid(fmt.Sprintf("The page %q of the template cannot be read.", p.Name))
		}
		p.Document = normalize(remap(doc, schema, ids, pageIDs))
		for _, problem := range Validate(p.Document, schema) {
			if !driftCodes[problem.Code] {
				return kernel.Invalid(fmt.Sprintf("The page %q of the template cannot be used. %s", p.Name, problem.Message))
			}
		}
		if err := insertPage(ctx, tx, &p); err != nil {
			return err
		}
		if err := addVersion(ctx, tx, &p, &actor.UserID, sourceImport, nil); err != nil {
			return err
		}
	}
	return nil
}

// remap gives everything the document names its new id. What the template does
// not have, such as an automation, gets an id nothing has: the page then says
// that it is missing, and never names something else by accident.
func remap(doc Document, schema *Schema, ids tables.PageIDs, pageIDs map[uuid.UUID]uuid.UUID) Document {
	gone := map[uuid.UUID]uuid.UUID{}
	change := func(r Ref) {
		var known map[uuid.UUID]uuid.UUID
		switch r.Kind {
		case RefVariable:
			return
		case RefTable:
			known = ids.Tables
		case RefField:
			known = ids.Fields
		case RefView:
			known = ids.Views
		case RefPage:
			known = pageIDs
		}
		if id, ok := known[*r.ID]; ok {
			*r.ID = id
			return
		}
		if _, ok := gone[*r.ID]; !ok {
			gone[*r.ID] = kernel.NewID()
		}
		*r.ID = gone[*r.ID]
	}
	doc = eachBlock(doc, func(t Type, props any) {
		remapFixed(doc, schema, ids, props, t)
		// The filters first: their link fields are looked up by their old ids.
		WalkFilters(props, func(_ string, _ uuid.UUID, f *api.Filter) *api.Filter {
			return remapLinks(f, ids.Links)
		})
		WalkRefs(props, change)
	})
	for i := range doc.Variables {
		v := &doc.Variables[i]
		if v.Type == VarRecord && len(v.Default) > 0 {
			v.Default = remapRecord(v, ids.Records)
		}
		WalkRefs(v, change)
	}
	return doc
}

// remapLinks gives the records that conditions on link fields name their new
// ids. A condition on a record that the import does not bring stays, and
// matches nothing.
func remapLinks(f *api.Filter, links map[uuid.UUID]map[uuid.UUID]uuid.UUID) *api.Filter {
	out := *f
	if text, ok := f.Value.(string); ok && f.FieldID != nil {
		if id, err := uuid.Parse(strings.TrimSpace(text)); err == nil {
			if mapped, ok := links[*f.FieldID][id]; ok {
				out.Value = mapped.String()
			}
		}
	}
	if len(f.Args) > 0 {
		out.Args = make([]api.Filter, len(f.Args))
		for i := range f.Args {
			out.Args[i] = *remapLinks(&f.Args[i], links)
		}
	}
	return &out
}

// remapRecord is the default of a record variable with the record's new id,
// or nil when the import does not bring the record.
func remapRecord(v *Variable, records map[uuid.UUID]map[uuid.UUID]uuid.UUID) json.RawMessage {
	var id uuid.UUID
	if v.TableID == nil || json.Unmarshal(v.Default, &id) != nil {
		return nil
	}
	mapped, ok := records[*v.TableID][id]
	if !ok {
		return nil
	}
	raw, err := json.Marshal(mapped)
	if err != nil {
		return nil
	}
	return raw
}

var _ tables.Pages = (*Service)(nil)
