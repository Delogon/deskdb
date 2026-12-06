package backup

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/testutil"
)

// ReadPITRTargets runs without a scheduler (deskdb restore --to with the
// server stopped): the stand-in scheduler must have what Config needs.
func TestReadPITRTargetsWithoutAScheduler(t *testing.T) {
	pool := testutil.DB(t)
	dir := t.TempDir()
	setup, err := ReadPITRTargets(context.Background(), PITRSourceOptions{
		Pool: pool, Settings: settings.New(pool, nil), DataDir: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !setup.LocalOnly || len(setup.Targets) != 1 || setup.LocalDir != filepath.Join(dir, "backups", PITRLocalSubdir) {
		t.Fatalf("setup %+v", setup)
	}
}
