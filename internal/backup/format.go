// Package backup writes and reads DeskDB archives: one gzip-compressed tar
// stream that holds a pg_dump of the database (or of one base's schema), the
// base's rows of the deskdb schema for a base archive, and the attachment
// files. docs/BACKUP.md describes the format.
//
// The database part is written by pg_dump and read by pg_restore
// (internal/backup/pgtools); everything around it, from the manifest to the
// checksums, is this package's.
package backup

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/google/uuid"
)

// FormatVersion is the archive layout this build writes and the only one it
// reads. A change that older readers cannot handle must raise it.
//
// Format 1 held the base schemas as DDL read from the catalog and every table
// as COPY chunks. It was only written by development builds, before backups
// used pg_dump, and is not read.
const FormatVersion = 2

// Kind marks an archive as ours.
const Kind = "deskdb-backup"

// Entry names. Data entries are split into chunks so that neither the writer
// nor the reader holds more than a few megabytes of a table at once.
const (
	manifestName = "manifest.json"
	trailerName  = "trailer.json"
	s3KeysName   = "attachments-s3.json"
	dataDir      = "data/"
	filesDir     = "attachments/"
	// dumpDir holds the pg_dump custom-format output (-Fc -Z0), cut into
	// chunks: db/database.dump/000001, 000002, ... Concatenated they are the
	// dump.
	dumpDir = "db/database.dump/"
	// appDir holds the dumps of the app databases, cut in the same way:
	// app-databases/<database>.dump/000001, ... (appdb.go).
	appDir = "app-databases/"

	// chunkSize is the size at which a data or dump chunk is closed.
	chunkSize = 4 << 20
)

// Scope selects what an archive contains. The zero value is the whole
// instance. A non-nil Base limits the archive to one base: its schema, its
// metadata rows in the deskdb schema and its attachment files. Snapshots use
// the base scope.
type Scope struct {
	Base *uuid.UUID
	// ReadPoint, when set, is called by Backup once it fixed the point in
	// time the archive reads and pg_dump holds its locks on the base's tables
	// (M6-A02). From then on the archive cannot contain a write that starts
	// after the call, and a write that alters a table waits for the dump
	// instead of queueing in front of pg_dump's locks, which would wait for
	// each other forever. It must return quickly. It is not called when the
	// backup fails first.
	ReadPoint func()
}

// Instance is the scope of a whole-installation backup.
func Instance() Scope { return Scope{} }

// OneBase is the scope of a single base.
func OneBase(id uuid.UUID) Scope { return Scope{Base: &id} }

// ScopeInfo is the scope as recorded in the manifest.
type ScopeInfo struct {
	// Kind is "instance", "base" or "app_database".
	Kind       string    `json:"kind"`
	BaseID     uuid.UUID `json:"baseId,omitempty"`
	SchemaName string    `json:"schemaName,omitempty"`
}

// MigrationRef identifies one applied migration.
type MigrationRef struct {
	Version  int64  `json:"version"`
	Name     string `json:"name"`
	Checksum string `json:"checksum"`
}

// TableInfo describes one deskdb table whose rows a base archive holds as
// COPY data. The manifest lists them in load order: a table comes after the
// tables it references.
type TableInfo struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
}

// Manifest is the first entry of every archive.
type Manifest struct {
	Kind             string `json:"kind"`
	Format           int    `json:"format"`
	DeskDBVersion    string `json:"deskdbVersion"`
	MigrationVersion int64  `json:"migrationVersion"`
	// LayoutVersion is the data layout of the source (internal/db). Archives
	// written before it was recorded leave it out; they are layout 1.
	LayoutVersion    int            `json:"layoutVersion,omitempty"`
	Migrations       []MigrationRef `json:"migrations"`
	ServerVersionNum int            `json:"serverVersionNum"`
	CreatedAt        time.Time      `json:"createdAt"`
	Scope            ScopeInfo      `json:"scope"`
	// Snapshot is the exported snapshot id of the dump transaction, for
	// diagnosis. It is only valid while the backup runs.
	Snapshot string `json:"snapshot,omitempty"`
	// Tables are the deskdb tables whose rows a base archive holds (under
	// data/deskdb/), in load order. An instance archive has them in the dump.
	Tables []TableInfo `json:"tables"`
	// Schemas are the base schemas in the dump.
	Schemas []string `json:"schemas"`
	// AttachmentBackend is "local", "s3" or "none".
	AttachmentBackend string `json:"attachmentBackend"`
	// AppDatabases are the app databases that the backup set out to dump;
	// what became of each is in the trailer.
	AppDatabases []AppDatabase `json:"appDatabases,omitempty"`
	// Notes are things the archive does not cover, such as extensions in the
	// source database that DeskDB did not create.
	Notes []string `json:"notes,omitempty"`
	// AuditAnchor is the head of the audit log's hash chain at the time of the
	// backup (M5-S13): a copy that is kept elsewhere lets `deskdb audit verify`
	// notice that the live log was cut or rewritten. Absent while the log is
	// empty and in archives of older versions.
	AuditAnchor *AuditAnchor `json:"auditAnchor,omitempty"`
}

