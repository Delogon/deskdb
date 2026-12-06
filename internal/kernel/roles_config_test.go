package kernel

import "testing"

// docs/UPGRADING.md ("Database roles") converts a compose install with
// `-e DESKDB_OWNER_DATABASE_URL=`: an empty value must count as unset, so the
// superuser URL is the admin connection.
func TestEmptyOwnerURLFallsBackToDatabaseURL(t *testing.T) {
	const super = "postgres://deskdb@127.0.0.1/db?sslmode=disable"
	cfg, err := FromEnviron([]string{"DESKDB_ENV=development", "DESKDB_DATABASE_URL=" + super, "DESKDB_OWNER_DATABASE_URL="})
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.AdminDatabaseURL(); got != super {
		t.Fatalf("AdminDatabaseURL = %q, want the DESKDB_DATABASE_URL", got)
	}
}
