package pitr

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/klauspost/compress/zstd"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/targets"
)

// encoding says how an object is stored.
type encoding struct {
	// compress with zstd (WAL files). Base backup files come compressed.
	compress bool
	// key encrypts; disabled means plain.
	key backup.KeySource
}

func (e encoding) encrypted() bool { return e.key.Enabled() }

// newEncoder makes a zstd encoder at its fastest level that keeps its memory
// small: one segment at a time, one goroutine.
func newEncoder() (*zstd.Encoder, error) {
	return zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1),
		zstd.WithLowerEncoderMem(true), zstd.WithWindowSize(1<<20))
}

// newDecoder makes the matching decoder.
func newDecoder() (*zstd.Decoder, error) {
	return zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
}

// putObject stores what src yields under name on tg: compressed, encrypted,
// under a temporary name until the target has checked size and checksum.
// zenc may be nil when e.compress is false.
func putObject(ctx context.Context, tg targets.Target, name string, src io.Reader, e encoding, zenc *zstd.Encoder) (targets.Receipt, error) {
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
		dec, err := newDecoder()
		if err != nil {
			_ = rc.Close()
			return nil, err
		}
		if err := dec.Reset(r); err != nil {
			dec.Close()
			_ = rc.Close()
			return nil, err
		}
		return &closer{Reader: dec, close: func() error { dec.Close(); return rc.Close() }}, nil
	}
	return &closer{Reader: r, close: rc.Close}, nil
}

type closer struct {
	io.Reader
	close func() error
}

func (c *closer) Close() error { return c.close() }

// fileSum reads a file and returns its size and SHA-256.
func fileSum(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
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
	var r io.Reader = io.TeeReader(rc, io.MultiWriter(stored, cnt))
	if info.Encrypted {
		if r, err = backup.NewDecryptReader(r, keys); err != nil {
			return targets.Receipt{}, false, err
		}
	}
	if info.WAL != nil {
		dec, err := newDecoder()
		if err != nil {
			return targets.Receipt{}, false, err
		}
		defer dec.Close()
		if err := dec.Reset(r); err != nil {
			return targets.Receipt{}, false, err
		}
		r = dec
	}
	plain := sha256.New()
	if _, err := io.Copy(plain, r); err != nil {
		return targets.Receipt{}, false, nil // damaged or foreign: not a usable copy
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
