package recovery_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/testutil"
)

func TestKeyTextRoundTripAndID(t *testing.T) {
	k, err := recovery.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	back, err := recovery.ParseKey("  " + k.String() + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if back.String() != k.String() || back.ID() != k.ID() || len(k.ID()) != 16 {
		t.Fatalf("round trip: %s vs %s, id %s", k, back, k.ID())
	}
	other, _ := recovery.GenerateKey()
	if other.ID() == k.ID() {
		t.Fatal("two keys with one id")
	}
	for _, bad := range []string{"", "deskdb-rk1-", "deskdb-rk1-AAAA", "rk-" + k.String(), strings.TrimSuffix(k.String(), "A") + "!"} {
		if _, err := recovery.ParseKey(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestKeyNeverPrintsItself(t *testing.T) {
	k, _ := recovery.GenerateKey()
	for _, s := range []string{fmt.Sprint(k), fmt.Sprintf("%v %+v %#v %s", k, k, k, k), fmt.Sprint(struct{ K *recovery.Key }{k})} {
		if strings.Contains(s, "deskdb-rk1-") {
			t.Errorf("a formatted key shows the key: %s", s)
		}
	}
}

func TestWrapUnwrap(t *testing.T) {
	k, _ := recovery.GenerateKey()
	data := bytes.Repeat([]byte{9}, 32)
	w, err := k.Wrap(data, "deskdb.backup_archive")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(w, data) {
		t.Fatal("the wrapped key holds the key")
	}
	if got, err := k.Unwrap(w, "deskdb.backup_archive"); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("unwrap: %v", err)
	}
	if _, err := k.Unwrap(w, "other"); !errors.Is(err, recovery.ErrWrongKey) {
		t.Errorf("wrong context: %v", err)
	}
	other, _ := recovery.GenerateKey()
	if _, err := other.Unwrap(w, "deskdb.backup_archive"); !errors.Is(err, recovery.ErrWrongKey) {
		t.Errorf("wrong key: %v", err)
	}
	w[len(w)-1] ^= 1
	if _, err := k.Unwrap(w, "deskdb.backup_archive"); !errors.Is(err, recovery.ErrWrongKey) {
		t.Errorf("tampered: %v", err)
	}
	if _, err := k.Unwrap(nil, "x"); !errors.Is(err, recovery.ErrWrongKey) {
		t.Errorf("empty: %v", err)
	}
	w2, _ := k.Wrap(data, "deskdb.backup_archive")
	w3, _ := k.Wrap(data, "deskdb.backup_archive")
	if bytes.Equal(w2, w3) {
		t.Error("two wraps are identical: the nonce is not random")
	}
}

func TestKitTextParsesBack(t *testing.T) {
	rk, _ := recovery.GenerateKey()
	sk := secrets.GenerateKey()
	kit := recovery.Kit{Instance: "https://db.example.org", SecretKey: sk, RecoveryKey: rk, CheckCode: recovery.CheckCode(sk, rk)}
	kit.Created, _ = parseTime("2026-12-05T10:00:00Z")
	text := kit.Text()
	for _, label := range []string{"Secret key:", "Recovery key:", "Check code:", "Instance:", "Created:", "deskdb restore"} {
		if !strings.Contains(text, label) {
			t.Errorf("the kit lacks %q", label)
		}
	}
	// CRLF, indentation and surrounding blank lines are tolerated.
	mangled := "\r\n\r\n  " + strings.ReplaceAll(text, "\n", "\r\n") + "\r\n\r\n"
	got, err := recovery.ParseKit(strings.NewReader(mangled))
	if err != nil {
		t.Fatal(err)
	}
	if got.RecoveryKey.String() != rk.String() || got.SecretKey != sk || got.Instance != kit.Instance ||
		got.CheckCode != kit.CheckCode || !got.Created.Equal(kit.Created) {
		t.Fatalf("parsed %+v", got)
	}
	if _, err := recovery.ParseKit(strings.NewReader("Secret key: x\nCheck code: AAAA-AAAA")); err == nil {
		t.Error("a kit without a recovery key parsed")
	}
	if _, err := recovery.ParseKit(strings.NewReader("Recovery key: nonsense")); err == nil {
		t.Error("a damaged recovery key parsed")
	}
}

func TestCheckCode(t *testing.T) {
	rk, _ := recovery.GenerateKey()
	sk := secrets.GenerateKey()
	code := recovery.CheckCode(sk, rk)
	if len(code) != 9 || code[4] != '-' || strings.ContainsAny(code, "ILOU") {
		t.Fatalf("code %q", code)
	}
	if recovery.CheckCode(sk, rk) != code {
		t.Error("not deterministic")
	}
	if recovery.CheckCode(secrets.GenerateKey(), rk) == code {
		t.Error("the code does not depend on the secret key")
	}
	other, _ := recovery.GenerateKey()
	if recovery.CheckCode(sk, other) == code {
		t.Error("the code does not depend on the recovery key")
	}
	typed := " " + strings.ToLower(strings.ReplaceAll(code, "-", "")) + " "
	if !recovery.CodesEqual(typed, code) {
		t.Errorf("a code typed in lower case without the dash is refused: %q", typed)
	}
	if recovery.CodesEqual("0000-0000", code) {
		t.Error("a wrong code matches")
	}
}

func ring(t *testing.T, b byte) *secrets.Keyring {
	t.Helper()
	k, err := secrets.NewKeyring(1, bytes.Repeat([]byte{b}, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestStore(t *testing.T) {
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	ctx := context.Background()
	k := ring(t, 3)

	if _, err := recovery.Current(ctx, pool, k); !errors.Is(err, recovery.ErrNoKey) {
		t.Fatalf("before Ensure: %v", err)
	}
	if _, err := recovery.Ensure(ctx, pool, nil); !errors.Is(err, secrets.ErrNoKey) {
		t.Fatalf("no keyring: %v", err)
	}

	// Concurrent first calls agree on one key.
	var wg sync.WaitGroup
	ids := make([]string, 6)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key, err := recovery.Ensure(ctx, pool, k)
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = key.ID()
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] || id == "" {
			t.Fatalf("Ensure disagreed: %v", ids)
		}
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.recovery_keys`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d keys stored", n)
	}

	// The stored key is sealed: neither the text nor the raw bytes are in the row.
	cur, _ := recovery.Current(ctx, pool, k)
	var sealed []byte
	_ = pool.QueryRow(ctx, `SELECT sealed_key FROM deskdb.recovery_keys`).Scan(&sealed)
	if _, err := secrets.KeyVersion(sealed); err != nil || strings.Contains(string(sealed), cur.String()) {
		t.Fatal("the recovery key is not sealed")
	}
	// A different secret key cannot read it.
	if _, err := recovery.Current(ctx, pool, ring(t, 4)); err == nil {
		t.Fatal("the recovery key opened with another secret key")
	}

	st, err := recovery.Status(ctx, pool)
	if err != nil || st.Confirmed || st.KeyID != cur.ID() {
		t.Fatalf("status %+v %v", st, err)
	}

	// Rotation keeps the old key, retires it, and makes the kit unconfirmed.
	user := testutil.NewUser(t, pool, "a@example.org", "A")
	// The runtime role may not create the signing key; the server does it
	// through the owner at start.
	if err := pqsign.NewStore(testutil.OwnerPool(t, pool), k).Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	kit, _ := recovery.Build(ctx, pool, k, "https://x")
	if err := recovery.Confirm(ctx, pool, k, "https://x", user.ID, kit.CheckCode); err != nil {
		t.Fatal(err)
	}
	if st, _ := recovery.Status(ctx, pool); !st.Confirmed {
		t.Fatal("not confirmed")
	}
	fresh, err := recovery.Rotate(ctx, pool, k, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	all, err := recovery.All(ctx, pool, k)
	if err != nil || len(all) != 2 || all[0].ID() != fresh.ID() || all[1].ID() != cur.ID() {
		t.Fatalf("All: %v %v", all, err)
	}
	if now, _ := recovery.Current(ctx, pool, k); now.ID() != fresh.ID() {
		t.Fatal("the current key is not the new one")
	}
	if st, _ := recovery.Status(ctx, pool); st.Confirmed || st.KeyID != fresh.ID() {
		t.Fatalf("after rotation %+v", st)
	}
	// The old kit's code no longer confirms.
	if err := recovery.Confirm(ctx, pool, k, "https://x", user.ID, kit.CheckCode); !errors.Is(err, recovery.ErrBadCode) {
		t.Fatalf("old code: %v", err)
	}

	// Audit events carry no key material.
	rows, _ := pool.Query(ctx, `SELECT details::text FROM deskdb.audit_events WHERE action LIKE 'recovery.%'`)
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var d string
		_ = rows.Scan(&d)
		seen++
		for _, secret := range []string{cur.String(), fresh.String(), kit.SecretKey, kit.CheckCode} {
			if strings.Contains(d, secret) {
				t.Errorf("an audit event holds key material: %s", d)
			}
		}
	}
	if seen != 2 { // confirm, rotate
		t.Errorf("%d recovery audit events, want 2", seen)
	}
}

func parseTime(s string) (t time.Time, err error) { return time.Parse(time.RFC3339, s) }
