package crypt

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
)

// Archive encryption (#83, docs/BACKUP.md "Encrypted archives").
//
// An encrypted archive is the ordinary archive, encrypted as a stream of
// chunks with XChaCha20-Poly1305. Layout:
//
//	"DESKDBENC" 0x02          magic and format version (0x01 archives are still read)
//	uint16, big endian        length of the header
//	header                    JSON, EncryptionHeader
//	chunk*                    each: ciphertext of up to ChunkSize bytes + 16 bytes tag
//
// Every chunk is sealed with the nonce noncePrefix||counter (the counter
// counts chunks from 0) and the additional data SHA-256(magic..header)||final.
// The last chunk, possibly empty, carries final=1, so a stream cut short at a
// chunk boundary, chunks left out, reordered or taken from another archive all
// fail to open.
//
// The key comes from a passphrase (Argon2id over the salt in the header),
// from the instance's secret key (a random key for this archive is sealed with
// internal/secrets and kept in the header) or from the recovery key (M5-S04: a
// random key for this archive is wrapped by the recovery key, internal/recovery,
// and kept in the header, together with the recovery key's id). Only the
// recovery key mode needs version 0x02; new archives of every mode use it.

// Encryption modes.
const (
	EncryptionNone        = "none"
	EncryptionPassphrase  = "passphrase"
	EncryptionInstanceKey = "instance_key"
	// EncryptionRecoveryKey is the default: each archive has a random key,
	// wrapped by the instance's recovery key (M5-S04).
	EncryptionRecoveryKey = "recovery_key"
)

const (
	encMagicBase = "DESKDBENC"
	// encMagic is what new archives start with. Readers accept version 1 too.
	encMagic     = encMagicBase + "\x02"
	encVersion1  = 1
	encVersion2  = 2
	encChunkSize = 64 << 10
	encContext   = "deskdb.backup_archive"
	// The bounds a header's key derivation parameters must keep, so that a
	// crafted archive cannot make a restore allocate gigabytes.
	maxKDFMemoryKiB = 1 << 20
	maxKDFTime      = 16
	maxKDFThreads   = 16
)

// Argon2id parameters for new archives. Variables so tests can lower them.
var (
	kdfTime      uint32 = 3
	kdfMemoryKiB uint32 = 64 << 10
	kdfThreads   uint8  = 4
)

// ErrWrongKey is returned when an encrypted archive does not open with the
// given key. A damaged archive gives the same error, because authenticated
// encryption cannot tell the two apart; wrongKey adds which mode failed.
var ErrWrongKey = errors.New("backup: the archive does not decrypt")

// wrongKey wraps ErrWrongKey with the encryption mode that failed and the two
// possible causes, so that the message names the key to check.
func wrongKey(h *EncryptionHeader) error {
	switch h.Mode {
	case EncryptionPassphrase:
		return fmt.Errorf("%w with the passphrase: the passphrase is wrong, or the archive may be damaged", ErrWrongKey)
	case EncryptionRecoveryKey:
		return fmt.Errorf("%w with the recovery key %s: that key is not the right one for this archive (check the kit), or the archive may be damaged", ErrWrongKey, h.RecoveryKeyID)
	default:
		return fmt.Errorf("%w with the instance secret key (DESKDB_SECRET_KEY): the key is not the one that wrote this archive, or the archive may be damaged", ErrWrongKey)
	}
}

// ErrTruncated is returned when an encrypted archive ends before its last
// chunk.
var ErrTruncated = errors.New("backup: the encrypted archive is incomplete")

// ErrNoRecoveryKey is returned when an archive is wrapped by a recovery key
// that none of the given keys is. The error names the key's id.
var ErrNoRecoveryKey = errors.New("backup: the archive is encrypted with a recovery key that was not given")

// KeySource says how an archive is encrypted or decrypted. To write, a
// non-empty Passphrase selects the passphrase mode, else RecoveryKeys (the
// first is the current key) the recovery key mode, else Keyring is the
// instance key. To read, the header names the mode and the matching part is
// used; RecoveryKeys are tried by id.
type KeySource struct {
	Passphrase   string
	Keyring      *secrets.Keyring
	RecoveryKeys []*recovery.Key
}

// Enabled reports whether the source can write an encrypted archive.
func (k KeySource) Enabled() bool {
	return k.Passphrase != "" || len(k.RecoveryKeys) > 0 || k.Keyring != nil
}

