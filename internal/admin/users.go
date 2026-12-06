package admin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
)

// UserMembership is a workspace a user belongs to.
type UserMembership struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Role string    `json:"role"`
}

// UserEntry is an account as the admin panel lists it.
type UserEntry struct {
	ID         uuid.UUID        `json:"id"`
	Email      string           `json:"email"`
	Name       string           `json:"name"`
	IsAdmin    bool             `json:"isAdmin"`
	Disabled   bool             `json:"disabled"`
	TwoFactor  bool             `json:"twoFactor" doc:"Whether the account has a second factor."`
	CreatedAt  time.Time        `json:"createdAt"`
	LastSignIn *time.Time       `json:"lastSignIn,omitempty" doc:"When the person last signed in. Absent when they never did."`
	Workspaces []UserMembership `json:"workspaces"`
}

// UserList is a page of users.
type UserList struct {
	Items []UserEntry `json:"items"`
	Total int         `json:"total" doc:"How many users match the search."`
}

// likePattern turns a search term into an ILIKE pattern that matches it as
// plain text.
func likePattern(term string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(term) + "%"
}

// ListUsers returns users, filtered by a search of name and email.
func (s *Service) ListUsers(ctx context.Context, search string, limit, offset int) (UserList, error) {
	return s.queryUsers(ctx, search, nil, limit, offset)
}

// userByID reads one account.
func (s *Service) userByID(ctx context.Context, id uuid.UUID) (UserEntry, error) {
	page, err := s.queryUsers(ctx, "", &id, 1, 0)
	if err != nil {
		return UserEntry{}, err
	}
	if len(page.Items) == 0 {
		return UserEntry{}, kernel.NotFound("user")
	}
	return page.Items[0], nil
}

func (s *Service) queryUsers(ctx context.Context, search string, only *uuid.UUID, limit, offset int) (UserList, error) {
	search = strings.TrimSpace(search)
	rows, err := s.pool.Query(ctx, `
		SELECT u.id, u.email, u.name, u.is_admin, u.disabled_at IS NOT NULL, u.created_at,
		       (SELECT max(s.created_at) FROM deskdb.sessions s WHERE s.user_id = u.id),
		       EXISTS (SELECT 1 FROM deskdb.user_totp t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL)
		         OR EXISTS (SELECT 1 FROM deskdb.user_passkeys p WHERE p.user_id = u.id),
		       count(*) OVER ()
		FROM deskdb.users u
		WHERE ($5::uuid IS NULL OR u.id = $5) AND ($1 = '' OR u.email ILIKE $2 OR u.name ILIKE $2)
		ORDER BY lower(u.email), u.id
		LIMIT $3 OFFSET $4`, search, likePattern(search), limit, offset, only)
	if err != nil {
		return UserList{}, fmt.Errorf("admin: list users: %w", err)
	}
	defer rows.Close()
	page := UserList{Items: []UserEntry{}}
	var ids []uuid.UUID
	for rows.Next() {
		var u UserEntry
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &u.IsAdmin, &u.Disabled, &u.CreatedAt, &u.LastSignIn, &u.TwoFactor, &page.Total); err != nil {
			return UserList{}, fmt.Errorf("admin: scan user: %w", err)
		}
		u.CreatedAt = u.CreatedAt.UTC()
		if u.LastSignIn != nil {
			t := u.LastSignIn.UTC()
			u.LastSignIn = &t
		}
		u.Workspaces = []UserMembership{}
		page.Items = append(page.Items, u)
		ids = append(ids, u.ID)
	}
	if err := rows.Err(); err != nil {
		return UserList{}, fmt.Errorf("admin: list users: %w", err)
	}
	if len(ids) == 0 {
		if offset > 0 {
			// A page past the end still reports the total.
			err := s.pool.QueryRow(ctx, `
				SELECT count(*) FROM deskdb.users u WHERE $1 = '' OR u.email ILIKE $2 OR u.name ILIKE $2`,
				search, likePattern(search)).Scan(&page.Total)
			if err != nil {
				return UserList{}, fmt.Errorf("admin: count users: %w", err)
			}
		}
		return page, nil
	}
	ws, err := s.pool.Query(ctx, `
		SELECT m.user_id, w.id, w.name, m.role
		FROM deskdb.memberships m JOIN deskdb.workspaces w ON w.id = m.workspace_id
		WHERE m.user_id = ANY($1)
		ORDER BY lower(w.name), w.id`, ids)
	if err != nil {
		return UserList{}, fmt.Errorf("admin: list memberships: %w", err)
	}
	defer ws.Close()
	byUser := map[uuid.UUID][]UserMembership{}
	for ws.Next() {
		var uid uuid.UUID
		var w UserMembership
		if err := ws.Scan(&uid, &w.ID, &w.Name, &w.Role); err != nil {
			return UserList{}, fmt.Errorf("admin: scan membership: %w", err)
		}
		byUser[uid] = append(byUser[uid], w)
	}
	if err := ws.Err(); err != nil {
		return UserList{}, fmt.Errorf("admin: list memberships: %w", err)
	}
	for i := range page.Items {
		if list := byUser[page.Items[i].ID]; list != nil {
			page.Items[i].Workspaces = list
		}
	}
	return page, nil
}

