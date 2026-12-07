package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/secrets/secretstest"
	"github.com/Delogon/deskdb/internal/testutil"
)

// M5-S03: the recovery kit. The audit events of this file are the ones of
// audit.RecoveryKitShow, RecoveryKitConfirm and RecoveryKeyRotate.

func kitStatus(c *client) admin.KitStatus {
	var st admin.KitStatus
	c.ok(http.MethodGet, adminURL("recovery-kit"), nil, &st)
	return st
}

func TestTheKitIsShownUntilItIsConfirmed(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()

	// Right after setup the row fails, and the kit is waiting.
	var card admin.ScorecardReport
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &card)
	if row := scorecardRow(card, "secret_key"); row.Status != scorecard.StatusFailing || row.Code != "unconfirmed" || row.Fix.Action != "download_recovery_kit" {
		t.Fatalf("scorecard row: %+v", row)
	}
	if st := kitStatus(ada); !st.Available || st.Confirmed {
		t.Fatalf("status %+v", st)
	}

	var kit admin.KitMaterial
	ada.ok(http.MethodPost, adminURL("recovery-kit", "show"), nil, &kit)
	parsed, err := recovery.ParseKit(strings.NewReader(kit.Text))
	if err != nil {
		t.Fatal(err)
	}
	if kit.SecretKey != secretstest.Keyring(t, 7).KeyText() || parsed.RecoveryKey.String() != kit.RecoveryKey ||
		parsed.CheckCode != kit.CheckCode || kit.Instance != testutil.PublicOrigin ||
		kit.CheckCode != recovery.CheckCode(kit.SecretKey, parsed.RecoveryKey) {
		t.Fatalf("kit %+v", kit)
	}

	// A wrong code does not confirm; the right one does, in any case.
	ada.send(http.MethodPost, adminURL("recovery-kit", "confirm"), admin.KitConfirm{CheckCode: "0000-0000"}).
		refused(http.StatusUnprocessableEntity, "check code")
	if kitStatus(ada).Confirmed {
		t.Fatal("a wrong code confirmed the kit")
	}
	var st admin.KitStatus
	ada.ok(http.MethodPost, adminURL("recovery-kit", "confirm"), admin.KitConfirm{CheckCode: strings.ToLower(kit.CheckCode)}, &st)
	if !st.Confirmed || st.ConfirmedAt == nil {
		t.Fatalf("after confirming: %+v", st)
	}
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &card)
	if row := scorecardRow(card, "secret_key"); row.Status != scorecard.StatusPass {
		t.Fatalf("scorecard row after confirming: %+v", row)
	}

	// After confirmation the API never returns the key material again.
	r := ada.send(http.MethodPost, adminURL("recovery-kit", "show"), nil)
	r.refused(http.StatusConflict, "deskdb kit show")
	for _, secret := range []string{kit.SecretKey, kit.RecoveryKey, kit.CheckCode} {
		if bytes.Contains(r.body, []byte(secret)) {
			t.Fatal("a refused show still carries key material")
		}
		if bytes.Contains(ada.send(http.MethodGet, adminURL("recovery-kit"), nil).body, []byte(secret)) {
			t.Fatal("the status carries key material")
		}
		if bytes.Contains(ada.send(http.MethodGet, adminURL("scorecard"), nil).body, []byte(secret)) {
			t.Fatal("the scorecard carries key material")
		}
	}

	// Audit: shown once, confirmed once, and no key in any event.
	if auditCount(s, audit.RecoveryKitShow) != 1 || auditCount(s, audit.RecoveryKitConfirm) != 1 {
		t.Fatalf("audit events: show %d, confirm %d", auditCount(s, audit.RecoveryKitShow), auditCount(s, audit.RecoveryKitConfirm))
	}
	for _, d := range s.rows(`SELECT details::text FROM deskdb.audit_events WHERE action LIKE 'recovery.%'`) {
		for _, secret := range []string{kit.SecretKey, kit.RecoveryKey, kit.CheckCode} {
			if strings.Contains(d, secret) {
				t.Errorf("an audit event holds key material: %s", d)
			}
		}
	}
}

func TestOnlyAdminsReachTheKit(t *testing.T) {
	s := start(t)
	s.admin()
	eve := s.stranger("eve@example.org", "Eve")
	eve.send(http.MethodGet, adminURL("recovery-kit"), nil).wantStatus(http.StatusNotFound)
	eve.send(http.MethodPost, adminURL("recovery-kit", "show"), nil).wantStatus(http.StatusNotFound)
	eve.send(http.MethodPost, adminURL("recovery-kit", "confirm"), admin.KitConfirm{CheckCode: "AAAA-AAAA"}).wantStatus(http.StatusNotFound)
	s.browser().send(http.MethodPost, adminURL("recovery-kit", "show"), nil).wantStatus(http.StatusUnauthorized)
}

