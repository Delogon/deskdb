package largetable

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
)

// HistoryKeep is how long a table keeps its change history.
type HistoryKeep struct {
	// Days is the table's own number of days; null follows the instance.
	Days *int `json:"days" minimum:"1" maximum:"36500" doc:"Keep the change history of this table for this many days; null follows the instance's retention."`
	// InstanceDays is the instance's retention in days; 0 keeps history forever.
	InstanceDays int `json:"instanceDays" doc:"How long the instance keeps record history for every table, in days; 0 is forever."`
	// Effective is what applies to the table now, in days; 0 is forever.
	Effective int `json:"effective"`
	// Oldest is the time of the oldest history entry of the table; null when it has none.
	Oldest *time.Time `json:"oldest" doc:"When the oldest kept change of the table was made. Undo and the record history reach back this far."`
}

type tableIn struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
}

type keepOut struct{ Body HistoryKeep }

type keepSetIn struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
	Body    struct {
		Days *int `json:"days" minimum:"1" maximum:"36500" doc:"The number of days, or null to follow the instance's retention."`
	}
}

// Register mounts the endpoints of a table's history retention.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix
	get := httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/tables/{tableId}/history-keep", "getTableHistoryKeep",
		"Read how long a table keeps its change history")
	get.Errors = append(get.Errors, http.StatusNotFound)
	httpx.Register(srv, get, auth.Protected(s.getKeep))

	set := httpx.ProtectedOperation(http.MethodPut, p+"/bases/{baseId}/tables/{tableId}/history-keep", "setTableHistoryKeep",
		"Set how many days a table keeps its change history. Undo and the record history end where the history ends")
	set.Errors = append(set.Errors, http.StatusNotFound)
	httpx.Register(srv, set, auth.Protected(s.setKeep))
}

// keepOf reads the table's setting and the oldest entry it has.
func (s *Service) keepOf(ctx context.Context, tableID uuid.UUID) (HistoryKeep, error) {
	var k HistoryKeep
	err := s.o.Pool.QueryRow(ctx, `SELECT keep_days FROM deskdb.table_history_keep WHERE table_id = $1`, tableID).Scan(&k.Days)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return k, err
	}
	k.InstanceDays = int(s.o.GlobalKeep.Hours() / 24)
	k.Effective = k.InstanceDays
	if k.Days != nil {
		k.Effective = *k.Days
	}
	// The oldest change summary stands for the oldest kept history: it is
	// removed together with the last entry it summarises.
	err = s.o.Pool.QueryRow(ctx, `SELECT min(created_at) FROM deskdb.changes WHERE table_id = $1`, tableID).Scan(&k.Oldest)
	return k, err
}

