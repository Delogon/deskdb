package admin

import (
	"context"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/testutil"
)

// M5 review S1: the heartbeat of `deskdb maintain` as the scorecard reads it.
func TestReadMaintainStatus(t *testing.T) {
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	owner := testutil.OwnerPool(t, pool)
	ctx := context.Background()
	now := time.Now()
	read := func() MaintainStatus {
		t.Helper()
		st, err := ReadMaintainStatus(ctx, pool, now)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := owner.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	if st := read(); !st.Missing || st.LastSeen != nil {
		t.Fatalf("never started: %+v", st)
	}
	// A running maintain keeps the schedule's next run ahead and finishes beats.
	exec(`INSERT INTO deskdb.job_schedules (name, kind, spec, payload, next_run_at) VALUES ($1, $2, $3, '{}', $4)`,
		MaintainHeartbeatSchedule, KindMaintainHeartbeat, MaintainHeartbeatSpec, now.Add(3*time.Minute))
	exec(`INSERT INTO deskdb.jobs (id, kind, payload, max_attempts, state, finished_at) VALUES (gen_random_uuid(), $1, '{}', 1, 'done', $2)`,
		KindMaintainHeartbeat, now.Add(-2*time.Minute))
	if st := read(); st.Missing || st.LastSeen == nil {
		t.Fatalf("running: %+v", st)
	}
	// It stopped: nobody moves the schedule on.
	exec(`UPDATE deskdb.job_schedules SET next_run_at = $2 WHERE name = $1`, MaintainHeartbeatSchedule, now.Add(-time.Hour))
	if st := read(); !st.Missing || st.LastSeen == nil {
		t.Fatalf("stopped: %+v", st)
	}
	// Or it enqueued a beat and nobody claims it.
	exec(`UPDATE deskdb.job_schedules SET next_run_at = $2 WHERE name = $1`, MaintainHeartbeatSchedule, now.Add(time.Minute))
	exec(`INSERT INTO deskdb.jobs (id, kind, payload, max_attempts, run_at) VALUES (gen_random_uuid(), $1, '{}', 1, $2)`,
		KindMaintainHeartbeat, now.Add(-time.Hour))
	if st := read(); !st.Missing {
		t.Fatalf("unclaimed beat: %+v", st)
	}
}
