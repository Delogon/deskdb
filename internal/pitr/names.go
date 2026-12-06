// Package pitr is point-in-time recovery (M5-S12, docs/PITR.md): the WAL
// shipper that empties PostgreSQL's archive spool into the backup targets,
// the weekly base backup, the chains they make, retention, the backpressure
// that breaks a chain on purpose rather than fill a disk, the status the
// admin panel, the metrics and the scorecard show, and the plan and staging
// of `deskdb restore --to`.
package pitr

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SegmentSize is the size of a WAL segment. DeskDB's clusters use the
// default; the shipper refuses segments of another size.
const SegmentSize = 16 << 20

// segmentsPerID is how many segments one "log id" (the middle 8 hex digits
// of a name) holds.
const segmentsPerID = 0x100000000 / SegmentSize

// WAL file kinds.
const (
	KindSegment = "segment"
	KindHistory = "history"
	KindBackup  = "backup"
	// KindPartial is the last, incomplete segment of a timeline that
	// PostgreSQL archives at promotion ("<segment>.partial").
	KindPartial = "partial"
)

// WALFile is a file name PostgreSQL archives.
type WALFile struct {
	Name     string
	Kind     string
	Timeline uint32
	// SegNo is the segment number (for a .backup or .partial file: of the
	// segment it belongs to). Zero for history files.
	SegNo uint64
}

var (
	segmentRe = regexp.MustCompile(`^([0-9A-F]{8})([0-9A-F]{8})([0-9A-F]{8})$`)
	historyRe = regexp.MustCompile(`^([0-9A-F]{8})\.history$`)
	backupRe  = regexp.MustCompile(`^([0-9A-F]{8})([0-9A-F]{8})([0-9A-F]{8})\.[0-9A-F]{8}\.backup$`)
	partialRe = regexp.MustCompile(`^([0-9A-F]{8})([0-9A-F]{8})([0-9A-F]{8})\.partial$`)
)

func hex32(s string) uint32 {
	n, _ := strconv.ParseUint(s, 16, 32)
	return uint32(n)
}

// timelineOf reads a timeline ID. PostgreSQL's are unsigned 32-bit, but
// the catalogue stores them as integer: an ID above 2^31-1 (which no real
// cluster reaches) is refused rather than wrapped.
func timelineOf(s string) (uint32, bool) {
	n, err := strconv.ParseUint(s, 16, 31)
	return uint32(n), err == nil
}

// ParseWALName reads a WAL file name. It returns false for anything else,
// such as the spool's own files.
func ParseWALName(name string) (WALFile, bool) {
	seg := func(m []string, kind string) (WALFile, bool) {
		lo := hex32(m[3])
		tl, ok := timelineOf(m[1])
		if lo >= segmentsPerID || !ok {
			return WALFile{}, false
		}
		return WALFile{Name: name, Kind: kind, Timeline: tl, SegNo: uint64(hex32(m[2]))*segmentsPerID + uint64(lo)}, true
	}
	if m := segmentRe.FindStringSubmatch(name); m != nil {
		return seg(m, KindSegment)
	}
	if m := backupRe.FindStringSubmatch(name); m != nil {
		return seg(m, KindBackup)
	}
	if m := partialRe.FindStringSubmatch(name); m != nil {
		return seg(m, KindPartial)
	}
	if m := historyRe.FindStringSubmatch(name); m != nil {
		tl, ok := timelineOf(m[1])
		if !ok {
			return WALFile{}, false
		}
		return WALFile{Name: name, Kind: KindHistory, Timeline: tl}, true
	}
	return WALFile{}, false
}

// SegmentName is the file name of a segment.
func SegmentName(timeline uint32, segno uint64) string {
	return fmt.Sprintf("%08X%08X%08X", timeline, segno/segmentsPerID, segno%segmentsPerID)
}

// SegNoOfLSN is the segment that holds an LSN written as "X/Y".
func SegNoOfLSN(lsn string) (uint64, error) {
	hi, lo, ok := strings.Cut(lsn, "/")
	if !ok {
		return 0, fmt.Errorf("pitr: %q is not an LSN", lsn)
	}
	h, err1 := strconv.ParseUint(hi, 16, 32)
	l, err2 := strconv.ParseUint(lo, 16, 32)
	if err1 != nil || err2 != nil {
		return 0, fmt.Errorf("pitr: %q is not an LSN", lsn)
	}
	return (h<<32 | l) / SegmentSize, nil
}

