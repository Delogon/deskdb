package integration

// PC06: the download of the CA certificate of the PostgreSQL port, and what
// the admin page is told about the endpoint.

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

func init() {
	// An account endpoint: any workspace's member may have the certificate,
	// which is public, so the roles of one workspace do not decide it.
	notInTheMatrix["getPostgresCA"] = "the public CA certificate, for a session of a member of any workspace; TestPostgresCAIsServedToMembers"
}

func TestPostgresCAIsServedToMembers(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	path := apiPrefix + "/postgres/ca"

	// Nothing to offer: a clear 404.
	res := admin.send(http.MethodGet, path, nil)
	if res.status != http.StatusNotFound || !strings.Contains(string(res.body), "no CA certificate") {
		t.Fatalf("without a CA: %d %s", res.status, res.body)
	}

	file := filepath.Join(t.TempDir(), "ca.pem")
	const cert = "-----BEGIN CERTIFICATE-----\nTUlJQg==\n-----END CERTIFICATE-----\n"
	const key = "-----BEGIN EC PRIVATE KEY-----\nU0VDUkVU\n-----END EC PRIVATE KEY-----\n"
	if err := os.WriteFile(file, []byte(key+cert), 0o600); err != nil {
		t.Fatal(err)
	}
	s.app.PgReads.CAFile, s.app.AppDatabases.CAFile = file, file

	for _, role := range authz.Roles {
		c := s.member(ws.ID, string(role)+"-ca@example.org", "Member", role)
		res := c.send(http.MethodGet, path, nil)
		if res.status != http.StatusOK || string(res.body) != cert {
			t.Fatalf("%s: %d %q", role, res.status, res.body)
		}
	}
	gone := s.member(ws.ID, "gone-ca@example.org", "Gone", authz.RoleViewer)
	if _, err := s.pool.Exec(context.Background(), `DELETE FROM deskdb.memberships WHERE user_id = $1`,
		userID(s, "gone-ca@example.org")); err != nil {
		t.Fatal(err)
	}
	if res := gone.send(http.MethodGet, path, nil); res.status != http.StatusForbidden {
		t.Fatalf("no membership: %d %s", res.status, res.body)
	}
	if res := s.browser().send(http.MethodGet, path, nil); res.status != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", res.status)
	}

	var list api.AppDatabaseList
	admin.ok(http.MethodGet, adminURL("app-databases"), nil, &list)
	if e := list.Endpoint; !e.CAAvailable || e.Enabled || e.PortPublished || e.Port != 5432 || e.SSLMode != "verify-full" {
		t.Fatalf("endpoint: %+v", e)
	}
}
