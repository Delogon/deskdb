package bigdata

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// m7Ops are the operations of M7 that leave the table as it is, in the order
// they run.
func (h *Harness) m7Ops() []op {
	var ops []op
	ops = append(ops, h.tsOps()...)
	ops = append(ops, h.graphOps()...)
	ops = append(ops, h.fulltextOps()...)
	ops = append(ops, h.meaningOps()...)
	return ops
}

// m7Late are the operations that remove or re-key records: a retention drop
// and a conversion to a time series. They run after the backups.
func (h *Harness) m7Late() []op {
	var ops []op
	if ts := h.m.Plan.TimeSeries; ts != nil && h.opt.M7.DB != nil {
		ops = append(ops, h.multi("heavy/retention drop", "the oldest two months are removed by the retention job, next to interactive requests", h.retention))
	}
	if h.m.Plan.Convert != nil {
		ops = append(ops, h.multi("heavy/convert", "a standard table becomes a time series (D15), next to interactive requests", h.convert))
	}
	return ops
}

// describeDatabase writes what the report needs to know about PostgreSQL:
// the settings that decide the lock budget, and the size of the database.
func (h *Harness) describeDatabase(ctx context.Context, rep *Report) {
	db := h.opt.M7.DB
	if db == nil {
		return
	}
	if rep.Info == nil {
		rep.Info = map[string]string{}
	}
	var size int64
	var locks, conns, prepared, buffers string
	err := db.QueryRow(ctx, `SELECT pg_database_size(current_database()),
		current_setting('max_locks_per_transaction'), current_setting('max_connections'),
		current_setting('max_prepared_transactions'), current_setting('shared_buffers')`).Scan(&size, &locks, &conns, &prepared, &buffers)
	if err != nil {
		return
	}
	rep.Info["database size at the start"] = size2(size)
	rep.Info["lock table"] = fmt.Sprintf("max_locks_per_transaction %s x (max_connections %s + max_prepared_transactions %s) slots", locks, conns, prepared)
	rep.Info["shared_buffers"] = buffers
}

func size2(n int64) string { return size(n) }

// watchLocks samples pg_locks every 100 ms and, when stopped, says the most
// locks one session held and how many all sessions held together, and the
// size of the database. A pg_dump takes a lock on every table and partition.
func (h *Harness) watchLocks(ctx context.Context) (stop func() string) {
	db := h.opt.M7.DB
	if db == nil {
		return func() string { return "" }
	}
	var mu sync.Mutex
	var maxOne, maxAll int
	quit := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			var one, all int
			// The harness's own backend is not counted (it runs this query).
			// Only the locks on relations of this database, of the restore
			// database and of the drill's scratch database: the server may be
			// shared.
			err := db.QueryRow(context.WithoutCancel(ctx), `
				SELECT coalesce(max(n), 0), coalesce(sum(n), 0) FROM (
					SELECT count(*)::int AS n FROM pg_locks l JOIN pg_database d ON d.oid = l.database
					WHERE l.pid <> pg_backend_pid() AND l.locktype = 'relation'
					  AND (d.datname LIKE current_database() || '%' OR d.datname LIKE 'deskdb\_verify\_' || current_database() || '\_%')
					GROUP BY l.pid) x`).Scan(&one, &all)
			if err == nil {
				mu.Lock()
				maxOne, maxAll = max(maxOne, one), max(maxAll, all)
				mu.Unlock()
			}
			select {
			case <-quit:
				return
			case <-tick.C:
			}
		}
	}()
	return func() string {
		close(quit)
		<-done
		mu.Lock()
		defer mu.Unlock()
		return fmt.Sprintf("locks: at most %d held by one session, %d by all sessions together", maxOne, maxAll)
	}
}

// drill runs the restore drill on the archive of the last backup.
func (h *Harness) drill(ctx context.Context) (int64, error) {
	lastBackup.Lock()
	path := lastBackup.path
	lastBackup.Unlock()
	if path == "" {
		return 0, errors.New("no backup archive to verify (the backup operation did not run or failed)")
	}
	d := h.opt.M7.Drill
	cmd := exec.CommandContext(ctx, d.Bin, "backup", "verify", "--restore", path)
	cmd.Env = d.Environ
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		text := out.String()
		if len(text) > 600 {
			text = text[len(text)-600:]
		}
		return 0, fmt.Errorf("the restore drill: %w: %s", err, strings.TrimSpace(text))
	}
	return 0, nil
}

