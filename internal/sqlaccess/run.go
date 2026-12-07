package sqlaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
)

// MaxRows is the most rows one statement returns.
const MaxRows = 500

// AuditTextLimit is how much of a statement's text the audit log keeps.
const AuditTextLimit = 2000

// defaultMaxBytes is the response cap when Options.MaxResponseBytes is nil
// (the MCP default, mcp.DefaultMaxResponseBytes).
const defaultMaxBytes = 256 << 10

// Refusal is why a request may not use SQL in a base. Its text is for the
// agent and says what to do instead.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return r.Reason }

// Check says whether the request (its token and the token's owner) may run
// SQL on the base. It returns a *Refusal, or a NotFound for a base the
// request does not reach.
func (s *Service) Check(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (uuid.UUID, error) {
	var workspaceID uuid.UUID
	err := s.opts.Pool.QueryRow(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).Scan(&workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, kernel.NotFound("base")
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("sqlaccess: read the base: %w", err)
	}
	az := authz.New(s.opts.Pool)
	m, err := az.MembershipIn(ctx, actor.UserID, workspaceID, baseID)
	if err != nil {
		return uuid.Nil, err
	}
	if err := m.Allow(ctx, authz.ActionRead); err != nil {
		return uuid.Nil, &Refusal{"This token may not read this base, so it cannot run SQL on it."}
	}
	if why := s.Unavailable(ctx); why != "" {
		return uuid.Nil, &Refusal{why}
	}
	st, _, err := settingOf(ctx, s.opts.Pool, baseID)
	if err != nil {
		return uuid.Nil, err
	}
	if !st.Enabled {
		return uuid.Nil, &Refusal{"SQL access is off for this base. A workspace owner can switch it on in the base's settings; until then use deskdb_query_records and deskdb_aggregate."}
	}
	if m.Role.Restricted() {
		rules, err := az.RulesIn(ctx, baseID, m.Role)
		if err != nil {
			return uuid.Nil, err
		}
		if !rules.Empty() {
			return uuid.Nil, &Refusal{"Table or field rules narrow what the owner of this token sees in this base, and SQL cannot apply them, so SQL is not offered here. Use deskdb_query_records and deskdb_aggregate."}
		}
	}
	// With personal fields in the views (M6-A21), only a request that sees
	// personal data in clear may read them.
	if st.Personal && !authz.SeesPersonal(ctx, m) {
		return uuid.Nil, &Refusal{"The SQL views of this base hold personal data, which this token may not see, so SQL is not offered here."}
	}
	return workspaceID, nil
}

// Statement is one statement to run.
type Statement struct {
	BaseID uuid.UUID
	SQL    string
	// MaxRows is at most MaxRows; 0 means MaxRows.
	MaxRows int
}

// Answer is what a statement returned.
type Answer struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
	// Truncated is set when the rows were cut at MaxRows or at the response
	// cap; Cut says where.
	Truncated  bool   `json:"truncated"`
	Cut        string `json:"cut,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

// Outcomes of a statement in the audit log.
const (
	outcomeOK        = "ok"
	outcomeTruncated = "truncated"
	outcomeError     = "error"
	outcomeTimeout   = "timeout"
	outcomeBusy      = "busy"
)

// Run checks the request, runs one statement on a base's views and writes
// it to the audit log.
func (s *Service) Run(ctx context.Context, actor auth.Actor, st Statement) (Answer, error) {
	workspaceID, err := s.Check(ctx, actor, st.BaseID)
	if err != nil {
		return Answer{}, err
	}
	if strings.TrimSpace(st.SQL) == "" {
		return Answer{}, kernel.Invalid("The statement is empty.")
	}
	if st.MaxRows <= 0 || st.MaxRows > MaxRows {
		st.MaxRows = MaxRows
	}
	maxBytes := defaultMaxBytes
	if s.opts.MaxResponseBytes != nil {
		if n := s.opts.MaxResponseBytes(ctx); n > 0 {
			maxBytes = n
		}
	}
	start := time.Now()
	ans, outcome, runErr := s.execute(ctx, st, maxBytes)
	ans.DurationMS = time.Since(start).Milliseconds()

	details := map[string]any{
		"statement":  clipText(st.SQL, AuditTextLimit),
		"baseId":     st.BaseID.String(),
		"rows":       len(ans.Rows),
		"durationMs": ans.DurationMS,
		"outcome":    outcome,
	}
	var pgErr *pgconn.PgError
	var stErr *StatementError
	switch {
	case errors.As(runErr, &pgErr):
		details["sqlstate"] = pgErr.Code
	case errors.As(runErr, &stErr) && stErr.Server != nil && stErr.Server.Code != "":
		details["sqlstate"] = stErr.Server.Code
	}
	if err := audit.Record(context.WithoutCancel(ctx), s.opts.Pool, audit.Entry{
		WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.SQLStatement,
		ObjectType: "base", ObjectID: st.BaseID.String(), Details: details,
	}); err != nil {
		// A statement that cannot be audited is not answered.
		s.opts.Log.Error("sqlaccess: audit a statement", "err", err)
		return Answer{}, fmt.Errorf("sqlaccess: audit: %w", err)
	}
	if runErr != nil {
		return Answer{}, runErr
	}
	return ans, nil
}

// StatementError is a statement that PostgreSQL refused or stopped. Message
// is DeskDB's own text for the agent. Server is what PostgreSQL said, which
// can quote record content (a value that does not convert, a constraint's
// detail): it is data, never part of Message (review AS5).
type StatementError struct {
	Message string
	Server  *ServerMessage
}

// ServerMessage is PostgreSQL's own report of a failed statement.
type ServerMessage struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
	Hint    string `json:"hint,omitempty"`
}

func (e *StatementError) Error() string { return e.Message }

// maxServerText bounds each text of a ServerMessage: a message that quotes a
// long cell is cut, so the error stays small.
const maxServerText = 1000

func cutServerText(s string) string {
	if len(s) <= maxServerText {
		return s
	}
	cut := maxServerText
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// execute runs the statement. It holds the one connection throughout.
func (s *Service) execute(ctx context.Context, st Statement, maxBytes int) (Answer, string, error) {
	wait, cancel := context.WithTimeout(ctx, busyWait)
	defer cancel()
	select {
	case s.slot <- struct{}{}:
	case <-wait.Done():
		return Answer{}, outcomeBusy, kernel.Rejected("SQL is busy with another statement. Try again in a few seconds.")
	}
	defer func() { <-s.slot }()

	layout, err := s.ensureViews(ctx, st.BaseID)
	if err != nil {
		return Answer{}, outcomeError, err
	}
	if err := s.connect(ctx); err != nil {
		return Answer{}, outcomeError, err
	}

	// The lease: written and committed on the server's own connection
	// before the statement, deleted afterwards whatever happens.
	leaseFor := s.timeout + 5*time.Second
	if _, err := s.opts.Pool.Exec(ctx, `
		INSERT INTO deskdb.sql_leases (pid, base_id, expires_at) VALUES ($1, $2, now() + $3::interval)
		ON CONFLICT (pid) DO UPDATE SET base_id = EXCLUDED.base_id, expires_at = EXCLUDED.expires_at`,
		int32(s.pid), st.BaseID, fmt.Sprintf("%d milliseconds", leaseFor.Milliseconds())); err != nil {
		return Answer{}, outcomeError, fmt.Errorf("sqlaccess: write the lease: %w", err)
	}
	if _, err := s.opts.Pool.Exec(ctx, `UPDATE deskdb.sql_bases SET last_statement_at = now() WHERE base_id = $1`, st.BaseID); err != nil {
		s.opts.Log.Warn("sqlaccess: note the last statement of a base", "err", err)
	}
	pid := s.pid
	defer func() {
		if _, err := s.opts.Pool.Exec(context.WithoutCancel(ctx), `DELETE FROM deskdb.sql_leases WHERE pid = $1`, int32(pid)); err != nil {
			s.opts.Log.Error("sqlaccess: delete the lease", "err", err)
		}
	}()

	ans, outcome, err := s.statement(ctx, layout, st, maxBytes)
	if err != nil || outcome != outcomeOK {
		// After an error, a timeout or a cut, the connection is not reused:
		// it is cancelled, closed and gone before the next statement.
		s.dropConn(context.WithoutCancel(ctx))
	}
	return ans, outcome, err
}

// statement runs the agent's text in a read-only transaction.
func (s *Service) statement(ctx context.Context, layout *Layout, st Statement, maxBytes int) (Answer, string, error) {
	conn := s.conn
	runCtx, cancel := context.WithTimeout(ctx, s.timeout+2*time.Second)
	defer cancel()
	setup := []string{
		"BEGIN READ ONLY",
		fmt.Sprintf("SET LOCAL statement_timeout = %d", s.timeout.Milliseconds()),
		"SET LOCAL lock_timeout = 1000",
		"SET LOCAL search_path = " + quoteIdent(layout.Schema),
		// The snapshot is taken now, so that SET TRANSACTION READ WRITE in the
		// statement fails.
		"SELECT 1",
	}
	for _, q := range setup {
		if _, err := conn.Exec(runCtx, q, pgx.QueryExecModeSimpleProtocol); err != nil {
			return Answer{}, outcomeError, fmt.Errorf("sqlaccess: prepare the transaction: %w", err)
		}
	}

	// The extended protocol takes exactly one statement.
	rows, err := conn.Query(runCtx, st.SQL, pgx.QueryExecModeDescribeExec)
	if err != nil {
		o, e := failure(runCtx, err)
		return Answer{}, o, e
	}
	ans := Answer{Columns: []string{}, Rows: [][]any{}}
	var dates []bool
	for _, fd := range rows.FieldDescriptions() {
		ans.Columns = append(ans.Columns, fd.Name)
		dates = append(dates, fd.DataTypeOID == pgtype.DateOID)
	}
	// Room for the rows within the response cap: the answer is sent twice
	// (structured and as text, whose quotes and backslashes are escaped once
	// more) with a notice and an envelope.
	budget := maxBytes - 4096 - 2048
	size := 128
	for _, c := range ans.Columns {
		size += wireBytes([]byte(strconv.Quote(c))) + 4
	}
	outcome := outcomeOK
	for rows.Next() {
		if len(ans.Rows) >= st.MaxRows {
			ans.Truncated, ans.Cut = true, fmt.Sprintf("cut at %d rows", st.MaxRows)
			outcome = outcomeTruncated
			break
		}
		vals, err := rows.Values()
		if err != nil {
			rows.Close()
			o, e := failure(runCtx, err)
			return Answer{}, o, e
		}
		row := make([]any, len(vals))
		for i, v := range vals {
			if t, ok := v.(time.Time); ok && i < len(dates) && dates[i] {
				row[i] = t.Format(time.DateOnly)
				continue
			}
			row[i] = jsonValue(v)
		}
		b, err := json.Marshal(row)
		if err != nil {
			rows.Close()
			return Answer{}, outcomeError, fmt.Errorf("sqlaccess: encode a row: %w", err)
		}
		if size+wireBytes(b)+2 > budget {
			ans.Truncated, ans.Cut = true, fmt.Sprintf("cut at %d rows to stay within the response limit of %d bytes", len(ans.Rows), maxBytes)
			outcome = outcomeTruncated
			break
		}
		size += wireBytes(b) + 2
		ans.Rows = append(ans.Rows, row)
	}
	if outcome == outcomeTruncated {
		// The rest is not read: execute drops the connection, which cancels
		// the statement at the server.
		return ans, outcome, nil
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		o, e := failure(runCtx, err)
		return Answer{}, o, e
	}
	// Leave nothing behind: no transaction, no session setting, no prepared
	// statement, no LISTEN, no advisory lock, no temporary object.
	if _, err := conn.Exec(runCtx, "ROLLBACK", pgx.QueryExecModeSimpleProtocol); err != nil {
		return ans, outcomeError, fmt.Errorf("sqlaccess: end the transaction: %w", err)
	}
	if _, err := conn.Exec(runCtx, "DISCARD ALL", pgx.QueryExecModeSimpleProtocol); err != nil {
		return ans, outcomeError, fmt.Errorf("sqlaccess: reset the session: %w", err)
	}
	return ans, outcomeOK, nil
}

// failure turns an error of the statement into the answer for the agent.
func failure(ctx context.Context, err error) (string, error) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if db.IsQueryCanceled(err) { // query_canceled: the statement timeout
			return outcomeTimeout, &StatementError{Message: "The statement took too long and was stopped. Ask for less, add a filter or a LIMIT."}
		}
		return outcomeError, &StatementError{
			Message: "PostgreSQL refused the statement (SQLSTATE " + pgErr.Code + "). What it said is in the data of this answer; fix the statement and run it again.",
			Server: &ServerMessage{
				Code: pgErr.Code, Message: cutServerText(pgErr.Message),
				Detail: cutServerText(pgErr.Detail), Hint: cutServerText(pgErr.Hint),
			},
		}
	}
	if ctx.Err() != nil {
		return outcomeTimeout, &StatementError{Message: "The statement took too long and was stopped. Ask for less, add a filter or a LIMIT."}
	}
	return outcomeError, &StatementError{
		Message: "The statement could not run. What went wrong is in the data of this answer.",
		Server:  &ServerMessage{Message: cutServerText(err.Error())},
	}
}

// connect opens the connection when there is none.
func (s *Service) connect(ctx context.Context) error {
	if s.conn != nil && !s.conn.IsClosed() {
		return nil
	}
	s.conn = nil
	cfg, err := pgx.ParseConfig(s.opts.URL)
	if err != nil {
		return fmt.Errorf("sqlaccess: DESKDB_SQL_DATABASE_URL: %w", err)
	}
	// No statement cache: every statement is parsed afresh, and DISCARD ALL
	// leaves no prepared statement that pgx would expect.
	cfg.StatementCacheCapacity = 0
	cfg.DescriptionCacheCapacity = 0
	cfg.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
	cfg.RuntimeParams["application_name"] = "deskdb-sql"
	dial, cancel := context.WithTimeout(ctx, busyWait)
	defer cancel()
	conn, err := pgx.ConnectConfig(dial, cfg)
	if err != nil {
		return kernel.Rejected("SQL is unavailable right now: the server could not connect as deskdb_sql. Try again later.")
	}
	var user, session, dbName, appDB string
	var pid int32
	if err := conn.QueryRow(dial, `SELECT current_user, session_user, current_database(), pg_backend_pid()`).Scan(&user, &session, &dbName, &pid); err != nil {
		_ = conn.Close(context.WithoutCancel(ctx))
		return fmt.Errorf("sqlaccess: check the connection: %w", err)
	}
	if user != db.RoleSQL || session != db.RoleSQL {
		_ = conn.Close(context.WithoutCancel(ctx))
		s.opts.Log.Error("sqlaccess: DESKDB_SQL_DATABASE_URL does not connect as deskdb_sql", "user", session)
		return &Refusal{"SQL access is unavailable: DESKDB_SQL_DATABASE_URL must connect as deskdb_sql."}
	}
	// The lease names the connection by its process id, which means something
	// only in the server's own database.
	if err := s.opts.Pool.QueryRow(dial, `SELECT current_database()`).Scan(&appDB); err != nil {
		_ = conn.Close(context.WithoutCancel(ctx))
		return fmt.Errorf("sqlaccess: check the connection: %w", err)
	}
	if dbName != appDB {
		_ = conn.Close(context.WithoutCancel(ctx))
		s.opts.Log.Error("sqlaccess: DESKDB_SQL_DATABASE_URL names another database", "database", dbName, "want", appDB)
		return &Refusal{"SQL access is unavailable: DESKDB_SQL_DATABASE_URL must name the server's own database."}
	}
	s.conn, s.pid = conn, uint32(pid)
	return nil
}

// dropConn cancels what the connection runs, closes it and waits until its
// backend is gone, so that no second session of deskdb_sql ever runs next to
// the next statement's.
func (s *Service) dropConn(ctx context.Context) {
	conn, pid := s.conn, s.pid
	s.conn, s.pid = nil, 0
	if conn == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !conn.IsClosed() {
		_ = conn.PgConn().CancelRequest(cctx)
	}
	_ = conn.Close(cctx)
	deadline := time.Now().Add(busyWait)
	for time.Now().Before(deadline) {
		var alive bool
		if err := s.opts.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1)`, int32(pid)).Scan(&alive); err != nil || !alive {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	s.opts.Log.Warn("sqlaccess: the backend of a closed deskdb_sql connection is still running", "pid", pid)
}