// EncryptionHeader is the readable part of an encrypted archive.
type EncryptionHeader struct {
	Mode        string `json:"mode"`
	Chunk       int    `json:"chunk"`
	NoncePrefix []byte `json:"noncePrefix"`
	// Passphrase mode.
	KDF       string `json:"kdf,omitempty"`
	Salt      []byte `json:"salt,omitempty"`
	Time      uint32 `json:"time,omitempty"`
	MemoryKiB uint32 `json:"memoryKiB,omitempty"`
	Threads   uint8  `json:"threads,omitempty"`
	// Instance key mode: the archive's key, sealed with the secret key.
	SealedKey []byte `json:"sealedKey,omitempty"`
	// Recovery key mode (version 2): the archive's key wrapped by the
	// recovery key with this id.
	RecoveryKeyID string `json:"recovery_key_id,omitempty"`
	WrappedKey    []byte `json:"wrapped_key,omitempty"`
}

// IsEncrypted reports whether the file starts like an encrypted archive and,
// when it does, returns its header.
func IsEncrypted(r io.ReaderAt) (*EncryptionHeader, bool, error) {
	head := make([]byte, len(encMagic))
	if n, err := r.ReadAt(head, 0); n < len(head) {
		if err == nil || errors.Is(err, io.EOF) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if v := int(head[len(encMagicBase)]); string(head[:len(encMagicBase)]) != encMagicBase || (v != encVersion1 && v != encVersion2) {
		return nil, false, nil
	}
	h, _, err := readEncryptionHeader(io.NewSectionReader(r, 0, 1<<20))
	if err != nil {
		return nil, true, err
	}
	return h, true, nil
}

// readEncryptionHeader reads the magic and the header, and returns the bytes
// the chunks are bound to.
func readEncryptionHeader(r io.Reader) (*EncryptionHeader, []byte, error) {
	magic := make([]byte, len(encMagic))
	if _, err := io.ReadFull(r, magic); err != nil || string(magic[:len(encMagicBase)]) != encMagicBase {
		return nil, nil, errors.New("backup: not an encrypted archive")
	}
	version := int(magic[len(encMagicBase)])
	if version != encVersion1 && version != encVersion2 {
		return nil, nil, fmt.Errorf("backup: the encrypted archive has format version %d; this deskdb reads versions 1 and 2", version)
	}
	var n [2]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return nil, nil, ErrTruncated
	}
	body := make([]byte, binary.BigEndian.Uint16(n[:]))
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, nil, ErrTruncated
	}
	var h EncryptionHeader
	if err := json.Unmarshal(body, &h); err != nil {
		return nil, nil, fmt.Errorf("backup: the encryption header is damaged: %w", err)
	}
	if h.Chunk <= 0 || h.Chunk > 1<<24 || len(h.NoncePrefix) != chacha20poly1305.NonceSizeX-8 {
		return nil, nil, errors.New("backup: the encryption header is damaged")
	}
	if h.Mode == EncryptionRecoveryKey && version < encVersion2 {
		return nil, nil, errors.New("backup: the encryption header is damaged")
	}
	bound := sha256.Sum256(append(append(magic, n[:]...), body...))
	return &h, bound[:], nil
}

// deriveKey returns the archive key for a header.
func (k KeySource) deriveKey(h *EncryptionHeader) ([]byte, error) {
	switch h.Mode {
	case EncryptionPassphrase:
		if k.Passphrase == "" {
			return nil, errors.New("backup: the archive is encrypted with a passphrase; none was given")
		}
		if h.KDF != "argon2id" || h.Time == 0 || h.Time > maxKDFTime || h.MemoryKiB == 0 ||
			h.MemoryKiB > maxKDFMemoryKiB || h.Threads == 0 || h.Threads > maxKDFThreads || len(h.Salt) < 8 {
			return nil, errors.New("backup: the encryption header has unsupported key derivation parameters")
		}
		return argon2.IDKey([]byte(k.Passphrase), h.Salt, h.Time, h.MemoryKiB, h.Threads, chacha20poly1305.KeySize), nil
	case EncryptionInstanceKey:
		if k.Keyring == nil {
			return nil, errors.New("backup: the archive is encrypted with the instance secret key (DESKDB_SECRET_KEY); none is configured")
		}
		key, err := k.Keyring.Open(h.SealedKey, encContext)
		if err != nil {
			return nil, wrongKey(h)
		}
		if len(key) != chacha20poly1305.KeySize {
			return nil, wrongKey(h)
		}
		return key, nil
	case EncryptionRecoveryKey:
		if len(h.WrappedKey) == 0 || len(h.WrappedKey) > 256 || !recoveryIDRe.MatchString(h.RecoveryKeyID) {
			return nil, errors.New("backup: the encryption header is damaged")
		}
		for _, rk := range k.RecoveryKeys {
			if rk == nil || rk.ID() != h.RecoveryKeyID {
				continue
			}
			key, err := rk.Unwrap(h.WrappedKey, encContext)
			if err != nil || len(key) != chacha20poly1305.KeySize {
				return nil, wrongKey(h)
			}
			return key, nil
		}
		return nil, fmt.Errorf("%w: it needs recovery key %s", ErrNoRecoveryKey, h.RecoveryKeyID)
	}
	return nil, fmt.Errorf("backup: unknown encryption mode %q", h.Mode)
}

var recoveryIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// EncryptWriter encrypts what is written to it. Close writes the last chunk;
// it does not close the underlying writer.
type EncryptWriter struct {
	w      io.Writer
	aead   cipherAEAD
	prefix []byte
	bound  []byte
	buf    []byte
	n      uint64
	err    error
	closed bool
}

type cipherAEAD interface {
	Seal(dst, nonce, plaintext, additionalData []byte) []byte
	Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error)
}

// NewEncryptWriter writes the header to w and returns the writer that
// encrypts the rest.
func NewEncryptWriter(w io.Writer, k KeySource) (*EncryptWriter, error) {
	h := EncryptionHeader{Chunk: encChunkSize, NoncePrefix: make([]byte, chacha20poly1305.NonceSizeX-8)}
	if _, err := rand.Read(h.NoncePrefix); err != nil {
		return nil, fmt.Errorf("backup: random: %w", err)
	}
	var key []byte
	if k.Passphrase != "" {
		h.Mode, h.KDF, h.Time, h.MemoryKiB, h.Threads = EncryptionPassphrase, "argon2id", kdfTime, kdfMemoryKiB, kdfThreads
		h.Salt = make([]byte, 16)
		if _, err := rand.Read(h.Salt); err != nil {
			return nil, fmt.Errorf("backup: random: %w", err)
		}
		var err error
		if key, err = k.deriveKey(&h); err != nil {
			return nil, err
		}
	} else if len(k.RecoveryKeys) > 0 {
		cur := k.RecoveryKeys[0]
		if cur == nil {
			return nil, recovery.ErrNoKey
		}
		key = make([]byte, chacha20poly1305.KeySize)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("backup: random: %w", err)
		}
		wrapped, err := cur.Wrap(key, encContext)
		if err != nil {
			return nil, err
		}
		h.Mode, h.RecoveryKeyID, h.WrappedKey = EncryptionRecoveryKey, cur.ID(), wrapped
	} else {
		if k.Keyring == nil || k.Keyring.Version() == 0 {
			return nil, secrets.ErrNoKey
		}
		key = make([]byte, chacha20poly1305.KeySize)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("backup: random: %w", err)
		}
		sealed, err := k.Keyring.Seal(key, encContext)
		if err != nil {
			return nil, err
		}
		h.Mode, h.SealedKey = EncryptionInstanceKey, sealed
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	if len(body) > 1<<16-1 {
		return nil, errors.New("backup: the encryption header is too large")
	}
	var n [2]byte
	binary.BigEndian.PutUint16(n[:], uint16(len(body)))
	head := append(append([]byte(encMagic), n[:]...), body...)
	if _, err := w.Write(head); err != nil {
		return nil, err
	}
	bound := sha256.Sum256(head)
	return &EncryptWriter{w: w, aead: aead, prefix: h.NoncePrefix, bound: bound[:], buf: make([]byte, 0, encChunkSize+1)}, nil
}

func chunkNonce(prefix []byte, n uint64) []byte {
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	copy(nonce, prefix)
	binary.BigEndian.PutUint64(nonce[len(prefix):], n)
	return nonce
}

func chunkData(bound []byte, final bool) []byte {
	ad := make([]byte, 0, len(bound)+1)
	ad = append(ad, bound...)
	if final {
		return append(ad, 1)
	}
	return append(ad, 0)
}

