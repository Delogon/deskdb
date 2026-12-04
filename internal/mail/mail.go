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
}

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
}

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
		Backoff:     30 * time.Second,
		MaxBackoff:  time.Hour,
		Timeout:     2 * opts.Timeout,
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
	return s.send.Enqueue(ctx, db, sendArgs{To: to.String(), Template: m.Template, Rendered: r})
}

// deliver is the job handler.
func (s *Service) deliver(ctx context.Context, job jobs.Job[sendArgs]) error {
	a := job.Args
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
	switch cfg.TLS {
	case kernel.SMTPTLSImplicit:
		opts = append(opts, gomail.WithSSL())
	case kernel.SMTPTLSNone:
		opts = append(opts, gomail.WithTLSPolicy(gomail.NoTLS))
	default:
		opts = append(opts, gomail.WithTLSPolicy(gomail.TLSMandatory))
	}
	if s.opts.TLSConfig != nil {
		opts = append(opts, gomail.WithTLSConfig(s.opts.TLSConfig))
	}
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
