package integration

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/backup/targets/s3test"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
)

// Stored secrets (#89, ARCHITECTURE.md section 6). A secret the server must
// read back is sealed with internal/secrets; one it only has to compare is
// stored as a hash. A new column that looks like a secret has to be on one of
// the lists below, with the reason, or TestNoSecretLookingColumnIsStoredInTheClear fails.

// sealedColumns hold values sealed by internal/secrets, as "table.column".
// TestSealedColumnsHoldSealedValues checks each one against a real value.
var sealedColumns = []string{
	"webhooks.secret",
	"webhooks.previous_secret",
	"automations.secrets",
	"backup_secrets.value",
	"smtp_secret.password",
	"user_totp.secret",
	"recovery_keys.sealed_key", // M5-S03: the recovery key, sealed with the secret key
	"alert_secrets.value",      // M5-S05
	"backup_targets.secrets",   // M5-S07: the passwords and keys of the further backup targets
}

// notSecrets are columns whose name looks like a secret and which are not one
// that can be used by whoever reads the database, with the reason.
var notSecrets = map[string]string{
	"webhooks.secret_hint":           "the last four characters of the signing secret, shown to recognise it",
	"webhooks.previous_secret_until": "a time",
	"jobs.claim_token":               "a lease on a job between workers, worth nothing outside the database",
	"user_passkeys.credential_id":    "a public identifier of a passkey; the private key never leaves the device",
	"sso_states.code_verifier":       "the PKCE verifier of a sign-in in progress: single use, deleted when used, expires in minutes, and useless without the authorisation code that only the browser holds",
	"record_history.token_id":        "the id of the access token a write was made with (M6-A02), not the token, which is stored only as a hash",
	"changes.token_id":               "the id of the access token a change was made with (M6-A02), to tell whose change it is; not the token, which is stored only as a hash",
	"oauth_connections.token_id":     "the id of the access token row of an OAuth connection (M6-A13), not the token, which is stored only as a hash",
	"pg_logins.password_set":         "whether the PostgreSQL role has a password",
	"pg_logins.pending_verifier":     "PostgreSQL's own SCRAM verifier of 256 random bits, a one-way hash; removed as soon as the role has it",
	"bulk_jobs.token_id":             "the id of the access token a bulk edit or delete was started with (M7-D08), so its change carries it; not the token",
}

// secretLooking matches the names of columns that hold, or could hold, a
// credential. A column named *_hash is a one-way hash and is not flagged.
var secretLooking = regexp.MustCompile(`(?i)(secret|password|passphrase|token|credential|api_?key|private|access_?key|signing|seed|otp|salt|verifier)`)

