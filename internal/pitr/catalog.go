package pitr

import (
	"context"
	"errors"
	"fmt"
	"github.com/Delogon/deskdb/internal/kernel"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Catalog is the record of what was stored (migration 0053).
type Catalog struct {
	Pool *pgxpool.Pool
}

// SegmentRecord is a row of pitr_segments.
type SegmentRecord struct {
	SysID       string
	Name        string
	Timeline    uint32
	SegNo       *uint64
	ArchivedAt  time.Time
	PlainSize   int64
	PlainSHA256 string
	ShippedAt   *time.Time
}

// Segment returns the record of a WAL file, or false.
func (c *Catalog) Segment(ctx context.Context, sysid, name string) (SegmentRecord, bool, error) {
	var r SegmentRecord
	var tl int32
	var segno *int64
	err := c.Pool.QueryRow(ctx, `
		SELECT system_identifier, name, timeline, segno, archived_at, plain_size, plain_sha256, shipped_at
		FROM deskdb.pitr_segments WHERE system_identifier = $1 AND name = $2`, sysid, name).
		Scan(&r.SysID, &r.Name, &tl, &segno, &r.ArchivedAt, &r.PlainSize, &r.PlainSHA256, &r.ShippedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("pitr: read segment %s: %w", name, err)
	}
	r.Timeline = uint32(tl)
	if segno != nil {
		n := uint64(*segno)
		r.SegNo = &n
	}
	return r, true, nil
}

// PutSegment records a WAL file (before or after it is shipped). A record
// that is shipped already stays as it is.
func (c *Catalog) PutSegment(ctx context.Context, r SegmentRecord) error {
	var segno *int64
	if r.SegNo != nil {
		n := int64(*r.SegNo)
		segno = &n
	}
	_, err := c.Pool.Exec(ctx, `
		INSERT INTO deskdb.pitr_segments (system_identifier, name, timeline, segno, archived_at, plain_size, plain_sha256, shipped_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (system_identifier, name) DO UPDATE SET timeline = EXCLUDED.timeline, segno = EXCLUDED.segno,
			archived_at = EXCLUDED.archived_at, plain_size = EXCLUDED.plain_size, plain_sha256 = EXCLUDED.plain_sha256,
			shipped_at = EXCLUDED.shipped_at
		WHERE deskdb.pitr_segments.shipped_at IS NULL`,
		r.SysID, r.Name, int32(r.Timeline), segno, r.ArchivedAt, r.PlainSize, r.PlainSHA256, r.ShippedAt)
	if err != nil {
		return fmt.Errorf("pitr: record segment %s: %w", r.Name, err)
	}
	return nil
}

// ObjectRecord is a row of pitr_objects.
type ObjectRecord struct {
	TargetKey, TargetLabel string
	Name                   string
	SysID                  string
	SegmentName            string
	BaseBackupID           *uuid.UUID
	Size                   int64
	SHA256                 string
}

// PutObject records a verified copy on one target.
func (c *Catalog) PutObject(ctx context.Context, o ObjectRecord) error {
	var seg *string
	if o.SegmentName != "" {
		seg = &o.SegmentName
	}
	_, err := c.Pool.Exec(ctx, `
		INSERT INTO deskdb.pitr_objects (target_key, target_label, object_name, system_identifier, segment_name, base_backup_id, size_bytes, sha256)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (target_key, object_name) DO UPDATE SET size_bytes = EXCLUDED.size_bytes, sha256 = EXCLUDED.sha256,
			verified_at = now(), deleted_at = NULL`,
		o.TargetKey, o.TargetLabel, o.Name, o.SysID, seg, o.BaseBackupID, o.Size, o.SHA256)
	if err != nil {
		return fmt.Errorf("pitr: record object %s: %w", o.Name, err)
	}
	return nil
}

// SegmentCopies returns, per target key, the name of the verified copy of a
// WAL file.
func (c *Catalog) SegmentCopies(ctx context.Context, sysid, name string) (map[string]string, error) {
	rows, err := c.Pool.Query(ctx, `
		SELECT target_key, object_name FROM deskdb.pitr_objects
		WHERE system_identifier = $1 AND segment_name = $2 AND deleted_at IS NULL`, sysid, name)
	if err != nil {
		return nil, fmt.Errorf("pitr: read copies of %s: %w", name, err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, n string
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// LastShippedBefore is the archive time of the newest shipped segment of a
// timeline before segno, or the zero time.
func (c *Catalog) LastShippedBefore(ctx context.Context, sysid string, timeline uint32, segno uint64) (time.Time, string, error) {
	var at time.Time
	var name string
	err := c.Pool.QueryRow(ctx, `
		SELECT archived_at, name FROM deskdb.pitr_segments
		WHERE system_identifier = $1 AND timeline = $2 AND segno < $3 AND shipped_at IS NOT NULL
		ORDER BY segno DESC LIMIT 1`, sysid, int32(timeline), int64(segno)).Scan(&at, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, "", nil
	}
	return at, name, err
}

// Gap is a row of pitr_gaps.
type Gap struct {
	ID           uuid.UUID  `json:"id"`
	SysID        string     `json:"-"`
	Timeline     uint32     `json:"timeline"`
	FirstDropped string     `json:"firstDropped"`
	LastDropped  string     `json:"lastDropped"`
	Count        int        `json:"droppedCount"`
	Reason       string     `json:"reason"`
	From         time.Time  `json:"unrecoverableFrom"`
	Until        *time.Time `json:"unrecoverableUntil,omitempty" doc:"Empty while the gap is open: no newer base backup has been verified yet."`
	CreatedAt    time.Time  `json:"createdAt"`
}

const gapColumns = `id, system_identifier, timeline, first_dropped, last_dropped, dropped_count, reason, unrecoverable_from, unrecoverable_until, created_at`

func scanGap(r pgx.Row) (Gap, error) {
	var g Gap
	var tl int32
	err := r.Scan(&g.ID, &g.SysID, &tl, &g.FirstDropped, &g.LastDropped, &g.Count, &g.Reason, &g.From, &g.Until, &g.CreatedAt)
	g.Timeline = uint32(tl)
	return g, err
}

// OpenGap returns the gap that no base backup has closed yet, or false.
func (c *Catalog) OpenGap(ctx context.Context) (Gap, bool, error) {
	g, err := scanGap(c.Pool.QueryRow(ctx, `SELECT `+gapColumns+` FROM deskdb.pitr_gaps WHERE unrecoverable_until IS NULL ORDER BY created_at DESC LIMIT 1`))
	if errors.Is(err, pgx.ErrNoRows) {
		return g, false, nil
	}
	return g, err == nil, err
}

// Gaps lists the newest gaps.
func (c *Catalog) Gaps(ctx context.Context, limit int) ([]Gap, error) {
	rows, err := c.Pool.Query(ctx, `SELECT `+gapColumns+` FROM deskdb.pitr_gaps ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Gap{}
	for rows.Next() {
		g, err := scanGap(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// AddDropped records dropped segments: in the open gap, or a new one.
func (c *Catalog) AddDropped(ctx context.Context, sysid string, d Dropped, from time.Time) (Gap, error) {
	w, _ := ParseWALName(d.Name)
	g, open, err := c.OpenGap(ctx)
	if err != nil {
		return Gap{}, err
	}
	if open {
		_, err := c.Pool.Exec(ctx, `
			UPDATE deskdb.pitr_gaps SET last_dropped = greatest(last_dropped, $2), dropped_count = dropped_count + 1 WHERE id = $1`, g.ID, d.Name)
		if err != nil {
			return Gap{}, err
		}
		g.Count++
		if d.Name > g.LastDropped {
			g.LastDropped = d.Name
		}
		return g, nil
	}
	reason := d.Reason
	if reason == "" {
		reason = "dropped"
	}
	return scanGap(c.Pool.QueryRow(ctx, `
		INSERT INTO deskdb.pitr_gaps (system_identifier, timeline, first_dropped, last_dropped, reason, unrecoverable_from)
		VALUES ($1, $2, $3, $3, $4, $5) RETURNING `+gapColumns, sysid, int32(w.Timeline), d.Name, reason, from))
}

// CloseGaps sets the end of every open gap to the end of a verified base
// backup and returns the gaps it closed.
func (c *Catalog) CloseGaps(ctx context.Context, until time.Time) ([]Gap, error) {
	rows, err := c.Pool.Query(ctx, `
		UPDATE deskdb.pitr_gaps SET unrecoverable_until = $1 WHERE unrecoverable_until IS NULL RETURNING `+gapColumns, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Gap
	for rows.Next() {
		g, err := scanGap(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// BaseRecord is a row of pitr_base_backups.
type BaseRecord struct {
	ID            uuid.UUID  `json:"id"`
	SysID         string     `json:"-"`
	Label         string     `json:"label"`
	Trigger       string     `json:"trigger" enum:"weekly,first,after_gap,after_restore,local_cap,manual,new_target,key_rotated"`
	Timeline      *int32     `json:"timeline,omitempty"`
	StartSegment  string     `json:"startSegment,omitempty"`
	StartedAt     time.Time  `json:"startedAt"`
	FinishedAt    *time.Time `json:"finishedAt,omitempty"`
	SizeBytes     *int64     `json:"sizeBytes,omitempty"`
	Verify        string     `json:"verify" enum:"pending,ok,failed"`
	VerifyError   string     `json:"verifyError,omitempty"`
	RecoveryKeyID string     `json:"recoveryKeyId,omitempty"`
	Prefix        string     `json:"-"`
	Status        string     `json:"status" enum:"running,done,failed,skipped,pruned"`
	Reason        string     `json:"reason,omitempty"`
}

const baseColumns = `id, system_identifier, label, reason_started, timeline, start_segment, started_at, finished_at, size_bytes,
	verify, verify_error, recovery_key_id, object_prefix, status, reason`

func scanBase(r pgx.Row) (BaseRecord, error) {
	var b BaseRecord
	var start *string
	err := r.Scan(&b.ID, &b.SysID, &b.Label, &b.Trigger, &b.Timeline, &start, &b.StartedAt, &b.FinishedAt, &b.SizeBytes,
		&b.Verify, &b.VerifyError, &b.RecoveryKeyID, &b.Prefix, &b.Status, &b.Reason)
	if start != nil {
		b.StartSegment = *start
	}
	return b, err
}

// StartBase records a base backup that begins now.
func (c *Catalog) StartBase(ctx context.Context, sysid, trigger string) (BaseRecord, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return BaseRecord{}, err
	}
	return scanBase(c.Pool.QueryRow(ctx, `
		INSERT INTO deskdb.pitr_base_backups (id, system_identifier, label, reason_started, status)
		VALUES ($1, $2, $3, $4, 'running') RETURNING `+baseColumns, id, sysid, "deskdb-"+id.String()[:8], trigger))
}

// EndBase records how a base backup ended.
func (c *Catalog) EndBase(ctx context.Context, b BaseRecord) error {
	_, err := c.Pool.Exec(ctx, `
		UPDATE deskdb.pitr_base_backups SET timeline = $2, start_segment = $3, finished_at = $4, size_bytes = $5,
			verify = $6, verify_error = $7, recovery_key_id = $8, object_prefix = $9, status = $10, reason = $11
		WHERE id = $1`,
		b.ID, b.Timeline, nullable(b.StartSegment), b.FinishedAt, b.SizeBytes, b.Verify, b.VerifyError, b.RecoveryKeyID, b.Prefix, b.Status, clip(b.Reason, 2000))
	return err
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return kernel.ClipBytes(s, n) + "..."
}

// Bases lists base backups, newest first.
func (c *Catalog) Bases(ctx context.Context, limit int) ([]BaseRecord, error) {
	rows, err := c.Pool.Query(ctx, `SELECT `+baseColumns+` FROM deskdb.pitr_base_backups ORDER BY started_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BaseRecord{}
	for rows.Next() {
		b, err := scanBase(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// VerifiedBases lists the kept verified base backups of a cluster, oldest
// first.
func (c *Catalog) VerifiedBases(ctx context.Context, sysid string) ([]BaseRecord, error) {
	rows, err := c.Pool.Query(ctx, `SELECT `+baseColumns+` FROM deskdb.pitr_base_backups
		WHERE system_identifier = $1 AND status = 'done' AND verify = 'ok' ORDER BY finished_at`, sysid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BaseRecord
	for rows.Next() {
		b, err := scanBase(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ShippedSegments lists the shipped segments of a cluster from a segment on.
func (c *Catalog) ShippedSegments(ctx context.Context, sysid string) ([]Segment, error) {
	rows, err := c.Pool.Query(ctx, `
		SELECT timeline, segno, archived_at FROM deskdb.pitr_segments
		WHERE system_identifier = $1 AND segno IS NOT NULL AND shipped_at IS NOT NULL AND name !~ '\.'`, sysid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Segment
	for rows.Next() {
		var tl int32
		var n int64
		var s Segment
		if err := rows.Scan(&tl, &n, &s.ArchivedAt); err != nil {
			return nil, err
		}
		s.Timeline, s.SegNo = uint32(tl), uint64(n)
		out = append(out, s)
	}
	return out, rows.Err()
}

// Chains builds the chains of a cluster from the catalogue.
func (c *Catalog) Chains(ctx context.Context, sysid string) ([]Chain, error) {
	bases, err := c.VerifiedBases(ctx, sysid)
	if err != nil {
		return nil, err
	}
	segs, err := c.ShippedSegments(ctx, sysid)
	if err != nil {
		return nil, err
	}
	return BuildChains(BasesFromRecords(bases), segs), nil
}

// BaseHolders returns, per verified base backup of a cluster, the keys of
// the targets that hold every one of its files.
func (c *Catalog) BaseHolders(ctx context.Context, sysid string) (map[uuid.UUID]map[string]bool, error) {
	rows, err := c.Pool.Query(ctx, `
		SELECT o.base_backup_id, o.target_key FROM deskdb.pitr_objects o
		JOIN deskdb.pitr_base_backups b ON b.id = o.base_backup_id
		WHERE b.system_identifier = $1 AND b.status = 'done' AND b.verify = 'ok' AND o.deleted_at IS NULL
		GROUP BY 1, 2 HAVING count(DISTINCT o.object_name) >= $2`, sysid, len(BaseFiles))
	if err != nil {
		return nil, fmt.Errorf("pitr: read where the base backups are: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]map[string]bool{}
	for rows.Next() {
		var id uuid.UUID
		var key string
		if err := rows.Scan(&id, &key); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]bool{}
		}
		out[id][key] = true
	}
	return out, rows.Err()
}

// TargetChains builds the chains of a cluster per target key, from what each
// target holds: a restore reads one target, so a chain counts on a target
// only when its base backup and its WAL are all there.
func (c *Catalog) TargetChains(ctx context.Context, sysid string) (map[string][]Chain, error) {
	recs, err := c.VerifiedBases(ctx, sysid)
	if err != nil {
		return nil, err
	}
	holders, err := c.BaseHolders(ctx, sysid)
	if err != nil {
		return nil, err
	}
	bases := map[string][]BaseRecord{}
	for _, r := range recs {
		for k := range holders[r.ID] {
			bases[k] = append(bases[k], r)
		}
	}
	rows, err := c.Pool.Query(ctx, `
		SELECT o.target_key, s.timeline, s.segno, s.archived_at FROM deskdb.pitr_objects o
		JOIN deskdb.pitr_segments s ON s.system_identifier = o.system_identifier AND s.name = o.segment_name
		WHERE o.system_identifier = $1 AND o.deleted_at IS NULL AND s.segno IS NOT NULL AND s.name !~ '\.'`, sysid)
	if err != nil {
		return nil, fmt.Errorf("pitr: read the WAL per target: %w", err)
	}
	segs := map[string][]Segment{}
	for rows.Next() {
		var key string
		var tl int32
		var n int64
		var s Segment
		if err := rows.Scan(&key, &tl, &n, &s.ArchivedAt); err != nil {
			rows.Close()
			return nil, err
		}
		s.Timeline, s.SegNo = uint32(tl), uint64(n)
		segs[key] = append(segs[key], s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[string][]Chain{}
	for k, b := range bases {
		out[k] = BuildChains(BasesFromRecords(b), segs[k])
	}
	return out, nil
}

// BasesFromRecords turns verified base backup records into chain bases.
func BasesFromRecords(recs []BaseRecord) []Base {
	var out []Base
	for _, r := range recs {
		w, ok := ParseWALName(r.StartSegment)
		if !ok || r.FinishedAt == nil {
			continue
		}
		b := Base{Prefix: r.Prefix, SysID: r.SysID, Timeline: w.Timeline, StartSeg: w.SegNo, End: CeilSecond(*r.FinishedAt)}
		if r.SizeBytes != nil {
			b.Size = *r.SizeBytes
		}
		out = append(out, b)
	}
	return out
}

// State is the row of pitr_state.
type State struct {
	AnnouncedAt     *time.Time
	PausedAt        *time.Time
	PauseReason     string
	RequestedAt     *time.Time
	RequestedReason string
}

// State reads the shipper's state.
func (c *Catalog) State(ctx context.Context) (State, error) {
	var s State
	err := c.Pool.QueryRow(ctx, `SELECT announced_at, paused_at, pause_reason, requested_at, requested_reason FROM deskdb.pitr_state`).
		Scan(&s.AnnouncedAt, &s.PausedAt, &s.PauseReason, &s.RequestedAt, &s.RequestedReason)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, nil
	}
	return s, err
}

// SetState changes one column group of the state.
func (c *Catalog) setState(ctx context.Context, set string, args ...any) error {
	if _, err := c.Pool.Exec(ctx, `INSERT INTO deskdb.pitr_state (singleton) VALUES (true) ON CONFLICT DO NOTHING`); err != nil {
		return err
	}
	_, err := c.Pool.Exec(ctx, `UPDATE deskdb.pitr_state SET `+set, args...)
	return err
}

// SetPaused records the pause.
func (c *Catalog) SetPaused(ctx context.Context, at *time.Time, reason string) error {
	return c.setState(ctx, `paused_at = $1, pause_reason = $2`, at, reason)
}

// SetRequested records that a base backup was asked for.
func (c *Catalog) SetRequested(ctx context.Context, at time.Time, reason string) error {
	return c.setState(ctx, `requested_at = $1, requested_reason = $2`, at, reason)
}

// SetAnnounced records that the "on" notice was sent.
func (c *Catalog) SetAnnounced(ctx context.Context, at time.Time) error {
	return c.setState(ctx, `announced_at = $1`, at)
}
