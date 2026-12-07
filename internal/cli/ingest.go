package cli

// M7-D13: deskdb ingest <base> <table> [file]: send CSV or NDJSON to a
// time series table in batches, with retries, progress and --follow.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// IngestHelp is the help text of "deskdb help ingest".
func init() { helpTexts["ingest"] = IngestHelp; summaries["ingest"] = IngestSummary }

// IngestSummary is the line of the command overview.
const IngestSummary = "Send CSV or NDJSON readings to a time series table in batches"

// IngestHelp is the help text of the command.
const IngestHelp = `deskdb ingest <base> <table> [file] [--format csv|ndjson] [--map column=field ...]
                              [--time-format iso8601|unix|unix_ms] [--batch n] [--follow]
                              [--retries n] [--no-key] [--json]

Sends the readings of a CSV file (first line names the columns) or of an
NDJSON file (one JSON object a line) to a time series table, in batches, with
the server's batch ingest. Without a file it reads standard input; then
--format is needed. The format of a file follows its extension (.csv, else
NDJSON) unless --format says otherwise.

  --map      Send the column (or key) to another field: --map temp=Temperature.
             Repeat it. Columns not named keep their name.
  --time-format  How the time is written: iso8601 (default), unix (seconds) or
             unix_ms (milliseconds).
  --batch    Readings per request (default 5000, at most the server's limit).
  --follow   Keep reading the file as it grows, like tail -f, until interrupted.
  --retries  How often a failed request is tried again, with growing waits
             (default 6). A rate limit is waited out as the server says.
  --no-key   Send no Idempotency-Key. Each batch is otherwise sent with a key
             made from its content, so a retry or a repeated run cannot add a
             reading twice (a key is remembered for 24 hours).

A table with Dedupe keeps one reading per time and series, so repeats change
nothing. Without Dedupe and with --no-key the command warns: a repeated batch
adds its readings again. A batch with a problem is refused whole with the
lines that are wrong; the command stops there.
`

func cmdIngest(ctx context.Context, args []string, env Env) error {
	fs := newFlags("ingest")
	format := fs.String("format", "", "")
	timeFormat := fs.String("time-format", "iso8601", "")
	batch := fs.Int("batch", 5000, "")
	follow := fs.Bool("follow", false, "")
	retries := fs.Int("retries", 6, "")
	noKey := fs.Bool("no-key", false, "")
	asJSON := fs.Bool("json", false, "")
	var maps mapFlag
	fs.Var(&maps, "map", "")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) < 2 || len(pos) > 3 {
		return usagef("ingest needs the base, the table and optionally a file")
	}
	switch *timeFormat {
	case "iso8601", "unix", "unix_ms":
	default:
		return usagef("--time-format must be iso8601, unix or unix_ms")
	}
	if *batch < 1 || *retries < 0 {
		return usagef("--batch must be at least 1 and --retries not negative")
	}
	in := env.Stdin
	fmtName := strings.ToLower(*format)
	if len(pos) == 3 {
		f, err := os.Open(pos[2])
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		in = f
		if fmtName == "" {
			if strings.EqualFold(filepath.Ext(pos[2]), ".csv") {
				fmtName = "csv"
			} else {
				fmtName = "ndjson"
			}
		}
	} else if *follow {
		return usagef("--follow needs a file")
	}
	switch fmtName {
	case "csv", "ndjson":
	case "":
		return usagef("reading standard input needs --format csv or --format ndjson")
	default:
		return usagef("--format must be csv or ndjson")
	}

	c, _, err := env.newClient()
	if err != nil {
		return err
	}
	base, err := c.resolveBase(ctx, pos[0])
	if err != nil {
		return err
	}
	table, err := c.resolveTable(ctx, base, pos[1])
	if err != nil {
		return err
	}
	if table.Storage.Kind != "time_series" {
		return fmt.Errorf("%s is not a time series table; batch ingest is only for time series", table.Name)
	}
	if !table.Storage.Dedupe && *noKey {
		_, _ = fmt.Fprintf(env.Stderr, "warning: %s has no Dedupe and no key is sent (--no-key): a batch sent twice adds its readings twice\n", table.Name)
	}
	s := &sender{
		c: c, env: env, path: "/bases/" + base.ID.String() + "/tables/" + table.ID.String() + "/ingest",
		format: fmtName, timeFormat: *timeFormat, retries: *retries, noKey: *noKey, table: table.ID.String(), quiet: *asJSON,
	}
	var r batchReader
	if fmtName == "csv" {
		r = &csvBatches{in: bufio.NewReaderSize(in, 1<<20), maps: maps.m, follow: *follow}
	} else {
		r = &ndjsonBatches{in: bufio.NewReaderSize(in, 1<<20), maps: maps.m, follow: *follow}
	}
	for {
		body, n, err := r.next(ctx, *batch)
		if n > 0 {
			if serr := s.send(ctx, body, n); serr != nil {
				s.finish(*asJSON, serr)
				return serr
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			s.finish(*asJSON, err)
			return err
		}
	}
	s.finish(*asJSON, nil)
	return nil
}

