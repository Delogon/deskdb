package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
)

// ResetFactorsByEmail is `deskdb admin reset-2fa <email>` (M5-S11): the way
// back for an admin who lost every second factor and every recovery code,
// when no other admin can reset them in the panel. It runs over the control
// socket, so only the server's own user can use it. The account's factors,
// pending sign-ins and sessions are removed; the person signs in with the
// password and, for an instance admin, sets a new factor up before anything
// else. The reset is recorded in the audit log without an actor and with
// via=cli.
func ResetFactorsByEmail(ctx context.Context, pool *pgxpool.Pool, rawEmail string) error {
	email := strings.ToLower(strings.TrimSpace(rawEmail))
	if email == "" {
		return kernel.Invalid("Give the e-mail address of the account.")
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM deskdb.users WHERE lower(email) = $1`, email).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("account")
		}
		if err != nil {
			return fmt.Errorf("admin: find account: %w", err)
		}
		u, _, err := lockTarget(ctx, tx, id)
		if err != nil {
			return err
		}
		counts, err := removeFactors(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		// A lost device is a reason to end the sessions it may hold.
		tag, err := tx.Exec(ctx, `UPDATE deskdb.sessions SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, u.ID)
		if err != nil {
			return fmt.Errorf("admin: end sessions: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.api_tokens SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, u.ID); err != nil {
			return fmt.Errorf("admin: end tokens: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Action: audit.AdminUserResetFactors, ObjectType: "user", ObjectID: u.ID.String(),
			Details: map[string]any{
				"email": u.Email, "via": "cli", "totp": counts["totp"], "passkeys": counts["passkeys"],
				"recoveryCodes": counts["recoveryCodes"], "sessionsEnded": tag.RowsAffected(),
			},
		})
	})
}

// reset2FAControl adds `POST /admin/reset-2fa` to the control socket.
func (o *Ops) reset2FAControl(mux *http.ServeMux) {
	mux.HandleFunc("POST /admin/reset-2fa", func(w http.ResponseWriter, r *http.Request) {
		reply := func(status int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(v)
		}
		var in struct {
			Email string `json:"email"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
			reply(http.StatusBadRequest, map[string]string{"error": "the request is not valid JSON"})
			return
		}
		err := ResetFactorsByEmail(r.Context(), o.pool, in.Email)
		var invalid *kernel.InvalidError
		switch {
		case err == nil:
			reply(http.StatusOK, map[string]string{"email": strings.ToLower(strings.TrimSpace(in.Email))})
		case kernel.AsNotFound(err):
			reply(http.StatusNotFound, map[string]string{"error": "no account has that e-mail address"})
		case errors.As(err, &invalid):
			reply(http.StatusUnprocessableEntity, map[string]string{"error": invalid.Reason})
		default:
			reply(http.StatusInternalServerError, map[string]string{"error": errorText(err)})
		}
	})
}
