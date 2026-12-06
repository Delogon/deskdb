package db

import (
	"context"
	"fmt"
)

// M5-S12: the PostgreSQL data directory, for the disk-full guard and the
// free-space checks.

// dataDirectorySQL reads data_directory only when the role may: without
// pg_read_all_settings PostgreSQL refuses with an error, which it also writes
// to its log at every check. The answer is then empty instead.
const dataDirectorySQL = `SELECT CASE WHEN pg_has_role(current_user, 'pg_read_all_settings', 'USAGE')
	THEN current_setting('data_directory', true) ELSE '' END`

// DataDirectory returns the server's data directory, or "" when the
// connection's role may not see it (a role without pg_read_all_settings, such
// as deskdb_app on a managed database where the grant could not be made).
func DataDirectory(ctx context.Context, q Querier) (string, error) {
	var dir *string
	if err := q.QueryRow(ctx, dataDirectorySQL).Scan(&dir); err != nil {
		return "", fmt.Errorf("read the data directory: %w", err)
	}
	if dir == nil {
		return "", nil
	}
	return *dir, nil
}
