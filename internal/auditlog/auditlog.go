// Package auditlog shows the audit log to the people allowed to read it and
// keeps it within its retention. Writing events is package audit's job.
//
// Owners and admins of a workspace read its events (authz.ActionAuditRead),
// filter them by actor, action, object and time, page through them and
// export a filtered range as CSV. The export is itself an audit event.
// Instance events, such as sign-ins, belong to no workspace and are left for
// the admin panel.
package auditlog

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	kpage "github.com/Delogon/deskdb/internal/kernel/page"
)

// Bounds of one page and of one export.
const (
	defaultPage = 50
	maxPage     = 200
	// MaxExportRows is the most events one CSV export holds. A larger range
	// is refused, so nobody receives a silently cut file.
	MaxExportRows = 100_000
)

// Service reads the audit log.
type Service struct {
	pool  *pgxpool.Pool
	authz *authz.Service
	chain *auditchain.Chain // M5-S13

	// The workspace route shares one result (M5 review S8): a check reads
	// the whole instance log, so it is not started more often than
	// verifyEvery, whoever asks.
	verifyMu    sync.Mutex
	verifyAfter time.Duration
	verifiedAt  time.Time
	verified    *auditchain.Verification
}

// verifyEvery is how long the result of the check of the workspace route is
// reused.
const verifyEvery = 10 * time.Minute

// SetVerifyInterval changes how long the result of the workspace check is
// reused; zero runs every check. For tests.
func (s *Service) SetVerifyInterval(d time.Duration) {
	s.verifyMu.Lock()
	s.verifyAfter = d
	s.verifyMu.Unlock()
}

// New creates the service.
func New(pool *pgxpool.Pool, az *authz.Service) *Service {
	return &Service{pool: pool, authz: az, verifyAfter: verifyEvery}
}

// Filter narrows the events of a workspace. Zero values match everything.
type Filter struct {
	// ActorID keeps the events one account caused.
	ActorID *uuid.UUID
	// Action keeps one action, such as "member.role_change", or with a
	// trailing dot every action of a group, such as "field.".
	Action string
	// ObjectType and ObjectID keep the events about one kind of object, or
	// one object.
	ObjectType string
	ObjectID   string
	// From and To bound the time: From inclusive, To exclusive.
	From *time.Time
	To   *time.Time
	// TokenID keeps the events made with one API token (its id), and Via the
	// events made through one channel: "api_token" or "mcp" (M6-A08).
	TokenID string
	Via     string
}

func (f Filter) validate() error {
	if len(f.TokenID) > 64 || len(f.Via) > 32 {
		return kernel.Invalid("A filter is too long.")
	}
	if len(f.Action) > 64 || len(f.ObjectType) > 64 || len(f.ObjectID) > 256 {
		return kernel.Invalid("A filter is too long.")
	}
	if f.From != nil && f.To != nil && !f.From.Before(*f.To) {
		return kernel.Invalid("The start of the time range must be before its end.")
	}
	return nil
}

// details describes the filter for the audit event of an export.
func (f Filter) details() map[string]any {
	out := map[string]any{}
	if f.ActorID != nil {
		out["actorId"] = f.ActorID.String()
	}
	if f.Action != "" {
		out["action"] = f.Action
	}
	if f.ObjectType != "" {
		out["objectType"] = f.ObjectType
	}
	if f.ObjectID != "" {
		out["objectId"] = f.ObjectID
	}
	if f.TokenID != "" {
		out["tokenId"] = f.TokenID
	}
	if f.Via != "" {
		out["via"] = f.Via
	}
	if f.From != nil {
		out["from"] = f.From.UTC().Format(time.RFC3339)
	}
	if f.To != nil {
		out["to"] = f.To.UTC().Format(time.RFC3339)
	}
	return out
}

