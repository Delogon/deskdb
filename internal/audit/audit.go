// Package audit keeps the audit log: an append-only record of who did what to
// the security-relevant parts of deskdb (sign-ins, members, schema, sharing,
// exports, deletions, tokens). docs/AUDIT.md is the catalogue of events.
//
// The application only ever inserts rows. The one exception is retention,
// which removes events older than DESKDB_AUDIT_RETENTION in a background job.
//
// # Writing an event
//
// Call Record inside the transaction that makes the change, so the change and
// its event commit together or not at all:
//
//	err := audit.Record(ctx, tx, audit.Entry{
//		WorkspaceID: &workspaceID,
//		ActorID:     &actor.UserID,
//		Action:      audit.WebhookCreate,
//		ObjectType:  "webhook",
//		ObjectID:    hook.ID.String(),
//		Details:     map[string]any{"name": hook.Name, "url": hook.URL},
//	})
//
// The action must be one of the catalogued constants (see catalogue.go); an
// unknown action is an error, so the catalogue and docs/AUDIT.md stay
// complete. The client address and user agent are taken from the request in
// ctx when the entry leaves them empty. Details must never hold a token,
// session id, password or secret; Record drops keys that name one and masks
// values that look like an API token, but callers should not rely on that.
package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// maxText bounds free-text columns so a hostile client cannot fill the log.
const maxText = 256

// maxDetails bounds the encoded details of one event.
const maxDetails = 8 << 10

// Execer is what Record needs from a transaction.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Entry is one audited event.
type Entry struct {
	// WorkspaceID is set when the event concerns one workspace. Events of
	// workspace scope must set it; instance events usually leave it nil.
	WorkspaceID *uuid.UUID
	// ActorID is the user who caused the event, when there is one. Anonymous
	// form submissions and system work leave it nil.
	ActorID *uuid.UUID
	Action  Action
	// ObjectType and ObjectID name what the event is about, such as
	// "table" and its id. Never a token or session id.
	ObjectType string
	ObjectID   string
	// IP and UserAgent default to those of the request in ctx.
	IP        string
	UserAgent string
	Details   map[string]any
}

// Record appends an event. Call it inside the transaction that makes the
// change, so the change and its audit trail commit together or not at all.
func Record(ctx context.Context, tx Execer, e Entry) error {
	def, ok := catalogue[e.Action]
	if !ok {
		return fmt.Errorf("audit: %q is not in the catalogue (internal/audit/catalogue.go)", e.Action)
	}
	if def.Scope == ScopeWorkspace && e.WorkspaceID == nil {
		return fmt.Errorf("audit %s: a workspace event needs a workspace", e.Action)
	}
	var workspace, actor *uuid.UUID
	if e.WorkspaceID != nil {
		w := *e.WorkspaceID
		workspace = &w
	}
	if e.ActorID != nil && *e.ActorID != uuid.Nil {
		a := *e.ActorID
		actor = &a
	}
	if e.IP == "" {
		e.IP = IP(ctx)
	}
	if e.UserAgent == "" {
		e.UserAgent = UserAgent(ctx)
	}
	details := []byte("{}")
	scrubbed := Scrub(e.Details)
	// An action made with an API token says so, and with which token (its id,
	// never its secret).
	if id := tokenFrom(ctx); id != "" {
		scrubbed["via"] = "api_token"
		if via := viaFrom(ctx); via != "" {
			scrubbed["via"] = via // "mcp" for a request through /mcp (M6)
		}
		scrubbed["viaId"] = id
	}
	if len(scrubbed) > 0 {
		var err error
		if details, err = json.Marshal(scrubbed); err != nil {
			return fmt.Errorf("audit %s: marshal details: %w", e.Action, err)
		}
		if len(details) > maxDetails {
			details, _ = json.Marshal(map[string]any{"truncated": true})
		}
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.audit_events
			(workspace_id, actor_id, action, object_type, object_id, ip, user_agent, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		workspace, actor, string(e.Action), clip(e.ObjectType), clip(e.ObjectID),
		clip(e.IP), clip(e.UserAgent), details)
	if err != nil {
		return fmt.Errorf("audit %s: %w", e.Action, err)
	}
	return nil
}

// Add is Record under its earlier name.
func Add(ctx context.Context, tx Execer, e Entry) error { return Record(ctx, tx, e) }

// secretWords are parts of detail keys whose values are never stored.
var secretWords = []string{"token", "secret", "password", "passwd", "session", "cookie", "apikey", "api_key", "hash", "credential", "private"}

// tokenPrefixes start values that are credentials whatever their key.
var tokenPrefixes = []string{"dsk_", "dso_", "dsr_"} // dso_ and dsr_: OAuth tokens (M6-A13)

// Redacted replaces a value Scrub removed.
const Redacted = "[redacted]"

// Scrub returns a copy of details without anything that looks like a
// credential: a key that names a token, secret, password, session or the
// like is dropped, and a string that looks like an API token is masked. It
// descends into nested maps and lists.
func Scrub(details map[string]any) map[string]any {
	out := make(map[string]any, len(details))
	for k, v := range details {
		if secretKey(k) {
			continue
		}
		out[k] = scrubValue(v)
	}
	return out
}

func scrubValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return Scrub(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = scrubValue(item)
		}
		return out
	case []string:
		out := make([]string, len(x))
		for i, item := range x {
			out[i], _ = scrubValue(item).(string)
		}
		return out
	case string:
		for _, p := range tokenPrefixes {
			if strings.HasPrefix(x, p) {
				return Redacted
			}
		}
		return x
	default:
		return v
	}
}

func secretKey(k string) bool {
	k = strings.ToLower(k)
	for _, w := range secretWords {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

// clip shortens free text so a hostile client cannot fill the log.
func clip(s string) string {
	if len(s) > maxText {
		s = s[:maxText]
		// Do not leave half a UTF-8 sequence behind: PostgreSQL refuses it.
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}
