package partition

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/testutil"
)

func TestBudgetSeverityAndSuggestion(t *testing.T) {
	for _, c := range []struct {
		relations int64
		sev       tablehealth.Severity
		finding   bool
		suggested int64
	}{
		{1000, tablehealth.Info, false, 64},
		{3300, tablehealth.Advice, true, 192},
		{5200, tablehealth.Attention, true, 256},
	} {
		b := Budget{Relations: c.relations, MaxLocks: 64, MaxConnections: 100}
		b.compute()
		sev, ok := b.Severity()
		if ok != c.finding || (ok && sev != c.sev) || b.Suggested != c.suggested || b.Capacity != 6400 {
			t.Errorf("%d relations: severity %v %v, suggested %d, capacity %d", c.relations, sev, ok, b.Suggested, b.Capacity)
		}
		// Four times the room: the suggestion holds four dumps' worth.
		if ok && b.Suggested*(b.MaxConnections+b.MaxPrepared) < 4*b.Relations {
			t.Errorf("%d relations: %d is not four times the room", c.relations, b.Suggested)
		}
	}
}

func TestTheLockBudgetFindingIsShownOnPartitionedTables(t *testing.T) {
	src := NewSource(nil)
	src.at, src.now = time.Now(), time.Now
	src.budget = Budget{Relations: 5200, Partitions: 4800, MaxLocks: 64, MaxConnections: 100}
	src.budget.compute()
	src.partitioned = map[[2]string]bool{{"b_1", "t_series"}: true}
	parted := tables.Table{ID: uuid.New(), BaseID: uuid.New(), SchemaName: "b_1", PhysicalName: "t_series"}
	plain := tables.Table{ID: uuid.New(), BaseID: uuid.New(), SchemaName: "b_1", PhysicalName: "t_plain"}
	ctx := context.Background()
	if f := src.Findings(ctx, tablehealth.Snapshot{Table: plain}); len(f) != 0 {
		t.Fatalf("a plain table got %+v", f)
	}
	f := src.Findings(ctx, tablehealth.Snapshot{Table: parted})
	if len(f) != 1 || f[0].Kind != FindingLockBudget || f[0].Severity != tablehealth.Attention || f[0].TableID != parted.ID {
		t.Fatalf("findings %+v", f)
	}
	ev := f[0].Evidence
	if ev["setting"] != "max_locks_per_transaction" || ev["suggested"] != int64(256) || ev["sharePercent"] != 81 || f[0].Action != nil {
		t.Fatalf("evidence %+v", ev)
	}
	if src.Kind() != "partitions" || tablehealth.SourceFor(FindingLockBudget) != nil && tablehealth.SourceFor(FindingLockBudget).Kind() != "partitions" {
		t.Fatal("kind")
	}
	if err := src.Apply(ctx, auth.Actor{}, f[0]); err == nil {
		t.Fatal("Apply did something")
	}
}

func TestLockBudgetReadsTheServer(t *testing.T) {
	pool := testutil.DB(t)
	b, err := LockBudget(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	if b.Relations < 50 || b.MaxLocks <= 0 || b.MaxConnections <= 0 || b.Capacity != b.MaxLocks*(b.MaxConnections+b.MaxPrepared) {
		t.Fatalf("budget %+v", b)
	}
	src := NewSource(pool)
	if _, _, err := src.read(context.Background()); err != nil {
		t.Fatal(err)
	}
}
