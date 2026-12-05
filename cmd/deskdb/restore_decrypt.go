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
	"github.com/Delogon/deskdb/internal/recovery"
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
	// KitFile (--kit) and RecoveryKeyFile (--recovery-key-file) hold the
	// recovery key of a recovery_key archive: the kit file of the instance
	// that wrote it, or just the key. Nothing else is needed to read one.
	KitFile, RecoveryKeyFile string
	// InstanceKeys, when set, returns the recovery keys of the instance this
	// restore runs against (recovery.All). It is called only for a
	// recovery_key archive, after the files, so that restoring from a kit
	// needs neither a secret key nor a database that has the keys.
	InstanceKeys func() []*recovery.Key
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

	key, err := o.keysFor(header)
	if err != nil {
		return nil, nil, err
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
		if errors.Is(err, backup.ErrNoRecoveryKey) {
			return nil, nil, fmt.Errorf("%w\nThe archive was written before the recovery key was rotated, or by another instance: use the recovery kit that was current when it was made", err)
		}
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

// keysFor finds the key an archive with this encryption header needs: the
// passphrase, the recovery key (from the kit or key file, else the instance's)
// or the instance's secret key.
func (o decryptOptions) keysFor(header *backup.EncryptionHeader) (backup.KeySource, error) {
	var key backup.KeySource
	switch header.Mode {
	case backup.EncryptionPassphrase:
		pass, err := o.passphrase()
		if err != nil {
			return backup.KeySource{}, err
		}
		key.Passphrase = pass
	case backup.EncryptionRecoveryKey:
		keys, err := o.recoveryKeys()
		if err != nil {
			return backup.KeySource{}, err
		}
		if !hasKeyID(keys, header.RecoveryKeyID) && o.InstanceKeys != nil {
			keys = append(keys, o.InstanceKeys()...)
		}
		if len(keys) == 0 {
			return backup.KeySource{}, fmt.Errorf("the archive is encrypted with recovery key %s: give the recovery kit of the instance that wrote it with --kit <file>, or the key with --recovery-key-file <file>", header.RecoveryKeyID)
		}
		key.RecoveryKeys = keys
	case backup.EncryptionInstanceKey:
		if o.Keyring == nil {
			return backup.KeySource{}, errors.New("the archive is encrypted with the instance's secret key: set DESKDB_SECRET_KEY or DESKDB_SECRET_KEY_FILE to the key of the instance that wrote it")
		}
		key.Keyring = o.Keyring
	default:
		return backup.KeySource{}, fmt.Errorf("the archive uses the unknown encryption mode %q; this deskdb cannot read it", header.Mode)
	}
	return key, nil
}

func hasKeyID(keys []*recovery.Key, id string) bool {
	for _, k := range keys {
		if k.ID() == id {
			return true
		}
	}
	return false
}

// recoveryKeys reads the keys named by --kit and --recovery-key-file.
func (o decryptOptions) recoveryKeys() ([]*recovery.Key, error) {
	var keys []*recovery.Key
	if o.KitFile != "" {
		f, err := os.Open(o.KitFile)
		if err != nil {
			return nil, fmt.Errorf("read the recovery kit: %w", err)
		}
		defer func() { _ = f.Close() }()
		kit, err := recovery.ParseKit(f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", o.KitFile, err)
		}
		keys = append(keys, kit.RecoveryKey)
	}
	if o.RecoveryKeyFile != "" {
		b, err := os.ReadFile(o.RecoveryKeyFile)
		if err != nil {
			return nil, fmt.Errorf("read the recovery key file: %w", err)
		}
		k, err := recovery.ParseKey(strings.TrimSpace(string(b)))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", o.RecoveryKeyFile, err)
		}
		keys = append(keys, k)
	}
	return keys, nil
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
