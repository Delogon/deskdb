package pitr

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// Modes of point-in-time recovery.
const (
	// ModeShipping: DeskDB ships the WAL itself (DESKDB_PITR_SPOOL).
	ModeShipping = "shipping"
	// ModeExternal: the server archives (archive_mode on) without DeskDB.
	ModeExternal = "external"
	// ModeOff: nobody archives WAL.
	ModeOff = "off"
)

// Archiver is what PostgreSQL says about its own archiving. Every role may
// read it.
type Archiver struct {
	ArchiveMode     string     `json:"archiveMode"`
	ArchiveCommand  string     `json:"archiveCommand,omitempty" doc:"Empty when the role may not read it."`
	ArchiveTimeout  string     `json:"archiveTimeout"`
	WALLevel        string     `json:"walLevel"`
	ArchivedCount   int64      `json:"archivedCount"`
	LastArchivedWAL string     `json:"lastArchivedWal,omitempty"`
	LastArchivedAt  *time.Time `json:"lastArchivedAt,omitempty"`
	FailedCount     int64      `json:"failedCount"`
	LastFailedWAL   string     `json:"lastFailedWal,omitempty"`
	LastFailedAt    *time.Time `json:"lastFailedAt,omitempty"`
}

// Failing reports whether the last attempt to archive failed.
func (a Archiver) Failing() bool {
	return a.LastFailedAt != nil && (a.LastArchivedAt == nil || a.LastFailedAt.After(*a.LastArchivedAt))
}

// ReadArchiver reads the archive settings and pg_stat_archiver.
func ReadArchiver(ctx context.Context, pool *pgxpool.Pool) (Archiver, error) {
	var a Archiver
	err := pool.QueryRow(ctx, `
		SELECT current_setting('archive_mode'), coalesce(current_setting('archive_command', true), ''),
		       current_setting('archive_timeout'), current_setting('wal_level'),
		       archived_count, coalesce(last_archived_wal, ''), last_archived_time,
		       failed_count, coalesce(last_failed_wal, ''), last_failed_time
		FROM pg_stat_archiver`).Scan(&a.ArchiveMode, &a.ArchiveCommand, &a.ArchiveTimeout, &a.WALLevel,
		&a.ArchivedCount, &a.LastArchivedWAL, &a.LastArchivedAt, &a.FailedCount, &a.LastFailedWAL, &a.LastFailedAt)
	return a, err
}

// Status is what the admin panel shows (docs/PITR.md).
type Status struct {
	Mode string `json:"mode" enum:"shipping,external,off"`
	// Archiver is PostgreSQL's own view.
	Archiver Archiver `json:"archiver"`
	// The rest is for ModeShipping.
	Replication   bool           `json:"replication" doc:"A replication connection is configured, so base backups can run."`
	LocalOnly     bool           `json:"localOnly" doc:"WAL and base backups stay on this server: time travel, but no protection from losing its disk."`
	Targets       []TargetStatus `json:"targets" nullable:"false"`
	Encryption    string         `json:"encryption" enum:",recovery_key,none"`
	KeepChains    int64          `json:"keepChains"`
	Paused        bool           `json:"paused"`
	PauseReason   string         `json:"pauseReason,omitempty"`
	SpoolBytes    int64          `json:"spoolBytes"`
	SpoolCapBytes int64          `json:"spoolCapBytes"`
	SpoolFiles    int            `json:"spoolFiles"`
	// ArchiveLagSeconds is the age of the oldest WAL file in the spool.
	ArchiveLagSeconds float64    `json:"archiveLagSeconds"`
	LastError         string     `json:"lastError,omitempty"`
	LastShippedAt     *time.Time `json:"lastShippedAt,omitempty" doc:"Archive time of the newest WAL file on every target."`
	// Ranges are the spans a restore reaches, oldest first; Window spans them.
	Ranges         []Range      `json:"ranges" nullable:"false"`
	Window         *Range       `json:"window,omitempty"`
	LastBaseBackup *BaseRecord  `json:"lastBaseBackup,omitempty"`
	BaseBackups    []BaseRecord `json:"baseBackups" nullable:"false"`
	OpenGap        *Gap         `json:"openGap,omitempty"`
	Gaps           []Gap        `json:"gaps" nullable:"false"`
	// RestoreCommand restores to <time> in this installation.
	RestoreCommand string `json:"restoreCommand"`
	// ArchiveTimeoutSeconds is the profile's archive_timeout.
	ArchiveTimeoutSeconds int `json:"archiveTimeoutSeconds"`
}

