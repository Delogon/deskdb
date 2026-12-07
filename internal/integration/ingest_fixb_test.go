//go:build integration

package integration

// M7-D13 review fixes: failed requests are rate limited, a repeat key covers
// how the body is read, a batch that replaced readings is not undone (with
// per-record history too), and Dedupe counts replaced readings exactly.

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
)

func TestIngestFailedRequestsAreRateLimited(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Profile = kernel.ProfilePi
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
	})
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Sensors")
	ts := createSeries(ada, s, base.ID, "Readings", nil)
	bot := s.withToken(createToken(ada, "logger", accessWrite, ws.ID).Secret)
	limited := 0
	for range 60 {
		// An unknown table, then a body type that is refused: both fail.
		r := ingestRaw(bot, base.ID, uuid.New(), "", ndjson, "{}", nil)
		if r.status == http.StatusTooManyRequests {
			limited++
		}
		if r := ingestRaw(bot, base.ID, ts.table.ID, "", "text/plain", "x", nil); r.status == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("failed ingest requests were never limited")
	}
}

func TestIngestKeyCoversHowTheBodyIsRead(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	key := map[string]string{"Idempotency-Key": "fmt-1"}
	body := fmt.Sprintf(`{"At":%d,"Device":"a","Value":1}`+"\n", time.Now().Unix()-60)
	ingestOK(c, ts, "timeFormat=unix", ndjson, body, key)
	// The same bytes read as another time format are another batch.
	r := ingestRaw(c, base.ID, ts.table.ID, "timeFormat=unix_ms", ndjson, body, key)
	r.refused(http.StatusUnprocessableEntity, "different batch")
}

func TestIngestWithHistoryAndDedupeCannotUndoAReplace(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", map[string]any{"dedupe": true, "historyPerRecord": true})
	ingestOK(c, ts, "", ndjson, ingestLines(3, "a"), nil)
	again := ingestOK(c, ts, "", ndjson, ingestLines(3, "a"), nil)
	if again.Updated != 3 || again.Undo != "overwrote" {
		t.Fatalf("%+v", again)
	}
	if d := readChange(c, again.ChangeID); d.Change.CanUndo {
		t.Fatalf("the change view offers an undo of a replace: %+v", d.Change)
	}
	c.send(http.MethodPost, undoPath(again.ChangeID), api.UndoRequest{}).refused(http.StatusConflict, "replaced")
	if n := readingCount(s, ts); n != 3 {
		t.Fatalf("%d readings", n)
	}
}

func TestDedupeCountsReplacedReadingsExactlyUnderConcurrency(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", map[string]any{"dedupe": true})
	body := ingestLines(50, "a")
	var wg sync.WaitGroup
	answers := make([]ingestAnswer, 4)
	for i := range answers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i] = ingestOK(c, ts, "", ndjson, body, nil)
		}()
	}
	wg.Wait()
	written, updated := 0, 0
	for _, a := range answers {
		written += a.Written
		updated += a.Updated
	}
	if written != 50 || updated != 150 {
		t.Fatalf("written %d updated %d, want 50 and 150", written, updated)
	}
}