func TestTheControlSocketShowsAndRotatesTheKit(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	var kit admin.KitMaterial
	ada.ok(http.MethodPost, adminURL("recovery-kit", "show"), nil, &kit)
	ada.ok(http.MethodPost, adminURL("recovery-kit", "confirm"), admin.KitConfirm{CheckCode: kit.CheckCode}, nil)

	ts := httptest.NewServer(s.app.Ops.ControlHandler())
	defer ts.Close()
	call := func(method, path string) (shown struct {
		Kit       admin.KitMaterial `json:"kit"`
		Confirmed bool              `json:"confirmed"`
	}) {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %d", method, path, resp.StatusCode)
		}
		if err := json.NewDecoder(resp.Body).Decode(&shown); err != nil {
			t.Fatal(err)
		}
		return shown
	}

	// Confirmed, the panel refuses but the socket still shows the kit.
	shown := call(http.MethodGet, "/kit")
	if shown.Kit.Text != kit.Text || !shown.Confirmed {
		t.Fatalf("kit show: confirmed=%v same=%v", shown.Confirmed, shown.Kit.Text == kit.Text)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'recovery.kit_show' AND details->>'via' = 'cli' AND actor_id IS NULL`); n != 1 {
		t.Fatalf("%d cli show events", n)
	}

	// Rotation: new recovery key, same secret key, kit unconfirmed again.
	rotated := call(http.MethodPost, "/kit/rotate")
	if rotated.Kit.RecoveryKey == kit.RecoveryKey || rotated.Kit.SecretKey != kit.SecretKey ||
		rotated.Kit.CheckCode == kit.CheckCode || rotated.Confirmed {
		t.Fatalf("rotated kit: %+v", rotated)
	}
	if st := kitStatus(ada); st.Confirmed {
		t.Fatal("the kit is still confirmed after a rotation")
	}
	if auditCount(s, audit.RecoveryKeyRotate) != 1 {
		t.Fatal("the rotation is not audited")
	}
	// The old key is kept, retired, so this instance can restore older archives.
	keys, err := recovery.All(context.Background(), s.pool, secretstest.Keyring(t, 7))
	if err != nil || len(keys) != 2 || keys[0].String() != rotated.Kit.RecoveryKey || keys[1].String() != kit.RecoveryKey {
		t.Fatalf("keys after rotation: %v %v", len(keys), err)
	}
	// The old kit's code is refused, the new one accepted.
	ada.send(http.MethodPost, adminURL("recovery-kit", "confirm"), admin.KitConfirm{CheckCode: kit.CheckCode}).wantStatus(http.StatusUnprocessableEntity)
	ada.ok(http.MethodPost, adminURL("recovery-kit", "confirm"), admin.KitConfirm{CheckCode: rotated.Kit.CheckCode}, nil)
}

func TestWithoutASecretKeyThereIsNoKit(t *testing.T) {
	s := startWithKeys(t, nil, nil)
	ada, _ := s.admin()
	if st := kitStatus(ada); st.Available || st.Confirmed {
		t.Fatalf("status %+v", st)
	}
	ada.send(http.MethodPost, adminURL("recovery-kit", "show"), nil).wantStatus(http.StatusConflict)
	ts := httptest.NewServer(s.app.Ops.ControlHandler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/kit")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("control socket: %d", resp.StatusCode)
	}
}

// The sealed recovery key travels in a backup, but not readable without the
// secret key: the archive holds neither the key's text nor its bytes, and the
// stored value opens only under the instance's secret key.
func TestTheRecoveryKeyIsNotReadableFromABackupWithoutTheSecretKey(t *testing.T) {
	s := startConfigured(t, withDataDir(t))
	ada, _ := s.admin()
	var kit admin.KitMaterial
	ada.ok(http.MethodPost, adminURL("recovery-kit", "show"), nil, &kit)
	rk, err := recovery.ParseKey(kit.RecoveryKey)
	if err != nil {
		t.Fatal(err)
	}

	run := backupAndWait(t, s, ada)
	if run.Status != backupops.StatusSucceeded {
		t.Fatalf("run %+v", run)
	}
	data, err := os.ReadFile(run.Location)
	if err != nil {
		t.Fatal(err)
	}
	// Inside the archive the dump is compressed, so also look at the raw
	// rows: what the archive carries is the sealed column, nothing else.
	for _, needle := range []string{kit.RecoveryKey, kit.SecretKey, strings.TrimPrefix(kit.RecoveryKey, "deskdb-rk1-")} {
		if bytes.Contains(data, []byte(needle)) {
			t.Fatal("the archive holds key material in the clear")
		}
	}
	var sealed []byte
	if err := s.pool.QueryRow(context.Background(), `SELECT sealed_key FROM deskdb.recovery_keys WHERE state = 'current'`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(kit.RecoveryKey)) {
		t.Fatal("the stored recovery key is not sealed")
	}
	other, _ := secrets.NewKeyring(1, bytes.Repeat([]byte{8}, secrets.KeySize))
	if _, err := other.Open(sealed, "deskdb.recovery_key"); err == nil {
		t.Fatal("the stored recovery key opened with another secret key")
	}
	if got, err := secretstest.Keyring(t, 7).Open(sealed, "deskdb.recovery_key"); err != nil || string(got) != rk.String() {
		t.Fatalf("the secret key does not open the stored recovery key: %v", err)
	}
	// A value sealed for another purpose is not accepted as the recovery key.
	if _, err := secretstest.Keyring(t, 7).Open(sealed, "deskdb.smtp_secret"); err == nil {
		t.Fatal("the sealed recovery key opens in another context")
	}
}
