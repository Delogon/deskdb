package integration

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/testutil"
	"github.com/Delogon/deskdb/internal/tlsseen"
)

// M5-S15: post-quantum status and policy.

// rewriteTrailer copies an archive and lets change adjust its trailer; the
// manifest is untouched, so only the trailer's signature can notice.
func rewriteTrailer(t testing.TB, path string, change func(*backup.Trailer)) string {
	t.Helper()
	in := openArchive(t, path)
	gz, err := gzip.NewReader(in)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == "trailer.json" {
			var trailer backup.Trailer
			if err := json.Unmarshal(body, &trailer); err != nil {
				t.Fatal(err)
			}
			change(&trailer)
			body, _ = json.Marshal(trailer)
			h.Size = int64(len(body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "trailer-rewritten.tar.gz")
	if err := os.WriteFile(out, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestBackupSignatureIsHybridAndBothMustVerify(t *testing.T) {
	s := start(t)
	s.admin()
	ctx := context.Background()
	if s.app.Signing == nil {
		t.Fatal("the app has no signing key")
	}
	pub, err := s.app.Signing.Public(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keyID := pub.ID()

	signed := s.engine(t.TempDir())
	signed.Signer = s.app.Signing
	path, _ := writeArchive(t, signed, backup.Instance())
	unsignedPath, _ := writeArchive(t, s.engine(t.TempDir()), backup.Instance())

	target := restoreTarget(t, "pq1")
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	preflight := func(p string, opts backup.RestoreOptions) (*backup.Plan, error) {
		return eng.Preflight(ctx, openArchive(t, p), opts)
	}

	t.Run("a signed archive is accepted and says by which key", func(t *testing.T) {
		plan, err := preflight(path, backup.RestoreOptions{TrustedSigningKeys: []string{keyID}})
		if err != nil {
			t.Fatal(err)
		}
		if !plan.Signature.Present || plan.Signature.KeyID != keyID ||
			!slices.Equal(plan.Signature.Algorithms, []string{pqsign.AlgEd25519, pqsign.AlgMLDSA65}) {
			t.Fatalf("signature: %+v", plan.Signature)
		}
		if len(plan.Warnings) != 0 {
			t.Fatalf("warnings: %v", plan.Warnings)
		}
	})
	t.Run("without a trusted key it warns with the key id", func(t *testing.T) {
		plan, err := preflight(path, backup.RestoreOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], keyID) {
			t.Fatalf("warnings: %v", plan.Warnings)
		}
	})
	t.Run("another key than the kit's is refused", func(t *testing.T) {
		_, err := preflight(path, backup.RestoreOptions{TrustedSigningKeys: []string{"00000000000000000000000000000000"}})
		if !errors.Is(err, crypt.ErrSignature) {
			t.Fatalf("error = %v, want ErrSignature", err)
		}
	})
	t.Run("an archive from before signing is accepted with a warning", func(t *testing.T) {
		plan, err := preflight(unsignedPath, backup.RestoreOptions{TrustedSigningKeys: []string{keyID}})
		if err != nil {
			t.Fatal(err)
		}
		if plan.Signature.Present || len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "not signed") {
			t.Fatalf("plan: %+v %v", plan.Signature, plan.Warnings)
		}
		if _, err := preflight(unsignedPath, backup.RestoreOptions{RequireSignature: true}); err == nil {
			t.Fatal("--require-signature accepted an unsigned archive")
		}
	})
	t.Run("a tampered manifest is refused even when the checksums are made to match", func(t *testing.T) {
		tampered := rewriteArchive(t, path, func(m *backup.Manifest) { m.Notes = append(m.Notes, "tampered") })
		_, err := preflight(tampered, backup.RestoreOptions{TrustedSigningKeys: []string{keyID}})
		if !errors.Is(err, crypt.ErrSignature) {
			t.Fatalf("error = %v, want ErrSignature", err)
		}
	})
	for _, drop := range []string{pqsign.AlgEd25519, pqsign.AlgMLDSA65} {
		t.Run("a signature without "+drop+" is refused", func(t *testing.T) {
			one := rewriteTrailer(t, path, func(tr *backup.Trailer) {
				tr.Signature.Parts = slices.DeleteFunc(tr.Signature.Parts, func(p pqsign.Part) bool { return p.Alg == drop })
			})
			_, err := preflight(one, backup.RestoreOptions{TrustedSigningKeys: []string{keyID}})
			if !errors.Is(err, crypt.ErrSignature) || !errors.Is(err, pqsign.ErrNotSigned) {
				t.Fatalf("error = %v, want ErrSignature wrapping ErrNotSigned", err)
			}
		})
	}
	t.Run("a signature of another key swapped in is refused", func(t *testing.T) {
		other, _ := pqsign.Generate()
		forged := rewriteTrailer(t, path, func(tr *backup.Trailer) {
			sum := sha256.Sum256([]byte("whatever"))
			sig, _ := other.Sign(pqsign.ContextBackup, []byte(hex.EncodeToString(sum[:])))
			tr.Signature = &crypt.ArchiveSignature{Signature: sig, PublicKeys: other.Public()}
		})
		// It verifies against its own keys only for its own payload: it does not.
		if _, err := preflight(forged, backup.RestoreOptions{}); !errors.Is(err, crypt.ErrSignature) {
			t.Fatalf("error = %v, want ErrSignature", err)
		}
	})
}

func TestAuditAnchorsAreSignedAndTheCheckVerifiesThem(t *testing.T) {
	s, chain, ws := freshChain(t)
	ctx := context.Background()
	chainEvents(t, s, ws, 3)
	if _, err := chain.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := chain.Anchor(ctx)
	if err != nil || a == nil {
		t.Fatalf("anchor: %v %v", a, err)
	}
	var alg string
	var sig []byte
	if err := s.pool.QueryRow(ctx, `SELECT signature_alg, signature FROM deskdb.audit_anchors WHERE id = $1`, a.ID).Scan(&alg, &sig); err != nil {
		t.Fatal(err)
	}
	if alg != pqsign.Algorithm || len(sig) == 0 {
		t.Fatalf("anchor signature: %q %d bytes", alg, len(sig))
	}
	v, err := chain.Verify(ctx)
	if err != nil || v.Status != auditchain.StatusOK || v.UnsignedAnchors != 0 {
		t.Fatalf("verify: %+v %v", v, err)
	}
	// Rewriting an anchor (as someone with database access would) is noticed.
	if _, err := s.owner().Exec(ctx, `ALTER TABLE deskdb.audit_anchors DISABLE TRIGGER USER`); err != nil {
		t.Skipf("cannot disable the anchor guards on this database: %v", err)
	}
	defer func() { _, _ = s.owner().Exec(ctx, `ALTER TABLE deskdb.audit_anchors ENABLE TRIGGER USER`) }()
	if _, err := s.owner().Exec(ctx, `UPDATE deskdb.audit_anchors SET row_count = row_count + 1 WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	v, err = chain.Verify(ctx)
	if err != nil || v.Status != auditchain.StatusBroken || v.Broken == nil || v.Broken.Code != auditchain.CodeBadSignature {
		t.Fatalf("a rewritten anchor: %+v %v", v, err)
	}
}

func TestRecoveryKitHoldsThePublicSigningKey(t *testing.T) {
	s := start(t)
	s.admin()
	ctx := context.Background()
	kit, err := recovery.Build(ctx, s.pool, s.app.Secrets, "test")
	if err != nil {
		t.Fatal(err)
	}
	pub, err := s.app.Signing.Public(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if kit.SigningKeyID != pub.ID() || kit.SigningKey != pub.Text() {
		t.Fatalf("kit: %q %q", kit.SigningKeyID, kit.SigningKey)
	}
	if strings.Contains(kit.Text(), "BEGIN PRIVATE") {
		t.Fatal("private key material in the kit")
	}
	parsed, err := recovery.ParseKit(strings.NewReader(kit.Text()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := pqsign.ParsePublicKeys(parsed.SigningKey)
	if err != nil || got.ID() != pub.ID() {
		t.Fatalf("the kit's signing key does not round trip: %v", err)
	}
	// The private halves are in the database only sealed.
	var sealed []byte
	if err := s.pool.QueryRow(ctx, `SELECT ed25519_sealed FROM deskdb.signing_keys`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, pub.Ed25519) || len(sealed) < 40 {
		t.Fatal("the private half is not sealed")
	}
}

func TestEncryptionSectionAndPolicy(t *testing.T) {
	s := start(t)
	c, ws := s.admin()
	t.Cleanup(func() {
		for _, class := range tlsseen.Classes {
			tlsseen.Default.SetRequire(class, nil)
		}
	})

	var st admin.EncryptionStatus
	c.ok(http.MethodGet, adminURL("encryption"), nil, &st)
	if st.Inbound.Mode != "proxy" || !strings.Contains(st.Inbound.Check, "-groups X25519MLKEM768") {
		t.Fatalf("inbound: %+v", st.Inbound)
	}
	if len(st.Classes) != len(tlsseen.Classes) || !st.Signing.Available || len(st.Signing.KeyID) != 32 {
		t.Fatalf("status: %+v", st)
	}
	// The test database link is plain TCP on loopback: it was recorded as such.
	var seen bool
	for _, d := range st.Destinations {
		if d.Class == tlsseen.ClassDatabase && d.Kind == "plaintext" {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("the database link was not recorded: %+v", st.Destinations)
	}

	c.ok(http.MethodPut, adminURL("encryption", "policy"), admin.EncryptionPolicy{Class: tlsseen.ClassSMTP, RequireHybrid: true}, &st)
	if !tlsseen.Default.Required(tlsseen.ClassSMTP) || tlsseen.Default.Required(tlsseen.ClassWebhook) {
		t.Fatal("the policy did not reach the recorder")
	}
	for _, cl := range st.Classes {
		if cl.Class == tlsseen.ClassSMTP && !cl.RequireHybrid {
			t.Fatal("the answer does not show the switch")
		}
	}
	c.ok(http.MethodPut, adminURL("encryption", "policy"), admin.EncryptionPolicy{Class: tlsseen.ClassSMTP, RequireHybrid: false}, &st)
	if tlsseen.Default.Required(tlsseen.ClassSMTP) {
		t.Fatal("the switch did not turn off")
	}
	if r := c.send(http.MethodPut, adminURL("encryption", "policy"), admin.EncryptionPolicy{Class: tlsseen.ClassDatabase, RequireHybrid: true}); r.status != http.StatusConflict {
		t.Fatalf("database class: status %d, want 409", r.status)
	}
	if r := c.send(http.MethodPut, adminURL("encryption", "policy"), admin.EncryptionPolicy{Class: "nope", RequireHybrid: true}); r.status != http.StatusUnprocessableEntity && r.status != http.StatusBadRequest {
		t.Fatalf("unknown class: status %d", r.status)
	}
	// Only an instance admin may read or change it.
	m := s.member(ws.ID, "member@example.com", "Mia", authz.RoleEditor)
	if r := m.send(http.MethodGet, adminURL("encryption"), nil); r.status != http.StatusForbidden && r.status != http.StatusNotFound {
		t.Fatalf("a member read the section: %d", r.status)
	}
}

func TestDatabaseLinkRequireHybridFailsClosedOnPlainTCP(t *testing.T) {
	url := testutil.DatabaseURL(t)
	tlsseen.Default.SetRequire(tlsseen.ClassDatabase, func() bool { return true })
	t.Cleanup(func() { tlsseen.Default.SetRequire(tlsseen.ClassDatabase, nil) })
	_, err := db.Open(context.Background(), url, 1)
	if err == nil || !tlsseen.IsRequireError(err) || !strings.Contains(err.Error(), tlsseen.DatabaseEnv) {
		t.Fatalf("a plain TCP link with the policy on: %v", err)
	}
}

// A single connection (the owner connections of reindex, the drill and the
// CLI) is under the same policy as the pool.
func TestDatabaseConnectRequireHybridFailsClosedOnPlainTCP(t *testing.T) {
	url := testutil.DatabaseURL(t)
	conn, err := db.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close(context.Background())
	tlsseen.Default.SetRequire(tlsseen.ClassDatabase, func() bool { return true })
	t.Cleanup(func() { tlsseen.Default.SetRequire(tlsseen.ClassDatabase, nil) })
	_, err = db.Connect(context.Background(), url)
	if err == nil || !tlsseen.IsRequireError(err) || !strings.Contains(err.Error(), tlsseen.DatabaseEnv) {
		t.Fatalf("a plain TCP link with the policy on: %v", err)
	}
}
