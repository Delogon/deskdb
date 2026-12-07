package pitr

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/fsinfo"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// KeyKeepChains is the setting of how many chains retention keeps.
const KeyKeepChains = "pitr.keep_chains"

// DefaultKeepChains keeps two chains: 7 to 14 days of time travel with the
// weekly base backup.
const DefaultKeepChains = 2

// localVolumeShare caps the local-only archive at this share of its volume.
const localVolumeShare = 0.10

// DefineSettings declares the settings of point-in-time recovery.
func DefineSettings(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeyKeepChains, Kind: settings.KindInt, Default: int64(DefaultKeepChains), Min: 1, Max: 52,
		Description: "How many chains (a weekly base backup and the WAL after it) point-in-time recovery keeps. Two give 7 to 14 days to restore to.",
	})
}

// RetentionPlan says what to delete.
type RetentionPlan struct {
	// Prune are the base backups to delete, oldest first.
	Prune []BaseRecord
	// Oldest is the oldest kept base backup; the WAL before its start
	// segment goes. Nil: nothing is kept, delete no WAL.
	Oldest *BaseRecord
	// NeedBase is true in local-only mode when the newest chain alone is
	// over the cap: an early base backup lets the old chain go.
	NeedBase bool
}

// PlanRetention keeps the newest keep verified base backups (never fewer
// than one), and in local-only mode drops older chains while the archive is
// over its cap. bases are oldest first; sizes[i] is what chain i takes on the
// local target (its base and its WAL up to the next chain).
func PlanRetention(bases []BaseRecord, keep int, localOnly bool, used, capBytes int64, sizes []int64) RetentionPlan {
	keep = max(keep, 1)
	var p RetentionPlan
	if len(bases) == 0 {
		return p
	}
	cut := max(len(bases)-keep, 0)
	if localOnly && capBytes > 0 {
		for i := 0; i < cut && i < len(sizes); i++ {
			used -= sizes[i]
		}
		for used > capBytes && cut < len(bases)-1 {
			if cut < len(sizes) {
				used -= sizes[cut]
			}
			cut++
		}
		p.NeedBase = used > capBytes && cut == len(bases)-1
	}
	p.Prune = append(p.Prune, bases[:cut]...)
	oldest := bases[cut]
	p.Oldest = &oldest
	return p
}

// RetentionOptions configure retention.
type RetentionOptions struct {
	Pool     *pgxpool.Pool
	Settings *settings.Store
	Setup    func(ctx context.Context) (destinations.PITRSetup, error)
	Cfg      kernel.PITRConfig
	Profile  kernel.Profile
	FS       diskguard.FS
	Log      *slog.Logger
	// RequestBase asks for an early base backup (local-only cap).
	RequestBase func(ctx context.Context, trigger string) error
	Now         func() time.Time
}

// Retention prunes old chains on every target.
type Retention struct {
	o   RetentionOptions
	cat *Catalog
}

