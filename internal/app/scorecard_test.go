package app

import (
	"strings"
	"testing"
)

// The web app translates rows by id and code, and the admin panel and
// `deskdb doctor` show them in this order.
func TestScorecardHasEveryCheckInOrder(t *testing.T) {
	var ids []string
	for _, c := range NewScorecard().Checks() {
		ids = append(ids, c.ID)
		if c.Title == "" || c.Why == "" || (c.Fix.Section == "" && c.Fix.Setting == "" && c.Fix.Action == "") {
			t.Errorf("%s needs a title, a reason and a place to fix it", c.ID)
		}
		if c.TitleDE == "" || c.WhyDE == "" {
			t.Errorf("%s has no German title", c.ID)
		}
	}
	want := "public_origin https_requests backups backup_tools secret_key email registration admins admin_2fa postgres dead_jobs disk updates" +
		" db_checksums db_checksum_failures db_collation db_wraparound db_transactions db_replication_slots db_tls db_clock filesystem backup_encryption backup_location backup_offsite db_role backup_verified tls_certificate post_quantum_transport pitr" +
		" table_health" +
		" ai_tls ai_private_endpoint ai_redaction" +
		" agents_https agents_unused agents_manage agents_idle_power" +
		" sql_role sql_unused" +
		" personal_unflagged personal_idle_token" +
		" pg_endpoint pg_login_rights pg_appdb_size pg_unused"
	if got := strings.Join(ids, " "); got != want {
		t.Fatalf("checks:\n%s\nwant\n%s", got, want)
	}
}
