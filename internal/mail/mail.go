// Package mail renders and sends email. Every message goes through the job
// queue, so it is enqueued in the caller's transaction and retried when the
// SMTP server is briefly unavailable.
//
// Without an SMTP server configured, messages are still enqueued and then
// finished as skipped, with the reason in the job and in the log, so nothing
// disappears silently and the admin can see what would have been sent.
package mail

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	netmail "net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	gomail "github.com/wneessen/go-mail"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/tlsseen"
)

// KindSend is the job kind that sends one message.
const KindSend = "mail.send"

// Message asks for one email from a template.
type Message struct {
	// To is the recipient's address, optionally with a name.
	To string
	// Template names a template in templates/, such as "test".
	Template string
	// Lang is the recipient's language; see Lang.
	Lang string
	// Data is what the template shows as .Data.
	Data any
}

// sendArgs is the job's stored form: the rendered message, so a retry sends
// exactly what was asked for even if the templates change in between.
type sendArgs struct {
	To       string `json:"to"`
	Template string `json:"template"`
	Rendered
	// Sealed holds the text and HTML of the message, sealed with the secret
	// key, in place of Rendered.Text and Rendered.HTML when a key is
	// configured. A message can carry a link that grants access (a password
	// reset, an invitation), which must not sit in the database as text.
	Sealed []byte `json:"sealed,omitempty"`
}

// sealedBody is what Sealed holds.
type sealedBody struct {
	Text string `json:"text"`
	HTML string `json:"html"`
}

// sealContext binds a sealed body to mail jobs.
const sealContext = "mail.send"

// Options adjusts the Service. Zero values are fine.
type Options struct {
	// TLSConfig overrides the TLS settings of the SMTP connection; tests use
	// it to trust their own server.
	TLSConfig *tls.Config
	// Timeout bounds one SMTP conversation. Default 30s.
	Timeout time.Duration
	// Observer is told after every attempt to send a message whether it was
	// handed to the SMTP server (the metrics count them).
	Observer func(sent bool)
	// Secrets seals the body of queued messages. Without a key the body is
	// stored as text until the message is delivered or given up, and then
	// removed.
	Secrets *secrets.Keyring
}

// ConfigSource returns the SMTP settings to use right now. The admin panel
// stores them in the database; the source is asked for every message, so a
// change takes effect without a restart.
type ConfigSource func(ctx context.Context) (kernel.SMTPConfig, error)

// Service renders and enqueues mail, and sends it from the queue.
type Service struct {
	smtp      kernel.SMTPConfig
	source    ConfigSource
	opts      Options
	log       *slog.Logger
	templates *templates
	send      jobs.Kind[sendArgs]
	tap       func(to string, m Message, r Rendered)
}

// SetTap makes the Service show every message it enqueues to fn, rendered.
// Tests use it to read what a person would be sent; nothing in the server
// sets it.
func (s *Service) SetTap(fn func(to string, m Message, r Rendered)) { s.tap = fn }

// New loads the templates and registers the send job on the queue.
func New(cfg *kernel.Config, q *jobs.Queue, log *slog.Logger, opts Options) (*Service, error) {
	t, err := loadTemplates(cfg.PublicOrigin)
	if err != nil {
		return nil, err
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	s := &Service{smtp: cfg.SMTP, opts: opts, log: log, templates: t}
	s.send = jobs.Register(q, KindSend, jobs.KindOptions{
		// About a day and a half of retries at the capped backoff of an hour.
		MaxAttempts: 40,
		ReadOnly:    jobs.ReadOnlyKeep, // the alert mails reach the admins
		Backoff:     30 * time.Second,
		MaxBackoff:  time.Hour,
		Timeout:     2 * opts.Timeout,
		// The body is not kept once the job has ended, whatever the outcome.
		ScrubOnEnd: []string{"text", "html", "sealed"},
	}, s.deliver)
	return s, nil
}

// SetConfigSource replaces where the SMTP settings come from. Without it, the
// settings the Service was made with are used.
func (s *Service) SetConfigSource(src ConfigSource) { s.source = src }

// config returns the SMTP settings to use now.
func (s *Service) config(ctx context.Context) (kernel.SMTPConfig, error) {
	if s.source != nil {
		return s.source(ctx)
	}
	return s.smtp, nil
}

// Configured reports whether an SMTP server is set up.
func (s *Service) Configured() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cfg, err := s.config(ctx)
	return err == nil && cfg.Configured()
}

