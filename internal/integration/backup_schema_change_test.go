package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/testutil"
)

// A schema change that starts while a backup holds its table locks, before
// pg_dump has asked for them, waits for the backup without stalling it. It
// used to ask for its ACCESS EXCLUSIVE lock at once; pg_dump then queued
// behind it while the schema change waited for the backup, until a lock
// timeout ended one of them.
func TestASchemaChangeDuringABackupDoesNotStallIt(t *testing.T) {
	in := buildSnapInstance(t)
	e := in.s.engine(in.dataDir)
	e.LockTimeout = 5 * time.Second
	w := &slowWriter{started: make(chan struct{}), release: make(chan struct{})}
	backupErr := make(chan error, 1)
	go func() {
		_, err := e.Backup(context.Background(), w, backup.OneBase(in.base.ID))
		backupErr <- err
	}()
	// The backup has its snapshot and its table locks; pg_dump has not
	// started.
	<-w.started

	added := make(chan response, 1)
	go func() {
		added <- in.admin.send(http.MethodPost, url("tables", in.tasks.ID.String(), "fields"),
			map[string]any{"name": "Added meanwhile", "type": "text"})
	}()
	testutil.Eventually(t, 10*time.Second, "the schema change waits for a lock", func() bool {
		return in.s.count(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0
	})
	close(w.release)

	select {
	case err := <-backupErr:
		if err != nil {
			t.Fatalf("backup: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the backup did not end")
	}
	res := <-added
	res.wantStatus(http.StatusCreated)
}