// jsonValue turns a value pgx decoded into one that encodes as JSON the way
// an agent expects.
func jsonValue(v any) any {
	switch x := v.(type) {
	case nil, bool, string, int8, int16, int32, int64, int, uint8, uint16, uint32, uint64:
		return x
	case float32:
		return floatValue(float64(x))
	case float64:
		return floatValue(x)
	case [16]byte:
		return uuid.UUID(x).String()
	case time.Time:
		return x.Format(time.RFC3339Nano)
	case pgtype.Numeric:
		if !x.Valid {
			return nil
		}
		if x.NaN || x.InfinityModifier != pgtype.Finite {
			b, _ := x.MarshalJSON()
			return strings.Trim(string(b), `"`)
		}
		b, err := x.MarshalJSON()
		if err != nil {
			return nil
		}
		return json.Number(b)
	case []byte:
		return "\\x" + fmt.Sprintf("%x", x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = jsonValue(e)
		}
		return out
	case map[string]any:
		return x
	case fmt.Stringer:
		return x.String()
	}
	if b, err := json.Marshal(v); err == nil && utf8.Valid(b) {
		return json.RawMessage(b)
	}
	return fmt.Sprint(v)
}

func floatValue(f float64) any {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return f
}

// clipText cuts s to n characters.
func clipText(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// wireBytes is what the JSON b takes in an answer that is sent twice: as
// structured data and inside a string, where every quote and backslash is
// escaped again.
func wireBytes(b []byte) int {
	n := 2 * len(b)
	for _, c := range b {
		if c == '"' || c == '\\' {
			n++
		}
	}
	return n
}
