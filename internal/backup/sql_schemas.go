package backup

import (
	"context"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// M6-A15: a base that is open to read-only SQL has a schema sql_<suffix of
// its base schema> that holds views over the base's tables
// (internal/sqlaccess). The views are derived data: backups leave them out,
// a restore drops them with what it replaces, and the server builds them
// again before the next statement.

// SQLViewSchemaPrefix starts the name of every schema of SQL views.
const SQLViewSchemaPrefix = "sql_"

// readLoginSchema matches the schema of views of a PostgreSQL read login
// (pgconn.SchemaOf). It is derived the same way, and its login has no role
// after a restore elsewhere.
var readLoginSchema = regexp.MustCompile(`^c_[a-z2-7]{12}$`)

// derivedSchema reports whether a schema holds only data DeskDB derives from
// the rest, so that a backup neither needs nor refuses it.
func derivedSchema(name string) bool {
	return strings.HasPrefix(name, SQLViewSchemaPrefix) || readLoginSchema.MatchString(name)
}

// resetReadViews drops the views of the PostgreSQL read logins that came with
// the dump of an instance: they are there without their owner and rights. The
// connections are marked, so that the server has the views built again; until
// then the logins, which may still exist on this PostgreSQL server, read
// nothing.
func (e *Engine) resetReadViews(ctx context.Context) error {
	return pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT nspname FROM pg_namespace WHERE nspname ~ $1`, readLoginSchema.String())
		if err != nil {
			return err
		}
		schemas, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, s := range schemas {
			if _, err := tx.Exec(ctx, "DROP SCHEMA "+sqlbuilder.Ident(s)+" CASCADE"); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO deskdb.pg_read_changes (connection_id, kind, at)
			SELECT id, 'shrink', now() - interval '1 hour' FROM deskdb.pg_read_connections`)
		return err
	})
}
