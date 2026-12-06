package targets

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestCheckEndpointScheme(t *testing.T) {
	old := resolveHost
	t.Cleanup(func() { resolveHost = old; SetPrivateNetworks(nil) })
	resolveHost = func(_ context.Context, h string) ([]netip.Addr, error) {
		switch h {
		case "nas.lan":
			return []netip.Addr{netip.MustParseAddr("192.168.1.20")}, nil
		case "mixed.lan":
			return []netip.Addr{netip.MustParseAddr("192.168.1.20"), netip.MustParseAddr("203.0.113.9")}, nil
		case "cloud.example.org":
			return []netip.Addr{netip.MustParseAddr("203.0.113.9")}, nil
		}
		return nil, errors.New("no such host")
	}
	SetPrivateNetworks([]netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")})
	cases := []struct {
		url string
		ok  bool
	}{
		{"https://cloud.example.org/dav", true},
		{"https://192.0.2.1:9000", true},
		{"http://cloud.example.org/dav", false},
		{"http://203.0.113.9:9000", false},
		{"http://192.168.1.20:9000", true},
		{"http://192.168.2.20:9000", false},
		{"http://nas.lan/dav", true},
		{"http://mixed.lan/dav", false},
		{"http://unknown.example/dav", false},
		{"http://127.0.0.1:9000", true},
		{"http://[::1]:9000", true},
		{"http://localhost:9000", true},
		{"ftp://nas.lan", false},
	}
	for _, c := range cases {
		u, _ := url.Parse(c.url)
		err := CheckEndpointScheme(u)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok = %v", c.url, err, c.ok)
		}
		if err != nil && c.url[:4] == "http" && !strings.Contains(err.Error(), "https") {
			t.Errorf("%s: the message does not say https: %v", c.url, err)
		}
	}
}

func TestTargetsApplyTheSchemePolicy(t *testing.T) {
	t.Cleanup(func() { SetPrivateNetworks(nil) })
	SetPrivateNetworks(nil)
	if _, err := NewWebDAV(WebDAVConfig{URL: "http://203.0.113.9/dav"}); err == nil {
		t.Error("WebDAV over http to a public host, without a password, was accepted")
	}
	if err := Validate(KindWebDAV, map[string]string{"url": "http://203.0.113.9/dav"}); err == nil {
		t.Error("Validate accepted http for WebDAV")
	}
	if _, err := NewS3(context.Background(), S3Config{Bucket: "b", Endpoint: "http://203.0.113.9:9000"}); err == nil {
		t.Error("S3 over http to a public host was accepted")
	}
	if err := Validate(KindS3, map[string]string{"bucket": "bucket-a", "endpoint": "http://203.0.113.9:9000", "prefix": ""}); err == nil {
		t.Error("Validate accepted an http S3 endpoint")
	}
	SetPrivateNetworks([]netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")})
	if _, err := NewWebDAV(WebDAVConfig{URL: "http://203.0.113.9/dav"}); err != nil {
		t.Errorf("an allow-listed network was refused: %v", err)
	}
	if _, err := NewS3(context.Background(), S3Config{Bucket: "b", Endpoint: "http://203.0.113.9:9000"}); err != nil {
		t.Errorf("an allow-listed S3 endpoint was refused: %v", err)
	}
}
