package destinations

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/testutil"
)

// A store of its own reads the PITR targets without a scheduler (deskdb
// restore --to with the server stopped).
func TestPITRTargetsWithoutAScheduler(t *testing.T) {
	pool := testutil.DB(t)
	dir := t.TempDir()
	st := settings.New(pool, nil)
	DefineSettings(st)
	setup, err := New(Options{Pool: pool, Settings: st, DataDir: dir}).PITRTargets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !setup.LocalOnly || len(setup.Targets) != 1 || setup.LocalDir != filepath.Join(dir, "backups", PITRLocalSubdir) {
		t.Fatalf("setup %+v", setup)
	}
}