// query builds the SELECT for a workspace's events under the filter, newest
// first. before continues after a cursor; limit 0 means no limit.
func (f Filter) query(workspaceID uuid.UUID, before *int64, limit int) (string, []any) {
	var where strings.Builder
	args := []any{workspaceID}
	where.WriteString("e.workspace_id = $1")
	add := func(cond string, v any) {
		args = append(args, v)
		where.WriteString(" AND " + strings.Replace(cond, "$N", "$"+strconv.Itoa(len(args)), 1))
	}
	if before != nil {
		add("e.id < $N", *before)
	}
	if f.ActorID != nil {
		add("e.actor_id = $N", *f.ActorID)
	}
	if f.Action != "" {
		if strings.HasSuffix(f.Action, ".") {
			add("starts_with(e.action, $N)", f.Action)
		} else {
			add("e.action = $N", f.Action)
		}
	}
	if f.ObjectType != "" {
		add("e.object_type = $N", f.ObjectType)
	}
	if f.ObjectID != "" {
		add("e.object_id = $N", f.ObjectID)
	}
	if f.TokenID != "" {
		add("e.details->>'viaId' = $N", f.TokenID)
	}
	if f.Via != "" {
		add("e.details->>'via' = $N", f.Via)
	}
	if f.From != nil {
		add("e.created_at >= $N", *f.From)
	}
	if f.To != nil {
		add("e.created_at < $N", *f.To)
	}
	sql := `
		SELECT e.id, e.created_at, e.action, e.actor_id, u.name, u.email,
		       e.object_type, e.object_id, e.ip, e.user_agent, e.details
		FROM deskdb.audit_events e
		LEFT JOIN deskdb.users u ON u.id = e.actor_id
		WHERE ` + where.String() + `
		ORDER BY e.id DESC`
	if limit > 0 {
		args = append(args, limit)
		sql += " LIMIT $" + strconv.Itoa(len(args))
	}
	return sql, args
}

func scanEvent(rows pgx.Rows) (api.AuditEvent, int64, error) {
	var (
		e           api.AuditEvent
		id          int64
		actorID     *uuid.UUID
		name, email *string
		raw         []byte
	)
	if err := rows.Scan(&id, &e.At, &e.Action, &actorID, &name, &email,
		&e.ObjectType, &e.ObjectID, &e.IP, &e.UserAgent, &raw); err != nil {
		return e, 0, fmt.Errorf("auditlog: read: %w", err)
	}
	e.ID = strconv.FormatInt(id, 10)
	if actorID != nil && name != nil {
		e.Actor = &api.AuditActor{ID: *actorID, Name: *name, Email: deref(email)}
	}
	e.Details = map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &e.Details); err != nil {
			return e, 0, fmt.Errorf("auditlog: read details: %w", err)
		}
	}
	return e, id, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// List returns a page of the workspace's events, newest first, continuing
// after the cursor.
func (s *Service) List(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, f Filter, limit int, cursor string) (api.AuditEventPage, error) {
	page := api.AuditEventPage{Events: []api.AuditEvent{}}
	if limit < 0 || limit > maxPage {
		return page, kernel.Invalid(fmt.Sprintf("Ask for between 1 and %d events at once.", maxPage))
	}
	limit = kpage.Limit(limit, defaultPage, maxPage)
	if err := f.validate(); err != nil {
		return page, err
	}
	var before *int64
	if cursor != "" {
		n, err := kpage.Decode[int64](cursor)
		if err != nil || n < 1 {
			return page, kernel.Invalid("The cursor is not valid.")
		}
		before = &n
	}
	if err := s.authz.Check(ctx, actor.UserID, workspaceID, authz.ActionAuditRead); err != nil {
		return page, err
	}
	sql, args := f.query(workspaceID, before, limit+1)
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return page, fmt.Errorf("auditlog: list: %w", err)
	}
	defer rows.Close()
	var last int64
	for rows.Next() {
		if len(page.Events) == limit {
			page.NextCursor = kpage.Encode(last)
			break
		}
		e, id, err := scanEvent(rows)
		if err != nil {
			return page, err
		}
		page.Events = append(page.Events, e)
		last = id
	}
	return page, rows.Err()
}

// csvHeader names the columns of an export.
var csvHeader = []string{"id", "time", "action", "actor_id", "actor_name", "actor_email",
	"object_type", "object_id", "ip", "user_agent", "details"}

