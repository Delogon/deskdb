// Package backup writes and reads DeskDB archives: one gzip-compressed tar
// stream that holds the deskdb schema's data, the DDL and data of the base
// schemas, and the attachment files. docs/BACKUP.md describes the format.
//
// The archive is produced by this package alone. It needs no pg_dump, which
// the distroless image does not contain.
package backup

import (
	"net/url"
	"time"

	"github.com/google/uuid"
)

// FormatVersion is the archive layout this build writes and the only one it
// reads. A change that older readers cannot handle must raise it.
const FormatVersion = 1

// Kind marks an archive as ours.
const Kind = "deskdb-backup"

// Entry names. Data entries are split into chunks so that neither the writer
// nor the reader holds more than a few megabytes of a table at once.
const (
	manifestName = "manifest.json"
	trailerName  = "trailer.json"
	s3KeysName   = "attachments-s3.json"
	schemaDir    = "schema/"
	dataDir      = "data/"
	filesDir     = "attachments/"

	// chunkSize is the size at which a data chunk is closed.
	chunkSize = 4 << 20
)

// Scope selects what an archive contains. The zero value is the whole
// instance. A non-nil Base limits the archive to one base: its schema, its
// metadata rows in the deskdb schema and its attachment files. Snapshots use
// the base scope.
type Scope struct {
	Base *uuid.UUID
}

// Instance is the scope of a whole-installation backup.
func Instance() Scope { return Scope{} }

// OneBase is the scope of a single base.
func OneBase(id uuid.UUID) Scope { return Scope{Base: &id} }

// ScopeInfo is the scope as recorded in the manifest.
type ScopeInfo struct {
	// Kind is "instance" or "base".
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

// TableInfo describes one deskdb table whose rows are in the archive. The
// manifest lists them in load order: a table comes after the tables it
// references.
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
	// Tables are the deskdb tables in load order.
	Tables []TableInfo `json:"tables"`
	// Schemas are the base schemas, each described by schema/<name>.json.
	Schemas []string `json:"schemas"`
	// AttachmentBackend is "local", "s3" or "none".
	AttachmentBackend string `json:"attachmentBackend"`
	// Notes are things the archive does not cover, such as extensions in the
	// source database that DeskDB did not create.
	Notes []string `json:"notes,omitempty"`
}

// EntryInfo is the checksum record of one archive entry.
type EntryInfo struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	// Rows is the number of rows in a data chunk.
	Rows int64 `json:"rows,omitempty"`
}

// TableRows is the total row count of one dumped table.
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
	Entries   []EntryInfo     `json:"entries"`
	Tables    []TableRows     `json:"tables"`
	Sequences []SequenceValue `json:"sequences"`
	// MissingFiles are attachment keys that rows refer to but that were not
	// in the storage directory when the archive was written.
	MissingFiles []string `json:"missingFiles,omitempty"`
}

// S3Keys is the attachment manifest written instead of files when the
// attachments live in S3. The objects themselves are not in the archive.
type S3Keys struct {
	Bucket   string   `json:"bucket"`
	Endpoint string   `json:"endpoint,omitempty"`
	Region   string   `json:"region,omitempty"`
	Keys     []string `json:"keys"`
}

// SchemaDump is the DDL of one base schema, read from the catalog.
type SchemaDump struct {
	Name   string      `json:"name"`
	Tables []TableDump `json:"tables"`
}

// TableDump is one table of a base schema.
type TableDump struct {
	Name        string       `json:"name"`
	Columns     []ColumnDump `json:"columns"`
	Constraints []ObjectDef  `json:"constraints,omitempty"`
	Indexes     []ObjectDef  `json:"indexes,omitempty"`
	Triggers    []ObjectDef  `json:"triggers,omitempty"`
}

// ColumnDump is one column.
type ColumnDump struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	NotNull   bool   `json:"notNull,omitempty"`
	Default   string `json:"default,omitempty"`
	Collation string `json:"collation,omitempty"`
	// Identity is "ALWAYS" or "BY DEFAULT" for an identity column.
	Identity string `json:"identity,omitempty"`
	// Generated is the expression of a generated column and GeneratedKind
	// is "STORED" or "VIRTUAL".
	Generated     string `json:"generated,omitempty"`
	GeneratedKind string `json:"generatedKind,omitempty"`
}

// ObjectDef is a constraint, index or trigger with the definition the
// server itself prints.
type ObjectDef struct {
	Name string `json:"name"`
	Def  string `json:"def"`
	// Type is the pg_constraint.contype letter for constraints.
	Type string `json:"type,omitempty"`
}

// Layout is the data layout of the archive's source.
func (m Manifest) Layout() int { return max(m.LayoutVersion, 1) }

func dataPrefix(schema, table string) string {
	return dataDir + url.PathEscape(schema) + "/" + url.PathEscape(table) + "/"
}
