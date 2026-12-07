package auditchain

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
)

// Status is the outcome of a check.
type Status string

// The outcomes. Pending is a chain that is valid as far as it was chained,
// with rows still waiting for the backfill job (large installs after the
// upgrade); it is not a failure.
const (
	StatusOK      Status = "ok"
	StatusPending Status = "pending"
	StatusBroken  Status = "broken"
)

// Codes name why a row is the first broken one. The web app and the command
// turn them into sentences.
const (
	CodeContentChanged = "content_changed" // the row's content does not match its hash: it was edited
	CodeLinkBroken     = "link_broken"     // the row does not continue the one before it: rows were reordered or swapped
	CodeGap            = "gap"             // rows between this one and the one before were removed
	CodeStartMissing   = "start_missing"   // the oldest rows were removed without a pruning marker
	CodeHashMissing    = "hash_missing"    // a row lost its hash after the backfill passed it
	CodeAnchorMismatch = "anchor_mismatch" // the row at an anchor's position is not the one the anchor recorded
	CodeTailMissing    = "tail_missing"    // the newest rows an anchor recorded are gone
	CodeBadSignature   = "bad_signature"   // a signature of an anchor or marker is not valid
	CodeMarkerMismatch = "marker_mismatch" // a pruning marker does not match the row it stands for
)

// Broken names the first broken row.
type Broken struct {
	// Seq is the position in the chain, and ID the row's id; either is zero
	// when the row is gone (a tail cut off) and Seq then names where it
	// should be.
	Seq    int64  `json:"seq"`
	ID     int64  `json:"id,omitempty"`
	Code   string `json:"code" enum:"content_changed,link_broken,gap,start_missing,hash_missing,anchor_mismatch,tail_missing,bad_signature,marker_mismatch"`
	Detail string `json:"detail" doc:"The reason in English."`
}

// Verification is what a check found.
type Verification struct {
	Status          Status    `json:"status" enum:"ok,pending,broken"`
	CheckedAt       time.Time `json:"checkedAt"`
	RowsChecked     int64     `json:"rowsChecked"`
	PendingRows     int64     `json:"pendingRows" doc:"Rows waiting for the backfill job; they are not checked yet."`
	FirstSeq        int64     `json:"firstSeq" doc:"The position of the oldest row left (after pruning)."`
	HeadSeq         int64     `json:"headSeq"`
	HeadHash        string    `json:"headHash,omitempty"`
	AnchorsChecked  int       `json:"anchorsChecked"`
	PruneMarkers    int       `json:"pruneMarkers"`
	UnsignedAnchors int       `json:"unsignedAnchors" doc:"Anchors without a signature (all of them until the instance signs)."`
	Broken          *Broken   `json:"broken,omitempty"`
}

// ErrBusy is returned when a check is already running.
var ErrBusy = errors.New("a check of the audit log is already running")

type anchorRow struct {
	id      int64
	seq     int64
	hash    []byte
	rows    int64
	at      time.Time
	sig     []byte
	sigAlgo *string
}

type markerRow struct {
	id       int64
	prunedAt time.Time
	through  int64
	hash     []byte
	rows     int64
	cutoff   time.Time
	sig      []byte
}

