package tables

// M7 wave 3 contract: a table can be blocked for writes while a job rewrites
// it (M7-D15's conversion). Reads, views and exports go on; everything that
// would change its records or fields is refused. Other items check
// Table.WriteBlock where they write outside the paths below (batch ingest,
// retention, summary refresh).

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
)

// WriteBlockConvert is the reason of a block held by a conversion job.
const WriteBlockConvert = "convert"

// WriteBlock says why a table's records may not be changed now.
type WriteBlock struct {
	Reason string    `json:"reason"`
	JobID  uuid.UUID `json:"jobId"`
}

// WriteBlockText gives the refusal of a write to a blocked table, such as
// "This table is being converted (40 percent done)." The owner of the block
// sets it (SetWriteBlockText); without one the refusal is generic.
type WriteBlockText func(ctx context.Context, t Table) string

// SetWriteBlockText sets the refusal text. Register before the server starts.
func (s *Service) SetWriteBlockText(f WriteBlockText) { s.writeBlockText = f }

// blocksWrites reports whether action changes a table's records or fields.
func blocksWrites(action authz.Action) bool {
	switch action {
	case authz.ActionRecordWrite, authz.ActionRecordDelete, authz.ActionImport,
		authz.ActionSchemaEdit, authz.ActionSchemaDelete, authz.ActionTrashRestore:
		return true
	}
	return false
}

// CheckWritable refuses a write to a table with a write block: a conflict
// that says why and for how long, as far as the block's owner knows.
func (s *Service) CheckWritable(ctx context.Context, t Table) error {
	if t.IsSummary() && !isSummaryWriter(ctx) { // M7-D14: DeskDB keeps a summary current, nobody else writes to it
		return summaryRefusal()
	}
	if t.WriteBlock == nil {
		return nil
	}
	msg := "This table is being rewritten by a job. Its records can be read but not changed until the job ends."
	if s.writeBlockText != nil {
		if text := s.writeBlockText(ctx, t); text != "" {
			msg = text
		}
	}
	return kernel.Conflict(msg)
}

// SetWriteBlock blocks or (with nil) unblocks writes to a table, in tx. The
// caller holds whatever lock its job needs; this only stores the block.
func (s *Service) SetWriteBlock(ctx context.Context, tx pgx.Tx, tableID uuid.UUID, b *WriteBlock) error {
	var raw []byte
	if b != nil {
		var err error
		if raw, err = json.Marshal(b); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE deskdb.tables SET write_block = $2 WHERE id = $1`, tableID, raw)
	if err != nil {
		return fmt.Errorf("tables: set write block: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return kernel.NotFound("table")
	}
	return nil
}

// scanWriteBlock reads the write_block column.
func scanWriteBlock(raw []byte) (*WriteBlock, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var b WriteBlock
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, fmt.Errorf("tables: read write block: %w", err)
	}
	return &b, nil
}