func TestNoSecretLookingColumnIsStoredInTheClear(t *testing.T) {
	s := start(t)
	rows, err := s.pool.Query(context.Background(), `
		SELECT table_name, column_name, data_type FROM information_schema.columns
		WHERE table_schema = 'deskdb'
		  -- M7-D03: a partition has the columns of its partitioned table
		  AND NOT EXISTS (SELECT 1 FROM pg_class c WHERE c.oid = to_regclass(quote_ident(table_schema) || '.' || quote_ident(table_name))
		                  AND c.relispartition)
		ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var table, column, typ string
		if err := rows.Scan(&table, &column, &typ); err != nil {
			t.Fatal(err)
		}
		name := table + "." + column
		seen[name] = true
		if !secretLooking.MatchString(column) || strings.HasSuffix(column, "_hash") {
			continue
		}
		if slices.Contains(sealedColumns, name) {
			if typ != "bytea" {
				t.Errorf("%s is sealed but is %s, not bytea", name, typ)
			}
			continue
		}
		if _, ok := notSecrets[name]; ok {
			continue
		}
		t.Errorf("%s (%s) looks like a secret and is on no list: seal it with internal/secrets and add it to sealedColumns, "+
			"store a hash and name it *_hash, or add it to notSecrets with the reason", name, typ)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	// The lists name columns that exist.
	for _, name := range sealedColumns {
		if !seen[name] {
			t.Errorf("sealedColumns lists %s, which the schema does not have", name)
		}
	}
	for name := range notSecrets {
		if !seen[name] {
			t.Errorf("notSecrets lists %s, which the schema does not have", name)
		}
	}
}

// TestSealedColumnsHoldSealedValues makes every kind of stored secret through
// the application and reads the raw columns: each value is a sealed value of
// the current key, and none holds what was put in.
func TestSealedColumnsHoldSealedValues(t *testing.T) {
	fake := s3test.New("backups")
	defer fake.Close()
	s := startConfigured(t, func(cfg *kernel.Config) {
		withDataDir(t)(cfg)
		cfg.Outbound.AllowedNetworks = loopback
	})
	rc := newReceiver(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Secrets")
	table := createTable(ada, base.ID, "T")

	const plain = "plain-secret-value-4711"
	// A webhook, with a rotation so that the previous secret is kept too.
	hook := createWebhook(ada, base.ID, api.WebhookCreate{Name: "Hook", URL: rc.srv.URL + "/hook", Events: []string{"record.created"}})
	ada.ok(http.MethodPost, url("webhooks", hook.Webhook.ID.String(), "rotate-secret"), nil, nil)
	// An automation with a secret header.
	var auto api.Automation
	ada.ok(http.MethodPost, url("bases", base.ID.String(), "automations"), api.AutomationInput{
		Name:    "Call",
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &table.ID},
		Actions: []api.AutomationAction{{
			Type: "url.call", Method: "POST", URL: rc.srv.URL + "/x",
			Headers: []api.AutomationHeader{{Name: "Authorization", Value: "Bearer " + plain, Secret: true}},
		}},
	}, &auto)
	// The SMTP password.
	form := emailForm("mail.example.org", 587, "starttls", "mailer", "db@example.org")
	form["password"] = plain
	ada.ok(http.MethodPut, adminURL("email"), form, nil)
	// The backup passphrase and the S3 keys.
	saveBackupSettings(ada, map[string]any{
		"target": "s3", "s3Bucket": "backups", "s3Endpoint": fake.URL, "s3Region": "eu-test",
		"s3AccessKeyId": plain, "s3SecretAccessKey": plain, "encryption": "passphrase", "passphrase": plain,
	}).wantStatus(http.StatusOK)
	// M5-S07: the password of a further backup target (nothing connects when it is saved).
	postTarget(ada, map[string]any{"name": "NAS", "kind": "webdav", "enabled": false,
		"values": map[string]string{"url": "https://nas.example.org/deskdb", "user": "backup", "password": plain}})
	// M5-S05: the webhook signing secret and the push and heartbeat URLs of the alert channels.
	ada.ok(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
		"emailEnabled": true, "webhookUrl": rc.srv.URL + "/alerts", "language": "en",
		"ntfyUrl": rc.srv.URL + "/topic-" + plain, "heartbeatUrl": rc.srv.URL + "/ping/" + plain,
	}, nil)
	// M6-A05: the API key of the AI provider (nothing connects when it is saved).
	ada.ok(http.MethodPut, adminURL("ai"), map[string]any{
		"endpoint": "https://ai.example.org/v1", "model": "test-model", "embeddingModel": "", "monthlyTokenBudget": 0,
		"redact": true, "apiKey": plain,
	}, nil)
	// An authenticator app seed.
	ada.ok(http.MethodPost, apiPrefix+"/auth/two-factor/totp", nil, nil)
	// The recovery key (M5-S03): made on first use, sealed with the secret key.
	// Its text is looked for in every column below, like the other secrets.
	var kit admin.KitMaterial
	ada.ok(http.MethodPost, adminURL("recovery-kit", "show"), nil, &kit)

	for _, name := range sealedColumns {
		table, column, _ := strings.Cut(name, ".")
		rows, err := s.pool.Query(context.Background(), `SELECT `+column+` FROM deskdb.`+table+` WHERE `+column+` IS NOT NULL`)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for rows.Next() {
			var value []byte
			if err := rows.Scan(&value); err != nil {
				t.Fatal(err)
			}
			n++
			if _, err := secrets.KeyVersion(value); err != nil {
				t.Errorf("%s holds a value that is not sealed: %d bytes", name, len(value))
			}
			if strings.Contains(string(value), plain) {
				t.Errorf("%s holds a secret in the clear", name)
			}
		}
		rows.Close()
		if n == 0 {
			t.Errorf("%s has no value: this test does not make this kind of secret", name)
		}
	}
	// A header kept in the actions of an automation is not the value.
	if n := s.count(`SELECT count(*) FROM deskdb.automations WHERE actions::text LIKE '%' || $1 || '%'`, plain); n != 0 {
		t.Error("an automation's secret header is stored in the clear")
	}
	// No text, JSON or bytea column of any table holds the plain value: not
	// the job payloads, not the audit trail, not a setting. (M4 review S8)
	if where := plainCopies(t, s, plain); len(where) != 0 {
		t.Errorf("the secret value is stored in the clear in %v", where)
	}
	// The recovery key and the secret key never appear in the database in the
	// clear (M5-S03); the kit shows them, the database does not hold them.
	for _, key := range []string{kit.RecoveryKey, kit.SecretKey} {
		if where := plainCopies(t, s, key); len(where) != 0 {
			t.Errorf("key material is stored in the clear in %v", where)
		}
	}
}
