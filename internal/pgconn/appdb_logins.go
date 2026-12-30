package pgconn

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/kernel"
)

// SetConnLimit changes how many sessions a login may have at once.
func (s *Logins) SetConnLimit(ctx context.Context, tx pgx.Tx, id uuid.UUID, limit int) error {
	if limit < 1 || limit > maxConnLimit {
		return kernel.Invalid(fmt.Sprintf("Enter a connection limit from 1 to %d.", maxConnLimit))
	}
	l, err := s.forChange(ctx, tx, id)
	if err != nil {
		return err
	}
	// PC07: one that is switched off counts when it is enabled.
	if l.State == StatePending || l.State == StateActive {
		if err := s.reserve(ctx, tx, limit-l.ConnLimit); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.pg_logins SET conn_limit = $2, version = version + 1, updated_at = now() WHERE id = $1`, id, limit); err != nil {
		return fmt.Errorf("pgconn: change the connection limit: %w", err)
	}
	_, err = s.enqueue(ctx, tx, id)
	return err
}
