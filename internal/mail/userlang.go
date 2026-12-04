package mail

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Querier is what UserLang needs: a pool or a transaction.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// UserLang returns the template language for the account with this e-mail
// address: the language the person chose in the web app (users.locale), or
// the default language for an unknown address or no choice yet. It never
// fails; mail in the default language beats no mail.
func UserLang(ctx context.Context, db Querier, email string) string {
	var locale string
	err := db.QueryRow(ctx, `SELECT locale FROM deskdb.users WHERE lower(email) = lower($1)`, email).Scan(&locale)
	if err != nil {
		return Languages[0]
	}
	return Lang(locale)
}

// UserLangByID is UserLang for an account id.
func UserLangByID(ctx context.Context, db Querier, userID any) string {
	var locale string
	if err := db.QueryRow(ctx, `SELECT locale FROM deskdb.users WHERE id = $1`, userID).Scan(&locale); err != nil {
		return Languages[0]
	}
	return Lang(locale)
}
