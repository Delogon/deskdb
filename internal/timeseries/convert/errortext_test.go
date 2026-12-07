package convert

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/kernel"
)

// A database error never reaches the conversion's error or the notice; a
// refusal does, with its reason.
func TestErrorTextHidesDatabaseErrors(t *testing.T) {
	db := fmt.Errorf("convert: re-key: %w", &pgconn.PgError{Code: "42P01", Message: `relation "b_1"."t_abc" does not exist`})
	if got := errorText(db); strings.Contains(got, "t_abc") || strings.Contains(got, "relation") {
		t.Fatalf("the database error leaks: %q", got)
	}
	if got := errorText(fmt.Errorf("wrapped: %w", kernel.Conflict("The disk is nearly full."))); got != "The disk is nearly full." {
		t.Fatalf("the refusal: %q", got)
	}
	if got := errorText(permanent("Nothing was converted.")); got != "Nothing was converted." {
		t.Fatalf("a permanent error: %q", got)
	}
}