func (s *Service) observe(sent bool) {
	if s.opts.Observer != nil {
		s.opts.Observer(sent)
	}
}

// Templates returns the names of the available templates.
func (s *Service) Templates() []string { return s.templates.names() }

// Render renders a message without sending it.
func (s *Service) Render(m Message) (Rendered, error) {
	return s.templates.render(m.Template, m.Lang, m.Data)
}

// Send renders the message and enqueues it. Pass the caller's transaction, so
// the message is sent only if the change that asked for it commits. A bad
// address or template is reported here, not later by the queue.
func (s *Service) Send(ctx context.Context, db jobs.DB, m Message) (uuid.UUID, error) {
	to, err := netmail.ParseAddress(m.To)
	if err != nil || strings.ContainsAny(m.To, "\r\n") {
		return uuid.Nil, fmt.Errorf("mail: recipient %q is not an email address", m.To)
	}
	r, err := s.Render(m)
	if err != nil {
		return uuid.Nil, err
	}
	if s.tap != nil {
		s.tap(to.Address, m, r)
	}
	args := sendArgs{To: to.String(), Template: m.Template, Rendered: r}
	if s.opts.Secrets != nil {
		body, err := json.Marshal(sealedBody{Text: r.Text, HTML: r.HTML})
		if err != nil {
			return uuid.Nil, fmt.Errorf("mail: seal message: %w", err)
		}
		if args.Sealed, err = s.opts.Secrets.Seal(body, sealContext); err != nil {
			return uuid.Nil, fmt.Errorf("mail: seal message: %w", err)
		}
		args.Text, args.HTML = "", ""
	}
	return s.send.Enqueue(ctx, db, args)
}

// deliver is the job handler.
func (s *Service) deliver(ctx context.Context, job jobs.Job[sendArgs]) error {
	a := job.Args
	if len(a.Sealed) > 0 {
		if s.opts.Secrets == nil {
			return jobs.Permanent(errors.New("the message is sealed and the server has no secret key"))
		}
		plain, err := s.opts.Secrets.Open(a.Sealed, sealContext)
		if err != nil {
			return jobs.Permanent(fmt.Errorf("open the message: %w", err))
		}
		var body sealedBody
		if err := json.Unmarshal(plain, &body); err != nil {
			return jobs.Permanent(fmt.Errorf("decode the message: %w", err))
		}
		a.Text, a.HTML = body.Text, body.HTML
	}
	if a.Text == "" && a.HTML == "" {
		return jobs.Permanent(errors.New("the message body was removed when the job ended, so it cannot be sent again"))
	}
	cfg, err := s.config(ctx)
	if err != nil {
		s.observe(false)
		return fmt.Errorf("read the mail settings: %w", err)
	}
	if !cfg.Configured() {
		s.log.Warn("mail: not sent because SMTP is not configured",
			"job", job.ID, "template", a.Template, "to", a.To)
		return jobs.Skip("not sent: SMTP is not configured (set DESKDB_SMTP_HOST or the e-mail settings in the admin panel)")
	}
	if err := s.transmit(ctx, cfg, a); err != nil {
		s.observe(false)
		var perm permanentError
		if errors.As(err, &perm) {
			return jobs.Permanent(perm.err)
		}
		return err
	}
	s.observe(true)
	s.log.Info("mail: sent", "job", job.ID, "template", a.Template)
	return nil
}

