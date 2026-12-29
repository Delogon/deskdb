package tables

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/db"
)

// What the pages of a base (M8, internal/pages) take from this package and
// give to it.

// Pages puts the pages of a base into a template and takes them out again.
// The pages module provides it.
type Pages interface {
	ExportTx(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) ([]api.TemplatePage, error)
	// ImportTx installs the pages of a template in a base whose tables and
	// views the import has just made.
	ImportTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, seed bases.TableSeed, pages []api.TemplatePage, ids PageIDs) error
}

// PageIDs are the new ids of everything a page of a template may name.
type PageIDs struct {
	CopyIDs
	// Records has the new record ids by the template's table, and Links the
	// same by the link field whose target they are in. An import without
	// records has none.
	Records, Links map[uuid.UUID]map[uuid.UUID]uuid.UUID
}

// SetPages installs the pages module.
func (s *Service) SetPages(p Pages) { s.pages = p }

// AuthorizeBase checks that the actor may take the action in the base and
// returns what narrows them there. With whole, a member whom any rule narrows
// is refused, as for every change to the structure of a base.
func (s *Service) AuthorizeBase(ctx context.Context, q db.Querier, actor auth.Actor, workspaceID, baseID uuid.UUID, action authz.Action, whole bool) (*Access, error) {
	return s.authorizeBase(ctx, q, actor, workspaceID, baseID, action, whole)
}