// NewRetention creates the pruner.
func NewRetention(o RetentionOptions) *Retention {
	if o.FS == nil {
		o.FS = diskguard.OS
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Retention{o: o, cat: &Catalog{Pool: o.Pool}}
}

// SetRequestBase sets how retention asks for an early base backup; the base
// backups need retention first, so it is set afterwards.
func (r *Retention) SetRequestBase(f func(ctx context.Context, trigger string) error) {
	r.o.RequestBase = f
}

// LocalCap is the cap of the local-only archive in dir: the configured or
// profile size, at most a tenth of the volume.
func LocalCap(cfg kernel.PITRConfig, p kernel.Profile, fs diskguard.FS, dir string) int64 {
	c := cfg.LocalCap(p)
	if u, err := fs.Usage(fsinfo.NearestExisting(dir)); err == nil && u.Total > 0 {
		c = min(c, int64(float64(u.Total)*localVolumeShare))
	}
	return c
}

// Run applies retention once.
func (r *Retention) Run(ctx context.Context) error {
	sysid, err := SystemID(ctx, r.o.Pool)
	if err != nil {
		return err
	}
	setup, err := r.o.Setup(ctx)
	if err != nil {
		return err
	}
	keep := int64(DefaultKeepChains)
	if r.o.Settings != nil {
		if keep, err = r.o.Settings.Int(ctx, KeyKeepChains); err != nil {
			return err
		}
	}
	bases, err := r.cat.VerifiedBases(ctx, sysid)
	if err != nil {
		return err
	}
	var used, capBytes int64
	var sizes []int64
	if setup.LocalOnly {
		capBytes = LocalCap(r.o.Cfg, r.o.Profile, r.o.FS, setup.LocalDir)
		if used, sizes, err = r.localUsage(ctx, sysid, bases); err != nil {
			return err
		}
	}
	plan := PlanRetention(bases, int(keep), setup.LocalOnly, used, capBytes, sizes)
	byKey := map[string]targets.Target{}
	for _, t := range setup.Targets {
		if t.Target != nil {
			byKey[t.Key] = t.Target
		}
	}
	// Once other targets took over, the local-only directory gets nothing
	// new, but what it holds must still go.
	if _, ok := byKey[destinations.PITRPrimaryKey]; !ok && setup.LocalDir != "" {
		byKey[destinations.PITRPrimaryKey] = &targets.Local{Dir: setup.LocalDir}
	}
	for _, b := range plan.Prune {
		if err := r.deleteObjects(ctx, byKey, `base_backup_id = $1`, b.ID); err != nil {
			return err
		}
		if _, err := r.o.Pool.Exec(ctx, `UPDATE deskdb.pitr_base_backups SET status = 'pruned' WHERE id = $1`, b.ID); err != nil {
			return err
		}
		r.o.Log.Info("pruned a point-in-time recovery chain", "base", b.Label, "ended", b.FinishedAt)
	}
	// Base backups that failed or were pruned may have left objects.
	if err := r.deleteObjects(ctx, byKey, `base_backup_id IN (SELECT id FROM deskdb.pitr_base_backups
		WHERE status IN ('failed', 'pruned') AND started_at < now() - interval '1 hour')`); err != nil {
		return err
	}
	if plan.Oldest != nil {
		w, ok := ParseWALName(plan.Oldest.StartSegment)
		if ok {
			if err := r.deleteObjects(ctx, byKey, `system_identifier = $1 AND segment_name IN (
				SELECT name FROM deskdb.pitr_segments WHERE system_identifier = $1 AND segno < $2)`, sysid, int64(w.SegNo)); err != nil {
				return err
			}
			if _, err := r.o.Pool.Exec(ctx, `DELETE FROM deskdb.pitr_segments s WHERE system_identifier = $1 AND segno < $2
				AND NOT EXISTS (SELECT 1 FROM deskdb.pitr_objects o WHERE o.system_identifier = s.system_identifier
					AND o.segment_name = s.name AND o.deleted_at IS NULL)`, sysid, int64(w.SegNo)); err != nil {
				return err
			}
		}
	}
	if plan.Oldest != nil {
		r.reconcile(ctx, byKey, sysid, *plan.Oldest)
	}
	if plan.NeedBase && r.o.RequestBase != nil {
		st, err := r.cat.State(ctx)
		if err == nil && (st.RequestedAt == nil || r.o.Now().Sub(*st.RequestedAt) > 6*time.Hour) {
			newest := bases[len(bases)-1]
			if newest.FinishedAt != nil && r.o.Now().Sub(*newest.FinishedAt) > 24*time.Hour {
				r.o.Log.Info("the local archive is over its cap; an early base backup starts a new chain", "used", used, "cap", capBytes)
				if err := r.o.RequestBase(ctx, TriggerLocalCap); err == nil {
					_ = r.cat.SetRequested(ctx, r.o.Now(), TriggerLocalCap)
				}
			}
		}
	}
	return nil
}

// deleteObjects deletes the recorded objects that match where on their
// targets, and marks them deleted. An object on a target that is no longer
// configured is marked too: there is nothing left to reach it with.
func (r *Retention) deleteObjects(ctx context.Context, byKey map[string]targets.Target, where string, args ...any) error {
	rows, err := r.o.Pool.Query(ctx, `SELECT id, target_key, object_name FROM deskdb.pitr_objects WHERE deleted_at IS NULL AND `+where, args...)
	if err != nil {
		return fmt.Errorf("pitr: retention: %w", err)
	}
	type obj struct{ id, key, name string }
	var list []obj
	for rows.Next() {
		var o obj
		if err := rows.Scan(&o.id, &o.key, &o.name); err != nil {
			rows.Close()
			return err
		}
		list = append(list, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, o := range list {
		if _, ok := ParseObjectName(o.name); !ok {
			continue // never delete a name this code did not make
		}
		if tg := byKey[o.key]; tg != nil {
			if err := tg.Delete(ctx, o.name); err != nil {
				r.o.Log.Warn("could not delete a point-in-time recovery object", "object", o.name, "err", err)
				continue
			}
		}
		if _, err := r.o.Pool.Exec(ctx, `UPDATE deskdb.pitr_objects SET deleted_at = now() WHERE id = $1`, o.id); err != nil {
			return err
		}
	}
	return nil
}

// reconcileMargin keeps unrecorded objects that are this close to the start
// of the oldest kept base backup.
const reconcileMargin = time.Hour

// reconcile deletes the objects of this cluster that a target holds but the
// catalogue does not know, once they are older than the oldest kept base
// backup. A restore (physical or of a nightly archive) rolls the catalogue
// back to its moment, so the base backups and WAL shipped after that moment
// are on the targets without a record; without this they would stay there
// for good. Timeline history files are kept: they are small, and a later
// restore needs them to pick a new timeline.
func (r *Retention) reconcile(ctx context.Context, byKey map[string]targets.Target, sysid string, oldest BaseRecord) {
	cutoff := oldest.StartedAt.Add(-reconcileMargin)
	for key, tg := range byKey {
		objs, err := tg.List(ctx)
		if err != nil {
			r.o.Log.Warn("point-in-time recovery retention could not list a target", "target", key, "err", err)
			continue
		}
		known, err := r.liveObjects(ctx, key)
		if err != nil {
			r.o.Log.Warn("point-in-time recovery retention could not read the catalogue", "err", err)
			return
		}
		for _, o := range objs {
			if !Orphaned(o.Name, sysid, cutoff) || known[o.Name] {
				continue
			}
			if err := tg.Delete(ctx, o.Name); err != nil {
				r.o.Log.Warn("could not delete a point-in-time recovery object", "object", o.Name, "err", err)
				continue
			}
			r.o.Log.Info("deleted a point-in-time recovery object the catalogue does not know", "target", key, "object", o.Name)
		}
	}
}

// Orphaned reports whether an object name is one of this cluster's PITR
// objects from before cutoff (a WAL file archived, or a base backup ended,
// before it). History files never are.
func Orphaned(name, sysid string, cutoff time.Time) bool {
	p, ok := ParseObjectName(name)
	if !ok || p.SysID != sysid {
		return false
	}
	if p.WAL != nil {
		return p.WAL.Kind != KindHistory && p.ArchivedAt.Before(cutoff)
	}
	return p.BaseEnd.Before(cutoff)
}

func (r *Retention) liveObjects(ctx context.Context, key string) (map[string]bool, error) {
	rows, err := r.o.Pool.Query(ctx, `SELECT object_name FROM deskdb.pitr_objects WHERE target_key = $1 AND deleted_at IS NULL`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

// localUsage is what the local-only archive holds, and per chain (oldest
// first) what it takes: its base backup and the WAL from its start to the
// next chain's start.
func (r *Retention) localUsage(ctx context.Context, sysid string, bases []BaseRecord) (int64, []int64, error) {
	var used int64
	if err := r.o.Pool.QueryRow(ctx, `SELECT coalesce(sum(size_bytes), 0)::bigint FROM deskdb.pitr_objects
		WHERE target_key = $1 AND deleted_at IS NULL`, destinations.PITRPrimaryKey).Scan(&used); err != nil {
		return 0, nil, err
	}
	sizes := make([]int64, len(bases))
	for i, b := range bases {
		from, _ := ParseWALName(b.StartSegment)
		to := uint64(1<<62 - 1)
		if i+1 < len(bases) {
			if n, ok := ParseWALName(bases[i+1].StartSegment); ok {
				to = n.SegNo
			}
		}
		var n int64
		if err := r.o.Pool.QueryRow(ctx, `SELECT coalesce(sum(o.size_bytes), 0)::bigint FROM deskdb.pitr_objects o
			LEFT JOIN deskdb.pitr_segments s ON s.system_identifier = o.system_identifier AND s.name = o.segment_name
			WHERE o.target_key = $1 AND o.deleted_at IS NULL
			  AND (o.base_backup_id = $2 OR (s.system_identifier = $3 AND s.segno >= $4 AND s.segno < $5))`,
			destinations.PITRPrimaryKey, b.ID, sysid, int64(from.SegNo), int64(to)).Scan(&n); err != nil {
			return 0, nil, err
		}
		sizes[i] = n
	}
	return used, sizes, nil
}
