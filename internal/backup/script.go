package backup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

// A base restore does not let pg_restore talk to the database. It asks
// pg_restore for the SQL script of one section (pgtools.Tools.Script) and runs
// that script itself, inside the restore transaction: the base's schema is
// created, filled and indexed in the same transaction as its deskdb rows, a
// fork renames the schema and rewrites ids on the way, and the
// deskdb.restoring setting stays local to the transaction.
//
// The script is plain SQL with three exceptions that psql would handle: COPY
// ... FROM stdin is followed by its rows up to a line "\.", the \restrict and
// \unrestrict meta-commands frame the script, and the header sets session
// settings. Statements are collected and sent as one multi-statement simple
// protocol Exec; every COPY block is streamed with CopyFrom.

// scriptRunner runs one section's script in a transaction.
type scriptRunner struct {
	tx pgx.Tx
	// stmt rewrites a statement that is not a COPY (rename the schema,
	// rewrite ids). Nil keeps it.
	stmt func(string) string
	// copy loads one COPY block: rows yields the data lines with their
	// newlines, without the terminating "\."; the callback may set its line
	// rewrite.
	copy func(ctx context.Context, h copyHeader, rows *copyRows) error

	pending strings.Builder
}

// sessionSettings are SET statements of the script that the restore does not
// take over: its own timeouts apply, and the connection speaks UTF-8.
var sessionSettings = map[string]bool{
	"statement_timeout": true, "lock_timeout": true, "idle_in_transaction_session_timeout": true,
	"transaction_timeout": true, "idle_session_timeout": true,
}

var setPattern = regexp.MustCompile(`(?is)^SET\s+([a-z_.]+)\s*(?:=|\s+TO\s+)\s*(.*)$`)

// setting turns a SET of the script into one that ends with the transaction.
// It returns "" for a statement to leave out.
func setting(stmt string) (string, bool, error) {
	if m := setPattern.FindStringSubmatch(stmt); m != nil {
		name := strings.ToLower(m[1])
		switch {
		case sessionSettings[name]:
			return "", true, nil
		case name == "client_encoding":
			v := strings.ToUpper(strings.Trim(strings.TrimSpace(m[2]), `'"`))
			if v != "UTF8" && v != "UTF-8" {
				return "", true, fmt.Errorf("restore: the dump is encoded in %s; only UTF8 databases are supported", v)
			}
			return "", true, nil
		}
		return "SET LOCAL " + m[1] + " = " + m[2], true, nil
	}
	// The header empties search_path for the session.
	const sp = "SELECT pg_catalog.set_config('search_path', '', false)"
	if stmt == sp {
		return "SELECT pg_catalog.set_config('search_path', '', true)", true, nil
	}
	return "", false, nil
}