// idleMemory stops the server, lets the supervisor start it again, waits
// until it is healthy and then ten seconds, and takes the highest of five
// samples of its resident memory, as scripts/check-idle-memory.sh does.
func (h *Harness) idleMemory(ctx context.Context) ([]Result, error) {
	fail := func(err error) ([]Result, error) {
		return []Result{{Op: "memory/idle", Status: "failed", Error: err.Error()}}, nil
	}
	old := h.pid()
	if old <= 0 {
		return fail(errors.New("no server process to stop"))
	}
	if err := syscall.Kill(old, syscall.SIGTERM); err != nil {
		return fail(err)
	}
	if err := poll(ctx, 500*time.Millisecond, 3*time.Minute, func() (bool, error) { return h.pid() != old && h.pid() > 0, nil }); err != nil {
		return fail(fmt.Errorf("the server did not start again: %w", err))
	}
	if !h.waitHealthy(ctx) {
		return fail(errors.New("the server did not become healthy"))
	}
	select {
	case <-ctx.Done():
		return fail(ctx.Err())
	case <-time.After(10 * time.Second):
	}
	var peak float64
	for range 5 {
		peak = max(peak, statusKB(h.pid(), "VmRSS:")/1024)
		time.Sleep(time.Second)
	}
	return []Result{{Op: "memory/idle", Status: "ok", Runs: 1, PeakRSSMB: peak, StartRSSMB: peak,
		Detail: fmt.Sprintf("the server's resident memory, idle, with the tables of the run present: %.1f MB", peak)}}, nil
}

// ------------------------------------------------------------- conversion

// convert makes a time series of the events table (D15) and measures
// interactive requests while the job runs. The conversion re-keys every
// record, so a record's id is not asked for during it.
func (h *Harness) convert(ctx context.Context) ([]Result, error) {
	cp := h.m.Plan.Convert
	path := "/api/v1/tables/" + cp.TableID + "/convert"
	var source string
	for _, t := range h.m.Tables {
		if t.ID == cp.TableID {
			source = t.Fields["Source"].ID
		}
	}
	req := map[string]any{"timeFieldId": cp.TimeField, "seriesFieldIds": []string{source}}
	var pre struct {
		CanStart bool `json:"canStart"`
		Blockers []struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		} `json:"blockers"`
		Width      string `json:"proposedWidth"`
		Partitions int    `json:"partitions"`
	}
	if err := h.sendJSON(ctx, http.MethodPost, path+"/preflight", req, &pre); err != nil {
		return []Result{{Op: "heavy/convert", Status: "failed", Error: err.Error()}}, nil
	}
	if !pre.CanStart {
		var why []string
		for _, b := range pre.Blockers {
			why = append(why, b.Kind+": "+b.Text)
		}
		return []Result{{Op: "heavy/convert", Status: "failed", Error: "the conversion cannot start: " + strings.Join(why, "; ")}}, nil
	}
	typed := h.main.Name
	start := map[string]any{"typedName": typed}
	for k, v := range req {
		start[k] = v
	}
	probes := h.probes(false)
	return h.nextToJob(ctx, "convert", fmt.Sprintf("%d records re-keyed into %d partitions of a time series", h.main.Records, pre.Partitions), probes,
		func(ctx context.Context) (func(context.Context) error, error) {
			if err := h.sendJSON(ctx, http.MethodPost, path, start, nil, 202); err != nil {
				return nil, err
			}
			return func(ctx context.Context) error {
				return poll(ctx, 2*time.Second, h.heavyTimeout(), func() (bool, error) {
					var c struct {
						Phase string `json:"phase"`
						Error string `json:"error"`
					}
					if err := h.getJSON(ctx, path, &c); err != nil {
						return false, err
					}
					switch c.Phase {
					case "done":
						return true, nil
					case "failed", "cancelled":
						return false, fmt.Errorf("the conversion is %s: %s", c.Phase, c.Error)
					}
					return false, nil
				})
			}, nil
		})
}
