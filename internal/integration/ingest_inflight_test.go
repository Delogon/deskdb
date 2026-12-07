package integration

// M7 review C9: the process reads and writes only a few batches at once (two
// on pi); a request beyond that is answered 503 with Retry-After and holds no
// memory.

import (
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
)

func TestIngestBoundsTheBatchesInFlight(t *testing.T) {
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
	slots := kernel.IngestRateLimits(kernel.ProfilePi).InFlight
	if slots != 2 {
		t.Fatalf("pi takes %d batches at once, want 2", slots)
	}

	// Batches whose senders are slow hold the slots while their bodies arrive.
	type slow struct {
		w    *io.PipeWriter
		done chan int
	}
	startSlow := func(i int) slow {
		r, w := io.Pipe()
		req, err := http.NewRequest(http.MethodPost, bot.base+ingestURL(base.ID, ts.table.ID, ""), r)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", ndjson)
		req.Header.Set("Origin", testutil.PublicOrigin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		done := make(chan int, 1)
		go func() {
			resp, err := bot.http.Do(req)
			if err != nil {
				done <- 0
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			done <- resp.StatusCode
		}()
		if _, err := io.WriteString(w, ingestLines(1, fmt.Sprint("slow", i))); err != nil {
			t.Fatal(err)
		}
		return slow{w: w, done: done}
	}
	senders := make([]slow, slots)
	for i := range senders {
		senders[i] = startSlow(i)
	}
	t.Cleanup(func() {
		for _, s := range senders {
			_ = s.w.Close()
		}
	})

	// One more batch is refused while they are read, with a time to retry.
	// (A slow batch that reached the server after a probe was refused in
	// its place, and is sent again.)
	deadline := time.Now().Add(10 * time.Second)
	for refused := false; !refused; {
		if time.Now().After(deadline) {
			t.Fatalf("no batch was refused while %d were in flight", slots)
		}
		time.Sleep(50 * time.Millisecond)
		alive := true
		for i, s := range senders {
			select {
			case code := <-s.done:
				if code != http.StatusServiceUnavailable {
					t.Fatalf("a slow batch ended early with %d", code)
				}
				_ = s.w.Close()
				senders[i] = startSlow(i)
				alive = false
			default:
			}
		}
		if !alive {
			continue
		}
		r := ingestRaw(bot, base.ID, ts.table.ID, "", ndjson, ingestLines(1, "late"), nil)
		switch r.status {
		case http.StatusServiceUnavailable:
			if r.header.Get("Retry-After") == "" {
				t.Fatal("a refused batch does not say when to retry")
			}
			refused = true
		case http.StatusOK:
		default:
			t.Fatalf("a late batch answered %d", r.status)
		}
	}

	// The slow batches finish, and the next batch is taken again.
	for _, s := range senders {
		_ = s.w.Close()
		if code := <-s.done; code != http.StatusOK {
			t.Fatalf("a slow batch answered %d", code)
		}
	}
	ingestOK(bot, ts, "", ndjson, ingestLines(1, "after"), nil)
}
