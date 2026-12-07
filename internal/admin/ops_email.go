package admin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/settings"
)

// The settings of the e-mail section. They hold everything but the password,
// which is stored sealed in deskdb.smtp_secret.
const (
	KeyMailHost = "mail.host"
	KeyMailPort = "mail.port"
	KeyMailTLS  = "mail.tls"
	KeyMailUser = "mail.user"
	KeyMailFrom = "mail.from"
)

// passwordContext binds a sealed password to its purpose.
const passwordContext = "deskdb.smtp_secret"

// DefineEmail declares the e-mail settings.
func DefineEmail(s *settings.Store) {
	// The mail settings are checked together with the password, so they are
	// changed through PUT /admin/email only.
	define := func(d settings.Def) {
		d.Owner = "email"
		s.Define(d)
	}
	define(settings.Def{
		Key: KeyMailHost, Kind: settings.KindString, Default: "", Env: "DESKDB_SMTP_HOST",
		Check: func(v any) (any, error) {
			host, _ := v.(string)
			if host != "" && !kernel.ValidSMTPHost(host) {
				return nil, kernel.Invalid("The host must be a host name or IP address, without a port or scheme.")
			}
			return host, nil
		},
		Description: "The SMTP server. Empty: no e-mail is sent.",
	})
	define(settings.Def{
		Key: KeyMailPort, Kind: settings.KindInt, Default: int64(0), Min: 0, Max: 65535, Env: "DESKDB_SMTP_PORT",
		Description: "The SMTP port. 0 uses the usual one for the encryption: 587, 465 or 25.",
	})
	define(settings.Def{
		Key: KeyMailTLS, Kind: settings.KindEnum, Default: kernel.SMTPTLSStartTLS, Env: "DESKDB_SMTP_TLS",
		Choices:     []string{kernel.SMTPTLSStartTLS, kernel.SMTPTLSImplicit, kernel.SMTPTLSNone},
		Description: "starttls (required), tls (from the first byte) or none.",
	})
	define(settings.Def{
		Key: KeyMailUser, Kind: settings.KindString, Default: "", Env: "DESKDB_SMTP_USER",
		Description: "The SMTP user name. Empty: no sign-in.",
	})
	define(settings.Def{
		Key: KeyMailFrom, Kind: settings.KindString, Default: "", Env: "DESKDB_SMTP_FROM",
		Description: "The sender address, such as db@example.org or \"deskdb <db@example.org>\".",
	})
}

// EmailLocks are the e-mail settings the environment forces: all of them
// once DESKDB_SMTP_HOST is set, because the environment then describes the
// whole mail server.
func EmailLocks(cfg *kernel.Config) map[string]settings.Lock {
	if !cfg.SMTP.Configured() {
		return nil
	}
	c := cfg.SMTP
	return map[string]settings.Lock{
		KeyMailHost: {Env: "DESKDB_SMTP_HOST", Value: c.Host},
		KeyMailPort: {Env: "DESKDB_SMTP_PORT", Value: int64(c.Port)},
		KeyMailTLS:  {Env: "DESKDB_SMTP_TLS", Value: c.TLS},
		KeyMailUser: {Env: "DESKDB_SMTP_USER", Value: c.User},
		KeyMailFrom: {Env: "DESKDB_SMTP_FROM", Value: c.From},
	}
}

// storedPassword returns the stored SMTP password, or "" when there is none.
func (o *Ops) storedPassword(ctx context.Context) (string, error) {
	var sealed []byte
	err := o.pool.QueryRow(ctx, `SELECT password FROM deskdb.smtp_secret`).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("admin: read the SMTP password: %w", err)
	}
	plain, err := o.secrets.Open(sealed, passwordContext)
	if err != nil {
		return "", fmt.Errorf("admin: open the SMTP password: %w", err)
	}
	return string(plain), nil
}

