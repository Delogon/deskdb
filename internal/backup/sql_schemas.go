package backup

import (
	"regexp"
	"strings"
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
