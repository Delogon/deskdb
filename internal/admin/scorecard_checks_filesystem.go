package admin

// M5-S01: the data directory and the PostgreSQL data directory must not sit on
// a network or user-space filesystem. FilesystemChecks returns the row.

import (
	"context"
	"os"
	"strings"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fsinfo"
	"github.com/Delogon/deskdb/internal/scorecard"
)

// filesystemKindOf is swapped by tests.
var filesystemKindOf = filesystemKind

// FilesystemChecks is the row "filesystem".
func FilesystemChecks() []scorecard.Check {
	return []scorecard.Check{{
		ID: "filesystem", Title: "Data lives on a local filesystem",
		Why: "NFS, CIFS/SMB, FUSE and 9p mounts do not give PostgreSQL the locking and fsync guarantees it relies on, and a stalled mount freezes the database. Use a local disk for the data.",
		Fix: scorecard.ScorecardFix{Setting: "DESKDB_DATA_DIR"}, Run: checkFilesystem,

		TitleDE: "Daten liegen auf einem lokalen Dateisystem",
		WhyDE:   "NFS-, CIFS/SMB-, FUSE- und 9p-Einhängungen bieten PostgreSQL nicht die Sperr- und fsync-Garantien, auf die es sich verlässt, und eine hängende Einhängung friert die Datenbank ein. Nutzen Sie für die Daten einen lokalen Datenträger.",
		FindingsDE: map[string]scorecard.Finding{
			"network":     scorecard.Format("%v liegt auf einem Netzwerk- oder Userspace-Dateisystem. PostgreSQL braucht zuverlässiges Sperren und fsync; verschieben Sie die Daten auf einen lokalen Datenträger."),
			"ok":          scorecard.Plain("Die Datenverzeichnisse liegen auf lokalen Dateisystemen."),
			"unsupported": scorecard.Plain("Der Dateisystemtyp lässt sich nur unter Linux lesen."),
		},
	}}
}

func checkFilesystem(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	if !filesystemKindSupported {
		return scorecard.Found(scorecard.StatusSkipped, "unsupported", "The filesystem type can only be read on Linux.")
	}
	type dir struct{ name, path string }
	dirs := []dir{{"DESKDB_DATA_DIR", env.Cfg.DataDir}}
	// The data directory of PostgreSQL is visible only to a role that may read it
	// (superuser or pg_read_all_settings), and only useful when it exists on this host.
	var pgdir string
	if env.Pool != nil {
		// M5-S12: empty, without an error in PostgreSQL's log, when the role may not see it.
		if pgdir, _ = db.DataDirectory(ctx, env.Pool); pgdir != "" {
			if _, err := os.Stat(pgdir); err == nil {
				dirs = append(dirs, dir{"PostgreSQL data directory", pgdir})
			}
		}
	}
	var hits []string
	for _, d := range dirs {
		if d.path == "" {
			continue
		}
		if kind := filesystemKindOf(fsinfo.NearestExisting(d.path)); kind != "" {
			hits = append(hits, d.name+" "+d.path+" ("+kind+")")
		}
	}
	if len(hits) > 0 {
		list := strings.Join(hits, "; ")
		return scorecard.Found(scorecard.StatusWarning, "network", list+" is on a network or user-space filesystem. "+
			"PostgreSQL needs reliable locking and fsync; move it to a local disk.", list)
	}
	return scorecard.Pass("ok", "The data directories are on local filesystems.")
}
