package backup

import "strings"

// M6-A15: a base that is open to read-only SQL has a schema sql_<suffix of
// its base schema> that holds views over the base's tables
// (internal/sqlaccess). The views are derived data: backups leave them out,
// a restore drops them with what it replaces, and the server builds them
// again before the next statement.

// SQLViewSchemaPrefix starts the name of every schema of SQL views.
const SQLViewSchemaPrefix = "sql_"

// derivedSchema reports whether a schema holds only data DeskDB derives from
// the rest, so that a backup neither needs nor refuses it.
func derivedSchema(name string) bool { return strings.HasPrefix(name, SQLViewSchemaPrefix) }
