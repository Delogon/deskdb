package kernel

import (
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// M5-S12: point-in-time recovery (docs/PITR.md).

// PITRConfig holds the settings of WAL archiving and base backups. The
// compose file and the all-in-one image set them; a plain binary install
// leaves them unset, and DeskDB then only reports on the server's own
// archiving (status only).
type PITRConfig struct {
	// Spool is DESKDB_PITR_SPOOL: the directory PostgreSQL's archive_command
	// copies finished WAL files into, and the shipper ships them from. Empty:
	// DeskDB does not ship WAL.
	Spool string
	// ReplicationURL is DESKDB_REPLICATION_DATABASE_URL: the connection of the
	// deskdb_replication role, used only by pg_basebackup. Empty, or a URL
	// whose password is empty: no base backups (the scorecard says how to
	// create the role).
	ReplicationURL string
	// SpoolCapBytes is DESKDB_PITR_SPOOL_CAP_BYTES: the spool's size limit as
	// the app sees it. Zero: the profile's (512 MiB on pi, 2 GiB otherwise).
	// The archive_command has its own backstop with the same default.
	SpoolCapBytes int64
	// LocalCapBytes is DESKDB_PITR_LOCAL_CAP_BYTES: how much the archive may
	// take on this server when there is no other target. Zero: the
	// profile's (2 GiB on pi, 10 GiB otherwise), never more than 10% of the
	// volume.
	LocalCapBytes int64
}

var pitrKeys = []string{
	"DESKDB_PITR_SPOOL", "DESKDB_REPLICATION_DATABASE_URL",
	"DESKDB_PITR_SPOOL_CAP_BYTES", "DESKDB_PITR_LOCAL_CAP_BYTES",
	// The server does not read it: the compose file builds the URL from it,
	// and PostgreSQL's init script sets it as the role's password.
	"DESKDB_REPLICATION_PASSWORD",
}

// readPITRConfig reads the PITR settings. It runs after the transport
// settings, because the replication URL is held to the same TLS rule as the
// other database URLs.
func readPITRConfig(cfg *Config, get func(string) (string, bool), bad func(string, string)) {
	if v, ok := get("DESKDB_PITR_SPOOL"); ok {
		if !filepath.IsAbs(v) {
			bad("DESKDB_PITR_SPOOL", "must be an absolute path")
		} else {
			cfg.PITR.Spool = filepath.Clean(v)
		}
	}
	if v, ok := get("DESKDB_REPLICATION_DATABASE_URL"); ok {
		if !strings.HasPrefix(v, "postgres://") && !strings.HasPrefix(v, "postgresql://") {
			bad("DESKDB_REPLICATION_DATABASE_URL", "must start with postgres://")
		} else if _, err := url.Parse(v); err != nil {
			bad("DESKDB_REPLICATION_DATABASE_URL", "cannot be parsed as a URL")
		} else {
			pg := func(name string) string { s, _ := get(name); return s }
			if err := CheckDatabaseTransport(v, pg, cfg.Transport.DatabaseInsecureTLS); err != nil {
				bad("DESKDB_REPLICATION_DATABASE_URL", err.Error())
			} else {
				cfg.PITR.ReplicationURL = v
			}
		}
	}
	size := func(key string, into *int64) {
		v, ok := get(key)
		if !ok {
			return
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 16<<20 {
			bad(key, "must be a number of bytes, at least 16777216 (one WAL file)")
			return
		}
		*into = n
	}
	size("DESKDB_PITR_SPOOL_CAP_BYTES", &cfg.PITR.SpoolCapBytes)
	size("DESKDB_PITR_LOCAL_CAP_BYTES", &cfg.PITR.LocalCapBytes)
}

// Enabled reports whether DeskDB ships WAL itself (a spool is configured).
func (c PITRConfig) Enabled() bool { return c.Spool != "" }

// HasReplication reports whether base backups can connect: the URL is set
// and carries a password (the compose file leaves the password empty until
// the operator sets DESKDB_REPLICATION_PASSWORD) or connects over a socket.
func (c PITRConfig) HasReplication() bool {
	if c.ReplicationURL == "" {
		return false
	}
	u, err := url.Parse(c.ReplicationURL)
	if err != nil || u.User == nil || u.User.Username() == "" {
		return false
	}
	pw, _ := u.User.Password()
	return pw != ""
}

// SpoolCap is the spool's limit for a profile: the configured one, else
// 512 MiB on pi and 2 GiB otherwise.
func (c PITRConfig) SpoolCap(p Profile) int64 {
	if c.SpoolCapBytes > 0 {
		return c.SpoolCapBytes
	}
	return DefaultSpoolCap(p)
}

// DefaultSpoolCap is the spool cap of a profile when none is configured.
// The archive_command's backstop in the compose file and the all-in-one
// entrypoint use the same numbers.
func DefaultSpoolCap(p Profile) int64 {
	if p == ProfilePi {
		return 512 << 20
	}
	return 2 << 30
}

// LocalCap is the limit of the archive on this server in local-only mode,
// before the share of the volume is applied.
func (c PITRConfig) LocalCap(p Profile) int64 {
	if c.LocalCapBytes > 0 {
		return c.LocalCapBytes
	}
	if p == ProfilePi {
		return 2 << 30
	}
	return 10 << 30
}

// ArchiveTimeout is PostgreSQL's archive_timeout for a profile: how long a
// finished WAL file may wait before it is handed over even when it is not
// full. It bounds what a disk loss costs.
func ArchiveTimeout(p Profile) time.Duration {
	if p == ProfilePi {
		return 5 * time.Minute
	}
	return time.Minute
}