// run executes the script read from r.
func (s *scriptRunner) run(ctx context.Context, r io.Reader) error {
	var saved string
	if err := s.tx.QueryRow(ctx, "SELECT current_setting('search_path')").Scan(&saved); err != nil {
		return fmt.Errorf("restore: read search_path: %w", err)
	}
	br := bufio.NewReaderSize(r, 1<<20)
	lx := &sqlLexer{}
	for {
		line, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if line != "" {
			if lx.atStart() && strings.HasPrefix(line, `\`) {
				// A psql meta-command. pg_restore frames its scripts with
				// \restrict and \unrestrict; nothing else is expected.
				cmd, _, _ := strings.Cut(strings.TrimSpace(line), " ")
				if cmd != `\restrict` && cmd != `\unrestrict` {
					return fmt.Errorf("restore: unexpected %s in the restore script", cmd)
				}
			} else if ferr := lx.feed(line, func(stmt string) error { return s.statement(ctx, stmt, br) }); ferr != nil {
				return ferr
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if !lx.atStart() {
		return errors.New("restore: the restore script ends inside a statement")
	}
	if err := s.flush(ctx); err != nil {
		return err
	}
	if _, err := s.tx.Exec(ctx, "SELECT set_config('search_path', $1, true)", saved); err != nil {
		return fmt.Errorf("restore: reset search_path: %w", err)
	}
	return nil
}

var copyPattern = regexp.MustCompile(`(?is)^COPY\s+(.*)\s+FROM\s+stdin$`)

func (s *scriptRunner) statement(ctx context.Context, stmt string, br *bufio.Reader) error {
	stmt = strings.TrimSpace(stmt)
	if stmt == "" {
		return nil
	}
	if m := copyPattern.FindStringSubmatch(stmt); m != nil {
		h, err := parseCopyTarget(m[1])
		if err != nil {
			return err
		}
		if err := s.flush(ctx); err != nil {
			return err
		}
		rows := &copyRows{br: br}
		if err := s.copy(ctx, h, rows); err != nil {
			return err
		}
		if !rows.done {
			return fmt.Errorf("restore: the rows of %s.%s were not read to their end", h.schema, h.table)
		}
		return nil
	}
	if set, ok, err := setting(stmt); ok || err != nil {
		if err != nil || set == "" {
			return err
		}
		stmt = set
	} else if s.stmt != nil {
		if stmt = s.stmt(stmt); stmt == "" {
			return nil // left out (M7-D06)
		}
	}
	s.pending.WriteString(stmt)
	s.pending.WriteString(";\n")
	return nil
}

// flush runs the collected statements as one multi-statement Exec in the
// simple protocol.
func (s *scriptRunner) flush(ctx context.Context) error {
	if s.pending.Len() == 0 {
		return nil
	}
	sql := s.pending.String()
	s.pending.Reset()
	if _, err := s.tx.Conn().PgConn().Exec(ctx, sql).ReadAll(); err != nil {
		return fmt.Errorf("restore: run the restore script: %w", err)
	}
	return nil
}

// copyRows serves the data lines of one COPY block and stops at "\.".
type copyRows struct {
	br   *bufio.Reader
	buf  []byte
	done bool
	// line rewrites one data line (without its newline); nil keeps it.
	line func([]byte) []byte
	rows int64
}

func (c *copyRows) Read(p []byte) (int, error) {
	for len(c.buf) == 0 {
		if c.done {
			return 0, io.EOF
		}
		line, err := c.br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			// A row longer than the buffer: collect it whole.
			rest, err2 := c.br.ReadBytes('\n')
			line, err = append(append([]byte(nil), line...), rest...), err2
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		body := line
		if n := len(body); n > 0 && body[n-1] == '\n' {
			body = body[:n-1]
		} else if errors.Is(err, io.EOF) {
			return 0, errors.New("restore: the restore script ends inside the rows of a COPY")
		}
		if string(body) == `\.` {
			c.done = true
			return 0, io.EOF
		}
		c.rows++
		if c.line != nil {
			body = c.line(body)
		} else {
			body = append([]byte(nil), body...)
		}
		c.buf = append(body, '\n')
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

// copyHeader is the target of a COPY statement of the script.
type copyHeader struct {
	schema, table string
	columns       []string
}

// parseCopyTarget reads `schema.table (col, "Col 2")`.
func parseCopyTarget(s string) (copyHeader, error) {
	var h copyHeader
	p := &identParser{s: strings.TrimSpace(s)}
	first, err := p.ident()
	if err != nil {
		return h, err
	}
	if p.eat('.') {
		h.schema = first
		if h.table, err = p.ident(); err != nil {
			return h, err
		}
	} else {
		h.table = first
	}
	if p.eat('(') {
		for {
			c, err := p.ident()
			if err != nil {
				return h, err
			}
			h.columns = append(h.columns, c)
			if p.eat(')') {
				break
			}
			if !p.eat(',') {
				return h, fmt.Errorf("restore: cannot read the COPY statement %q", s)
			}
		}
	}
	p.space()
	if p.i != len(p.s) {
		return h, fmt.Errorf("restore: cannot read the COPY statement %q", s)
	}
	return h, nil
}

type identParser struct {
	s string
	i int
}

func (p *identParser) space() {
	for p.i < len(p.s) && strings.ContainsRune(" \t\r\n", rune(p.s[p.i])) {
		p.i++
	}
}

func (p *identParser) eat(c byte) bool {
	p.space()
	if p.i < len(p.s) && p.s[p.i] == c {
		p.i++
		return true
	}
	return false
}

func (p *identParser) ident() (string, error) {
	p.space()
	if p.i < len(p.s) && p.s[p.i] == '"' {
		var b strings.Builder
		for p.i++; p.i < len(p.s); p.i++ {
			if p.s[p.i] == '"' {
				if p.i+1 < len(p.s) && p.s[p.i+1] == '"' {
					b.WriteByte('"')
					p.i++
					continue
				}
				p.i++
				return b.String(), nil
			}
			b.WriteByte(p.s[p.i])
		}
		return "", fmt.Errorf("restore: unterminated identifier in %q", p.s)
	}
	start := p.i
	for p.i < len(p.s) && isIdentByte(p.s[p.i]) {
		p.i++
	}
	if start == p.i {
		return "", fmt.Errorf("restore: expected an identifier in %q", p.s)
	}
	// An unquoted identifier is folded to lower case, as the server does.
	return strings.ToLower(p.s[start:p.i]), nil
}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// sqlLexer splits SQL text into statements at semicolons outside of string
// literals, quoted identifiers, dollar-quoted strings and comments. Comments
// are dropped.
type sqlLexer struct {
	state    lexState
	escape   bool // the string literal is an E'' string
	tag      string
	depth    int
	buf      strings.Builder
	nonBlank bool
}

type lexState int

const (
	lexNormal lexState = iota
	lexString
	lexIdent
	lexDollar
	lexComment
)

// atStart reports whether no statement has begun.
func (lx *sqlLexer) atStart() bool { return lx.state == lexNormal && !lx.nonBlank }

func (lx *sqlLexer) write(s string) {
	lx.buf.WriteString(s)
	if !lx.nonBlank && strings.TrimSpace(s) != "" {
		lx.nonBlank = true
	}
}

var dollarTag = regexp.MustCompile(`^\$([A-Za-z_\x80-\xff][A-Za-z0-9_\x80-\xff]*)?\$`)

// feed consumes one line, newline included, and passes each statement that
// ends on it to emit.
func (lx *sqlLexer) feed(line string, emit func(string) error) error {
	for i := 0; i < len(line); {
		c := line[i]
		var next byte
		if i+1 < len(line) {
			next = line[i+1]
		}
		switch lx.state {
		case lexNormal:
			switch {
			case c == '-' && next == '-':
				lx.write("\n")
				return nil
			case c == '/' && next == '*':
				lx.state, lx.depth = lexComment, 1
				i += 2
				continue
			case c == '\'':
				lx.state = lexString
				prev := lx.buf.String()
				lx.escape = false
				if n := len(prev); n > 0 && (prev[n-1] == 'E' || prev[n-1] == 'e') && (n == 1 || !isIdentByte(prev[n-2])) {
					lx.escape = true
				}
			case c == '"':
				lx.state = lexIdent
			case c == '$':
				prev := lx.buf.String()
				if n := len(prev); n == 0 || !isIdentByte(prev[n-1]) {
					if tag := dollarTag.FindString(line[i:]); tag != "" {
						lx.state, lx.tag = lexDollar, tag
						lx.write(tag)
						i += len(tag)
						continue
					}
				}
			case c == ';':
				stmt := lx.buf.String()
				lx.buf.Reset()
				lx.nonBlank = false
				if err := emit(stmt); err != nil {
					return err
				}
				i++
				continue
			}
			lx.write(line[i : i+1])
		case lexString:
			lx.write(line[i : i+1])
			switch {
			case lx.escape && c == '\\' && i+1 < len(line):
				lx.write(line[i+1 : i+2])
				i += 2
				continue
			case c == '\'' && next == '\'':
				lx.write("'")
				i += 2
				continue
			case c == '\'':
				lx.state = lexNormal
			}
		case lexIdent:
			lx.write(line[i : i+1])
			if c == '"' {
				if next == '"' {
					lx.write(`"`)
					i += 2
					continue
				}
				lx.state = lexNormal
			}
		case lexDollar:
			if strings.HasPrefix(line[i:], lx.tag) {
				lx.write(lx.tag)
				i += len(lx.tag)
				lx.state = lexNormal
				continue
			}
			lx.write(line[i : i+1])
		case lexComment:
			switch {
			case c == '/' && next == '*':
				lx.depth++
				i += 2
				continue
			case c == '*' && next == '/':
				lx.depth--
				i += 2
				if lx.depth == 0 {
					lx.state = lexNormal
					lx.write(" ")
				}
				continue
			}
		}
		i++
	}
	return nil
}
