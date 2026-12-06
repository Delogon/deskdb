package kernel

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// M5-S14: transport security of the database link.

// TransportConfig holds the transport-security settings that relax a
// default.
type TransportConfig struct {
	// DatabaseInsecureTLS is DESKDB_DATABASE_INSECURE_TLS=allow: a database
	// on another machine may be reached without sslmode=verify-full.
	DatabaseInsecureTLS bool
}

var transportKeys = []string{"DESKDB_DATABASE_INSECURE_TLS"}

func readTransportConfig(cfg *Config, get func(string) (string, bool), bad func(string, string)) {
	if v, ok := get("DESKDB_DATABASE_INSECURE_TLS"); ok && v != "" {
		if v != "allow" {
			bad("DESKDB_DATABASE_INSECURE_TLS", `must be "allow" or unset`)
			return
		}
		cfg.Transport.DatabaseInsecureTLS = true
	}
	for _, k := range []struct{ key, url string }{
		{"DESKDB_DATABASE_URL", cfg.DatabaseURL}, {"DESKDB_OWNER_DATABASE_URL", cfg.OwnerDatabaseURL},
	} {
		if k.url == "" {
			continue
		}
		pg := func(name string) string { v, _ := get(name); return v }
		if err := CheckDatabaseTransport(k.url, pg, cfg.Transport.DatabaseInsecureTLS); err != nil {
			bad(k.key, err.Error())
		}
	}
}

// CheckDatabaseTransport refuses a database URL whose host is not on this
// machine unless it says sslmode=verify-full (encrypted, certificate and host
// name checked), or insecure is true (DESKDB_DATABASE_INSECURE_TLS=allow).
//
// Local means a Unix socket (a host that starts with "/", or no host at all,
// which libpq reads as the default socket), the name localhost, or a loopback
// address. The test is on the text of the host, never a DNS lookup, so it
// cannot change after the check. Everything else is remote, a compose service
// name such as "postgres" included: the compose files give it a certificate
// and say verify-full. getenv supplies PGHOST and PGSSLMODE as libpq does
// when the URL leaves them out.
func CheckDatabaseTransport(rawURL string, getenv func(string) string, insecure bool) error {
	hosts, mode, err := databaseEndpoint(rawURL, getenv)
	if err != nil {
		return err
	}
	var remote []string
	for _, h := range hosts {
		if !LocalDatabaseHost(h) {
			remote = append(remote, h)
		}
	}
	if len(remote) == 0 || mode == "verify-full" || insecure {
		return nil
	}
	return fmt.Errorf("the database host %s is not on this machine and sslmode is %q: use sslmode=verify-full (and sslrootcert=<CA file>) "+
		"so the connection is encrypted and the server is verified, or set DESKDB_DATABASE_INSECURE_TLS=allow to accept the risk",
		strings.Join(remote, ", "), mode)
}

// LocalDatabaseHost reports whether a database host stays on this machine:
// a socket directory, localhost or a loopback address.
func LocalDatabaseHost(h string) bool {
	if h == "" || strings.HasPrefix(h, "/") || strings.HasPrefix(h, "@") || strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// databaseEndpoint reads the hosts and the sslmode of a postgres:// URL.
func databaseEndpoint(raw string, getenv func(string) string) (hosts []string, mode string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, "", fmt.Errorf("cannot be parsed as a URL")
	}
	q := u.Query()
	list := u.Host
	if h := q.Get("host"); h != "" {
		list = h
	} else if i := strings.LastIndex(list, "@"); i >= 0 {
		list = list[i+1:]
	}
	if list == "" && getenv != nil {
		list = getenv("PGHOST")
	}
	mode = q.Get("sslmode")
	if mode == "" && getenv != nil {
		mode = getenv("PGSSLMODE")
	}
	if mode == "" {
		mode = "prefer"
	}
	for h := range strings.SplitSeq(list, ",") {
		h = strings.TrimSpace(h)
		switch {
		case strings.HasPrefix(h, "["):
			if end := strings.Index(h, "]"); end > 0 {
				h = h[1:end]
			}
		case strings.HasPrefix(h, "/"), strings.Count(h, ":") > 1:
			// a socket path or a bare IPv6 address
		default:
			if i := strings.LastIndex(h, ":"); i >= 0 {
				h = h[:i]
			}
		}
		hosts = append(hosts, h)
	}
	return hosts, mode, nil
}
