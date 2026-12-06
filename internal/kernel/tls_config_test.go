package kernel

import (
	"strings"
	"testing"
)

func tlsEnv(extra ...string) []string {
	return append([]string{"DESKDB_DATABASE_URL=postgres://x@localhost/x", "DESKDB_PUBLIC_ORIGIN=https://db.example.org"}, extra...)
}

func TestTLSConfigDefaultsToOff(t *testing.T) {
	cfg, err := FromEnviron(tlsEnv())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TLS.Mode != TLSOff || cfg.TLS.Enabled() || cfg.TLS.Addr != ":8443" {
		t.Errorf("%+v", cfg.TLS)
	}
}

func TestTLSConfigModes(t *testing.T) {
	cfg, err := FromEnviron(tlsEnv("DESKDB_TLS=auto", "DESKDB_TLS_ADDR=0.0.0.0:443", "DESKDB_TLS_EMAIL=a@example.org",
		"DESKDB_TLS_ACME_URL=https://acme-staging-v02.api.letsencrypt.org/directory"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TLS.Mode != TLSAuto || cfg.TLS.Addr != "0.0.0.0:443" || cfg.TLS.Email != "a@example.org" || cfg.TLS.ACMEURL == "" {
		t.Errorf("%+v", cfg.TLS)
	}
	cfg, err = FromEnviron(tlsEnv("DESKDB_TLS=file", "DESKDB_TLS_CERT_FILE=/c.pem", "DESKDB_TLS_KEY_FILE=/k.pem"))
	if err != nil || cfg.TLS.Mode != TLSFile || cfg.TLS.CertFile != "/c.pem" {
		t.Errorf("%+v %v", cfg.TLS, err)
	}
	// File mode may serve an IP address or a single-label host; auto may not.
	if _, err := FromEnviron([]string{"DESKDB_DATABASE_URL=postgres://x@localhost/x", "DESKDB_PUBLIC_ORIGIN=https://10.0.0.5",
		"DESKDB_TLS=file", "DESKDB_TLS_CERT_FILE=/c", "DESKDB_TLS_KEY_FILE=/k"}); err != nil {
		t.Errorf("file mode with an IP origin: %v", err)
	}
}

func TestTLSConfigErrors(t *testing.T) {
	cases := []struct {
		env  []string
		want string
	}{
		{tlsEnv("DESKDB_TLS=yes"), "DESKDB_TLS"},
		{tlsEnv("DESKDB_TLS_ADDR=nonsense"), "DESKDB_TLS_ADDR"},
		{tlsEnv("DESKDB_TLS_ADDR=:99999"), "DESKDB_TLS_ADDR"},
		{tlsEnv("DESKDB_TLS_ACME_URL=http://insecure"), "DESKDB_TLS_ACME_URL"},
		{tlsEnv("DESKDB_TLS=file"), "DESKDB_TLS_CERT_FILE"},
		{[]string{"DESKDB_DATABASE_URL=postgres://x@localhost/x", "DESKDB_PUBLIC_ORIGIN=http://db.example.org", "DESKDB_TLS=auto"}, "https origin"},
		{[]string{"DESKDB_DATABASE_URL=postgres://x@localhost/x", "DESKDB_PUBLIC_ORIGIN=https://localhost", "DESKDB_TLS=auto"}, "public DNS host"},
		{[]string{"DESKDB_DATABASE_URL=postgres://x@localhost/x", "DESKDB_PUBLIC_ORIGIN=https://192.0.2.1", "DESKDB_TLS=auto"}, "public DNS host"},
	}
	for _, c := range cases {
		_, err := FromEnviron(c.env)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: err = %v, want mention of %q", c.env[len(c.env)-1], err, c.want)
		}
	}
}
