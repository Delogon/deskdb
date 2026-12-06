// Package auditchain makes the audit log tamper-evident: every row of
// deskdb.audit_events carries a SHA-256 hash over the previous row's hash and
// its own content, a daily anchor records the head of the chain, retention
// leaves a pruning marker, and Verify checks all of it and names the first
// broken row. The chain itself is built by the database (migration 0051), in
// the transaction that commits the audit row; this package reads it, verifies
// it and runs the jobs around it. docs/AUDIT.md, "Tamper evidence", defines
// the encoding precisely enough for an outside verifier.
package auditchain

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"time"
)

// Version is the first bytes of every hash input. A change of the encoding
// gets a new version.
const Version = "deskdb-audit-v1"

// HashSize is the length of a hash in bytes.
const HashSize = sha256.Size

// Genesis is the hash before the first row of the chain: 32 zero bytes.
var Genesis = make([]byte, HashSize)

// Row is the content of an audit row that its hash covers, as the database
// reads it with the casts of Verify's query: ids as text (or nil), details as
// the text of the jsonb value, the time in microseconds since the Unix epoch.
type Row struct {
	Seq         int64
	ID          int64
	CreatedAtUS int64
	WorkspaceID *string
	ActorID     *string
	Action      string
	ObjectType  string
	ObjectID    string
	IP          string
	UserAgent   string
	Details     string
}

// RowHash computes the hash of a row given the hash of the row before it
// (Genesis for the first).
//
// The input is Version, then prev (32 bytes), then for each of Seq, ID,
// CreatedAtUS (decimal text), WorkspaceID, ActorID, Action, ObjectType,
// ObjectID, IP, UserAgent, Details one field: a single 0x00 byte for NULL,
// otherwise 0x01, the byte length as 8 bytes big-endian, and the UTF-8 bytes.
func RowHash(prev []byte, r Row) []byte {
	h := sha256.New()
	h.Write([]byte(Version))
	h.Write(prev)
	field := func(v *string) {
		if v == nil {
			h.Write([]byte{0})
			return
		}
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(*v)))
		h.Write([]byte{1})
		h.Write(n[:])
		h.Write([]byte(*v))
	}
	text := func(v string) { field(&v) }
	text(strconv.FormatInt(r.Seq, 10))
	text(strconv.FormatInt(r.ID, 10))
	text(strconv.FormatInt(r.CreatedAtUS, 10))
	field(r.WorkspaceID)
	field(r.ActorID)
	text(r.Action)
	text(r.ObjectType)
	text(r.ObjectID)
	text(r.IP)
	text(r.UserAgent)
	text(r.Details)
	return h.Sum(nil)
}

// Hex writes a hash the way the manifests, the API and the command show it.
func Hex(h []byte) string { return hex.EncodeToString(h) }

// anchorPayload is what a signature of an anchor covers.
func anchorPayload(headSeq int64, headHash []byte, rows int64, at time.Time) []byte {
	return []byte("deskdb-audit-anchor-v1\n" + strconv.FormatInt(headSeq, 10) + "\n" + Hex(headHash) + "\n" +
		strconv.FormatInt(rows, 10) + "\n" + strconv.FormatInt(at.UnixMicro(), 10))
}

// prunePayload is what a signature of a pruning marker covers.
func prunePayload(throughSeq int64, lastHash []byte, rows int64, cutoff time.Time) []byte {
	return []byte("deskdb-audit-prune-v1\n" + strconv.FormatInt(throughSeq, 10) + "\n" + Hex(lastHash) + "\n" +
		strconv.FormatInt(rows, 10) + "\n" + strconv.FormatInt(cutoff.UnixMicro(), 10))
}