// TargetStatus is one target and what a restore from it alone reaches.
type TargetStatus struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	Offsite bool   `json:"offsite" doc:"Objects on it leave this server: every kind but a local directory."`
	// Window is the newest span this target restores: its newest base
	// backup and the WAL after it.
	Window *Range `json:"window,omitempty" doc:"Empty while the target holds no verified base backup."`
	// Current is true when Window reaches the newest WAL file shipped.
	Current bool `json:"current" doc:"A restore from this target alone reaches the newest shipped WAL file."`
}

// StatusOptions are what ReadStatus needs.
type StatusOptions struct {
	Pool     *pgxpool.Pool
	Cfg      kernel.PITRConfig
	Profile  kernel.Profile
	Settings *settings.Store
	// Setup says which targets there are; Target may be nil in them (see
	// backup.DescribePITRTargets). Nil: the targets are not listed, and the
	// chains are those of every target together.
	Setup func(ctx context.Context) (backup.PITRSetup, error)
	// Shipper is the running shipper, or nil (the spool is then read here).
	Shipper *Shipper
	// AllInOne is true in the all-in-one image (the restore command differs).
	AllInOne bool
	Now      func() time.Time
}

// ReadStatus builds the status from the catalogue, the shipper and
// PostgreSQL.
func ReadStatus(ctx context.Context, o StatusOptions) (Status, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	st := Status{Targets: []TargetStatus{}, Ranges: []Range{}, BaseBackups: []BaseRecord{}, Gaps: []Gap{},
		ArchiveTimeoutSeconds: int(kernel.ArchiveTimeout(o.Profile).Seconds()), KeepChains: DefaultKeepChains}
	a, err := ReadArchiver(ctx, o.Pool)
	if err != nil {
		return st, err
	}
	st.Archiver = a
	switch {
	case o.Cfg.Enabled():
		st.Mode = ModeShipping
	case a.ArchiveMode == "on" || a.ArchiveMode == "always":
		st.Mode = ModeExternal
		return st, nil
	default:
		st.Mode = ModeOff
		return st, nil
	}
	st.Replication = o.Cfg.HasReplication()
	if o.Settings != nil {
		if n, err := o.Settings.Int(ctx, KeyKeepChains); err == nil {
			st.KeepChains = n
		}
	}
	var setup *backup.PITRSetup
	if o.Setup != nil {
		if s, err := o.Setup(ctx); err == nil {
			setup = &s
			st.LocalOnly, st.Encryption = s.LocalOnly, s.Encryption
		} else {
			st.LastError = err.Error()
		}
	}
	if snap := o.Shipper.Snapshot(); !snap.CheckedAt.IsZero() {
		st.Paused, st.PauseReason = snap.Paused, snap.PauseReason
		st.SpoolBytes, st.SpoolCapBytes, st.SpoolFiles = snap.SpoolBytes, snap.Cap, snap.SpoolFiles
		st.ArchiveLagSeconds = snap.Lag.Seconds()
		if snap.LastError != "" {
			st.LastError = snap.LastError
		}
	} else if l, err := (&Spool{Dir: o.Cfg.Spool}).List(); err == nil {
		st.Paused, st.SpoolBytes, st.SpoolFiles = l.Paused, l.Bytes, len(l.Files)
		st.SpoolCapBytes = o.Cfg.SpoolCap(o.Profile)
		for _, f := range l.Files {
			st.ArchiveLagSeconds = max(st.ArchiveLagSeconds, o.Now().Sub(f.ModTime).Seconds())
		}
	}
	cat := &Catalog{Pool: o.Pool}
	sysid, err := SystemID(ctx, o.Pool)
	if err != nil {
		return st, err
	}
	var last *time.Time
	if err := o.Pool.QueryRow(ctx, `SELECT max(archived_at) FROM deskdb.pitr_segments
		WHERE system_identifier = $1 AND shipped_at IS NOT NULL AND segno IS NOT NULL AND name !~ '\.'`, sysid).Scan(&last); err != nil {
		return st, err
	}
	st.LastShippedAt = last
	var chains []Chain
	if setup == nil {
		if chains, err = cat.Chains(ctx, sysid); err != nil {
			return st, err
		}
	} else {
		// A restore reads one target: the window is what some target
		// reaches on its own, not what all of them hold together.
		byTarget, err := cat.TargetChains(ctx, sysid)
		if err != nil {
			return st, err
		}
		for _, t := range setup.Targets {
			tc := byTarget[t.Key]
			chains = append(chains, tc...)
			st.Targets = append(st.Targets, targetStatus(t, tc, last))
		}
		slices.SortFunc(chains, func(a, b Chain) int { return a.From.Compare(b.From) })
	}
	st.Ranges = append(st.Ranges, Ranges(chains)...)
	if n := len(st.Ranges); n > 0 {
		st.Window = &Range{From: st.Ranges[0].From, To: st.Ranges[n-1].To}
	}
	if st.BaseBackups, err = cat.Bases(ctx, 10); err != nil {
		return st, err
	}
	for i := range st.BaseBackups {
		if b := st.BaseBackups[i]; b.Status == "done" && b.Verify == "ok" {
			st.LastBaseBackup = &st.BaseBackups[i]
			break
		}
	}
	if st.Gaps, err = cat.Gaps(ctx, 10); err != nil {
		return st, err
	}
	for i := range st.Gaps {
		if st.Gaps[i].Until == nil {
			st.OpenGap = &st.Gaps[i]
			break
		}
	}
	st.RestoreCommand = RestoreCommand(o.AllInOne, st.Encryption)
	return st, nil
}