// Verify checks the whole chain in one snapshot: every row's hash and link, the
// gap-free positions, the pruning markers, the anchors, and the signatures when
// a signer is installed. It returns the first broken row it finds, or the
// counts of a valid chain. Only one check runs at a time.
func (c *Chain) Verify(ctx context.Context) (*Verification, error) {
	if !c.verifying.TryLock() {
		return nil, ErrBusy
	}
	defer c.verifying.Unlock()

	tx, err := c.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("auditchain: verify: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// A long check must not be cut short by the database-wide default.
	if err := db.SetLocalTimeouts(ctx, tx, 0, db.KeepTimeout); err != nil {
		return nil, fmt.Errorf("auditchain: verify: %w", err)
	}
	res := &Verification{CheckedAt: c.now().UTC()}

	anchors, err := readAnchors(ctx, tx)
	if err != nil {
		return nil, err
	}
	markers, err := readMarkers(ctx, tx)
	if err != nil {
		return nil, err
	}
	res.PruneMarkers = len(markers)
	signer := c.signerNow()

	// A marker may cut away only what the configured retention allows (the
	// job never prunes more); anything else was made by hand.
	if c.keepSet {
		for _, m := range markers {
			if c.keep <= 0 || m.cutoff.After(m.prunedAt.Add(-c.keep)) {
				res.broken(&Broken{Seq: m.through, Code: CodeMarkerMismatch,
					Detail: c.tooEarlyDetail(m)})
				return res, nil
			}
		}
	}

	// Signatures first: a forged marker or anchor taints what follows.
	for _, m := range markers {
		if signer != nil && m.sig != nil {
			if err := signer.Verify(ctx, prunePayload(m.through, m.hash, m.rows, m.cutoff), m.sig); err != nil {
				res.broken(&Broken{Seq: m.through, Code: CodeBadSignature,
					Detail: fmt.Sprintf("The signature of the pruning marker %d is not valid: %v.", m.id, err)})
				return res, nil
			}
		}
	}
	bySeq := map[int64][]anchorRow{}
	for _, a := range anchors {
		bySeq[a.seq] = append(bySeq[a.seq], a)
		if a.sig == nil {
			res.UnsignedAnchors++
		} else if signer != nil {
			if err := signer.Verify(ctx, anchorPayload(a.seq, a.hash, a.rows, a.at), a.sig); err != nil {
				res.broken(&Broken{Seq: a.seq, Code: CodeBadSignature,
					Detail: fmt.Sprintf("The signature of the anchor %d is not valid: %v.", a.id, err)})
				return res, nil
			}
		}
	}
	markerAt := map[int64]markerRow{}
	for _, m := range markers {
		markerAt[m.through] = m
	}

	rows, err := tx.Query(ctx, `
		SELECT seq, id, (extract(epoch FROM created_at) * 1000000)::bigint, workspace_id::text, actor_id::text,
		       action, object_type, object_id, ip, user_agent, details::text, prev_hash, hash
		FROM deskdb.audit_events WHERE seq IS NOT NULL ORDER BY seq`)
	if err != nil {
		return nil, fmt.Errorf("auditchain: verify: %w", err)
	}
	defer rows.Close()

	var (
		prevSeq  int64
		prevHash []byte
		first    = true
	)
	for rows.Next() {
		var r Row
		var stored, link []byte
		if err := rows.Scan(&r.Seq, &r.ID, &r.CreatedAtUS, &r.WorkspaceID, &r.ActorID, &r.Action, &r.ObjectType,
			&r.ObjectID, &r.IP, &r.UserAgent, &r.Details, &link, &stored); err != nil {
			return nil, fmt.Errorf("auditchain: verify: %w", err)
		}
		bad := func(code, detail string) (*Verification, error) {
			res.broken(&Broken{Seq: r.Seq, ID: r.ID, Code: code, Detail: detail})
			return res, nil
		}
		if first {
			res.FirstSeq = r.Seq
			switch {
			case r.Seq == 1:
				prevHash = Genesis
			case markerAt[r.Seq-1].through == r.Seq-1 && r.Seq > 1:
				prevHash = markerAt[r.Seq-1].hash
			default:
				return bad(CodeStartMissing, fmt.Sprintf("The log starts at position %d, and no pruning marker explains why the oldest rows are gone.", r.Seq))
			}
			first = false
		} else if r.Seq != prevSeq+1 {
			return bad(CodeGap, fmt.Sprintf("Rows %d to %d are missing before this row.", prevSeq+1, r.Seq-1))
		}
		if !bytes.Equal(link, prevHash) {
			return bad(CodeLinkBroken, "This row does not continue the row before it: rows were swapped, reordered or replaced.")
		}
		if want := RowHash(prevHash, r); !bytes.Equal(want, stored) {
			return bad(CodeContentChanged, "The content of this row does not match its hash: it was changed after it was written.")
		}
		for _, a := range bySeq[r.Seq] {
			res.AnchorsChecked++
			if !bytes.Equal(a.hash, stored) {
				return bad(CodeAnchorMismatch, fmt.Sprintf("The anchor %d of %s recorded another row at this position.", a.id, a.at.UTC().Format(time.RFC3339)))
			}
		}
		if m, ok := markerAt[r.Seq-1]; ok && !bytes.Equal(m.hash, link) {
			return bad(CodeMarkerMismatch, fmt.Sprintf("The pruning marker %d does not match the row before this one.", m.id))
		}
		prevSeq, prevHash = r.Seq, stored
		res.RowsChecked++
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("auditchain: verify: %w", err)
	}
	rows.Close()

	// What the anchors saw beyond the scan, or before it.
	res.HeadSeq, res.HeadHash = prevSeq, Hex(prevHash)
	if first { // no chained row at all
		res.HeadSeq, res.HeadHash = 0, ""
		if m := lastMarker(markers); m != nil {
			res.HeadSeq, res.HeadHash = m.through, Hex(m.hash)
			res.FirstSeq = m.through + 1
		}
		prevSeq = res.HeadSeq
	}
	for _, a := range anchors {
		switch {
		case a.seq > prevSeq:
			res.broken(&Broken{Seq: prevSeq + 1, Code: CodeTailMissing,
				Detail: fmt.Sprintf("The anchor %d of %s recorded the log up to position %d, but it ends at %d: the newest rows were removed.", a.id, a.at.UTC().Format(time.RFC3339), a.seq, prevSeq)})
			return res, nil
		case a.seq < res.FirstSeq:
			// Pruned since: the marker of that position, if any, stands for it.
			if m, ok := markerAt[a.seq]; ok {
				res.AnchorsChecked++
				if !bytes.Equal(m.hash, a.hash) {
					res.broken(&Broken{Seq: a.seq, Code: CodeMarkerMismatch,
						Detail: fmt.Sprintf("The pruning marker %d does not match the anchor %d at its position.", m.id, a.id)})
					return res, nil
				}
			}
		}
	}

	// Rows waiting for the backfill must all be newer than the chained ones.
	var pending, stripped int64
	var oldestPending *int64
	if err := tx.QueryRow(ctx, `
		SELECT count(*), min(id),
		       (SELECT count(*) FROM deskdb.audit_events h WHERE h.seq IS NOT NULL
		        AND h.id > (SELECT min(id) FROM deskdb.audit_events WHERE seq IS NULL))
		FROM deskdb.audit_events WHERE seq IS NULL`).Scan(&pending, &oldestPending, &stripped); err != nil {
		return nil, fmt.Errorf("auditchain: verify: %w", err)
	}
	res.PendingRows = pending
	if stripped > 0 && oldestPending != nil {
		res.broken(&Broken{ID: *oldestPending, Code: CodeHashMissing,
			Detail: "This row has no hash although newer rows have one: its hash was removed."})
		return res, nil
	}
	switch {
	case pending > 0:
		res.Status = StatusPending
	default:
		res.Status = StatusOK
	}
	return res, nil
}

func (c *Chain) tooEarlyDetail(m markerRow) string {
	if c.keep <= 0 {
		return fmt.Sprintf("The pruning marker %d removed events, but the retention is set to keep them forever: they were removed by hand.", m.id)
	}
	return fmt.Sprintf("The pruning marker %d removed events up to %s, which is more than the retention of %s allowed on %s: they were removed by hand.",
		m.id, m.cutoff.UTC().Format(time.RFC3339), c.keep, m.prunedAt.UTC().Format(time.RFC3339))
}

func (r *Verification) broken(b *Broken) {
	r.Status = StatusBroken
	r.Broken = b
}

func lastMarker(ms []markerRow) *markerRow {
	if len(ms) == 0 {
		return nil
	}
	m := ms[0]
	for _, x := range ms {
		if x.through > m.through {
			m = x
		}
	}
	return &m
}

func readAnchors(ctx context.Context, q pgx.Tx) ([]anchorRow, error) {
	rows, err := q.Query(ctx, `
		SELECT id, head_seq, head_hash, row_count, anchored_at, signature, signature_alg
		FROM deskdb.audit_anchors ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("auditchain: read the anchors: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (anchorRow, error) {
		var a anchorRow
		return a, r.Scan(&a.id, &a.seq, &a.hash, &a.rows, &a.at, &a.sig, &a.sigAlgo)
	})
}

func readMarkers(ctx context.Context, q pgx.Tx) ([]markerRow, error) {
	rows, err := q.Query(ctx, `
		SELECT id, pruned_at, through_seq, last_hash, rows_pruned, cutoff, signature FROM deskdb.audit_prunes ORDER BY through_seq`)
	if err != nil {
		return nil, fmt.Errorf("auditchain: read the pruning markers: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (markerRow, error) {
		var m markerRow
		return m, r.Scan(&m.id, &m.prunedAt, &m.through, &m.hash, &m.rows, &m.cutoff, &m.sig)
	})
}