func (e *EncryptWriter) flush(final bool) error {
	sealed := e.aead.Seal(nil, chunkNonce(e.prefix, e.n), e.buf, chunkData(e.bound, final))
	e.n++
	e.buf = e.buf[:0]
	_, err := e.w.Write(sealed)
	return err
}

// Write buffers p and writes every full chunk that is followed by more data.
func (e *EncryptWriter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	if e.closed {
		return 0, errors.New("backup: write to a closed encrypted stream")
	}
	total := len(p)
	for len(p) > 0 {
		// A full chunk is held back until more data proves it is not the last.
		if len(e.buf) == encChunkSize {
			if e.err = e.flush(false); e.err != nil {
				return total - len(p), e.err
			}
		}
		room := encChunkSize - len(e.buf)
		take := min(room, len(p))
		e.buf = append(e.buf, p[:take]...)
		p = p[take:]
	}
	return total, nil
}

// Close writes the last chunk.
func (e *EncryptWriter) Close() error {
	if e.closed {
		return e.err
	}
	e.closed = true
	if e.err == nil {
		e.err = e.flush(true)
	}
	return e.err
}

// DecryptReader decrypts an encrypted archive stream.
type DecryptReader struct {
	r      *bufio.Reader
	aead   cipherAEAD
	prefix []byte
	bound  []byte
	chunk  int
	header *EncryptionHeader
	n      uint64
	plain  []byte
	done   bool
	err    error
}

// NewDecryptReader reads the header from src and returns a reader of the
// plain archive. The key is checked when the first chunk is read.
func NewDecryptReader(src io.Reader, k KeySource) (*DecryptReader, error) {
	br := bufio.NewReaderSize(src, encChunkSize+chacha20poly1305.Overhead+1)
	h, bound, err := readEncryptionHeader(br)
	if err != nil {
		return nil, err
	}
	key, err := k.deriveKey(h)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	return &DecryptReader{r: br, aead: aead, prefix: h.NoncePrefix, bound: bound, chunk: h.Chunk, header: h}, nil
}

func (d *DecryptReader) next() error {
	sealedLen := d.chunk + chacha20poly1305.Overhead
	buf := make([]byte, sealedLen)
	n, err := io.ReadFull(d.r, buf)
	switch {
	case err == nil:
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		buf = buf[:n]
	default:
		return err
	}
	// A chunk is the last when nothing follows it.
	_, peekErr := d.r.Peek(1)
	final := errors.Is(peekErr, io.EOF)
	if len(buf) < chacha20poly1305.Overhead || (!final && len(buf) < sealedLen) {
		return ErrTruncated
	}
	plain, err := d.aead.Open(nil, chunkNonce(d.prefix, d.n), buf, chunkData(d.bound, final))
	if err != nil {
		if d.n == 0 {
			return wrongKey(d.header)
		}
		if final {
			// The stream may have been cut at a chunk boundary: the chunk
			// before was not marked final.
			return fmt.Errorf("%w (or damaged)", ErrTruncated)
		}
		return fmt.Errorf("backup: the encrypted archive is damaged at chunk %d", d.n)
	}
	d.n++
	d.plain = plain
	d.done = final
	return nil
}

// Read returns decrypted bytes.
func (d *DecryptReader) Read(p []byte) (int, error) {
	for len(d.plain) == 0 {
		if d.err != nil {
			return 0, d.err
		}
		if d.done {
			return 0, io.EOF
		}
		if d.err = d.next(); d.err != nil {
			return 0, d.err
		}
	}
	n := copy(p, d.plain)
	d.plain = d.plain[n:]
	return n, nil
}

// DecryptTo decrypts the encrypted archive read from src into w.
func DecryptTo(w io.Writer, src io.Reader, k KeySource) error {
	d, err := NewDecryptReader(src, k)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, d)
	return err
}

// OpenPlain returns the plain archive stream: src itself, or its decryption
// when it starts like an encrypted archive.
func OpenPlain(src io.Reader, keys KeySource) (r io.Reader, encrypted bool, err error) {
	br := bufio.NewReaderSize(src, 1<<16)
	head, perr := br.Peek(len(encMagicBase))
	if perr == nil && string(head) == encMagicBase {
		d, err := NewDecryptReader(br, keys)
		if err != nil {
			return nil, true, err
		}
		return d, true, nil
	}
	return br, false, nil
}
