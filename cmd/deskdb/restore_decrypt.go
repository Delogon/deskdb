package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/secrets"
)

// decryptOptions say where the key of an encrypted archive can come from.
type decryptOptions struct {
	// PassphraseFile holds the passphrase (--passphrase-file).
	PassphraseFile string
	// EnvPassphrase is DESKDB_BACKUP_PASSPHRASE.
	EnvPassphrase string
	// Keyring is the instance's secret key, for archives encrypted with it.
	Keyring *secrets.Keyring
	// Stdin and Stdout are for asking for the passphrase.
	Stdin  io.Reader
	Stdout io.Writer
	// TempDir is where the decrypted copy goes. It needs as much space as
	// the plain archive.
	TempDir string
}

// openForRestore opens the archive for restore. A plain archive is opened as
// it is. An encrypted one (docs/BACKUP.md) is detected by its header, the
// key found (passphrase file, DESKDB_BACKUP_PASSPHRASE, a prompt, or the
// instance's secret key) and the archive decrypted to a temporary file that
// the returned cleanup removes.
func openForRestore(path string, o decryptOptions) (*os.File, func(), error) {
	src, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	header, encrypted, err := backup.IsEncrypted(src)
	if err != nil {
		_ = src.Close()
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if !encrypted {
		return src, func() { _ = src.Close() }, nil
	}
	defer func() { _ = src.Close() }()

	var key backup.KeySource
	switch header.Mode {
	case backup.EncryptionPassphrase:
		pass, err := o.passphrase()
		if err != nil {
			return nil, nil, err
		}
		key.Passphrase = pass
	case backup.EncryptionInstanceKey:
		if o.Keyring == nil {
			return nil, nil, errors.New("the archive is encrypted with the instance's secret key: set DESKDB_SECRET_KEY or DESKDB_SECRET_KEY_FILE to the key of the instance that wrote it")
		}
		key.Keyring = o.Keyring
	default:
		return nil, nil, fmt.Errorf("the archive uses the unknown encryption mode %q; this deskdb cannot read it", header.Mode)
	}

	if o.TempDir != "" {
		if err := os.MkdirAll(o.TempDir, 0o700); err != nil {
			return nil, nil, err
		}
	}
	tmp, err := os.CreateTemp(o.TempDir, ".deskdb-restore-*")
	if err != nil {
		return nil, nil, fmt.Errorf("create a temporary file for the decrypted archive: %w", err)
	}
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }
	_, _ = fmt.Fprintf(o.Stdout, "The archive is encrypted. Decrypting it to %s (as much space as the plain archive needs).\n", tmp.Name())
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, nil, err
	}
	w := bufio.NewWriterSize(tmp, 1<<20)
	if err := backup.DecryptTo(w, bufio.NewReaderSize(src, 1<<20), key); err != nil {
		cleanup()
		return nil, nil, err
	}
	if err := w.Flush(); err != nil {
		cleanup()
		return nil, nil, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, nil, err
	}
	return tmp, cleanup, nil
}

// passphrase finds the passphrase: the file, the environment, then a prompt.
func (o decryptOptions) passphrase() (string, error) {
	if o.PassphraseFile != "" {
		b, err := os.ReadFile(o.PassphraseFile)
		if err != nil {
			return "", fmt.Errorf("read the passphrase file: %w", err)
		}
		// Editors add a final newline that is not part of the passphrase.
		pass := strings.TrimRight(string(b), "\r\n")
		if pass == "" {
			return "", errors.New("the passphrase file is empty")
		}
		return pass, nil
	}
	if o.EnvPassphrase != "" {
		return o.EnvPassphrase, nil
	}
	if o.Stdin == nil {
		return "", errors.New("the archive is encrypted with a passphrase; give it with --passphrase-file <file>")
	}
	_, _ = fmt.Fprint(o.Stdout, "The archive is encrypted with a passphrase. Passphrase: ")
	restore := hideInput(o.Stdin)
	line, err := bufio.NewReader(o.Stdin).ReadString('\n')
	restore()
	_, _ = fmt.Fprintln(o.Stdout)
	pass := strings.TrimRight(line, "\r\n")
	if pass == "" {
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return "", errors.New("no passphrase was given; use --passphrase-file <file> when not running in a terminal")
	}
	return pass, nil
}

// hideInput switches off the echo of a terminal on stdin while the passphrase
// is typed, where stty is there to do it. Elsewhere the input stays visible.
// It returns the function that switches the echo back on.
func hideInput(in io.Reader) func() {
	f, ok := in.(*os.File)
	if !ok {
		return func() {}
	}
	if st, err := f.Stat(); err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return func() {}
	}
	off := exec.Command("stty", "-echo")
	off.Stdin = f
	if err := off.Run(); err != nil {
		return func() {}
	}
	return func() {
		on := exec.Command("stty", "echo")
		on.Stdin = f
		_ = on.Run()
	}
}