// AuditAnchor is the chain head recorded in a manifest.
type AuditAnchor struct {
	// HeadSeq is the position of the newest chained row and HeadHash its
	// hash (hex SHA-256).
	HeadSeq  int64  `json:"headSeq"`
	HeadHash string `json:"headHash"`
	// Rows is how many audit rows the log stored, and Pending how many of
	// them were not chained yet (the backfill of an upgrade).
	Rows    int64 `json:"rows"`
	Pending int64 `json:"pending,omitempty"`
	// At is the time of the backup.
	At time.Time `json:"at"`
}

// EntryInfo is the checksum record of one archive entry.
type EntryInfo struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	// Rows is the number of rows in a data chunk.
	Rows int64 `json:"rows,omitempty"`
}

// TableRows is the total row count of one table in the archive, counted in
// the backup's snapshot. A base restore checks it against the rows it loads.
type TableRows struct {
	Schema string `json:"schema"`
	Table  string `json:"table"`
	Rows   int64  `json:"rows"`
}

// SequenceValue is the state of a sequence owned by a column.
type SequenceValue struct {
	Schema    string `json:"schema"`
	Table     string `json:"table"`
	Column    string `json:"column"`
	LastValue int64  `json:"lastValue"`
	IsCalled  bool   `json:"isCalled"`
}

// Trailer is the last entry. The checksums of the other entries cannot be
// known before they are streamed, so they are collected here.
type Trailer struct {
	Entries []EntryInfo `json:"entries"`
	Tables  []TableRows `json:"tables"`
	// Sequences are the sequences of the deskdb tables of a base archive;
	// the dump carries those of its own tables.
	Sequences []SequenceValue `json:"sequences"`
	// MissingFiles are attachment keys that rows refer to but that were not
	// in the storage directory when the archive was written.
	MissingFiles []string `json:"missingFiles,omitempty"`
	// AppDatabases are the dumps of the app databases, also the failed ones.
	AppDatabases []AppDump `json:"appDatabases,omitempty"`
	// Signature is the hybrid signature of the instance (M5-S15) over this
	// trailer without the signature. Archives written before it, and base
	// archives, leave it out.
	Signature *crypt.ArchiveSignature `json:"signature,omitempty"`
}

// S3Keys is the attachment manifest written instead of files when the
// attachments live in S3. The objects themselves are not in the archive.
type S3Keys struct {
	Bucket   string   `json:"bucket"`
	Endpoint string   `json:"endpoint,omitempty"`
	Region   string   `json:"region,omitempty"`
	Keys     []string `json:"keys"`
}

// Layout is the data layout of the archive's source.
func (m Manifest) Layout() int { return max(m.LayoutVersion, 1) }

func dataPrefix(schema, table string) string {
	return dataDir + url.PathEscape(schema) + "/" + url.PathEscape(table) + "/"
}

// MissingFilesWarning describes the attachment files that rows referred to
// but that were not in storage when the archive was written, or "".
func (tr Trailer) MissingFilesWarning() string {
	n := len(tr.MissingFiles)
	if n == 0 {
		return ""
	}
	const show = 5
	list := tr.MissingFiles[:min(n, show)]
	more := ""
	if n > show {
		more = fmt.Sprintf(" and %d more", n-show)
	}
	return fmt.Sprintf("%d attachment file(s) that records refer to were missing from storage and are not in the archive: %s%s.",
		n, strings.Join(list, ", "), more)
}
