package backup

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// querier is what the catalog readers need; a pgx transaction satisfies it.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func quoteIdent(parts ...string) string { return pgx.Identifier(parts).Sanitize() }

func quoteList(cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = quoteIdent(c)
	}
	return strings.Join(q, ", ")
}

// ErrUnsupported is wrapped by the error that a backup returns when the
// database holds something an archive cannot carry, such as a schema DeskDB
// did not create. The backup stops instead of leaving it out.
var ErrUnsupported = errors.New("backup: unsupported object in the database")

func unsupported(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsupported, fmt.Sprintf(format, args...))
}

// conversionFunction is the trigger function of a running field conversion
// (migration 0031).
const conversionFunction = "deskdb.conversion_note_write"
