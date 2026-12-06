package tlsserve

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/acme/autocert"

	"github.com/Delogon/deskdb/internal/secrets"
)

// SealedCache is an autocert.Cache that keeps every entry (the ACME account
// key, certificates and their private keys) sealed with the instance key in
// one file each under a directory of the data directory. Files are mode 0600
// in a 0700 directory. An entry that cannot be opened (the key changed) counts
// as missing: autocert then asks the CA again instead of failing for good.
type SealedCache struct {
	dir     string
	keyring *secrets.Keyring
}

var _ autocert.Cache = (*SealedCache)(nil)

// NewSealedCache creates the directory if needed.
func NewSealedCache(dir string, keyring *secrets.Keyring) (*SealedCache, error) {
	if keyring == nil {
		return nil, errors.New("the certificate cache is sealed with the instance secret key, which is not available")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("certificate cache: %w", err)
	}
	return &SealedCache{dir: dir, keyring: keyring}, nil
}

// fileName maps a cache key to a safe file name: autocert keys are host names
// and a few fixed words, but nothing here trusts that.
func fileName(key string) string {
	var b strings.Builder
	b.WriteString("k-")
	for _, c := range []byte(key) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '+':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02x", c)
		}
	}
	b.WriteString(".sealed")
	return b.String()
}

func sealContext(key string) string { return "tls-cache:" + key }

// Get implements autocert.Cache.
func (c *SealedCache) Get(ctx context.Context, key string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sealed, err := os.ReadFile(filepath.Join(c.dir, fileName(key)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, autocert.ErrCacheMiss
	}
	if err != nil {
		return nil, err
	}
	plain, err := c.keyring.Open(sealed, sealContext(key))
	if err != nil {
		return nil, autocert.ErrCacheMiss
	}
	return plain, nil
}

// Put implements autocert.Cache.
func (c *SealedCache) Put(ctx context.Context, key string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sealed, err := c.keyring.Seal(data, sealContext(key))
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir, ".put-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(sealed); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(c.dir, fileName(key)))
}

// Delete implements autocert.Cache.
func (c *SealedCache) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(c.dir, fileName(key)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
