package tables

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
)

// M7-D05: the hierarchy option of a link field. A hierarchy is a self-link
// that holds at most one record, the parent, and never closes a loop. The
// write path refuses a link that would close one (records.refuseHierarchyLoop);
// this file checks the option itself and the data that exists when it is
// turned on.

// maxLoopNames is how many records of a loop the refusal names.
const maxLoopNames = 8

// validateHierarchyOption refuses the option on a link that is not a
// self-link.
func validateHierarchyOption(t Table, cfg api.LinkFieldOptions) error {
	if cfg.Hierarchy && cfg.TargetTableID != t.ID {
		return kernel.Invalid("A hierarchy links a table to itself: choose this table as the linked table.")
	}
	return nil
}

// checkHierarchyData runs when the option is turned on for a field that
// already holds links. Nothing changes if it finds a problem: the option stays
// off and the answer names the records.
func (s *Service) checkHierarchyData(ctx context.Context, tx pgx.Tx, t Table, field Field) error {
	if err := ClaimLinkField(ctx, tx, field.ID); err != nil {
		return err
	}
	// The walk over every link of the field is bounded in time, so that a
	// huge field cannot hold the transaction (and its locks) for long. The
	// limit applies to this check only.
	var previous string
	if err := tx.QueryRow(ctx, `SELECT current_setting('statement_timeout')`).Scan(&previous); err != nil {
		return fmt.Errorf("tables: check hierarchy: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, hierarchyCheckTimeout); err != nil {
		return fmt.Errorf("tables: check hierarchy: %w", err)
	}
	err := s.checkHierarchyLinks(ctx, tx, t, field)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "57014" {
		return kernel.Conflict("The links of this field are too many to check for a loop in the time allowed, so it cannot become a hierarchy here. Check them in smaller parts first.")
	}
	if err == nil {
		if _, rerr := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, previous); rerr != nil {
			return fmt.Errorf("tables: check hierarchy: %w", rerr)
		}
	}
	return err
}

// hierarchyCheckTimeout bounds the check of the existing links.
const hierarchyCheckTimeout = "10s"

func (s *Service) checkHierarchyLinks(ctx context.Context, tx pgx.Tx, t Table, field Field) error {
	var many uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT source_record_id FROM deskdb.links WHERE field_id = $1
		GROUP BY source_record_id HAVING count(*) > 1 LIMIT 1`, field.ID).Scan(&many)
	if err == nil {
		return kernel.Conflict(fmt.Sprintf(
			"A hierarchy has one parent per record, but the record %s links to several. Unlink all but one first.", s.recordName(ctx, tx, t, many)))
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("tables: check hierarchy: %w", err)
	}
	// Follow each record's parent chain; a chain that returns to its start is
	// a loop. Every record has one parent, so each walk is one chain.
	var trail []uuid.UUID
	err = tx.QueryRow(ctx, `
		WITH RECURSIVE up(start, id, trail) AS (
			SELECT source_record_id, target_record_id, ARRAY[source_record_id, target_record_id]
			FROM deskdb.links WHERE field_id = $1
			UNION ALL
			SELECT up.start, l.target_record_id, up.trail || l.target_record_id
			FROM up JOIN deskdb.links l ON l.field_id = $1 AND l.source_record_id = up.id
			WHERE up.id <> up.start AND NOT l.target_record_id = ANY(up.trail[2:]) AND cardinality(up.trail) < 10000
		)
		SELECT trail FROM up WHERE id = start LIMIT 1`, field.ID).Scan(&trail)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("tables: check hierarchy: %w", err)
	}
	names := make([]string, 0, len(trail))
	for i, id := range trail {
		if i >= maxLoopNames {
			names = append(names, "...")
			break
		}
		names = append(names, s.recordName(ctx, tx, t, id))
	}
	return kernel.Conflict(fmt.Sprintf(
		"The existing links already form a loop, so the field cannot be a hierarchy yet: %s. Break the loop first.",
		strings.Join(names, " > ")))
}

// recordName is the primary value of a record of the table, or its id.
func (s *Service) recordName(ctx context.Context, tx pgx.Tx, t Table, id uuid.UUID) string {
	for _, f := range t.Fields {
		if !f.IsPrimary || f.PhysicalName == "" {
			continue
		}
		var label *string
		b := sqlbuilder.New().SQL("SELECT ").Ident(f.PhysicalName).SQL("::text FROM ").QualIdent(t.SchemaName, t.PhysicalName).
			SQL(" WHERE ").Ident(ColID).SQL(" = ").Param(id)
		sql, args := b.Build()
		if err := tx.QueryRow(ctx, sql, args...).Scan(&label); err == nil && label != nil && strings.TrimSpace(*label) != "" {
			return "\"" + strings.TrimSpace(*label) + "\""
		}
	}
	return id.String()
}