// lockedUser is an account read under a lock inside a transaction.
type lockedUser struct {
	ID       uuid.UUID
	Email    string
	IsAdmin  bool
	Disabled bool
}

// lockAdmins locks the accounts that count as admins and returns how many are
// enabled, so two requests cannot together remove the last one. It also locks
// the target.
func lockTarget(ctx context.Context, tx pgx.Tx, id uuid.UUID) (lockedUser, int, error) {
	// A fixed order (admins first by id, then the target) avoids deadlocks.
	rows, err := tx.Query(ctx, `
		SELECT id FROM deskdb.users WHERE (is_admin AND disabled_at IS NULL) OR id = $1 ORDER BY id FOR UPDATE`, id)
	if err != nil {
		return lockedUser{}, 0, fmt.Errorf("admin: lock users: %w", err)
	}
	rows.Close()
	var u lockedUser
	err = tx.QueryRow(ctx, `SELECT id, email, is_admin, disabled_at IS NOT NULL FROM deskdb.users WHERE id = $1`, id).
		Scan(&u.ID, &u.Email, &u.IsAdmin, &u.Disabled)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return lockedUser{}, 0, kernel.NotFound("user")
		}
		return lockedUser{}, 0, fmt.Errorf("admin: read user: %w", err)
	}
	var active int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM deskdb.users WHERE is_admin AND disabled_at IS NULL`).Scan(&active); err != nil {
		return lockedUser{}, 0, fmt.Errorf("admin: count admins: %w", err)
	}
	return u, active, nil
}

func errLastAdmin() error {
	return kernel.Conflict("This is the last administrator. Make someone else an administrator first.")
}

// UserChange is what an admin may change about a user. Nil leaves it as it is.
type UserChange struct {
	IsAdmin  *bool
	Disabled *bool
}

// UpdateUser grants or revokes admin and disables or re-enables an account.
// The last enabled admin cannot lose admin or be disabled. Disabling ends the
// user's sessions and revokes their API tokens.
func (s *Service) UpdateUser(ctx context.Context, actorID, userID uuid.UUID, c UserChange) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, active, err := lockTarget(ctx, tx, userID)
		if err != nil {
			return err
		}
		activeAdmin := u.IsAdmin && !u.Disabled
		if c.IsAdmin != nil && *c.IsAdmin != u.IsAdmin {
			if !*c.IsAdmin && activeAdmin && active <= 1 {
				return errLastAdmin()
			}
			if _, err := tx.Exec(ctx, `UPDATE deskdb.users SET is_admin = $2, updated_at = now() WHERE id = $1`, userID, *c.IsAdmin); err != nil {
				return fmt.Errorf("admin: set admin: %w", err)
			}
			action := audit.AdminUserGrantAdmin
			if !*c.IsAdmin {
				action = audit.AdminUserRevokeAdmin
			}
			if err := s.record(ctx, tx, actorID, action, u); err != nil {
				return err
			}
			u.IsAdmin = *c.IsAdmin
			activeAdmin = u.IsAdmin && !u.Disabled
		}
		if c.Disabled != nil && *c.Disabled != u.Disabled {
			if *c.Disabled {
				if activeAdmin && active <= 1 {
					return errLastAdmin()
				}
				if _, err := tx.Exec(ctx, `UPDATE deskdb.users SET disabled_at = now(), updated_at = now() WHERE id = $1`, userID); err != nil {
					return fmt.Errorf("admin: disable user: %w", err)
				}
				if _, err := tx.Exec(ctx, `UPDATE deskdb.sessions SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
					return fmt.Errorf("admin: end sessions: %w", err)
				}
				if _, err := tx.Exec(ctx, `UPDATE deskdb.api_tokens SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
					return fmt.Errorf("admin: end tokens: %w", err)
				}
				if _, err := tx.Exec(ctx, `DELETE FROM deskdb.auth_challenges WHERE user_id = $1`, userID); err != nil {
					return fmt.Errorf("admin: drop challenges: %w", err)
				}
				// Links issued before the account was disabled must not work
				// again when it is enabled: the mailbox may be the reason.
				if _, err := tx.Exec(ctx, `DELETE FROM deskdb.password_resets WHERE user_id = $1 AND used_at IS NULL`, userID); err != nil {
					return fmt.Errorf("admin: drop reset links: %w", err)
				}
				if _, err := tx.Exec(ctx, `DELETE FROM deskdb.pending_signups WHERE lower(email) = lower($1)`, u.Email); err != nil {
					return fmt.Errorf("admin: drop sign-up links: %w", err)
				}
				return s.record(ctx, tx, actorID, audit.AdminUserDisable, u)
			}
			if _, err := tx.Exec(ctx, `UPDATE deskdb.users SET disabled_at = NULL, updated_at = now() WHERE id = $1`, userID); err != nil {
				return fmt.Errorf("admin: enable user: %w", err)
			}
			return s.record(ctx, tx, actorID, audit.AdminUserEnable, u)
		}
		return nil
	})
}

func (s *Service) record(ctx context.Context, tx pgx.Tx, actorID uuid.UUID, action audit.Action, u lockedUser, extra ...any) error {
	details := map[string]any{"email": u.Email}
	for i := 0; i+1 < len(extra); i += 2 {
		details[extra[i].(string)] = extra[i+1]
	}
	return audit.Record(ctx, tx, audit.Entry{
		ActorID: &actorID, Action: action, ObjectType: "user", ObjectID: u.ID.String(), Details: details,
	})
}

// ResetFactors removes every second factor of an account (authenticator
// app, passkeys and recovery codes), for someone who lost them. The person
// signs in with their password again and sets new factors up.
func (s *Service) ResetFactors(ctx context.Context, actorID, userID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, _, err := lockTarget(ctx, tx, userID)
		if err != nil {
			return err
		}
		counts, err := removeFactors(ctx, tx, userID)
		if err != nil {
			return err
		}
		return s.record(ctx, tx, actorID, audit.AdminUserResetFactors, u,
			"totp", counts["totp"], "passkeys", counts["passkeys"], "recoveryCodes", counts["recoveryCodes"])
	})
}

// removeFactors deletes every second factor of an account, and its pending
// sign-ins, and says how many of each there were.
func removeFactors(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (map[string]int64, error) {
	counts := map[string]int64{}
	for name, table := range map[string]string{"totp": "user_totp", "passkeys": "user_passkeys", "recoveryCodes": "user_recovery_codes"} {
		tag, err := tx.Exec(ctx, `DELETE FROM deskdb.`+table+` WHERE user_id = $1`, userID)
		if err != nil {
			return nil, fmt.Errorf("admin: remove %s: %w", name, err)
		}
		counts[name] = tag.RowsAffected()
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.auth_challenges WHERE user_id = $1`, userID); err != nil {
		return nil, fmt.Errorf("admin: drop challenges: %w", err)
	}
	return counts, nil
}

