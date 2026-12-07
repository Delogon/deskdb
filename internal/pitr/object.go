package pitr

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
)

// encoding says how an object is stored.
type encoding struct {
	// compress with gzip (WAL files). Base backup files come compressed.
	compress bool
	// key encrypts; disabled means plain.
	key crypt.KeySource
}

func (e encoding) encrypted() bool { return e.key.Enabled() }

// newEncoder makes a gzip writer. gzip and not zstd: the standard library's
// is in the binary already (the backup archives). A segment is compressed
// without its zero tail (docs/PITR.md, "Compression"), which is where zstd
// would have won.
func newEncoder() (*gzip.Writer, error) {
	return gzip.NewWriterLevel(nil, gzip.DefaultCompression)
}

// putObject stores what src yields under name on tg: compressed, encrypted,
// under a temporary name until the target has checked size and checksum.
// zenc may be nil when e.compress is false.
func putObject(ctx context.Context, tg targets.Target, name string, src io.Reader, e encoding, zenc *gzip.Writer) (targets.Receipt, error) {
	up, err := tg.Create(ctx, name)
	if err != nil {
		return targets.Receipt{}, err
	}
	fail := func(err error) (targets.Receipt, error) {
		up.Abort(context.WithoutCancel(ctx))
		return targets.Receipt{}, err
	}
	bw := bufio.NewWriterSize(up, 64<<10)
	var w io.Writer = bw
	var enc *crypt.EncryptWriter
	if e.encrypted() {
		if enc, err = crypt.NewEncryptWriter(bw, e.key); err != nil {
			return fail(err)
		}
		w = enc
	}
	if e.compress {
		zenc.Reset(w)
		if _, err := io.Copy(zenc, src); err != nil {
			return fail(err)
		}
		if err := zenc.Close(); err != nil {
			return fail(err)
		}
	} else if _, err := io.Copy(w, src); err != nil {
		return fail(err)
	}
	if enc != nil {
		if err := enc.Close(); err != nil {
			return fail(err)
		}
	}
	if err := bw.Flush(); err != nil {
		return fail(err)
	}
	return up.Commit(ctx)
}

// zencPool holds gzip writers for concurrent uploads: a writer is reset
// before each use, and one writer serves one upload at a time.
var zencPool = sync.Pool{New: func() any {
	z, _ := newEncoder() // only fails for an invalid level
	return z
}}

// storeSpec says what storeOnTargets stores and how.
type storeSpec struct {
	Name string
	Path string
	// Limit, when not negative, stores only the first Limit bytes of the file.
	Limit int64
	Enc   encoding
	// Skip names the targets that hold a copy already.
	Skip func(destinations.PITRTarget) bool
	// Fallback is asked when the upload failed: it may accept an object that
	// the target holds already (a crash after the target's commit).
	Fallback func(ctx context.Context, t destinations.PITRTarget) (targets.Receipt, bool)
	// FailPrefix goes between the target's label and its error in a failure
	// text.
	FailPrefix string
	// Record builds the catalogue row of a stored copy.
	Record func(t destinations.PITRTarget, rcpt targets.Receipt) ObjectRecord
}

// storeOnTargets stores one file on every target that has no copy yet, the
// uploads running at the same time, and writes the catalogue rows afterwards.
// failed has one text per target that did not store it; err is a catalogue
// error.
func storeOnTargets(ctx context.Context, cat *Catalog, m *Metrics, ts []destinations.PITRTarget, sp storeSpec) (failed []string, err error) {
	type result struct {
		rcpt targets.Receipt
		err  error
		ran  bool
	}
	results := make([]result, len(ts))
	var wg sync.WaitGroup
	for i, t := range ts {
		if sp.Skip != nil && sp.Skip(t) {
			continue
		}
		if t.Err != nil || t.Target == nil {
			results[i].err = errors.New(errText(t.Err))
			continue
		}
		results[i].ran = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i].rcpt, results[i].err = storeOne(ctx, t, sp)
		}()
	}
	wg.Wait()
	for i, t := range ts {
		r := results[i]
		switch {
		case r.err != nil && r.ran:
			failed = append(failed, t.Label+": "+sp.FailPrefix+r.err.Error())
		case r.err != nil:
			failed = append(failed, t.Label+": "+r.err.Error())
		case r.ran:
			m.shipped()
			if err := cat.PutObject(ctx, sp.Record(t, r.rcpt)); err != nil {
				return failed, err
			}
		}
	}
	return failed, nil
}

