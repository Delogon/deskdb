package integration

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/secrets"
)

// M4 review S4 and S8: what the person is mailed, and anything else that
// grants access, is not stored as text in any deskdb column.

// plainCopies lists the "table.column" of every text, JSON and bytea column of
// the deskdb schema that holds the value as it is.
func plainCopies(t testing.TB, s *server, plain string) []string {
	t.Helper()
	ctx := context.Background()
	rows, err := s.pool.Query(ctx, `
		SELECT c.table_name, c.column_name, c.data_type
		FROM information_schema.columns c
		JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		WHERE c.table_schema = 'deskdb' AND t.table_type = 'BASE TABLE'
		  AND c.data_type IN ('text', 'character varying', 'json', 'jsonb', 'bytea', 'ARRAY')
		ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	type column struct{ table, name, typ string }
	var columns []column
	for rows.Next() {
		var c column
		if err := rows.Scan(&c.table, &c.name, &c.typ); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, c)
	}
	rows.Close()
	var found []string
	for _, c := range columns {
		ident := `"` + c.table + `"."` + c.name + `"`
		query := fmt.Sprintf(`SELECT count(*) FROM deskdb."%s" WHERE %s::text LIKE '%%' || $1 || '%%'`, c.table, ident)
		if c.typ == "bytea" {
			query = fmt.Sprintf(`SELECT count(*) FROM deskdb."%s" WHERE position(convert_to($1, 'UTF8') in %s) > 0`, c.table, ident)
		}
		var n int
		if err := s.pool.QueryRow(ctx, query, plain).Scan(&n); err != nil {
			t.Fatalf("scan %s.%s: %v", c.table, c.name, err)
		}
		if n > 0 {
			found = append(found, c.table+"."+c.name)
		}
	}
	return found
}

// mailJobsSettled waits until no mail job is waiting, running or failing.
func mailJobsSettled(t testing.TB, s *server) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'mail.send' AND state IN ('queued', 'running', 'failed')`) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the mail jobs did not end")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Without an SMTP server a message is given up at once: whatever the outcome,
// the link is gone from the database when the job has ended.
func TestMailedLinksAreNotKeptAfterTheJobEnds(t *testing.T) {
	for name, keys := range map[string]*secrets.Keyring{"with a secret key": testKeyring(t), "without a secret key": nil} {
		t.Run(name, func(t *testing.T) {
			s := startWithKeys(t, nil, keys)
			ada, _ := s.admin()
			s.addAccount("grace@example.org", "Grace")
			ada.ok(http.MethodPost, adminURL("users", userID(s, "grace@example.org").String(), "password-reset"), map[string]any{}, nil)
			token, n := s.mailedLink("password_reset", "grace@example.org", resetToken)
			if n != 1 || token == "" {
				t.Fatalf("reset mail: %q, %d", token, n)
			}
			mailJobsSettled(t, s)
			if where := plainCopies(t, s, token); len(where) != 0 {
				t.Errorf("the reset token is stored as text in %v after the job ended", where)
			}
			if s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'mail.send' AND state = 'skipped'`) != 1 {
				t.Error("the message was not given up")
			}
			if s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'mail.send' AND payload ?| array['text', 'html', 'sealed']`) != 0 {
				t.Error("a finished mail job still holds its body")
			}
		})
	}
}

// While a message waits to be retried, its body is sealed, and the sealed body
// opens again for the next attempt.
func TestAWaitingMessageIsSealed(t *testing.T) {
	s := startWithKeys(t, mailConfigured, testKeyring(t))
	ada, _ := s.admin()
	s.addAccount("grace@example.org", "Grace")
	ada.ok(http.MethodPost, adminURL("users", userID(s, "grace@example.org").String(), "password-reset"), map[string]any{}, nil)
	token, _ := s.mailedLink("password_reset", "grace@example.org", resetToken)
	updateAdminSettings(ada, map[string]any{"registration.mode": "open"}).wantStatus(http.StatusOK)
	signUpAs(s.browser(), "new@example.org", password).wantStatus(http.StatusAccepted)
	signup, _ := s.mailedLink("signup_verification", "new@example.org", signUpToken)
	if token == "" || signup == "" {
		t.Fatal("no links were mailed")
	}
	// Nothing listens at the SMTP address: both jobs fail once and wait.
	deadline := time.Now().Add(20 * time.Second)
	for s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'mail.send' AND state = 'failed'`) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the mail jobs did not fail")
		}
		time.Sleep(50 * time.Millisecond)
	}
	for label, plain := range map[string]string{"reset": token, "sign-up": signup} {
		if where := plainCopies(t, s, plain); len(where) != 0 {
			t.Errorf("the %s token is stored as text in %v", label, where)
		}
	}
	if s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'mail.send' AND last_error LIKE '%open the message%'`) != 0 {
		t.Fatal("the sealed message could not be opened")
	}
}
