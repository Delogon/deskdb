package backup

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Delogon/deskdb/internal/backup/crypt"
)

// maxJSONEntry bounds the JSON entries read into memory.
const maxJSONEntry = 64 << 20

// ErrCorrupt wraps every complaint about the archive itself.
var ErrCorrupt = errors.New("the archive is damaged or not a DeskDB archive")

func corrupt(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorrupt, fmt.Sprintf(format, args...))
}

// archiveSummary is what a verification pass learns.
type archiveSummary struct {
	manifest  Manifest
	trailer   Trailer
	files     int
	fileBytes int64
	dataBytes int64
	hasS3Keys bool
	signature crypt.SignatureStatus
}

func readJSON(r io.Reader, size int64, v any) error {
	if size > maxJSONEntry {
		return corrupt("a metadata entry is %d bytes", size)
	}
	if err := json.NewDecoder(io.LimitReader(r, maxJSONEntry)).Decode(v); err != nil {
		return corrupt("%v", err)
	}
	return nil
}

// verifyArchive reads the whole archive once and checks it against the
// checksums in its trailer. It does not touch the database.
func verifyArchive(src io.Reader) (*archiveSummary, error) { return verifyArchiveTee(src, nil) }

// verifyArchiveTee is verifyArchive that also copies the bytes of the dumps,
// as they stream by, to the writer that dumps returns for an entry (M5-S06:
// pg_restore --list and the restore drill read a dump in the same pass that
// checks the checksums). dumps is called for every entry, in order, with the
// manifest once it was read. Errors of the writers are the caller's business
// and never stop the pass.
func verifyArchiveTee(src io.Reader, dumps func(m Manifest, entry string) io.Writer) (*archiveSummary, error) {
	gz, err := gzip.NewReader(src)
	if err != nil {
		return nil, corrupt("not a gzip stream: %v", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)

	sum := &archiveSummary{}
	seen := map[string]EntryInfo{}
	haveTrailer := false
	for first := true; ; first = false {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, corrupt("%v", err)
		}
		if haveTrailer {
			return nil, corrupt("entry %s follows the trailer", h.Name)
		}
		if first && h.Name != manifestName {
			return nil, corrupt("the first entry is %q, not %s", h.Name, manifestName)
		}
		if h.Typeflag != tar.TypeReg {
			return nil, corrupt("entry %s is not a regular file", h.Name)
		}
		if _, dup := seen[h.Name]; dup {
			return nil, corrupt("entry %s appears twice", h.Name)
		}
		hash := sha256.New()
		body := io.TeeReader(tr, hash)
		if dumps != nil && h.Name != manifestName {
			if w := dumps(sum.manifest, h.Name); w != nil {
				body = io.TeeReader(body, w)
			}
		}
		switch h.Name {
		case manifestName:
			if err := readJSON(body, h.Size, &sum.manifest); err != nil {
				return nil, err
			}
		case trailerName:
			if err := readJSON(body, h.Size, &sum.trailer); err != nil {
				return nil, err
			}
			haveTrailer = true
		}
		// Whatever the JSON decoder left unread still has to be hashed.
		n, err := io.Copy(io.Discard, body)
		if err != nil {
			return nil, corrupt("read %s: %v", h.Name, err)
		}
		_ = n
		seen[h.Name] = EntryInfo{Name: h.Name, Size: h.Size, SHA256: hex.EncodeToString(hash.Sum(nil))}
		switch {
		case strings.HasPrefix(h.Name, filesDir):
			sum.files++
			sum.fileBytes += h.Size
		case strings.HasPrefix(h.Name, dataDir), strings.HasPrefix(h.Name, dumpDir), strings.HasPrefix(h.Name, appDir):
			sum.dataBytes += h.Size
		case h.Name == s3KeysName:
			sum.hasS3Keys = true
		}
	}
	if sum.manifest.Kind != Kind {
		return nil, corrupt("the manifest is missing or is not a DeskDB manifest")
	}
	if !haveTrailer {
		return nil, corrupt("the trailer is missing, the archive is incomplete")
	}
	listed := map[string]EntryInfo{}
	for _, e := range sum.trailer.Entries {
		listed[e.Name] = e
	}
	for name, got := range seen {
		if name == trailerName {
			continue
		}
		want, ok := listed[name]
		if !ok {
			return nil, corrupt("entry %s is not listed in the trailer", name)
		}
		if want.SHA256 != got.SHA256 || want.Size != got.Size {
			return nil, corrupt("checksum mismatch for %s", entryLabel(name))
		}
	}
	for name := range listed {
		if _, ok := seen[name]; !ok {
			return nil, corrupt("entry %s is listed in the trailer but missing", name)
		}
	}
	if err := sum.checkApps(); err != nil {
		return nil, err
	}
	// M5-S15: a signature must hold; whether it is the right one is judged by
	// the caller (SignatureStatus.Assess).
	if sum.signature, err = checkSignature(sum.trailer); err != nil {
		return nil, err
	}
	return sum, nil
}
