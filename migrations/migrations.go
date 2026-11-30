// Package migrations exposes the embedded SQL migrations. Keeping the embed
// in its own package lets internal/db load the files from the repository's
// migrations directory.
package migrations

import "embed"

// FS contains every SQL migration, named NNNN_description.sql.
//
//go:embed *.sql
var FS embed.FS
