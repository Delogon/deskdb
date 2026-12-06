package auditchain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db"
)

// Signer is the hook of M5-S15: it signs the anchors and the pruning markers
// and checks the signatures again, so that rewriting them takes the signing
// key. Nothing implements it yet; Chain works without one and leaves the
// signature columns empty.
type Signer interface {
	// Algorithm names the signature, such as "ed25519"; it is stored with it.
	Algorithm() string
	// Sign signs a payload (see anchorPayload and prunePayload).
	Sign(ctx context.Context, payload []byte) ([]byte, error)
	// Verify returns an error when the signature is not valid for the payload.
	Verify(ctx context.Context, payload, signature []byte) error
}

// Noticer tells the configured alert channels something that is no alarm:
// alerts.Store.Notice.
type Noticer interface {
	Notice(ctx context.Context, key string, args map[string]any) error
}

// KeyAnchor is the alert key of the daily anchor notice.
const KeyAnchor = "audit.anchor"

// Options are what New needs. Only Pool is required.
type Options struct {
	Pool *pgxpool.Pool
	// OwnerURL is the owner connection (DESKDB_OWNER_DATABASE_URL). Retention
	// and the signatures of anchors and markers run on it: the runtime role
	// may not call deskdb.audit_prune or deskdb.audit_set_signature (migration
	// 0054). When it is empty they run on Pool, which works only in a
	// single-role setup (see docs/AUDIT.md, "Retention").
	OwnerURL string
	// Retention is the configured DESKDB_AUDIT_RETENTION (zero keeps events
	// forever), and RetentionKnown says whether it is known. Verify then
	// reports a pruning marker that cut away more than the retention allows.
	Retention      time.Duration
	RetentionKnown bool
	Notices        Noticer
	Signer         Signer
	Log            *slog.Logger
	Now            func() time.Time
}

// Chain is the audit chain of one instance.
type Chain struct {
	pool     *pgxpool.Pool
	ownerURL string
	keep     time.Duration
	keepSet  bool
	notices  Noticer
	log      *slog.Logger
	now      func() time.Time

	mu     sync.Mutex
	signer Signer

	verifying sync.Mutex
}

// New creates the chain.
func New(o Options) *Chain {
	c := &Chain{pool: o.Pool, ownerURL: o.OwnerURL, keep: o.Retention, keepSet: o.RetentionKnown, notices: o.Notices, signer: o.Signer, log: o.Log, now: o.Now}
	if c.log == nil {
		c.log = slog.Default()
	}
	if c.now == nil {
		c.now = time.Now
	}
	return c
}

// SetSigner installs the signer of M5-S15. Call it while the app is built.
func (c *Chain) SetSigner(s Signer) {
	c.mu.Lock()
	c.signer = s
	c.mu.Unlock()
}

func (c *Chain) signerNow() Signer {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.signer
}

// Querier is a pool or a transaction.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Head is the newest chained row.
type Head struct {
	Seq  int64
	Hash []byte
	// Rows is how many audit rows are stored.
	Rows int64
	// Pending is how many of them wait for the backfill.
	Pending int64
}