// Object name prefixes on the targets. Retention deletes only names it
// recorded; the dump backups' retention never matches them.
const (
	WALPrefix  = "deskdb-wal-"
	BasePrefix = "deskdb-base-"
	stampFmt   = "20060102T150405Z"
	// EncSuffix ends the name of an encrypted object.
	EncSuffix = ".enc"
	zstSuffix = ".zst"
)

// The files of a base backup, as pg_basebackup writes them.
const (
	FileBase     = "base.tar.gz"
	FileWAL      = "pg_wal.tar.gz"
	FileManifest = "backup_manifest"
)

// BaseFiles are the files of a base backup, in upload order.
var BaseFiles = []string{FileBase, FileWAL, FileManifest}

// WALObjectName names a shipped WAL file: the cluster, the file and the time
// the archive command copied it, so that a restore can plan from a listing.
func WALObjectName(sysid, wal string, archived time.Time, encrypted bool) string {
	n := WALPrefix + sysid + "-" + wal + "-" + archived.UTC().Format(stampFmt) + zstSuffix
	if encrypted {
		n += EncSuffix
	}
	return n
}

// BaseObjectPrefix is the common start of the objects of one base backup:
// the cluster, the end of the backup and the WAL file it starts in. The end
// is rounded up to the second, because a restore cannot stop before it.
func BaseObjectPrefix(sysid string, end time.Time, startSegment string) string {
	return BasePrefix + sysid + "-" + CeilSecond(end).Format(stampFmt) + "-" + startSegment + "-"
}

// CeilSecond rounds a time up to the next whole second, in UTC.
func CeilSecond(t time.Time) time.Time {
	t = t.UTC()
	if r := t.Truncate(time.Second); !r.Equal(t) {
		return r.Add(time.Second)
	}
	return t
}

// BaseObjectName names one file of a base backup.
func BaseObjectName(prefix, file string, encrypted bool) string {
	n := prefix + file
	if encrypted {
		n += EncSuffix
	}
	return n
}

// Object is what a target's object name says.
type Object struct {
	Name      string
	SysID     string
	Encrypted bool
	// WAL objects.
	WAL        *WALFile
	ArchivedAt time.Time
	// Base backup objects.
	BasePrefix   string
	BaseFile     string
	BaseEnd      time.Time
	StartSegment *WALFile
}

var (
	walObjRe  = regexp.MustCompile(`^deskdb-wal-([0-9]{1,20})-([0-9A-Za-z.]+)-([0-9]{8}T[0-9]{6}Z)\.zst(\.enc)?$`)
	baseObjRe = regexp.MustCompile(`^(deskdb-base-([0-9]{1,20})-([0-9]{8}T[0-9]{6}Z)-([0-9A-F]{24})-)(base\.tar\.gz|pg_wal\.tar\.gz|backup_manifest)(\.enc)?$`)
)

// ParseObjectName reads the name of a PITR object. It returns false for
// anything else (dump archives, foreign files).
func ParseObjectName(name string) (Object, bool) {
	if m := walObjRe.FindStringSubmatch(name); m != nil {
		w, ok := ParseWALName(m[2])
		at, err := time.Parse(stampFmt, m[3])
		if !ok || err != nil {
			return Object{}, false
		}
		return Object{Name: name, SysID: m[1], Encrypted: m[4] != "", WAL: &w, ArchivedAt: at}, true
	}
	if m := baseObjRe.FindStringSubmatch(name); m != nil {
		at, err := time.Parse(stampFmt, m[3])
		start, ok := ParseWALName(m[4])
		if err != nil || !ok {
			return Object{}, false
		}
		return Object{Name: name, SysID: m[2], Encrypted: m[6] != "", BasePrefix: m[1], BaseFile: m[5], BaseEnd: at, StartSegment: &start}, true
	}
	return Object{}, false
}