func (s *Service) getKeep(ctx context.Context, in *tableIn, actor auth.Actor) (*keepOut, error) {
	if _, err := s.table(ctx, actor, in.BaseID, in.TableID, authz.ActionRead); err != nil {
		return nil, httpx.Err(err)
	}
	k, err := s.keepOf(ctx, in.TableID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &keepOut{Body: k}, nil
}

func (s *Service) table(ctx context.Context, actor auth.Actor, baseID, tableID uuid.UUID, action authz.Action) (uuid.UUID, error) {
	t, err := s.o.Tables.Get(ctx, actor, tableID, action)
	if err != nil {
		return uuid.Nil, err
	}
	if t.BaseID != baseID {
		return uuid.Nil, kernel.NotFound("table")
	}
	return t.WorkspaceID, nil
}

func (s *Service) setKeep(ctx context.Context, in *keepSetIn, actor auth.Actor) (*keepOut, error) {
	ws, err := s.table(ctx, actor, in.BaseID, in.TableID, authz.ActionTrashPurge)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if days := in.Body.Days; days != nil {
		if *days < 1 || *days > 36500 {
			return nil, httpx.Err(kernel.Invalid("Keep history for between 1 and 36,500 days."))
		}
		if g := int(s.o.GlobalKeep.Hours() / 24); g > 0 && *days > g {
			return nil, httpx.Err(kernel.Invalid(fmt.Sprintf(
				"This instance keeps record history for %d days (DESKDB_HISTORY_RETENTION), so a table cannot keep it longer. Choose %d days or fewer.", g, g)))
		}
	}
	err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		var err error
		if in.Body.Days == nil {
			_, err = tx.Exec(ctx, `DELETE FROM deskdb.table_history_keep WHERE table_id = $1`, in.TableID)
		} else {
			_, err = tx.Exec(ctx, `
				INSERT INTO deskdb.table_history_keep (table_id, keep_days, updated_by) VALUES ($1, $2, $3)
				ON CONFLICT (table_id) DO UPDATE SET keep_days = EXCLUDED.keep_days, updated_at = now(), updated_by = EXCLUDED.updated_by`,
				in.TableID, *in.Body.Days, actor.UserID)
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &ws, ActorID: &actor.UserID, Action: audit.TableHistoryKeepSet,
			ObjectType: "table", ObjectID: in.TableID.String(),
			Details: map[string]any{"baseId": in.BaseID, "days": in.Body.Days},
		})
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	k, err := s.keepOf(ctx, in.TableID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &keepOut{Body: k}, nil
}

// KeepDays returns a table's own number of days, and whether it has one
// (records.SetTableHistoryKeep).
func (s *Service) KeepDays(ctx context.Context, tableID uuid.UUID) (int, bool) {
	var days int
	if err := s.o.Pool.QueryRow(ctx, `SELECT keep_days FROM deskdb.table_history_keep WHERE table_id = $1`, tableID).Scan(&days); err != nil {
		return 0, false
	}
	return days, true
}

// PruneKind is the name of the daily job that removes the history the tables'
// own retention has outlived.
const PruneKind = "largetable.history_prune"

type pruneArgs struct{}

// pruneBatch bounds how many rows one statement removes.
const pruneBatch = 10_000

func (s *Service) registerPrune(q *jobs.Queue) error {
	kind := jobs.Register(q, PruneKind, jobs.KindOptions{MaxAttempts: 5},
		func(ctx context.Context, _ jobs.Job[pruneArgs]) error {
			n, err := s.Prune(ctx)
			if err != nil {
				return err
			}
			if n > 0 {
				s.log.Info("pruned the record history of tables with their own retention", "entries", n)
			}
			return nil
		})
	return kind.Every("history-keep-tables", "20 3 * * *", pruneArgs{})
}

// Prune removes, for every table that has its own retention, the history
// entries and change summaries older than it. It returns how many entries it
// removed.
func (s *Service) Prune(ctx context.Context) (int64, error) {
	rows, err := s.o.Pool.Query(ctx, `SELECT table_id, keep_days FROM deskdb.table_history_keep`)
	if err != nil {
		return 0, err
	}
	type entry struct {
		table uuid.UUID
		days  int
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (entry, error) {
		var e entry
		return e, r.Scan(&e.table, &e.days)
	})
	if err != nil {
		return 0, err
	}
	var total int64
	for _, e := range list {
		n, err := s.pruneTable(ctx, e.table, s.o.Now().AddDate(0, 0, -e.days))
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// pruneTable removes one table's history older than cutoff, in steps.
func (s *Service) pruneTable(ctx context.Context, tableID uuid.UUID, cutoff time.Time) (int64, error) {
	var total int64
	for {
		tag, err := s.o.Pool.Exec(ctx, `
			DELETE FROM deskdb.record_history WHERE (created_at, id) IN (
				SELECT created_at, id FROM deskdb.record_history
				WHERE table_id = $1 AND created_at < $2 ORDER BY created_at, id LIMIT $3)`, tableID, cutoff, pruneBatch)
		if err != nil {
			return total, fmt.Errorf("largetable: prune history: %w", err)
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < pruneBatch {
			break
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
	for {
		tag, err := s.o.Pool.Exec(ctx, `
			DELETE FROM deskdb.changes WHERE id IN (
				SELECT c.id FROM deskdb.changes c
				WHERE c.table_id = $1 AND c.created_at < $2 AND c.state <> 'running'
				  AND NOT EXISTS (SELECT 1 FROM deskdb.record_history h WHERE h.change_id = c.id)
				LIMIT $3)`, tableID, cutoff, pruneBatch)
		if err != nil {
			return total, fmt.Errorf("largetable: prune changes: %w", err)
		}
		if tag.RowsAffected() < pruneBatch {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}