// ReadHead reads the head of the chain. It is the anchor of a backup, so it
// takes no lock: in the snapshot of a backup it is the head at that time. ok is
// false while no row is chained.
func ReadHead(ctx context.Context, q Querier) (h Head, ok bool, err error) {
	// A backup made before migration 0051 (the upgrade's own) has no chain yet.
	var chained bool
	if err = q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'deskdb.audit_events'::regclass AND attname = 'seq' AND NOT attisdropped)`).Scan(&chained); err != nil || !chained {
		if err != nil {
			err = fmt.Errorf("auditchain: read the head: %w", err)
		}
		return h, false, err
	}
	err = q.QueryRow(ctx, `
		SELECT COALESCE((SELECT seq FROM deskdb.audit_events WHERE seq IS NOT NULL ORDER BY seq DESC LIMIT 1), 0),
		       (SELECT hash FROM deskdb.audit_events WHERE seq IS NOT NULL ORDER BY seq DESC LIMIT 1),
		       (SELECT count(*) FROM deskdb.audit_events),
		       (SELECT count(*) FROM deskdb.audit_events WHERE seq IS NULL)`).Scan(&h.Seq, &h.Hash, &h.Rows, &h.Pending)
	if err != nil {
		return h, false, fmt.Errorf("auditchain: read the head: %w", err)
	}
	return h, h.Seq > 0, nil
}

// Anchor is a row of deskdb.audit_anchors.
type Anchor struct {
	ID           int64     `json:"id"`
	At           time.Time `json:"at"`
	HeadSeq      int64     `json:"headSeq"`
	HeadHash     string    `json:"headHash" doc:"Hex SHA-256 of the newest chained row."`
	Rows         int64     `json:"rows" doc:"How many audit rows were stored."`
	Signature    string    `json:"signature,omitempty" doc:"Hex signature, once the signer of the instance has made one."`
	SignatureAlg string    `json:"signatureAlg,omitempty"`
}

// Anchor writes the anchor of the day (deskdb.audit_anchor_now), signs it when
// a signer is installed and tells the alert channels. It returns nil while the
// chain is empty.
func (c *Chain) Anchor(ctx context.Context) (*Anchor, error) {
	var a Anchor
	var head []byte
	err := c.pool.QueryRow(ctx, `SELECT id, anchored_at, head_seq, head_hash, row_count FROM deskdb.audit_anchor_now() WHERE id IS NOT NULL`).
		Scan(&a.ID, &a.At, &a.HeadSeq, &head, &a.Rows)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auditchain: anchor: %w", err)
	}
	a.HeadHash = Hex(head)
	if err := c.SignPending(ctx); err != nil {
		c.log.Warn("the audit anchor could not be signed", "error", err)
	}
	if c.notices != nil {
		if err := c.notices.Notice(ctx, KeyAnchor, map[string]any{
			"head": a.HeadHash, "seq": a.HeadSeq, "rows": a.Rows, "at": a.At.UTC().Format(time.RFC3339),
		}); err != nil {
			// A channel that is down must not fail the anchor: it is stored.
			c.log.Warn("the audit anchor was not announced", "error", err)
		}
	}
	return &a, nil
}

// SignPending signs the anchors and pruning markers that have no signature
// yet. It does nothing without a signer.
func (c *Chain) SignPending(ctx context.Context) error {
	s := c.signerNow()
	if s == nil {
		return nil
	}
	rows, err := c.pool.Query(ctx, `
		SELECT 'anchor', id, head_seq, head_hash, row_count, anchored_at FROM deskdb.audit_anchors WHERE signature IS NULL
		UNION ALL
		SELECT 'prune', id, through_seq, last_hash, rows_pruned, cutoff FROM deskdb.audit_prunes WHERE signature IS NULL
		ORDER BY 1, 2`)
	if err != nil {
		return fmt.Errorf("auditchain: list unsigned: %w", err)
	}
	type item struct {
		kind    string
		id, seq int64
		hash    []byte
		n       int64
		at      time.Time
	}
	var todo []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.kind, &it.id, &it.seq, &it.hash, &it.n, &it.at); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// The signature is the owner's to store (migration 0054).
	w, release, err := c.writer(ctx)
	if err != nil {
		return err
	}
	defer release()
	for _, it := range todo {
		payload := anchorPayload(it.seq, it.hash, it.n, it.at)
		if it.kind == "prune" {
			payload = prunePayload(it.seq, it.hash, it.n, it.at)
		}
		sig, err := s.Sign(ctx, payload)
		if err != nil {
			return fmt.Errorf("auditchain: sign the %s %d: %w", it.kind, it.id, err)
		}
		var stored bool
		if err := w.QueryRow(ctx, `SELECT deskdb.audit_set_signature($1, $2, $3, $4)`, it.kind, it.id, sig, s.Algorithm()).Scan(&stored); err != nil {
			return fmt.Errorf("auditchain: store the signature of the %s %d: %w", it.kind, it.id, err)
		}
	}
	return nil
}

// Backfill chains the rows that were stored before the chain existed, a batch
// at a time, and returns how many it chained. It stops when none are left or
// the context ends.
func (c *Chain) Backfill(ctx context.Context) (int64, error) {
	var total int64
	for {
		var n int
		if err := c.pool.QueryRow(ctx, `SELECT deskdb.audit_backfill($1)`, backfillBatch).Scan(&n); err != nil {
			return total, fmt.Errorf("auditchain: backfill: %w", err)
		}
		total += int64(n)
		if n < backfillBatch {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

const backfillBatch = 5000

// PruneBefore removes the oldest events, those older than cutoff, in batches,
// on the connection that fits: the owner's when the server has one, else the
// pool's own (which the runtime role may use only without the three roles).
// It returns how many events it removed.
func (c *Chain) PruneBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	q, release, err := c.writer(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	n, err := PruneBatches(ctx, q, cutoff)
	if err == nil && n > 0 {
		if serr := c.SignPending(ctx); serr != nil {
			c.log.Warn("the pruning marker could not be signed", "error", serr)
		}
	}
	return n, err
}

// EffectiveRetention is how long the instance keeps audit events: the
// configured keep, or zero (forever) for an instance upgraded with events in
// its log until DESKDB_AUDIT_RETENTION is set. legacy is true in that case.
func EffectiveRetention(ctx context.Context, q Querier, keep time.Duration, set bool) (effective time.Duration, legacy bool, err error) {
	if set {
		return keep, false, nil
	}
	if err := q.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.instance_flags WHERE name = 'audit_keep_until_configured')`).Scan(&legacy); err != nil {
		return 0, false, fmt.Errorf("auditchain: read instance flags: %w", err)
	}
	if legacy {
		return 0, true, nil
	}
	return keep, false, nil
}

// writer returns the connection for what only the owner may do: the owner's
// when the server has one, else the pool's own.
func (c *Chain) writer(ctx context.Context) (Querier, func(), error) {
	if c.ownerURL == "" {
		return c.pool, func() {}, nil
	}
	owner, err := db.Open(ctx, c.ownerURL, 1)
	if err != nil {
		return nil, nil, fmt.Errorf("auditchain: connect as the owner: %w", err)
	}
	return owner, owner.Close, nil
}

// PruneBatches calls deskdb.audit_prune until nothing older than cutoff is
// left.
func PruneBatches(ctx context.Context, q Querier, cutoff time.Time) (int64, error) {
	var total int64
	for {
		var n int64
		if err := q.QueryRow(ctx, `SELECT deskdb.audit_prune($1, $2)`, cutoff, PruneBatch).Scan(&n); err != nil {
			return total, fmt.Errorf("auditchain: prune: %w", err)
		}
		total += n
		if n < PruneBatch {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

// PruneBatch bounds how many events one call removes, so pruning a long log
// never holds a long lock or a large transaction.
const PruneBatch = 10_000