// mapFlag collects --map column=field.
type mapFlag struct{ m map[string]string }

func (f *mapFlag) String() string { return "" }
func (f *mapFlag) Set(v string) error {
	from, to, ok := strings.Cut(v, "=")
	if !ok || strings.TrimSpace(from) == "" || strings.TrimSpace(to) == "" {
		return fmt.Errorf("--map takes column=field, not %q", v)
	}
	if f.m == nil {
		f.m = map[string]string{}
	}
	f.m[strings.TrimSpace(from)] = strings.TrimSpace(to)
	return nil
}

// sender posts batches and keeps the totals.
type sender struct {
	c                 *Client
	env               Env
	path, format      string
	timeFormat, table string
	retries           int
	noKey, quiet      bool
	sent, batches     int
	updated           int
	started           time.Time
	// sleep waits between tries; tests shorten it.
	sleep func(context.Context, time.Duration) error
}

func (s *sender) wait(ctx context.Context, d time.Duration) error {
	if s.sleep != nil {
		return s.sleep(ctx, d)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

type ingestAnswer struct {
	Written int `json:"written"`
	Updated int `json:"updated"`
}

func (s *sender) send(ctx context.Context, body []byte, n int) error {
	if s.started.IsZero() {
		s.started = time.Now()
	}
	ct := "application/x-ndjson"
	if s.format == "csv" {
		ct = "text/csv"
	}
	q := url.Values{"timeFormat": {s.timeFormat}}
	key := ""
	if !s.noKey {
		sum := sha256.Sum256(append([]byte(s.table+"\x00"), body...))
		key = "cli-" + hex.EncodeToString(sum[:16])
	}
	delay := time.Second
	for attempt := 0; ; attempt++ {
		var out ingestAnswer
		err := s.post(ctx, q, ct, key, body, &out)
		if err == nil {
			s.sent += out.Written + out.Updated
			s.updated += out.Updated
			s.batches++
			if !s.quiet {
				_, _ = fmt.Fprintf(s.env.Stderr, "sent %d readings (%d batches)\n", s.sent, s.batches)
			}
			return nil
		}
		wait, retry := retryAfter(err, delay)
		if !retry || attempt >= s.retries || ctx.Err() != nil {
			return err
		}
		if !s.quiet {
			_, _ = fmt.Fprintf(s.env.Stderr, "retrying in %s: %v\n", wait.Round(time.Second), firstLine(err))
		}
		if err := s.wait(ctx, wait); err != nil {
			return err
		}
		delay = min(delay*2, 30*time.Second)
	}
}

func firstLine(err error) string {
	s, _, _ := strings.Cut(err.Error(), "\n")
	return s
}

// retryAfter says whether an error is worth another try, and after how long:
// a connection that broke, a server that failed, a rate limit.
func retryAfter(err error, backoff time.Duration) (time.Duration, bool) {
	var pe *ProblemError
	if errors.As(err, &pe) {
		switch {
		case pe.Status == http.StatusTooManyRequests:
			if pe.RetryAfter > 0 {
				return pe.RetryAfter, true
			}
			if i := strings.LastIndex(pe.Detail, "Retry after "); i >= 0 {
				if n, perr := strconv.Atoi(strings.Fields(pe.Detail[i+len("Retry after "):])[0]); perr == nil {
					return time.Duration(n) * time.Second, true
				}
			}
			return backoff, true
		case pe.Status >= 500:
			return backoff, true
		}
		return 0, false
	}
	var ue *userError
	if errors.As(err, &ue) {
		return 0, false
	}
	return backoff, true // the connection broke
}

type userError struct{ error }

func (s *sender) post(ctx context.Context, q url.Values, ct, key string, body []byte, out *ingestAnswer) error {
	u := s.c.base + "/api/v1" + s.path + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return &userError{err}
	}
	req.Header.Set("Authorization", "Bearer "+s.c.token)
	req.Header.Set("User-Agent", s.c.agent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", ct)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := s.c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("cannot reach %s: %w", s.c.base, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return problemFrom(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("the server's answer is not valid JSON: %w", err)
	}
	return nil
}

func (s *sender) finish(asJSON bool, err error) {
	if asJSON {
		_ = printJSON(s.env.Stdout, map[string]any{"readings": s.sent, "batches": s.batches, "replaced": s.updated, "ok": err == nil})
		return
	}
	if err == nil {
		took := time.Since(s.started)
		if s.started.IsZero() {
			took = 0
		}
		_, _ = fmt.Fprintf(s.env.Stdout, "Sent %d readings in %d batches (%s).\n", s.sent, s.batches, took.Round(time.Millisecond))
	}
}

// ---------------------------------------------------------------- batching

// batchReader cuts the input into request bodies of up to n readings. It
// returns io.EOF with the last body (n may be 0).
type batchReader interface {
	next(ctx context.Context, n int) (body []byte, count int, err error)
}

var errIdle = errors.New("idle")

// nextLine reads whole lines; with follow it waits for a line to end
// instead of stopping at the end of the file.
func nextLine(ctx context.Context, in *bufio.Reader, follow bool, partial *[]byte, pending bool) ([]byte, error) {
	idle := 0
	for {
		chunk, err := in.ReadBytes('\n')
		*partial = append(*partial, chunk...)
		if err == nil {
			line := *partial
			*partial = nil
			return line, nil
		}
		if !errors.Is(err, io.EOF) {
			return nil, err
		}
		if !follow {
			if len(*partial) == 0 {
				return nil, io.EOF
			}
			line := append(*partial, '\n')
			*partial = nil
			return line, io.EOF
		}
		// A batch that is waiting goes out when the file has been quiet.
		if idle++; pending && idle >= 2 {
			return nil, errIdle
		}
		select {
		case <-ctx.Done():
			return nil, io.EOF
		case <-time.After(500 * time.Millisecond):
		}
	}
}

type ndjsonBatches struct {
	in      *bufio.Reader
	maps    map[string]string
	follow  bool
	partial []byte
}

func (b *ndjsonBatches) next(ctx context.Context, n int) ([]byte, int, error) {
	var out bytes.Buffer
	count := 0
	for count < n {
		line, err := nextLine(ctx, b.in, b.follow, &b.partial, count > 0)
		if errors.Is(err, errIdle) {
			return out.Bytes(), count, nil
		}
		if t := bytes.TrimSpace(line); len(t) > 0 {
			if len(b.maps) > 0 {
				mapped, merr := renameKeys(t, b.maps)
				if merr != nil {
					return out.Bytes(), count, &userError{fmt.Errorf("a line is not a JSON object: %v", merr)}
				}
				t = mapped
			}
			out.Write(t)
			out.WriteByte('\n')
			count++
		}
		if err != nil {
			return out.Bytes(), count, err
		}
	}
	return out.Bytes(), count, nil
}

func renameKeys(line []byte, maps map[string]string) ([]byte, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(line, &obj); err != nil {
		return nil, err
	}
	out := make(map[string]json.RawMessage, len(obj))
	for k, v := range obj {
		if to, ok := maps[k]; ok {
			k = to
		}
		out[k] = v
	}
	keys := make([]string, 0, len(out))
	for k := range out {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		b.Write(kb)
		b.WriteByte(':')
		b.Write(out[k])
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

type csvBatches struct {
	in      *bufio.Reader
	maps    map[string]string
	follow  bool
	partial []byte
	header  []byte
}

func (b *csvBatches) next(ctx context.Context, n int) ([]byte, int, error) {
	var out bytes.Buffer
	count := 0
	started := false
	start := func() {
		if !started {
			out.Write(b.header)
			started = true
		}
	}
	for count < n {
		line, err := nextLine(ctx, b.in, b.follow, &b.partial, count > 0)
		if errors.Is(err, errIdle) {
			return out.Bytes(), count, nil
		}
		if len(bytes.TrimSpace(line)) > 0 {
			if b.header == nil {
				b.header = renameHeader(line, b.maps)
			} else {
				start()
				out.Write(line)
				count++
			}
		}
		if err != nil {
			return out.Bytes(), count, err
		}
	}
	return out.Bytes(), count, nil
}

// renameHeader applies --map to the header line (columns without quotes or
// commas inside, as header names are).
func renameHeader(line []byte, maps map[string]string) []byte {
	if len(maps) == 0 {
		return line
	}
	text := strings.TrimRight(string(line), "\r\n")
	cols := strings.Split(text, ",")
	for i, col := range cols {
		name := strings.Trim(strings.TrimSpace(col), `"`)
		if to, ok := maps[name]; ok {
			cols[i] = to
		}
	}
	return []byte(strings.Join(cols, ",") + "\n")
}

// RunIngest runs the command as a client command of the deskdb binary and
// returns the exit code.
func RunIngest(ctx context.Context, args []string, env Env) int {
	env = env.withDefaults()
	return finish("ingest", cmdIngest(ctx, args, env), env)
}
