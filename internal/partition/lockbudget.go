package partition

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// Budget compares what a dump locks with what PostgreSQL's lock table holds.
//
// pg_dump (backups, snapshots, restore drills) takes ACCESS SHARE on every
// table and every partition it dumps, all in one transaction. The shared lock
// table has room for max_locks_per_transaction × (max_connections +
// max_prepared_transactions) locks, for all sessions together. When a dump
// needs more, it fails with "out of shared memory", and so does every other
// session that needs a lock meanwhile.
type Budget struct {
	// Relations is what a dump of the whole instance locks: the tables,
	// partitioned tables, partitions, materialised views and foreign tables
	// of the deskdb and base schemas.
	Relations int64
	// Partitions is how many of Relations are partitions.
	Partitions                            int64
	MaxLocks, MaxConnections, MaxPrepared int64
	Capacity                              int64
	Share                                 float64
	// Suggested is a max_locks_per_transaction that gives four times the
	// room Relations needs, never below the current value.
	Suggested int64
}

// Budget shares at which the finding is raised.
const (
	budgetAdvice    = 0.5
	budgetAttention = 0.8
)

// LockBudget reads the numbers of the lock budget from the catalogue and the
// server's settings.
func LockBudget(ctx context.Context, q db.Querier) (Budget, error) {
	var b Budget
	err := q.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE c.relispartition),
		       current_setting('max_locks_per_transaction')::bigint,
		       current_setting('max_connections')::bigint,
		       current_setting('max_prepared_transactions')::bigint
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p', 'm', 'f') AND (n.nspname = 'deskdb' OR n.nspname LIKE 'b\_%')`).
		Scan(&b.Relations, &b.Partitions, &b.MaxLocks, &b.MaxConnections, &b.MaxPrepared)
	if err != nil {
		return b, fmt.Errorf("partition: read the lock budget: %w", err)
	}
	b.compute()
	return b, nil
}

func (b *Budget) compute() {
	slots := b.MaxConnections + b.MaxPrepared
	b.Capacity = b.MaxLocks * slots
	if b.Capacity > 0 {
		b.Share = float64(b.Relations) / float64(b.Capacity)
	}
	b.Suggested = b.MaxLocks
	if slots > 0 {
		need := (4*b.Relations + slots - 1) / slots
		need = (need + 63) / 64 * 64 // a round number
		b.Suggested = max(b.Suggested, need)
	}
}

// Severity is the finding's severity, and false when there is nothing to say.
func (b Budget) Severity() (tablehealth.Severity, bool) {
	switch {
	case b.Share >= budgetAttention:
		return tablehealth.Attention, true
	case b.Share >= budgetAdvice:
		return tablehealth.Advice, true
	}
	return tablehealth.Info, false
}

// FindingLockBudget is the kind of the lock budget finding.
const FindingLockBudget = "partitions.lock_budget"

// Source is the table health source of the partitioning engine (kind
// "partitions"). Its finding, partitions.lock_budget, is about the instance,
// so it is shown on the partitioned tables, whose partitions spend the
// budget: an Advice from half of the budget, Attention from 80 %. The
// evidence names the PostgreSQL setting to raise and a value with four times
// the room. Nothing can be clicked: the setting is changed in
// postgresql.conf and needs a restart.
type Source struct {
	q   db.Querier
	ttl time.Duration
	now func() time.Time

	mu          sync.Mutex
	at          time.Time
	budget      Budget
	partitioned map[[2]string]bool
	err         error
}

// NewSource returns the source on q. Its numbers are read at most once a
// minute, so the finding costs nothing per table.
func NewSource(q db.Querier) *Source {
	return &Source{q: q, ttl: time.Minute, now: time.Now}
}

// Kind is "partitions".
func (s *Source) Kind() string { return "partitions" }

// Findings returns the lock budget finding for a partitioned table when the
// budget is half spent or more.
func (s *Source) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	b, parted, err := s.read(ctx)
	if err != nil || !parted[[2]string{snap.Table.SchemaName, snap.Table.PhysicalName}] {
		return nil
	}
	sev, ok := b.Severity()
	if !ok {
		return nil
	}
	return []tablehealth.Finding{{
		Kind: FindingLockBudget, Severity: sev, BaseID: snap.Table.BaseID, TableID: snap.Table.ID,
		Evidence: map[string]any{
			"relations":               b.Relations,
			"partitions":              b.Partitions,
			"capacity":                b.Capacity,
			"sharePercent":            int(b.Share*100 + 0.5),
			"setting":                 "max_locks_per_transaction",
			"current":                 b.MaxLocks,
			"suggested":               b.Suggested,
			"maxConnections":          b.MaxConnections,
			"maxPreparedTransactions": b.MaxPrepared,
		},
	}}
}

// Apply refuses: the setting is changed in PostgreSQL's configuration.
func (s *Source) Apply(context.Context, auth.Actor, tablehealth.Finding) error {
	return errors.New("partition: raise max_locks_per_transaction in postgresql.conf and restart PostgreSQL; DeskDB cannot change it")
}

func (s *Source) read(ctx context.Context) (Budget, map[[2]string]bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.at.IsZero() && s.now().Sub(s.at) < s.ttl {
		return s.budget, s.partitioned, s.err
	}
	s.at = s.now()
	s.budget, s.err = LockBudget(ctx, s.q)
	if s.err != nil {
		return s.budget, nil, s.err
	}
	rows, err := s.q.Query(ctx, `
		SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'p' AND NOT c.relispartition AND n.nspname LIKE 'b\_%'`)
	if err != nil {
		s.err = fmt.Errorf("partition: list partitioned tables: %w", err)
		return s.budget, nil, s.err
	}
	defer rows.Close()
	s.partitioned = map[[2]string]bool{}
	for rows.Next() {
		var k [2]string
		if err := rows.Scan(&k[0], &k[1]); err != nil {
			s.err = err
			return s.budget, nil, err
		}
		s.partitioned[k] = true
	}
	s.err = rows.Err()
	return s.budget, s.partitioned, s.err
}
