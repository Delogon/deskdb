package embeddings

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
)

// PauseSkipped is backup.Engine.OnSideTablesSkipped: a restore onto a server
// without pgvector left the side tables of schema out, so the embedding
// fields that own them are paused (reason extension). It runs in the
// restore's transaction. When pgvector is back, the hourly check (or a
// person) resumes them; their side tables are created again, empty, and
// filled by a new backfill.
func PauseSkipped(ctx context.Context, tx pgx.Tx, schema string, sideTables []string) error {
	names := make([]string, 0, len(sideTables))
	for _, n := range sideTables {
		if i := strings.LastIndex(n, "."); i >= 0 {
			n = n[i+1:]
		}
		names = append(names, n)
	}
	_, err := tx.Exec(ctx, `
		UPDATE deskdb.embedding_fields e SET
			state = CASE WHEN e.state = 'replacing' THEN 'replacing' ELSE 'paused' END,
			paused_reason = 'extension', paused_at = now(), cursor_id = NULL, records_done = 0,
			last_error = 'The restore left the vectors out because pgvector is not available on this server.'
		FROM deskdb.bases b
		WHERE b.id = e.base_id AND b.schema_name = $1 AND e.side_table = ANY($2)`, schema, names)
	return err
}
