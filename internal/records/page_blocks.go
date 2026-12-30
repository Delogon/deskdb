package records

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/tables"
)

// What the data of page blocks (M8-P02, internal/pages) needs beside
// QueryShared and AggregateShared.

// LoadShared reads records by id from a table that the caller authorized
// itself, like QueryShared, with the values of the given fields only. The
// records come in the order of the ids; ids without a record are left out.
func (s *Service) LoadShared(ctx context.Context, tx pgx.Tx, t tables.Table, ids, fieldIDs []uuid.UUID) ([]api.Record, error) {
	found, err := s.load(ctx, tx, t.WithReduced(), ids)
	if err != nil {
		return nil, err
	}
	for i := range found {
		if len(fieldIDs) == 0 {
			found[i].Values, found[i].Errors = map[string]any{}, nil
			continue
		}
		found[i] = s.project(found[i], fieldIDs)
	}
	return found, nil
}

// DateGranularity says what a date-like field holds: "date" for a day without
// a time zone, "moment" for an instant, "" for anything else.
func DateGranularity(f tables.Field) string { return dateGranularity(f) }