func (o *Ops) hasStoredPassword(ctx context.Context) (bool, error) {
	var has bool
	err := o.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.smtp_secret)`).Scan(&has)
	return has, err
}

// SMTPConfig is the SMTP configuration in effect: the environment's when
// DESKDB_SMTP_HOST is set, else what the admin panel stored. The mail queue
// asks for it with every message, so a change needs no restart.
func (o *Ops) SMTPConfig(ctx context.Context) (kernel.SMTPConfig, error) {
	if o.cfg.SMTP.Configured() {
		return o.cfg.SMTP, nil
	}
	host, err := o.store.String(ctx, KeyMailHost)
	if err != nil || host == "" {
		return kernel.SMTPConfig{}, err
	}
	c := kernel.SMTPConfig{Host: host}
	if c.TLS, err = o.store.String(ctx, KeyMailTLS); err != nil {
		return kernel.SMTPConfig{}, err
	}
	port, err := o.store.Int(ctx, KeyMailPort)
	if err != nil {
		return kernel.SMTPConfig{}, err
	}
	c.Port = int(port)
	if c.Port == 0 {
		c.Port = kernel.DefaultSMTPPort(c.TLS)
	}
	if c.User, err = o.store.String(ctx, KeyMailUser); err != nil {
		return kernel.SMTPConfig{}, err
	}
	if c.From, err = o.store.String(ctx, KeyMailFrom); err != nil {
		return kernel.SMTPConfig{}, err
	}
	if c.User != "" {
		if c.Password, err = o.storedPassword(ctx); err != nil {
			return kernel.SMTPConfig{}, err
		}
	}
	return c, nil
}

// EmailSettings is the e-mail section's form. The password is never sent.
type EmailSettings struct {
	Host string `json:"host"`
	Port int    `json:"port" doc:"The port in use: the stored one, or the usual one for the encryption."`
	TLS  string `json:"tls" enum:"starttls,tls,none"`
	User string `json:"user"`
	From string `json:"from"`
	// PasswordSet says whether a password is stored (or set by the
	// environment); the password itself never leaves the server.
	PasswordSet bool `json:"passwordSet"`
	// Locked is true when the environment sets the SMTP server; nothing can
	// be changed here then.
	Locked bool   `json:"locked"`
	Env    string `json:"env,omitempty" doc:"The variable that sets the host, when locked."`
	// Configured is true when mail is sent: there is a host.
	Configured bool `json:"configured"`
	// CanStorePassword is false when the server has no secret key, so a
	// password cannot be kept encrypted.
	CanStorePassword bool `json:"canStorePassword"`
}

type emailOutput struct{ Body EmailSettings }

func (o *Ops) emailState(ctx context.Context) (EmailSettings, error) {
	cfg, err := o.SMTPConfig(ctx)
	if err != nil {
		return EmailSettings{}, err
	}
	out := EmailSettings{
		Host: cfg.Host, Port: cfg.Port, TLS: cfg.TLS, User: cfg.User, From: cfg.From,
		Locked: o.cfg.SMTP.Configured(), Configured: cfg.Configured(),
		CanStorePassword: o.secrets != nil && o.secrets.Version() != 0,
	}
	if out.Locked {
		out.Env = "DESKDB_SMTP_HOST"
		out.PasswordSet = cfg.Password != ""
		return out, nil
	}
	// The form shows what is stored even while no host is set.
	if cfg.Host == "" {
		out.TLS = kernel.SMTPTLSStartTLS
		out.Port = 0
		if out.User, err = o.store.String(ctx, KeyMailUser); err != nil {
			return EmailSettings{}, err
		}
		if out.From, err = o.store.String(ctx, KeyMailFrom); err != nil {
			return EmailSettings{}, err
		}
	}
	if out.PasswordSet, err = o.hasStoredPassword(ctx); err != nil {
		return EmailSettings{}, err
	}
	return out, nil
}

func (o *Ops) getEmail(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*emailOutput, error) {
	st, err := o.emailState(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &emailOutput{Body: st}, nil
}

// EmailUpdate is the form the admin submits.
type EmailUpdate struct {
	Host string `json:"host" maxLength:"253" doc:"The SMTP server. Empty turns e-mail off."`
	Port int    `json:"port" minimum:"0" maximum:"65535" doc:"0 for the usual port of the encryption."`
	TLS  string `json:"tls" enum:"starttls,tls,none"`
	User string `json:"user" maxLength:"255"`
	From string `json:"from" maxLength:"320"`
	// Password is the new SMTP password. Absent keeps the stored one; an
	// empty string removes it.
	Password *string `json:"password,omitempty" maxLength:"1024"`
}

type updateEmailInput struct{ Body EmailUpdate }

func (o *Ops) updateEmail(ctx context.Context, in *updateEmailInput, actor auth.Actor) (*emailOutput, error) {
	if o.cfg.SMTP.Configured() {
		return nil, httpx.Err(kernel.Conflict("The mail server is set by the environment (DESKDB_SMTP_HOST) and cannot be changed here."))
	}
	b := in.Body
	host := strings.TrimSpace(b.Host)
	user := strings.TrimSpace(b.User)
	from := strings.TrimSpace(b.From)

	// The password after this change: kept, removed or replaced.
	password := ""
	hadStored, err := o.hasStoredPassword(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	switch {
	case b.Password == nil:
		if user != "" && hadStored {
			// A stored password goes only to the server it was entered for:
			// pointing the mail at another host, port or user without
			// entering the password again would send it there.
			cur, err := o.SMTPConfig(ctx)
			if err != nil {
				return nil, httpx.Err(err)
			}
			if sameMailServer(cur, host, b.Port, b.TLS, user) {
				if password, err = o.storedPassword(ctx); err != nil {
					return nil, httpx.Err(err)
				}
			} else {
				return nil, httpx.Err(kernel.Invalid("Enter the password again: the server, port or user changed, and a stored password is sent only to the server it was entered for."))
			}
		}
	case *b.Password != "":
		if o.secrets.Version() == 0 {
			return nil, httpx.Err(kernel.Conflict("A password can only be stored with a secret key on the server: set DESKDB_SECRET_KEY."))
		}
		password = *b.Password
	}
	if user == "" {
		password = "" // no sign-in, no password
	}
	port := b.Port
	candidate := kernel.SMTPConfig{Host: host, Port: port, TLS: b.TLS, User: user, Password: password, From: from}
	if candidate.Port == 0 {
		candidate.Port = kernel.DefaultSMTPPort(candidate.TLS)
	}
	if err := candidate.Validate(); err != nil {
		return nil, httpx.Err(err)
	}

	changes := map[string]any{
		KeyMailHost: host, KeyMailPort: int64(port), KeyMailTLS: b.TLS, KeyMailUser: user, KeyMailFrom: from,
	}
	if err := o.store.Update(ctx, actor.UserID, changes); err != nil {
		return nil, httpx.Err(err)
	}
	changed := b.Password != nil || (user == "" && hadStored)
	if changed {
		if err := o.storePassword(ctx, actor, password); err != nil {
			return nil, httpx.Err(err)
		}
	}
	st, err := o.emailState(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &emailOutput{Body: st}, nil
}

// sameMailServer reports whether the form still addresses the server and
// account the stored password belongs to.
func sameMailServer(cur kernel.SMTPConfig, host string, port int, tls, user string) bool {
	port = max(port, 0)
	if port == 0 {
		port = kernel.DefaultSMTPPort(tls)
	}
	curPort := cur.Port
	if curPort == 0 {
		curPort = kernel.DefaultSMTPPort(cur.TLS)
	}
	return strings.EqualFold(cur.Host, host) && curPort == port && cur.User == user
}

// storePassword seals and stores the password, or removes it when empty.
func (o *Ops) storePassword(ctx context.Context, actor auth.Actor, password string) error {
	var sealed []byte
	if password != "" {
		var err error
		if sealed, err = o.secrets.Seal([]byte(password), passwordContext); err != nil {
			if errors.Is(err, secrets.ErrNoKey) {
				return kernel.Conflict("A password can only be stored with a secret key on the server: set DESKDB_SECRET_KEY.")
			}
			return err
		}
	}
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		if password == "" {
			if _, err := tx.Exec(ctx, `DELETE FROM deskdb.smtp_secret`); err != nil {
				return fmt.Errorf("admin: remove the SMTP password: %w", err)
			}
		} else if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.smtp_secret (singleton, password, updated_by) VALUES (true, $1, $2)
			ON CONFLICT (singleton) DO UPDATE SET password = $1, updated_by = $2, updated_at = now()`,
			sealed, actor.UserID); err != nil {
			return fmt.Errorf("admin: store the SMTP password: %w", err)
		}
		id := actor.UserID
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &id, Action: audit.AdminEmailPasswordSet, ObjectType: "setting", ObjectID: "mail.password",
			Details: map[string]any{"cleared": password == ""},
		})
	})
}