// resetPath is where the web app lets a person choose a new password. The
// token goes in the fragment, so it does not end up in server logs.
const resetPath = "/reset-password#"

// SendPasswordReset mails the user a link to choose a new password, through
// the mail queue, and records it. The link is not shown to the admin.
func (s *Service) SendPasswordReset(ctx context.Context, actorID, userID uuid.UUID, lang string) error {
	if s.mail == nil {
		return kernel.Conflict("Sending e-mail is not available.")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, _, err := lockTarget(ctx, tx, userID)
		if err != nil {
			return err
		}
		if u.Disabled {
			return kernel.Conflict("This account is disabled. Enable it first.")
		}
		var name string
		if err := tx.QueryRow(ctx, `SELECT name FROM deskdb.users WHERE id = $1`, userID).Scan(&name); err != nil {
			return fmt.Errorf("admin: read user: %w", err)
		}
		token, expires, err := s.auth.IssuePasswordReset(ctx, tx, userID, actorID)
		if err != nil {
			return err
		}
		if lang == "" {
			lang = mail.UserLangByID(ctx, tx, userID)
		}
		lang = mail.Lang(lang)
		if _, err := s.mail.Send(ctx, tx, mail.Message{
			To: u.Email, Template: "password_reset", Lang: lang,
			Data: map[string]any{"Name": name, "Path": resetPath + token, "Expires": expires.Format("2006-01-02 15:04 UTC")},
		}); err != nil {
			return err
		}
		return s.record(ctx, tx, actorID, audit.AdminUserPasswordReset, u)
	})
}
