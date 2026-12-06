package mail_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	netmail "net/mail"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/testutil"
)

const origin = "https://db.example.org"

func config(t *testing.T, extra ...string) *kernel.Config {
	t.Helper()
	cfg, err := kernel.FromEnviron(append([]string{
		"DESKDB_DATABASE_URL=postgres://u:p@127.0.0.1/db",
		"DESKDB_PUBLIC_ORIGIN=" + origin,
	}, extra...))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func service(t *testing.T, cfg *kernel.Config, q *jobs.Queue, opts mail.Options) *mail.Service {
	t.Helper()
	if q == nil {
		q = jobs.New(nil, jobs.Options{})
	}
	s, err := mail.New(cfg, q, testutil.Logger(t), opts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// sampleData is what a template that needs more than a name is rendered with.
var sampleData = map[string]any{
	"automation":     map[string]any{"Subject": "Order 42 shipped", "Body": "Hello,\nit is on its way.", "Automation": "Shipping"},
	"invitation":     map[string]any{"Inviter": "Ada", "Workspace": "Home", "Role": "editor", "Path": "/invite#inv_abc", "Expires": "2026-12-11"},
	"password_reset": map[string]any{"Name": "Ada", "Path": "/reset-password#reset_abc", "Expires": "2026-12-05 10:00 UTC"}, // #77 admin
	"webhook_disabled": map[string]any{
		"Name": "Ada", "Webhook": "CRM sync", "Base": "Sales", "Reason": "5 deliveries in a row failed.", "Path": "/bases/x",
	},
	"signup_verification": map[string]any{"Name": "Ada", "Path": "/verify-sign-up#signup_abc", "Expires": "2026-12-05 10:00 UTC"}, // M4 review S1
	"instance_alert": map[string]any{ // M5-S05 alerts
		"Name": "Ada", "Title": "A backup failed", "Severity": "critical", "Path": "/admin/backups",
		"Lines": []string{"The scheduled backup failed.", "Error: disk full"},
	},
	"notifications": map[string]any{
		"Name": "Ada", "Count": 2, "More": 1,
		"Unsubscribe": "/unsubscribe/token", "Preferences": "/?notifications=preferences",
		"Items": []map[string]any{
			{"Kind": "mention", "Actor": "Grace", "Workspace": "Team", "Title": "Launch", "Excerpt": "Look", "Link": "/bases/b/tables/t?record=r"},
			{"Kind": "automationFailed", "Actor": "", "Workspace": "Team", "Title": "Nightly", "Excerpt": "", "Link": "/bases/b"},
		},
	},
}

func TestEveryTemplateRendersInEveryLanguage(t *testing.T) {
	s := service(t, config(t), nil, mail.Options{})
	if len(s.Templates()) == 0 {
		t.Fatal("no templates")
	}
	for _, name := range s.Templates() {
		for _, lang := range mail.Languages {
			data, ok := sampleData[name]
			if !ok {
				data = map[string]any{"Name": "Ada"}
			}
			r, err := s.Render(mail.Message{Template: name, Lang: lang, Data: data})
			if err != nil {
				t.Fatalf("%s (%s): %v", name, lang, err)
			}
			if r.Subject == "" || r.Text == "" || !strings.Contains(r.HTML, `<html lang="`+lang+`">`) {
				t.Fatalf("%s (%s): incomplete: %+v", name, lang, r)
			}
		}
	}
}

func TestRenderLinksLanguagesAndEscaping(t *testing.T) {
	s := service(t, config(t), nil, mail.Options{})
	data := map[string]any{"Name": `<script>alert("x")</script>`}

	en, err := s.Render(mail.Message{Template: "test", Lang: "en-GB", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if en.Subject != "deskdb can send email" {
		t.Errorf("subject %q", en.Subject)
	}
	if !strings.Contains(en.Text, "Open deskdb: "+origin+"/") || !strings.Contains(en.HTML, `href="`+origin+`/"`) {
		t.Errorf("links are not absolute on the public origin:\n%s\n%s", en.Text, en.HTML)
	}
	if strings.Contains(en.HTML, "<script>") || !strings.Contains(en.HTML, "&lt;script&gt;") {
		t.Errorf("HTML does not escape data:\n%s", en.HTML)
	}
	if !strings.Contains(en.Text, `<script>alert("x")</script>`) {
		t.Errorf("plain text should carry data as written:\n%s", en.Text)
	}

	de, err := s.Render(mail.Message{Template: "test", Lang: "de-AT", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if de.Subject != "deskdb kann E-Mails senden" || !strings.Contains(de.Text, "Gesendet von deskdb") {
		t.Errorf("German: %+v", de)
	}

	fallback, err := s.Render(mail.Message{Template: "test", Lang: "fr", Data: data})
	if err != nil || fallback.Subject != en.Subject {
		t.Errorf("an unknown language should fall back to English: %+v %v", fallback, err)
	}

	if _, err := s.Render(mail.Message{Template: "nope", Lang: "en"}); err == nil {
		t.Error("unknown template rendered")
	}
	if _, err := s.Render(mail.Message{Template: "test", Lang: "en", Data: map[string]any{}}); err == nil {
		t.Error("missing data rendered")
	}
}

func TestSendRejectsBadRecipients(t *testing.T) {
	s := service(t, config(t), nil, mail.Options{})
	for _, to := range []string{"", "not an address", "a@b.test\r\nBcc: x@y.test"} {
		if _, err := s.Send(context.Background(), nil, mail.Message{To: to, Template: "test", Data: map[string]any{"Name": "x"}}); err == nil {
			t.Errorf("%q accepted", to)
		}
	}
}

type harness struct {
	pool *pgxpool.Pool
	q    *jobs.Queue
	mail *mail.Service
}

func newHarness(t *testing.T, cfg *kernel.Config, opts mail.Options) harness {
	t.Helper()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	q := jobs.New(pool, jobs.Options{PollInterval: 20 * time.Millisecond, Log: testutil.Logger(t)})
	s := service(t, cfg, q, opts)
	if err := q.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		q.Stop(ctx)
	})
	return harness{pool: pool, q: q, mail: s}
}

func (h harness) send(t *testing.T, to string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := pgx.BeginFunc(context.Background(), h.pool, func(tx pgx.Tx) error {
		var err error
		id, err = h.mail.Send(context.Background(), tx, mail.Message{
			To: to, Template: "test", Lang: "de", Data: map[string]any{"Name": "Ada"},
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (h harness) waitState(t *testing.T, id uuid.UUID, want string) (attempts int, lastError string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var state string
		var last *string
		if err := h.pool.QueryRow(context.Background(),
			`SELECT state, attempts, last_error FROM deskdb.jobs WHERE id = $1`, id).Scan(&state, &attempts, &last); err != nil {
			t.Fatal(err)
		}
		if state == want {
			if last != nil {
				lastError = *last
			}
			return attempts, lastError
		}
		if time.Now().After(deadline) {
			t.Fatalf("job is %s, want %s (last error %v)", state, want, last)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWithoutSMTPMailIsRecordedAndSkipped(t *testing.T) {
	h := newHarness(t, config(t), mail.Options{})
	if h.mail.Configured() {
		t.Fatal("configured without a host")
	}
	id := h.send(t, "ada@example.org")
	_, reason := h.waitState(t, id, jobs.StateSkipped)
	if !strings.Contains(reason, "SMTP is not configured") {
		t.Fatalf("skip reason %q does not say why", reason)
	}
}

func TestSendOverSTARTTLSWithAuth(t *testing.T) {
	srv := startSMTP(t, true, "deskdb", "s3cret")
	cfg := config(t,
		"DESKDB_SMTP_HOST=localhost", "DESKDB_SMTP_PORT="+strconv.Itoa(srv.port()),
		"DESKDB_SMTP_USER=deskdb", "DESKDB_SMTP_PASSWORD=s3cret",
		"DESKDB_SMTP_FROM=deskdb <db@example.org>")
	h := newHarness(t, cfg, mail.Options{TLSConfig: &tls.Config{
		RootCAs: certPool(t, srv), ServerName: "localhost", MinVersion: tls.VersionTLS12,
	}})

	// A message in a rolled-back transaction is never sent.
	ctx := context.Background()
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.mail.Send(ctx, tx, mail.Message{To: "ghost@example.org", Template: "test", Data: map[string]any{"Name": "x"}}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)

	id := h.send(t, "Ada Lovelace <ada@example.org>")
	h.waitState(t, id, jobs.StateDone)

	msgs := srv.messages()
	if len(msgs) != 1 {
		t.Fatalf("%d messages received, want 1", len(msgs))
	}
	m := msgs[0]
	if m.From != "db@example.org" || m.To != "ada@example.org" || !m.TLS {
		t.Fatalf("envelope %s -> %s, TLS %v", m.From, m.To, m.TLS)
	}
	srv.mu.Lock()
	authed := srv.authed
	srv.mu.Unlock()
	if len(authed) != 1 || authed[0] != "deskdb" {
		t.Fatalf("authenticated as %v", authed)
	}

	parsed, err := netmail.ReadMessage(strings.NewReader(m.Data))
	if err != nil {
		t.Fatal(err)
	}
	subject, _ := new(mime.WordDecoder).DecodeHeader(parsed.Header.Get("Subject"))
	if subject != "deskdb kann E-Mails senden" {
		t.Errorf("subject %q", subject)
	}
	if parsed.Header.Get("Auto-Submitted") != "auto-generated" || parsed.Header.Get("Message-Id") == "" {
		t.Errorf("headers: %v", parsed.Header)
	}
	text, html := parts(t, parsed)
	if !strings.Contains(text, "Hallo Ada") || !strings.Contains(text, origin+"/") {
		t.Errorf("text part:\n%s", text)
	}
	if !strings.Contains(html, "<p>Hallo Ada,</p>") || !strings.Contains(html, `href="`+origin+`/"`) {
		t.Errorf("HTML part:\n%s", html)
	}
}

func TestSMTPRejectionsAreDeadOrRetried(t *testing.T) {
	srv := startSMTP(t, false, "", "")
	cfg := config(t,
		"DESKDB_SMTP_HOST=127.0.0.1", "DESKDB_SMTP_PORT="+strconv.Itoa(srv.port()),
		"DESKDB_SMTP_TLS=none", "DESKDB_SMTP_FROM=db@example.org")
	h := newHarness(t, cfg, mail.Options{})

	rejected := h.send(t, "nobody@reject.test")
	if attempts, last := h.waitState(t, rejected, jobs.StateDead); attempts != 1 || !strings.Contains(last, "550") {
		t.Errorf("a permanent rejection took %d attempts (%s), want 1", attempts, last)
	}

	busy := h.send(t, "someone@busy.test")
	if attempts, last := h.waitState(t, busy, jobs.StateFailed); attempts != 1 || !strings.Contains(last, "451") {
		t.Errorf("a temporary rejection: %d attempts, %q", attempts, last)
	}

	ok := h.send(t, "ada@example.org")
	h.waitState(t, ok, jobs.StateDone)
	if n := len(srv.messages()); n != 1 {
		t.Errorf("%d messages delivered, want 1", n)
	}
}

func TestUnreachableServerIsRetried(t *testing.T) {
	srv := startSMTP(t, false, "", "")
	port := srv.port()
	_ = srv.ln.Close()
	cfg := config(t,
		"DESKDB_SMTP_HOST=127.0.0.1", "DESKDB_SMTP_PORT="+strconv.Itoa(port),
		"DESKDB_SMTP_TLS=none", "DESKDB_SMTP_FROM=db@example.org")
	h := newHarness(t, cfg, mail.Options{Timeout: time.Second})
	id := h.send(t, "ada@example.org")
	if attempts, _ := h.waitState(t, id, jobs.StateFailed); attempts != 1 {
		t.Errorf("%d attempts", attempts)
	}
}

// parts returns the decoded plain-text and HTML parts of a message.
func parts(t *testing.T, m *netmail.Message) (text, html string) {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		t.Fatalf("content type %q: %v", m.Header.Get("Content-Type"), err)
	}
	r := multipart.NewReader(m.Body, params["boundary"])
	for {
		p, err := r.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var body io.Reader = p
		if p.Header.Get("Content-Transfer-Encoding") == "quoted-printable" {
			body = quotedprintable.NewReader(p)
		}
		b, err := io.ReadAll(body)
		if err != nil {
			t.Fatal(err)
		}
		ct, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		switch ct {
		case "text/plain":
			text = string(b)
		case "text/html":
			html = string(b)
		}
	}
	if text == "" || html == "" {
		t.Fatal("message lacks a plain-text or HTML part")
	}
	return text, html
}

// M5-S14: encryption is required unless the configuration says "none".
func TestPlaintextNeedsAnExplicitSetting(t *testing.T) {
	t.Run("default is STARTTLS and refuses a server without it", func(t *testing.T) {
		srv := startSMTP(t, false, "", "")
		cfg := config(t, "DESKDB_SMTP_HOST=127.0.0.1", "DESKDB_SMTP_PORT="+strconv.Itoa(srv.port()),
			"DESKDB_SMTP_FROM=db@example.org")
		if cfg.SMTP.TLS != kernel.SMTPTLSStartTLS {
			t.Fatalf("default encryption %q", cfg.SMTP.TLS)
		}
		h := newHarness(t, cfg, mail.Options{Timeout: time.Second})
		id := h.send(t, "ada@example.org")
		h.waitState(t, id, jobs.StateFailed)
		if n := len(srv.messages()); n != 0 {
			t.Fatalf("%d messages went out in plain text", n)
		}
	})
	t.Run("an empty or unknown mode is an error, not plaintext", func(t *testing.T) {
		srv := startSMTP(t, false, "", "")
		mode := ""
		h := newHarness(t, config(t), mail.Options{Timeout: time.Second})
		h.mail.SetConfigSource(func(context.Context) (kernel.SMTPConfig, error) {
			return kernel.SMTPConfig{Host: "127.0.0.1", Port: srv.port(), TLS: mode, From: "db@example.org"}, nil
		})
		for _, mode = range []string{"", "off", "plain"} {
			h.waitState(t, h.send(t, "ada@example.org"), jobs.StateDead)
		}
		if n := len(srv.messages()); n != 0 {
			t.Fatalf("%d messages went out in plain text", n)
		}
	})
}
