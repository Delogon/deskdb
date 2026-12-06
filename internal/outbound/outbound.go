// Package outbound is how the server calls URLs that users choose. Webhooks
// and automations use its client, so each of them gets the same protection
// against server-side request forgery (ARCHITECTURE.md §6). Sign-in providers
// are set by the operator and use their own client (docs/SSO.md):
//
//   - The host is resolved once, and every address it resolves to must be
//     public. Private, loopback, link-local, cloud metadata and other special
//     addresses are refused unless the configured allow-list admits them.
//   - The connection goes to the address that was checked, never to a second
//     lookup of the name, so DNS rebinding cannot swap in another address.
//   - Only ports 80, 443 and 1024 to 65535 are reachable.
//   - Redirects are not followed: the caller receives the 3xx response.
//   - Every call has a time limit, and a response body is cut off with
//     ErrResponseTooLarge once it passes the size limit.
//   - Proxy settings from the environment are ignored, because a proxy would
//     make the connection to an address this package never checked.
//
// The package never logs. Its errors name the host, never the full URL, its
// credentials or a response body.
package outbound

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Delogon/deskdb/internal/tlsseen"
)

// Defaults for Config fields left at zero.
const (
	DefaultTimeout          = 15 * time.Second
	DefaultMaxResponseBytes = 5 << 20
)

// ErrBlocked is returned when a host resolves to an address the client may not
// reach. Callers can show it to the user who configured the URL.
var ErrBlocked = errors.New("outbound: address is not allowed")

// ErrSelf is returned for a call to one of the hosts in Config.Refuse, which
// are the server's own: an automation or a webhook that calls the server
// that runs it can start itself over and over.
var ErrSelf = fmt.Errorf("%w: the server's own address", ErrBlocked)

// ErrPort is returned when a call goes to a port the client does not use:
// only 80, 443 and the ports from 1024 up are reachable, so a URL cannot be
// used to probe mail, database or admin services on the well-known ports.
var ErrPort = errors.New("outbound: port is not allowed")

// PortAllowed reports whether a call may go to the port, given as text.
func PortAllowed(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && (n == 80 || n == 443 || (n >= 1024 && n <= 65535))
}

// ErrResponseTooLarge is returned while reading a response body that is
// larger than the configured limit.
var ErrResponseTooLarge = errors.New("outbound: response is too large")

// Resolver looks up the addresses of a host. *net.Resolver satisfies it; tests
// pass their own.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Config sets up a Client. The zero value is usable and admits only public
// addresses.
type Config struct {
	// Allow admits addresses that would otherwise be refused, for home labs
	// that call services on their own network.
	Allow []netip.Prefix
	// Timeout bounds a whole call, from dialling to reading the last byte of
	// the body. Zero means DefaultTimeout.
	Timeout time.Duration
	// MaxResponseBytes bounds a response body. Zero means
	// DefaultMaxResponseBytes.
	MaxResponseBytes int64
	// Resolver replaces the system resolver. Nil means net.DefaultResolver.
	Resolver Resolver
	// Refuse lists host names the client never calls, such as the server's
	// own public host, so that what it sends cannot come straight back in.
	Refuse []string
	// DialTimeout bounds connecting and the TLS handshake. Zero means a
	// third of Timeout.
	DialTimeout time.Duration
	// TLSClass names the kind of destination for tlsseen (M5-S15): every TLS
	// handshake of the client is recorded under it, and the class's
	// require-hybrid policy applies. Empty records nothing.
	TLSClass string
}

// Client is an *http.Client that only reaches permitted addresses.
type Client struct {
	*http.Client
	guard *guard
	cfg   Config

	mu      sync.Mutex
	classes map[string]*Client
}

// ForClass returns a client with the same limits whose TLS handshakes are
// recorded under class (see tlsseen) and subject to its policy. The same
// class returns the same client; a nil client returns nil. It keeps its own
// connections, so the classes do not share a pool.
func (c *Client) ForClass(class string) *Client {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if d, ok := c.classes[class]; ok {
		return d
	}
	cfg := c.cfg
	cfg.TLSClass = class
	d := New(cfg)
	if c.classes == nil {
		c.classes = map[string]*Client{}
	}
	c.classes[class] = d
	return d
}