// EmailTest is the address a test message goes to.
type EmailTest struct {
	To   string `json:"to" maxLength:"320" doc:"Any e-mail address."`
	Lang string `json:"lang,omitempty" maxLength:"10" doc:"The language of the message, such as en or de."`
}

// EmailTestResult says whether the SMTP server took the message.
type EmailTestResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty" doc:"What went wrong, in the SMTP server's words."`
}

type sendTestInput struct{ Body EmailTest }

type testOutput struct{ Body EmailTestResult }

func (o *Ops) sendTestEmail(ctx context.Context, in *sendTestInput, actor auth.Actor) (*testOutput, error) {
	to := strings.TrimSpace(in.Body.To)
	err := o.mail.SendNow(ctx, mail.Message{
		To: to, Template: "test", Lang: in.Body.Lang, Data: map[string]any{"Name": "administrator"},
	})
	var invalid *kernel.InvalidError
	var conflict *kernel.ConflictError
	if errors.As(err, &invalid) || errors.As(err, &conflict) {
		return nil, httpx.Err(err) // a mistake in the request, not a failed send
	}
	result := EmailTestResult{OK: err == nil}
	details := map[string]any{"to": to, "ok": result.OK}
	if err != nil {
		result.Error = trim(err.Error(), 500)
		details["error"] = result.Error
	}
	// #88: the scorecard shows the outcome of the last test.
	if cfg, cerr := o.SMTPConfig(ctx); cerr == nil {
		_ = settings.WriteState(ctx, o.pool, stateEmailTest, emailTestState{OK: result.OK, At: time.Now().UTC(), Host: cfg.Host, Error: result.Error})
	}
	id := actor.UserID
	if aerr := audit.Record(ctx, o.pool, audit.Entry{
		ActorID: &id, Action: audit.AdminEmailTestSent, ObjectType: "setting", ObjectID: "mail", Details: details,
	}); aerr != nil {
		return nil, httpx.Err(aerr)
	}
	return &testOutput{Body: result}, nil
}

func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
