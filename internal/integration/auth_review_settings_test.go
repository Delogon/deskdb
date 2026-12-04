package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/backup/targets/s3test"
)

// M4 review S5: the generic settings endpoint does not change mail or backup
// keys, and a stored password or key does not follow the server it was
// entered for.

func TestTheGenericSettingsEndpointLeavesMailAndBackupKeysAlone(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	ada.ok(http.MethodPut, adminURL("email"), func() map[string]any {
		f := emailForm("mail.example.org", 587, "starttls", "mailer", "db@example.org")
		f["password"] = "smtp-secret-pw"
		return f
	}(), nil)

	for _, key := range []string{"mail.tls", "mail.host", "mail.user", "backup.encryption", "backup.s3_endpoint", "backup.target"} {
		var value any = "none"
		if key == "mail.host" || key == "mail.user" {
			value = "evil.example.net"
		}
		updateAdminSettings(ada, map[string]any{key: value}).refused(http.StatusUnprocessableEntity, "section")
	}
	// Nothing in a refused request is stored, and the keys are not listed.
	var st admin.EmailSettings
	ada.ok(http.MethodGet, adminURL("email"), nil, &st)
	if st.Host != "mail.example.org" || st.TLS != "starttls" || !st.PasswordSet {
		t.Fatalf("the e-mail settings changed: %+v", st)
	}
	var list struct{ Items []admin.InstanceSetting }
	ada.ok(http.MethodGet, adminURL("settings"), nil, &list)
	for _, item := range list.Items {
		if strings.HasPrefix(item.Key, "mail.") || strings.HasPrefix(item.Key, "backup.") {
			t.Errorf("the generic list shows %s", item.Key)
		}
	}
	// Settings of the generic endpoint still work.
	updateAdminSettings(ada, map[string]any{"quota.default_bases": 2}).wantStatus(http.StatusOK)
}

func TestTheSMTPPasswordDoesNotFollowAChangedServer(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	form := emailForm("mail.example.org", 587, "starttls", "mailer", "db@example.org")
	form["password"] = "smtp-secret-pw"
	ada.ok(http.MethodPut, adminURL("email"), form, nil)

	// The same server without the password keeps it.
	ada.ok(http.MethodPut, adminURL("email"), emailForm("mail.example.org", 587, "starttls", "mailer", "other@example.org"), nil)
	var st admin.EmailSettings
	ada.ok(http.MethodGet, adminURL("email"), nil, &st)
	if !st.PasswordSet {
		t.Fatal("the password was dropped although the server did not change")
	}
	// Another host without the password entered again is refused, and nothing
	// changes: the stored password is not sent there.
	ada.send(http.MethodPut, adminURL("email"), emailForm("evil.example.net", 587, "starttls", "mailer", "db@example.org")).
		refused(http.StatusUnprocessableEntity, "Enter the password again")
	ada.ok(http.MethodGet, adminURL("email"), nil, &st)
	if st.Host != "mail.example.org" {
		t.Fatalf("the host changed: %+v", st)
	}
	// With the password entered again, it is stored for the new host.
	form = emailForm("good.example.net", 587, "starttls", "mailer", "db@example.org")
	form["password"] = "another-pw"
	ada.ok(http.MethodPut, adminURL("email"), form, nil)
	ada.ok(http.MethodGet, adminURL("email"), nil, &st)
	if !st.PasswordSet {
		t.Fatal("the password entered with the new host was not stored")
	}
	// A different port is refused as well.
	ada.send(http.MethodPut, adminURL("email"), emailForm("good.example.net", 465, "tls", "mailer", "db@example.org")).
		refused(http.StatusUnprocessableEntity, "Enter the password again")
}

func TestS3KeysDoNotFollowAChangedEndpoint(t *testing.T) {
	fake := s3test.New("backups")
	defer fake.Close()
	other := s3test.New("backups")
	defer other.Close()
	s := start(t)
	ada, _ := s.admin()
	saveBackupSettings(ada, map[string]any{
		"target": "s3", "s3Bucket": "backups", "s3Endpoint": fake.URL, "s3Region": "eu-test",
		"s3AccessKeyId": "AKIAEXAMPLE", "s3SecretAccessKey": "sekret",
	}).wantStatus(http.StatusOK)
	if o := getBackups(ada); !o.Settings.S3AccessKeyIDSet || !o.Settings.S3SecretAccessKeySet {
		t.Fatalf("the keys are not stored: %+v", o.Settings)
	}
	// The same endpoint keeps them.
	saveBackupSettings(ada, map[string]any{"target": "s3", "s3Bucket": "backups", "s3Endpoint": fake.URL, "s3Region": "eu-test"}).wantStatus(http.StatusOK)
	if o := getBackups(ada); !o.Settings.S3AccessKeyIDSet || !o.Settings.S3SecretAccessKeySet {
		t.Fatalf("the keys were dropped without a change of endpoint: %+v", o.Settings)
	}
	// Another endpoint without keys drops them.
	saveBackupSettings(ada, map[string]any{"target": "s3", "s3Bucket": "backups", "s3Endpoint": other.URL, "s3Region": "eu-test"}).wantStatus(http.StatusOK)
	if o := getBackups(ada); o.Settings.S3AccessKeyIDSet || o.Settings.S3SecretAccessKeySet {
		t.Fatalf("the keys followed the new endpoint: %+v", o.Settings)
	}
}
