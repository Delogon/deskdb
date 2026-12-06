package records

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// maxLoopNames is how many records of a loop the refusal names.
const maxLoopNames = 8

// refuseHierarchyLoop refuses a write that would close a loop in a hierarchy
// field (M7-D05): a record that becomes its own parent, grandparent and so
// on. It runs before the links of the source record are replaced, inside the
// transaction of the write, after taking the field's lock, so two writers
// cannot each close half of a loop. The field holds at most one parent, so
// the walk up from the new parent is a single chain.
//
// t is the table of the field (a hierarchy is a self-link); it names the
// records of the loop by their primary value when the caller may see it.
func (s *Service) refuseHierarchyLoop(ctx context.Context, tx pgx.Tx, t tables.Table, target linkTarget, source uuid.UUID, ids []uuid.UUID) error {
	if len(ids) == 0 || !fieldtypes.IsHierarchy(target.field.Options) {
		return nil
	}
	if err := tables.ClaimLinkField(ctx, tx, target.field.ID); err != nil {
		return err
	}
	parent := ids[0]
	if parent == source {
		return s.loopError(ctx, tx, t, target.field, []uuid.UUID{source, source})
	}
	// Up from the new parent, one index probe (links_source_idx) per step: a
	// plain join here can turn into a hash join over every link of the
	// instance, once per step and per record of a batch. The trail ends at
	// the source when the new link would close a loop; a loop that is already
	// in old data ends the walk without a hit (the id is on the trail).
	var trail []uuid.UUID
	err := tx.QueryRow(ctx, `
		WITH RECURSIVE up(id, trail) AS (
			SELECT $1::uuid, ARRAY[$1::uuid]
			UNION ALL
			SELECT p.id, up.trail || p.id
			FROM up CROSS JOIN LATERAL (
				SELECT l.target_record_id AS id FROM deskdb.links l
				WHERE l.field_id = $2 AND l.source_record_id = up.id
				ORDER BY l.ordinal LIMIT 1) p
			WHERE NOT p.id = ANY(up.trail) AND cardinality(up.trail) < 10000
		)
		SELECT trail FROM up WHERE id = $3 LIMIT 1`,
		parent, target.field.ID, source).Scan(&trail)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("records: check hierarchy: %w", err)
	}
	// source -> parent -> ... -> source
	return s.loopError(ctx, tx, t, target.field, append([]uuid.UUID{source}, trail...))
}

// loopError names the records of a loop, the first record again at the end.
func (s *Service) loopError(ctx context.Context, tx pgx.Tx, t tables.Table, field tables.Field, loop []uuid.UUID) error {
	names := make([]string, 0, len(loop))
	labels, _ := s.Labels(ctx, tx, t, loop)
	for i, id := range loop {
		if i >= maxLoopNames {
			names = append(names, "...")
			break
		}
		if label := labels[id]; label != "" {
			names = append(names, label)
		} else {
			names = append(names, "a record")
		}
	}
	return kernel.Invalid(fmt.Sprintf(
		"The field \"%s\" is a hierarchy and this link would close a loop: %s.", field.Name, strings.Join(names, " > ")))
}
