package pqsign

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/secrets"
)

// The seal contexts bind a sealed private half to its purpose.
const (
	sealEd = "deskdb.signing_key.ed25519"
	sealML = "deskdb.signing_key.mldsa65"
)

// ErrNoKey is returned when the instance has no signing key yet.
var ErrNoKey = errors.New("pqsign: this instance has no signing key yet")

// DB is a pool or a transaction.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Store reads and creates the instance's signing keys, and signs and verifies
// with them. It implements auditchain.Signer.
type Store struct {
	db  DB
	key *secrets.Keyring

	// writer opens the connection that may add a key: the owner's, because
	// the runtime role only reads deskdb.signing_keys. Nil uses db.
	writer func(ctx context.Context) (DB, func(), error)

	mu      sync.Mutex
	current *Keys
	known   map[string]PublicKeys // every key, retired ones too
}

// NewStore returns the signing keys of the instance, sealed by key.
func NewStore(db DB, key *secrets.Keyring) *Store {
	return &Store{db: db, key: key, known: map[string]PublicKeys{}}
}

// SetKeyWriter makes Ensure insert a new key through the connection open
// returns (and release closes) instead of through the store's own: the
// runtime role has no INSERT on deskdb.signing_keys (migration 0054). Call it
// while the app is built.
func (s *Store) SetKeyWriter(open func(ctx context.Context) (DB, func(), error)) { s.writer = open }

