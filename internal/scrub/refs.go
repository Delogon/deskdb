package scrub

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/attachments"
	"github.com/Delogon/deskdb/internal/db"
)

// refsQuery wraps attachments.RefsSQL as rows of (key, thumb, size, sha), one
// per reference. The key is the one attachments stores the file under, as
// attachments.Key builds it, without the thumbnail suffix.
func refsQuery(ctx context.Context, q db.Querier) (string, error) {
	refs, _, err := attachments.RefsSQL(ctx, q, attachments.RefFilter{})
	if err != nil {
		return "", err
	}
	return `SELECT workspace_id::text || '/' || file_id::text AS key, thumb, size, sha256 AS sha FROM (` + refs + `) refs`, nil
}

// batch returns up to n files whose keys are after cursor, in key order.
func (s *Scrubber) batch(ctx context.Context, query, cursor string, n int) ([]ref, error) {
	rows, err := s.o.Pool.Query(ctx, `
		SELECT DISTINCT ON (key) key, thumb, size, sha FROM (`+query+`) u
		WHERE key > $1 ORDER BY key, sha DESC LIMIT $2`, cursor, n)
	if err != nil {
		return nil, fmt.Errorf("scrub: list files: %w", err)
	}
	defer rows.Close()
	var out []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.key, &r.thumb, &r.size, &r.sha); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// lookup returns the reference to one file, if records still refer to it.
func (s *Scrubber) lookup(ctx context.Context, query, key string) (ref, bool, error) {
	var r ref
	err := s.o.Pool.QueryRow(ctx, `
		SELECT key, thumb, size, sha FROM (`+query+`) u WHERE key = $1 ORDER BY sha DESC LIMIT 1`, key).Scan(&r.key, &r.thumb, &r.size, &r.sha)
	if errors.Is(err, pgx.ErrNoRows) {
		return ref{}, false, nil
	}
	if err != nil {
		return ref{}, false, fmt.Errorf("scrub: look up a file: %w", err)
	}
	return r, true, nil
}
