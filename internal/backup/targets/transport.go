package targets

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// M5-S14: transport security of remote targets. An S3 or WebDAV endpoint is
// https. Plain http is accepted only for a host that is loopback or on the
// operator's allow-list of private networks (DESKDB_OUTBOUND_ALLOWED_NETWORKS),
// that is for a MinIO or Nextcloud on the same machine or LAN.

var privateNetworks atomic.Pointer[[]netip.Prefix]

// SetPrivateNetworks sets the allow-list that admits plain http endpoints.
// The server calls it once at start with the outbound allow-list.
func SetPrivateNetworks(p []netip.Prefix) {
	cp := append([]netip.Prefix(nil), p...)
	privateNetworks.Store(&cp)
}

// resolveHost is replaced by tests.
var resolveHost = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// CheckEndpointScheme refuses an endpoint URL that is not https, unless its
// host is loopback or every address it resolves to is in the allow-list.
// It looks at the scheme and host only; the caller checks the rest.
func CheckEndpointScheme(u *url.URL) error {
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
	default:
		return errors.New("must be an HTTP or HTTPS URL")
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if addrs, err = resolveHost(ctx, host); err != nil || len(addrs) == 0 {
			return fmt.Errorf("must be https: %s does not resolve, so it cannot be shown to be on a private network from the allow-list", host)
		}
	}
	for _, a := range addrs {
		if !permittedPlain(a.Unmap()) {
			return fmt.Errorf("must be https: %s is not loopback and not in DESKDB_OUTBOUND_ALLOWED_NETWORKS, so data and credentials would cross the network unencrypted", host)
		}
	}
	return nil
}

func permittedPlain(a netip.Addr) bool {
	if a.IsLoopback() {
		return true
	}
	if p := privateNetworks.Load(); p != nil {
		for _, n := range *p {
			if n.Contains(a) {
				return true
			}
		}
	}
	return false
}
