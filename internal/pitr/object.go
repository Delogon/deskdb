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

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/targets"
)

// encoding says how an object is stored.
type encoding struct {
	// compress with gzip (WAL files). Base backup files come compressed.
	compress bool
	// key encrypts; disabled means plain.
	key backup.KeySource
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
	var enc *backup.EncryptWriter
	if e.encrypted() {
		if enc, err = backup.NewEncryptWriter(bw, e.key); err != nil {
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

// openObject reads an object back as its plain bytes: decrypted with keys
// when it is encrypted, decompressed when it is a WAL file.
func openObject(ctx context.Context, tg targets.Target, name string, keys backup.KeySource) (io.ReadCloser, error) {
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
		dr, err := backup.NewDecryptReader(r, keys)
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
func existingCopy(ctx context.Context, tg targets.Target, name string, keys backup.KeySource, wantSHA string) (targets.Receipt, bool, error) {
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
		if r, err = backup.NewDecryptReader(r, keys); err != nil {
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