// targetStatus says what one target reaches: its newest span, and whether
// that span reaches the newest shipped WAL file (lastShipped).
func targetStatus(t backup.PITRTarget, chains []Chain, lastShipped *time.Time) TargetStatus {
	ts := TargetStatus{Key: t.Key, Label: t.Label, Kind: t.Kind, Offsite: t.Offsite()}
	if r := Ranges(chains); len(r) > 0 {
		w := r[len(r)-1]
		ts.Window = &w
		ts.Current = lastShipped == nil || !w.To.Before(*lastShipped)
	}
	return ts
}

// RestoreCommand is the command that restores this installation to <time>.
// The server must be stopped first (docs/PITR.md).
func RestoreCommand(allInOne bool, encryption string) string {
	kit := ""
	if encryption != backup.EncryptionNone {
		kit = " --kit /path/to/deskdb-recovery-kit.txt"
	}
	if allInOne {
		return "AIO_MODE=maintenance docker compose -f deploy/compose.aio.yml up -d\n" +
			"docker compose -f deploy/compose.aio.yml exec deskdb deskdb restore --to '<time>'" + kit + "\n" +
			"docker compose -f deploy/compose.aio.yml up -d --force-recreate   # without AIO_MODE"
	}
	return "docker compose -f deploy/compose.yml stop deskdb\n" +
		"docker compose -f deploy/compose.yml run --rm deskdb restore --to '<time>'" + kit + "\n" +
		"docker compose -f deploy/compose.yml stop postgres\n" +
		"docker compose -f deploy/compose.yml run --rm --entrypoint /deskdb/restore-apply.sh postgres\n" +
		"docker compose -f deploy/compose.yml up -d"
}

// nearestDir is dir or its nearest existing parent, for reading free space
// before a directory is made.
func nearestDir(dir string) string {
	for d := dir; d != "" && d != "."; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			return d
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	return dir
}