// storeOne uploads the file to one target.
func storeOne(ctx context.Context, t destinations.PITRTarget, sp storeSpec) (targets.Receipt, error) {
	f, err := os.Open(sp.Path)
	if err != nil {
		return targets.Receipt{}, err
	}
	defer func() { _ = f.Close() }()
	var src io.Reader = f
	if sp.Limit >= 0 {
		src = io.LimitReader(f, sp.Limit)
	}
	var zenc *gzip.Writer
	if sp.Enc.compress {
		zenc = zencPool.Get().(*gzip.Writer)
		defer zencPool.Put(zenc)
	}
	rcpt, perr := putObject(ctx, t.Target, sp.Name, src, sp.Enc, zenc)
	if perr == nil {
		return rcpt, nil
	}
	if sp.Fallback != nil {
		if have, ok := sp.Fallback(ctx, t); ok {
			return have, nil
		}
	}
	return targets.Receipt{}, perr
}

// openObject reads an object back as its plain bytes: decrypted with keys
// when it is encrypted, decompressed when it is a WAL file.
func openObject(ctx context.Context, tg targets.Target, name string, keys crypt.KeySource) (io.ReadCloser, error) {
	info, ok := ParseObjectName(name)
	if !ok {
		return nil, fmt.Errorf("pitr: %s is not a point-in-time recovery object", name)
	}
	rc, _, err := tg.Open(ctx, name)
	if err != nil {
		return nil, err
	}
	var r io.Reader = bufio.NewReaderSize(rc, 64<<10)
	if info.Encrypted {
		dr, err := crypt.NewDecryptReader(r, keys)
		if err != nil {
			_ = rc.Close()
			return nil, err
		}
		r = dr
	}
	if info.WAL != nil {
		dec, err := gzip.NewReader(r)
		if err != nil {
			_ = rc.Close()
			return nil, err
		}
		dec.Multistream(false)
		return &closer{Reader: dec, close: func() error { _ = dec.Close(); return rc.Close() }}, nil
	}
	return &closer{Reader: r, close: rc.Close}, nil
}

type closer struct {
	io.Reader
	close func() error
}

func (c *closer) Close() error { return c.close() }

// fileSum reads a file and returns its size, its SHA-256 and the length of
// its data: the offset after its last byte that is not zero.
func fileSum(path string) (size int64, sum string, data int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", 0, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	buf := make([]byte, 64<<10)
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
			if end := len(bytes.TrimRight(buf[:n], "\x00")); end > 0 {
				data = size + int64(end)
			}
			size += int64(n)
		}
		if rerr == io.EOF {
			return size, hex.EncodeToString(h.Sum(nil)), data, nil
		}
		if rerr != nil {
			return 0, "", 0, rerr
		}
	}
}

// existingCopy checks whether a target already holds name with the given
// plain content: after a crash between the target's commit and the catalogue
// row, the object is there but unrecorded. An encrypted object differs on
// every upload, so the plain bytes are compared. It returns the receipt of
// the stored bytes when they match.
func existingCopy(ctx context.Context, tg targets.Target, name string, keys crypt.KeySource, wantSHA string) (targets.Receipt, bool, error) {
	info, ok := ParseObjectName(name)
	if !ok {
		return targets.Receipt{}, false, fmt.Errorf("pitr: %s is not a point-in-time recovery object", name)
	}
	rc, _, err := tg.Open(ctx, name)
	if err != nil {
		if errors.Is(err, targets.ErrNotFound) {
			return targets.Receipt{}, false, nil
		}
		return targets.Receipt{}, false, err
	}
	defer func() { _ = rc.Close() }()
	stored := sha256.New()
	cnt := &countWriter{}
	r := io.TeeReader(rc, io.MultiWriter(stored, cnt))
	if info.Encrypted {
		if r, err = crypt.NewDecryptReader(r, keys); err != nil {
			return targets.Receipt{}, false, err
		}
	}
	if info.WAL != nil {
		dec, err := gzip.NewReader(r)
		if err != nil {
			return targets.Receipt{}, false, nil // damaged or foreign: not a usable copy
		}
		defer func() { _ = dec.Close() }()
		r = dec
	}
	plain := sha256.New()
	n, err := io.Copy(plain, r)
	if err != nil {
		return targets.Receipt{}, false, nil // damaged or foreign: not a usable copy
	}
	// A segment is stored without its zero tail: hash it as the full file.
	if info.WAL != nil && info.WAL.Kind == KindSegment && n < SegmentSize {
		if _, err := io.CopyN(plain, zeros{}, SegmentSize-n); err != nil {
			return targets.Receipt{}, false, err
		}
	}
	if _, err := io.Copy(io.Discard, io.TeeReader(rc, io.MultiWriter(stored, cnt))); err != nil {
		return targets.Receipt{}, false, err
	}
	if hex.EncodeToString(plain.Sum(nil)) != wantSHA {
		return targets.Receipt{}, false, nil
	}
	return targets.Receipt{Size: cnt.n, SHA256: hex.EncodeToString(stored.Sum(nil)), ChecksumVerified: true}, true, nil
}

type countWriter struct{ n int64 }

func (c *countWriter) Write(p []byte) (int, error) { c.n += int64(len(p)); return len(p), nil }

// zeros reads as an endless run of zero bytes.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
