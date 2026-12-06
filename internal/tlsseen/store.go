package tlsseen

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"sync"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DB is a pool.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// PGStore keeps observations in deskdb.tls_seen.
type PGStore struct{ DB DB }

// Save implements Store.
func (s PGStore) Save(ctx context.Context, o Observation, refused bool) error {
	var err error
	if refused {
		_, err = s.DB.Exec(ctx, `
			INSERT INTO deskdb.tls_seen (class, destination, transport, group_name, hybrid, tls_version, first_seen, last_seen, refused_at, refused_group)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7, $8, $9)
			ON CONFLICT (class, destination) DO UPDATE SET refused_at = EXCLUDED.refused_at, refused_group = EXCLUDED.refused_group`,
			o.Class, o.Destination, o.Transport, nullIfEmpty(o.Group), o.Hybrid, nullIfEmpty(o.TLSVersion), o.FirstSeen, o.RefusedAt, nullIfEmpty(o.RefusedGroup))
	} else {
		_, err = s.DB.Exec(ctx, `
			INSERT INTO deskdb.tls_seen (class, destination, transport, group_name, hybrid, tls_version, first_seen, last_seen)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (class, destination) DO UPDATE SET transport = EXCLUDED.transport, group_name = EXCLUDED.group_name,
				hybrid = EXCLUDED.hybrid, tls_version = EXCLUDED.tls_version, last_seen = EXCLUDED.last_seen`,
			o.Class, o.Destination, o.Transport, nullIfEmpty(o.Group), o.Hybrid, nullIfEmpty(o.TLSVersion), o.FirstSeen, o.LastSeen)
	}
	if err != nil {
		return fmt.Errorf("tlsseen: save: %w", err)
	}
	return nil
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Load reads what is stored, ordered by class and destination.
func Load(ctx context.Context, db DB) ([]Observation, error) {
	rows, err := db.Query(ctx, `
		SELECT class, destination, transport, COALESCE(group_name, ''), hybrid, COALESCE(tls_version, ''),
		       first_seen, last_seen, refused_at, COALESCE(refused_group, '')
		FROM deskdb.tls_seen ORDER BY class, destination`)
	if err != nil {
		return nil, fmt.Errorf("tlsseen: load: %w", err)
	}
	defer rows.Close()
	var out []Observation
	for rows.Next() {
		var o Observation
		if err := rows.Scan(&o.Class, &o.Destination, &o.Transport, &o.Group, &o.Hybrid, &o.TLSVersion,
			&o.FirstSeen, &o.LastSeen, &o.RefusedAt, &o.RefusedGroup); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// Forget removes what is stored for a destination that is no longer used.
func Forget(ctx context.Context, db DB, class, dest string) error {
	_, err := db.Exec(ctx, `DELETE FROM deskdb.tls_seen WHERE class = $1 AND destination = $2`, class, dest)
	return err
}

// Merged combines what is stored with what this process saw (which is newer).
func (r *Recorder) Merged(stored []Observation) []Observation {
	byKey := map[string]Observation{}
	for _, o := range stored {
		byKey[o.Class+"\x00"+o.Destination] = o
	}
	for _, o := range r.Snapshot() {
		k := o.Class + "\x00" + o.Destination
		if old, ok := byKey[k]; ok {
			if !old.FirstSeen.IsZero() && old.FirstSeen.Before(o.FirstSeen) {
				o.FirstSeen = old.FirstSeen
			}
			if o.RefusedAt == nil {
				o.RefusedAt, o.RefusedGroup = old.RefusedAt, old.RefusedGroup
			}
		}
		byKey[k] = o
	}
	out := make([]Observation, 0, len(byKey))
	for _, o := range byKey {
		out = append(out, o)
	}
	sortObservations(out)
	return out
}

func sortObservations(o []Observation) {
	order := map[string]int{}
	for i, c := range Classes {
		order[c] = i
	}
	for i := 1; i < len(o); i++ {
		for j := i; j > 0 && less(order, o[j], o[j-1]); j-- {
			o[j], o[j-1] = o[j-1], o[j]
		}
	}
}

func less(order map[string]int, a, b Observation) bool {
	if order[a.Class] != order[b.Class] {
		return order[a.Class] < order[b.Class]
	}
	return a.Destination < b.Destination
}

// Capture remembers the key exchange group of the connection an HTTP request
// used, for the delivery log. Use Trace to make one.
type Capture struct {
	mu             sync.Mutex
	group, version string
	hybrid         bool
	set            bool
}

// Trace returns a context whose requests report their connection to the
// capture, including connections that were reused.
func Trace(ctx context.Context) (context.Context, *Capture) {
	c := &Capture{}
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(i httptrace.GotConnInfo) {
			if tc, ok := i.Conn.(*tls.Conn); ok {
				cs := tc.ConnectionState()
				if !resumedUnknown(cs) {
					c.mu.Lock()
					defer c.mu.Unlock()
					c.group, c.hybrid = Group(cs)
					c.version, c.set = tls.VersionName(cs.Version), true
				}
			}
		},
	}), c
}

// Group is the group of the connection, or "" when it was not TLS (or the
// request never got a connection).
func (c *Capture) Group() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.set {
		return ""
	}
	return c.group
}

// AWSClient is the HTTP client of the AWS SDK (S3 for backups and
// attachments) with its handshakes recorded under class.
func AWSClient(class string) *awshttp.BuildableClient {
	return awshttp.NewBuildableClient().WithTransportOptions(func(t *http.Transport) { Transport(class, t) })
}

// Transport makes the transport report its handshakes under class. HTTP/2
// stays on for a transport that had it.
func Transport(class string, t *http.Transport) {
	t.TLSClientConfig = Default.Config(class, t.TLSClientConfig)
	t.ForceAttemptHTTP2 = true
}
