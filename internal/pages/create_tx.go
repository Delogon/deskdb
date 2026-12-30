package pages

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
)

// What page templates need (M8-P13).

// AuthorizeWrite checks that the actor may change pages of the base now.
func (s *Service) AuthorizeWrite(ctx context.Context, q db.Querier, actor auth.Actor, baseID uuid.UUID) error {
	workspaceID, err := workspaceOf(ctx, q, baseID)
	if err != nil {
		return err
	}
	_, err = s.authorizeWrite(ctx, q, actor, workspaceID, baseID)
	return err
}

// CreateTx is Create inside the caller's transaction, which sees what it made
// there, such as new tables.
func (s *Service) CreateTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, baseID uuid.UUID, in CreateInput, dryRun bool) (Page, error) {
	p, err := prepare(actor, baseID, in)
	if err != nil {
		return Page{}, err
	}
	return s.createTx(ctx, tx, actor, &p, dryRun)
}