// permanentError marks a failure that retrying cannot fix.
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// transmit sends one rendered message to the SMTP server.
func (s *Service) transmit(ctx context.Context, cfg kernel.SMTPConfig, a sendArgs) error {
	msg := gomail.NewMsg()
	if err := msg.From(cfg.From); err != nil {
		return permanentError{fmt.Errorf("sender: %w", err)}
	}
	if err := msg.To(a.To); err != nil {
		return permanentError{fmt.Errorf("recipient: %w", err)}
	}
	msg.Subject(a.Subject)
	msg.SetDate()
	msg.SetMessageID()
	msg.SetGenHeader("Auto-Submitted", "auto-generated")
	msg.SetBodyString(gomail.TypeTextPlain, a.Text)
	msg.AddAlternativeString(gomail.TypeTextHTML, a.HTML)

	client, err := s.client(cfg)
	if err != nil {
		return permanentError{err}
	}
	if err := client.DialAndSendWithContext(ctx, msg); err != nil {
		// A permanent (5xx) rejection of this recipient or this message, such
		// as an unknown mailbox, will not change by retrying. Anything else,
		// including a rejected sender, may be fixed by the admin in time.
		var sendErr *gomail.SendError
		if errors.As(err, &sendErr) && !sendErr.IsTemp() &&
			(sendErr.Reason == gomail.ErrSMTPRcptTo || sendErr.Reason == gomail.ErrSMTPData) {
			return permanentError{fmt.Errorf("send to %s: %w", a.To, err)}
		}
		return fmt.Errorf("send to %s: %w", a.To, err)
	}
	return nil
}

// SendNow renders a message and sends it at once, not through the queue, and
// returns what the SMTP server said. The admin panel's test message uses it,
// so the admin sees the failure instead of a job that will be retried. It
// reports an error when no SMTP server is configured.
func (s *Service) SendNow(ctx context.Context, m Message) error {
	to, err := netmail.ParseAddress(m.To)
	if err != nil || strings.ContainsAny(m.To, "\r\n") {
		return kernel.Invalid(fmt.Sprintf("%q is not an e-mail address.", m.To))
	}
	cfg, err := s.config(ctx)
	if err != nil {
		return err
	}
	if !cfg.Configured() {
		return kernel.Conflict("No SMTP server is configured. Set the host and sender first.")
	}
	r, err := s.Render(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*s.opts.Timeout)
	defer cancel()
	if err := s.transmit(ctx, cfg, sendArgs{To: to.String(), Template: m.Template, Rendered: r}); err != nil {
		s.observe(false)
		return err
	}
	s.observe(true)
	return nil
}

func (s *Service) client(cfg kernel.SMTPConfig) (*gomail.Client, error) {
	opts := []gomail.Option{
		gomail.WithPort(cfg.Port),
		gomail.WithTimeout(s.opts.Timeout),
	}
	// Transport security (M5-S14): encryption is required unless the
	// configuration says "none" in so many words. An empty or unknown mode
	// is an error, never plaintext.
	switch cfg.TLS {
	case kernel.SMTPTLSImplicit:
		opts = append(opts, gomail.WithSSL())
	case kernel.SMTPTLSNone:
		opts = append(opts, gomail.WithTLSPolicy(gomail.NoTLS))
	case kernel.SMTPTLSStartTLS:
		opts = append(opts, gomail.WithTLSPolicy(gomail.TLSMandatory))
	default:
		return nil, fmt.Errorf("smtp client: unknown encryption %q: use starttls, tls or none", cfg.TLS)
	}
	// M5-S15: the key exchange group of the handshake is recorded under the
	// SMTP class, and its require-hybrid policy applies.
	if cfg.TLS == kernel.SMTPTLSNone {
		tlsseen.Default.RecordPlaintext(tlsseen.ClassSMTP, cfg.Host)
	}
	opts = append(opts, gomail.WithTLSConfig(tlsseen.ConfigFor(tlsseen.ClassSMTP, cfg.Host, s.opts.TLSConfig)))
	if cfg.User != "" {
		opts = append(opts,
			gomail.WithSMTPAuth(gomail.SMTPAuthAutoDiscover),
			gomail.WithUsername(cfg.User),
			gomail.WithPassword(cfg.Password))
	}
	c, err := gomail.NewClient(cfg.Host, opts...)
	if err != nil {
		return nil, fmt.Errorf("smtp client: %w", err)
	}
	return c, nil
}