// Export writes the workspace's events under the filter as CSV, newest first.
// The export is recorded in the same transaction that reads the events, so
// it appears in the file it produced.
func (s *Service) Export(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, f Filter) ([]byte, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if err := authz.New(tx).Check(ctx, actor.UserID, workspaceID, authz.ActionAuditRead); err != nil {
			return err
		}
		sql, args := f.query(workspaceID, nil, MaxExportRows+1)
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return fmt.Errorf("auditlog: export: %w", err)
		}
		var events []api.AuditEvent
		for rows.Next() {
			e, _, err := scanEvent(rows)
			if err != nil {
				rows.Close()
				return err
			}
			events = append(events, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("auditlog: export: %w", err)
		}
		if len(events) > MaxExportRows {
			return kernel.Invalid(fmt.Sprintf(
				"The range holds more than %d events. Narrow it, for example by time, and export it in parts.", MaxExportRows))
		}
		details := f.details()
		details["events"] = len(events)
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.AuditExport,
			ObjectType: "workspace", ObjectID: workspaceID.String(), Details: details,
		}); err != nil {
			return err
		}
		return writeCSV(&out, events)
	})
	if err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func writeCSV(out *bytes.Buffer, events []api.AuditEvent) error {
	// A byte order mark lets spreadsheet programs read the file as UTF-8.
	out.WriteString("\xef\xbb\xbf")
	w := csv.NewWriter(out)
	if err := w.Write(csvHeader); err != nil {
		return err
	}
	for _, e := range events {
		var actorID, name, email string
		if e.Actor != nil {
			actorID, name, email = e.Actor.ID.String(), e.Actor.Name, e.Actor.Email
		}
		details, err := json.Marshal(e.Details)
		if err != nil {
			return err
		}
		row := []string{e.ID, e.At.UTC().Format(time.RFC3339Nano), e.Action, actorID, name, email,
			e.ObjectType, e.ObjectID, e.IP, e.UserAgent, string(details)}
		for i := range row {
			row[i] = defuse(row[i])
		}
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

// defuse keeps a spreadsheet from reading a cell as a formula: names and user
// agents come from users and could start with one.
func defuse(cell string) string {
	if cell == "" {
		return cell
	}
	switch cell[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + cell
	}
	return cell
}

// SetChain connects the hash chain that Verify checks. Call it while the app
// is built.
func (s *Service) SetChain(c *auditchain.Chain) { s.chain = c }

// Verify checks the audit log's hash chain (M5-S13). The chain covers the
// whole instance, not one workspace. A scan reads the whole log, so the
// result is reused for ten minutes (M5 review S8); only an instance admin
// sees the counts and the head, everyone else the status and the first
// broken row, which names a row by its id and position and holds none of its
// content.
func (s *Service) Verify(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID) (*auditchain.Verification, error) {
	if err := s.authz.Check(ctx, actor.UserID, workspaceID, authz.ActionAuditRead); err != nil {
		return nil, err
	}
	if s.chain == nil {
		return nil, kernel.Conflict("The audit chain is not available.")
	}
	s.verifyMu.Lock()
	res := s.verified
	if res == nil || time.Since(s.verifiedAt) >= s.verifyAfter {
		fresh, err := s.chain.Verify(ctx)
		if errors.Is(err, auditchain.ErrBusy) {
			s.verifyMu.Unlock()
			return nil, kernel.Conflict("A check of the audit log is already running.")
		}
		if err != nil {
			s.verifyMu.Unlock()
			return nil, err
		}
		s.verified, s.verifiedAt, res = fresh, time.Now(), fresh
	}
	s.verifyMu.Unlock()
	out := *res
	if !actor.IsAdmin {
		out.RowsChecked, out.PendingRows, out.FirstSeq, out.HeadSeq, out.HeadHash = 0, 0, 0, 0, ""
		out.AnchorsChecked, out.PruneMarkers, out.UnsignedAnchors = 0, 0, 0
	}
	return &out, nil
}