// Ensure creates the instance's signing key on the first call (concurrent
// callers end up with the same key) and loads it.
func (s *Store) Ensure(ctx context.Context) error {
	if s.key == nil {
		return secrets.ErrNoKey
	}
	if err := s.load(ctx); err == nil {
		return nil
	} else if !errors.Is(err, ErrNoKey) {
		return err
	}
	k, err := Generate()
	if err != nil {
		return err
	}
	edSeed, mlSeed := k.Seeds()
	sealedEd, err := s.key.Seal(edSeed, sealEd)
	if err != nil {
		return err
	}
	sealedML, err := s.key.Seal(mlSeed, sealML)
	if err != nil {
		return err
	}
	pub := k.Public()
	w := s.db
	if s.writer != nil {
		wdb, release, err := s.writer(ctx)
		if err != nil {
			return fmt.Errorf("pqsign: connect to store the key: %w", err)
		}
		defer release()
		w = wdb
	}
	// The partial unique index lets one concurrent insert win.
	if _, err := w.Exec(ctx, `
		INSERT INTO deskdb.signing_keys (id, ed25519_public, ed25519_sealed, mldsa65_public, mldsa65_sealed)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
		pub.ID(), pub.Ed25519, sealedEd, pub.MLDSA65, sealedML); err != nil {
		return fmt.Errorf("pqsign: store the key (the runtime role may not: `deskdb maintain` creates it at its start, or `deskdb kit` with DESKDB_OWNER_DATABASE_URL): %w", err)
	}
	return s.load(ctx)
}

// load reads every key. The current one is opened; retired ones only verify.
func (s *Store) load(ctx context.Context) error {
	rows, err := s.db.Query(ctx, `
		SELECT id, state, ed25519_public, ed25519_sealed, mldsa65_public, mldsa65_sealed FROM deskdb.signing_keys`)
	if err != nil {
		return fmt.Errorf("pqsign: read the keys: %w", err)
	}
	defer rows.Close()
	known := map[string]PublicKeys{}
	var current *Keys
	for rows.Next() {
		var id, state string
		var p PublicKeys
		var sealedEd, sealedML []byte
		if err := rows.Scan(&id, &state, &p.Ed25519, &sealedEd, &p.MLDSA65, &sealedML); err != nil {
			return err
		}
		known[id] = p
		if state != "current" {
			continue
		}
		edSeed, err := s.key.Open(sealedEd, sealEd)
		if err != nil {
			return fmt.Errorf("pqsign: open the Ed25519 key (is the secret key the one that sealed it?): %w", err)
		}
		mlSeed, err := s.key.Open(sealedML, sealML)
		if err != nil {
			return fmt.Errorf("pqsign: open the ML-DSA-65 key: %w", err)
		}
		if current, err = FromSeeds(edSeed, mlSeed); err != nil {
			return err
		}
		if current.ID() != id {
			return fmt.Errorf("pqsign: the stored key %s does not match its private half", id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if current == nil {
		return ErrNoKey
	}
	s.mu.Lock()
	s.current, s.known = current, known
	s.mu.Unlock()
	return nil
}

// Public returns the public keys of the current key pair. ErrNoKey before
// Ensure.
func (s *Store) Public(ctx context.Context) (PublicKeys, error) {
	s.mu.Lock()
	cur := s.current
	s.mu.Unlock()
	if cur == nil {
		if err := s.load(ctx); err != nil {
			return PublicKeys{}, err
		}
		s.mu.Lock()
		cur = s.current
		s.mu.Unlock()
	}
	return cur.Public(), nil
}

// SignFor signs for a purpose with the current key.
func (s *Store) SignFor(ctx context.Context, context string, payload []byte) (Signature, error) {
	if _, err := s.Public(ctx); err != nil {
		return Signature{}, err
	}
	s.mu.Lock()
	cur := s.current
	s.mu.Unlock()
	return cur.Sign(context, payload)
}

// VerifyFor checks a signature against the stored key it names.
func (s *Store) VerifyFor(ctx context.Context, context string, payload []byte, sig Signature) error {
	s.mu.Lock()
	pub, ok := s.known[sig.KeyID]
	s.mu.Unlock()
	if !ok {
		if err := s.load(ctx); err != nil {
			return err
		}
		s.mu.Lock()
		pub, ok = s.known[sig.KeyID]
		s.mu.Unlock()
		if !ok {
			return fmt.Errorf("pqsign: the signature is by key %s, which this instance does not hold", sig.KeyID)
		}
	}
	return Verify(pub, context, payload, sig)
}

// Algorithm implements auditchain.Signer.
func (s *Store) Algorithm() string { return Algorithm }

// Sign implements auditchain.Signer: the signature is stored as JSON.
func (s *Store) Sign(ctx context.Context, payload []byte) ([]byte, error) {
	sig, err := s.SignFor(ctx, ContextAudit, payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(sig)
}

// Verify implements auditchain.Signer.
func (s *Store) Verify(ctx context.Context, payload, signature []byte) error {
	var sig Signature
	if err := json.Unmarshal(signature, &sig); err != nil {
		return fmt.Errorf("pqsign: the stored signature is not readable: %w", err)
	}
	return s.VerifyFor(ctx, ContextAudit, payload, sig)
}

// SignArchive signs a backup archive's trailer hash (backup.ArchiveSigner).
func (s *Store) SignArchive(ctx context.Context, payload []byte) (Signature, PublicKeys, error) {
	pub, err := s.Public(ctx)
	if err != nil {
		return Signature{}, PublicKeys{}, err
	}
	sig, err := s.SignFor(ctx, ContextBackup, payload)
	return sig, pub, err
}

// TrustedKeyIDs lists the ids of every key of the instance, retired ones too
// (backup.ArchiveSigner). Empty when they cannot be read.
func (s *Store) TrustedKeyIDs(ctx context.Context) []string { return KeyIDs(ctx, s.db) }

// KeyIDs reads the ids of the signing keys in a database without opening any
// private half, so it needs no secret key. A key counts only when its id is
// the one of its stored public halves, so a row made up of a bare id is not
// trusted. A database without the table (an older schema) has none.
func KeyIDs(ctx context.Context, db DB) []string {
	var present bool
	if err := db.QueryRow(ctx, `SELECT to_regclass('deskdb.signing_keys') IS NOT NULL`).Scan(&present); err != nil || !present {
		return nil
	}
	rows, err := db.Query(ctx, `SELECT id, ed25519_public, mldsa65_public FROM deskdb.signing_keys ORDER BY created_at`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		var p PublicKeys
		if rows.Scan(&id, &p.Ed25519, &p.MLDSA65) == nil && p.ID() == id {
			ids = append(ids, id)
		}
	}
	return ids
}
