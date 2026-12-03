package kernel

import (
	"net"
	"net/mail"
	"strconv"
	"strings"
)

// SMTP TLS modes.
const (
	// SMTPTLSStartTLS connects in plain text and upgrades with STARTTLS, which
	// the server must offer. The usual port is 587.
	SMTPTLSStartTLS = "starttls"
	// SMTPTLSImplicit speaks TLS from the first byte. The usual port is 465.
	SMTPTLSImplicit = "tls"
	// SMTPTLSNone never encrypts. Only for a relay on the same host or a
	// trusted network, and never with a password.
	SMTPTLSNone = "none"
)

// SMTPConfig is how outbound mail is sent. Host is empty when mail is not
// configured; mail is then recorded as skipped instead of sent.
type SMTPConfig struct {
	Host     string
	Port     int
	TLS      string
	User     string
	Password string
	// From is the sender address, optionally with a display name, as in
	// "deskdb <db@example.org>".
	From string
}

// Configured reports whether outbound mail is set up.
func (c SMTPConfig) Configured() bool { return c.Host != "" }

var smtpKeys = []string{
	"DESKDB_SMTP_HOST", "DESKDB_SMTP_PORT", "DESKDB_SMTP_TLS",
	"DESKDB_SMTP_USER", "DESKDB_SMTP_PASSWORD", "DESKDB_SMTP_FROM",
}

func readSMTPConfig(cfg *SMTPConfig, get func(string) (string, bool), bad func(string, string)) {
	host, hasHost := get("DESKDB_SMTP_HOST")
	if !hasHost {
		for _, key := range smtpKeys[1:] {
			if _, ok := get(key); ok {
				bad(key, "is set but DESKDB_SMTP_HOST is not; set the host to send mail")
			}
		}
		return
	}
	if net.ParseIP(host) == nil && !validHostname(host) {
		bad("DESKDB_SMTP_HOST", "must be a host name or IP address, without a port or scheme")
	} else {
		cfg.Host = host
	}

	cfg.TLS = SMTPTLSStartTLS
	if v, ok := get("DESKDB_SMTP_TLS"); ok {
		switch v {
		case SMTPTLSStartTLS, SMTPTLSImplicit, SMTPTLSNone:
			cfg.TLS = v
		default:
			bad("DESKDB_SMTP_TLS", `must be "starttls", "tls" or "none"`)
		}
	}
	switch cfg.TLS {
	case SMTPTLSImplicit:
		cfg.Port = 465
	case SMTPTLSNone:
		cfg.Port = 25
	default:
		cfg.Port = 587
	}
	if v, ok := get("DESKDB_SMTP_PORT"); ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			bad("DESKDB_SMTP_PORT", "must be a port number between 1 and 65535")
		} else {
			cfg.Port = n
		}
	}

	cfg.User, _ = get("DESKDB_SMTP_USER")
	cfg.Password, _ = get("DESKDB_SMTP_PASSWORD")
	switch {
	case cfg.User != "" && cfg.Password == "":
		bad("DESKDB_SMTP_PASSWORD", "is required with DESKDB_SMTP_USER")
	case cfg.User == "" && cfg.Password != "":
		bad("DESKDB_SMTP_USER", "is required with DESKDB_SMTP_PASSWORD")
	case cfg.User != "" && cfg.TLS == SMTPTLSNone:
		bad("DESKDB_SMTP_TLS", `must not be "none" with a password, which would travel unencrypted`)
	}

	if v, ok := get("DESKDB_SMTP_FROM"); ok {
		addr, err := mail.ParseAddress(v)
		if err != nil || strings.ContainsAny(v, "\r\n") {
			bad("DESKDB_SMTP_FROM", `must be an email address, such as db@example.org or "deskdb <db@example.org>"`)
		} else {
			cfg.From = addr.String()
		}
	} else {
		bad("DESKDB_SMTP_FROM", "is required with DESKDB_SMTP_HOST")
	}
}

func validHostname(h string) bool {
	h = strings.TrimSuffix(h, ".")
	if h == "" || len(h) > 253 {
		return false
	}
	for label := range strings.SplitSeq(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}
