package kernel

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// TLSMode says whether DeskDB terminates TLS itself (M5-S16).
type TLSMode string

// The modes of DESKDB_TLS.
const (
	// TLSOff is the default: plain HTTP, for a reverse proxy in front.
	TLSOff TLSMode = "off"
	// TLSAuto obtains and renews a certificate with ACME (TLS-ALPN-01).
	TLSAuto TLSMode = "auto"
	// TLSFile serves a certificate and key from files and reloads them when
	// they change.
	TLSFile TLSMode = "file"
)

// DefaultTLSAddr is where the HTTPS listener binds. The container maps
// port 443 to it.
const DefaultTLSAddr = ":8443"

// TLSConfig holds the built-in HTTPS settings (docs/admin/reverse-proxy.md,
// "Without a reverse proxy").
type TLSConfig struct {
	Mode TLSMode
	// Addr is DESKDB_TLS_ADDR, the HTTPS listener.
	Addr string
	// CertFile and KeyFile are the PEM files of file mode.
	CertFile, KeyFile string
	// Email is the optional ACME contact address.
	Email string
	// ACMEURL is the ACME directory; empty means Let's Encrypt.
	ACMEURL string
}

// Enabled reports whether DeskDB terminates TLS itself.
func (c TLSConfig) Enabled() bool { return c.Mode == TLSAuto || c.Mode == TLSFile }

var tlsKeys = []string{
	"DESKDB_TLS", "DESKDB_TLS_ADDR", "DESKDB_TLS_CERT_FILE", "DESKDB_TLS_KEY_FILE",
	"DESKDB_TLS_EMAIL", "DESKDB_TLS_ACME_URL",
}

func readTLSConfig(cfg *Config, get func(string) (string, bool), bad func(string, string)) {
	t := &cfg.TLS
	t.Mode, t.Addr = TLSOff, DefaultTLSAddr
	if v, ok := get("DESKDB_TLS"); ok {
		switch TLSMode(strings.ToLower(v)) {
		case TLSOff, TLSAuto, TLSFile:
			t.Mode = TLSMode(strings.ToLower(v))
		default:
			bad("DESKDB_TLS", `must be "off", "auto" or "file"`)
		}
	}
	if v, ok := get("DESKDB_TLS_ADDR"); ok {
		if _, port, err := net.SplitHostPort(v); err == nil {
			if n, err := strconv.Atoi(port); err == nil && n >= 1 && n <= 65535 {
				t.Addr = v
			} else {
				bad("DESKDB_TLS_ADDR", "must be host:port or :port, for example :8443")
			}
		} else {
			bad("DESKDB_TLS_ADDR", "must be host:port or :port, for example :8443")
		}
	}
	t.CertFile, _ = get("DESKDB_TLS_CERT_FILE")
	t.KeyFile, _ = get("DESKDB_TLS_KEY_FILE")
	t.Email, _ = get("DESKDB_TLS_EMAIL")
	if v, ok := get("DESKDB_TLS_ACME_URL"); ok {
		if u, err := url.Parse(v); err != nil || u.Scheme != "https" || u.Host == "" {
			bad("DESKDB_TLS_ACME_URL", "must be an https URL of an ACME directory")
		} else {
			t.ACMEURL = v
		}
	}
	if !t.Enabled() {
		return
	}
	u, err := url.Parse(cfg.PublicOrigin)
	if err != nil || u.Scheme != "https" {
		bad("DESKDB_PUBLIC_ORIGIN", "must be an https origin when DESKDB_TLS is "+string(t.Mode))
	} else if t.Mode == TLSAuto {
		host := u.Hostname()
		if host == "localhost" || net.ParseIP(host) != nil || !strings.Contains(host, ".") {
			bad("DESKDB_PUBLIC_ORIGIN", "must name a public DNS host (not an IP address or localhost) for DESKDB_TLS=auto")
		}
	}
	if t.Mode == TLSFile && (t.CertFile == "" || t.KeyFile == "") {
		bad("DESKDB_TLS_CERT_FILE", "and DESKDB_TLS_KEY_FILE are required when DESKDB_TLS=file")
	}
}
