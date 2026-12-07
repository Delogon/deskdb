package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/secrets"
)

func encryptedFile(t *testing.T, plain []byte, key crypt.KeySource) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.tar.gz.enc")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w, err := crypt.NewEncryptWriter(f, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func readAll(t *testing.T, f *os.File) []byte {
	t.Helper()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRestoreOpensPlainArchivesAsTheyAre(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plain.tar.gz")
	if err := os.WriteFile(path, []byte{0x1f, 0x8b, 8, 0, 1, 2, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	f, cleanup, err := openForRestore(path, decryptOptions{Stdout: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if f.Name() != path {
		t.Fatalf("opened %s", f.Name())
	}
}

func TestRestoreDecryptsWithAPassphraseFromFileEnvironmentOrPrompt(t *testing.T) {
	plain := bytes.Repeat([]byte("archive "), 20000)
	path := encryptedFile(t, plain, crypt.KeySource{Passphrase: "s3cret phrase"})
	dir := t.TempDir()
	passFile := filepath.Join(t.TempDir(), "pass")
	if err := os.WriteFile(passFile, []byte("s3cret phrase\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := map[string]decryptOptions{
		"file":   {PassphraseFile: passFile},
		"env":    {EnvPassphrase: "s3cret phrase"},
		"prompt": {Stdin: strings.NewReader("s3cret phrase\n")},
	}
	for name, o := range cases {
		o.Stdout, o.TempDir = &bytes.Buffer{}, dir
		f, cleanup, err := openForRestore(path, o)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := readAll(t, f); !bytes.Equal(got, plain) {
			t.Fatalf("%s: decrypted %d bytes, want %d", name, len(got), len(plain))
		}
		cleanup()
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("temporary files left behind: %v", entries)
	}

	for name, o := range map[string]decryptOptions{
		"wrong":     {EnvPassphrase: "nope", Stdout: io.Discard},
		"none":      {Stdin: strings.NewReader(""), Stdout: io.Discard},
		"empty":     {PassphraseFile: filepath.Join(t.TempDir(), "missing"), Stdout: io.Discard},
		"wrong key": {Keyring: mustKeyring(t, 1), Stdout: io.Discard},
	} {
		o.TempDir = dir
		if _, _, err := openForRestore(path, o); err == nil {
			t.Errorf("%s: decrypted", name)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("a failed decryption left files behind: %v", entries)
	}
}

func mustKeyring(t *testing.T, seed byte) *secrets.Keyring {
	t.Helper()
	k, err := secrets.NewKeyring(1, bytes.Repeat([]byte{seed}, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestRestoreDecryptsWithTheInstanceKey(t *testing.T) {
	plain := []byte("instance key archive")
	path := encryptedFile(t, plain, crypt.KeySource{Keyring: mustKeyring(t, 5)})
	f, cleanup, err := openForRestore(path, decryptOptions{Keyring: mustKeyring(t, 5), Stdout: io.Discard, TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if got := readAll(t, f); !bytes.Equal(got, plain) {
		t.Fatalf("got %q", got)
	}
	if _, _, err := openForRestore(path, decryptOptions{Stdout: io.Discard}); err == nil || !strings.Contains(err.Error(), "DESKDB_SECRET_KEY") {
		t.Fatalf("without the key: %v", err)
	}
	if _, _, err := openForRestore(path, decryptOptions{Keyring: mustKeyring(t, 6), Stdout: io.Discard}); err == nil {
		t.Fatal("decrypted with another key")
	}
}