// New returns a client for the configuration.
func New(cfg Config) *Client {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = cfg.Timeout / 3
	}
	var resolver Resolver = net.DefaultResolver
	if cfg.Resolver != nil {
		resolver = cfg.Resolver
	}
	g := &guard{allow: cfg.Allow, resolver: resolver, dialer: &net.Dialer{Timeout: cfg.DialTimeout}}
	for _, h := range cfg.Refuse {
		if h = strings.ToLower(strings.TrimSuffix(h, ".")); h != "" {
			g.refuse = append(g.refuse, h)
		}
	}

	transport := &http.Transport{
		Proxy:                  nil,
		DialContext:            g.dialContext,
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    cfg.DialTimeout,
		ResponseHeaderTimeout:  cfg.Timeout,
		ExpectContinueTimeout:  time.Second,
		MaxIdleConns:           16,
		MaxIdleConnsPerHost:    2,
		IdleConnTimeout:        60 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	}
	if cfg.TLSClass != "" {
		transport.TLSClientConfig = tlsseen.Config(cfg.TLSClass, nil)
	}
	return &Client{
		guard: g, cfg: cfg,
		Client: &http.Client{
			Transport: &limitTransport{next: transport, max: cfg.MaxResponseBytes},
			Timeout:   cfg.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// CheckHost resolves a host the way a call would and reports whether the
// client may reach it. Use it to reject a URL when it is saved, so the user
// learns about the problem then rather than on the first delivery. A call
// checks again, because the answer can change.
func (c *Client) CheckHost(ctx context.Context, host string) error {
	_, err := c.guard.resolve(ctx, host)
	return err
}

// Close drops idle connections.
func (c *Client) Close() {
	c.CloseIdleConnections()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, d := range c.classes {
		d.CloseIdleConnections()
	}
}

type guard struct {
	allow    []netip.Prefix
	refuse   []string
	resolver Resolver
	dialer   *net.Dialer
}

func (g *guard) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if !PortAllowed(port) {
		return nil, fmt.Errorf("%w: %s", ErrPort, port)
	}
	ips, err := g.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, ip := range ips {
		// The validated address is dialled directly; the name is not looked
		// up again.
		conn, err := g.dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// resolve returns the addresses of host, or ErrBlocked when any of them is not
// permitted. Refusing the whole name, rather than skipping the bad addresses,
// keeps a name that mixes public and private answers from reaching the
// private one on a retry.
func (g *guard) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	host = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSuffix(host, "]"), "["), ".")
	if host == "" {
		return nil, fmt.Errorf("%w: empty host", ErrBlocked)
	}
	if slices.Contains(g.refuse, strings.ToLower(host)) {
		return nil, fmt.Errorf("%w: %s", ErrSelf, host)
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return nil, fmt.Errorf("%w: %s", ErrBlocked, host)
		}
		ips = []netip.Addr{ip}
	} else {
		ips, err = g.resolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, fmt.Errorf("outbound: resolve %s: %w", host, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("outbound: resolve %s: no addresses", host)
		}
	}
	for i, ip := range ips {
		ip = ip.Unmap().WithZone("")
		ips[i] = ip
		if !g.permitted(ip) {
			return nil, fmt.Errorf("%w: %s resolves to %s", ErrBlocked, host, ip)
		}
	}
	return ips, nil
}

func (g *guard) permitted(ip netip.Addr) bool {
	if !ip.IsValid() || ip.IsUnspecified() {
		return false
	}
	for _, p := range g.allow {
		if p.Contains(ip) {
			return true
		}
	}
	return Public(ip)
}

// special lists the ranges that are not reachable public unicast addresses
// beyond what the netip predicates already cover.
var special = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this" network
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT, also Alibaba's metadata service
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, and broadcast
	netip.MustParsePrefix("::/96"),           // IPv4-compatible, deprecated
	netip.MustParsePrefix("100::/64"),        // discard
	netip.MustParsePrefix("2001::/23"),       // IETF protocol assignments, including Teredo
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("fec0::/10"),       // site-local, deprecated
}

// Embedded IPv4 addresses inside IPv6 translation prefixes are judged by the
// IPv4 address they carry.
var (
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	nat64Loc  = netip.MustParsePrefix("64:ff9b:1::/48")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

// Public reports whether ip is a public unicast address: not private,
// loopback, link-local (which holds the 169.254.169.254 metadata service),
// multicast, unique-local (which holds fd00:ec2::254) or otherwise reserved.
func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return false
		}
	}
	if ip.Is6() {
		b := ip.As16()
		switch {
		case nat64.Contains(ip):
			return Public(netip.AddrFrom4([4]byte(b[12:16])))
		case nat64Loc.Contains(ip):
			return false
		case sixToFour.Contains(ip):
			return Public(netip.AddrFrom4([4]byte(b[2:6])))
		}
	}
	return true
}

// limitTransport cuts every response body off at max bytes.
type limitTransport struct {
	next http.RoundTripper
	max  int64
}

func (t *limitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return nil, fmt.Errorf("outbound: scheme %q is not allowed", req.URL.Scheme)
	}
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.ContentLength > t.max {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%w: %d bytes declared, the limit is %d", ErrResponseTooLarge, resp.ContentLength, t.max)
	}
	resp.Body = &limitedBody{rc: resp.Body, left: t.max}
	return resp, nil
}

// CloseIdleConnections lets http.Client.CloseIdleConnections (and so Close)
// reach the transport underneath.
func (t *limitTransport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

type limitedBody struct {
	rc   io.ReadCloser
	left int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left < 0 {
		return 0, ErrResponseTooLarge
	}
	// Read one byte past the limit to tell "exactly the limit" from "more".
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1]
	}
	n, err := b.rc.Read(p)
	b.left -= int64(n)
	if b.left < 0 {
		return n + int(b.left), ErrResponseTooLarge
	}
	return n, err
}

func (b *limitedBody) Close() error { return b.rc.Close() }
