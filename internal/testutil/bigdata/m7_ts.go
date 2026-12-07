package bigdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// ------------------------------------------------------------ time series

func (h *Harness) timeFilter(from time.Time, span time.Duration) api.Filter {
	ts := h.m.Plan.TimeSeries
	id := mustUUID(ts.TimeField)
	return api.Filter{Operator: "and", Args: []api.Filter{
		{Operator: "gte", FieldID: &id, Value: from.UTC().Format(time.RFC3339)},
		{Operator: "lt", FieldID: &id, Value: from.Add(span).UTC().Format(time.RFC3339)},
	}}
}

// dayFilter is the readings of the span from a start.
func (h *Harness) dayFilter(from time.Time, span time.Duration) api.Filter {
	return h.timeFilter(from, span)
}

func (h *Harness) seriesFilter(from time.Time, span time.Duration) api.Filter {
	ts := h.m.Plan.TimeSeries
	dev := mustUUID(ts.DeviceField)
	return api.Filter{Operator: "and", Args: []api.Filter{
		{Operator: "eq", FieldID: &dev, Value: ts.Device},
		h.timeFilter(from, span),
	}}
}

// yearQuery is what a chart over a year asks the aggregate endpoint: the
// count and the average temperature per day, empty days filled in.
func (h *Harness) yearQuery(bucket string) map[string]any {
	ts := h.m.Plan.TimeSeries
	return map[string]any{
		"groupBy": []map[string]any{{"fieldId": ts.TimeField, "bucket": bucket, "fill": true}},
		"metrics": []map[string]any{{"operator": "count"}, {"operator": "average", "fieldId": ts.TempField}, {"operator": "max", "fieldId": ts.TempField}},
		"limit":   2000,
	}
}

// aggregate runs the aggregate endpoint and reports where the answer came
// from.
func (h *Harness) aggregate(ctx context.Context, q map[string]any) (groups int, source string, bytes int64, err error) {
	a, err := h.call(ctx, http.MethodPost, h.tablePath("/records/aggregate"), q)
	if err != nil {
		return 0, "", a.bytes, err
	}
	var out struct {
		Groups    []json.RawMessage `json:"groups"`
		Truncated bool              `json:"truncated"`
		Source    string            `json:"source"`
	}
	if err := json.Unmarshal(a.body, &out); err != nil {
		return 0, "", a.bytes, err
	}
	return len(out.Groups), out.Source, a.bytes, nil
}

func (h *Harness) tsOps() []op {
	ts := h.m.Plan.TimeSeries
	if ts == nil {
		return nil
	}
	var ops []op
	add := func(o op) { ops = append(ops, o) }
	listing := func(name, detail string, q map[string]any) op {
		return op{name: name, detail: detail, run: func(ctx context.Context) (int64, error) {
			a, err := h.query(ctx, cloneMap(q))
			return a.bytes, err
		}}
	}
	add(listing("ts/first page", "the newest 100 readings", map[string]any{}))
	add(listing("ts/range/day", "one day of readings, by a filter on the time", map[string]any{"filter": h.timeFilter(ts.Day, 24*time.Hour)}))
	add(listing("ts/range/hour", "one hour of readings", map[string]any{"filter": h.timeFilter(ts.Day, time.Hour)}))
	add(listing("ts/series/week", "one device over seven days", map[string]any{"filter": h.seriesFilter(ts.Day, 7*24*time.Hour)}))
	add(op{name: "ts/record by id", detail: "one reading, by its id", run: func(ctx context.Context) (int64, error) {
		a, err := h.call(ctx, http.MethodGet, h.tablePath("/records/"+h.m.Plan.ByID), nil)
		return a.bytes, err
	}})
	count := func(name, detail string, filter *api.Filter) op {
		return op{name: name, detail: detail, run: func(ctx context.Context) (int64, error) {
			q := map[string]any{"limit": 1, "includeCount": true}
			if filter != nil {
				q["filter"] = *filter
			}
			a, err := h.query(ctx, q)
			if err != nil {
				return a.bytes, err
			}
			var page api.RecordsPage
			if err := json.Unmarshal(a.body, &page); err != nil {
				return a.bytes, err
			}
			if page.Total == nil {
				return a.bytes, errors.New("the answer has no count")
			}
			return a.bytes, nil
		}}
	}
	day, week := h.timeFilter(ts.Day, 24*time.Hour), h.seriesFilter(ts.Day, 7*24*time.Hour)
	add(count("ts/count/table", "the count of the whole table (an estimate)", nil))
	add(count("ts/count/range day", "the count of one day", &day))
	add(count("ts/count/series week", "the count of one device over seven days", &week))

	// Aggregates over the raw readings: before a summary exists.
	add(op{name: "chart/year raw", detail: "what a chart over a year asks: count and average per day (365 buckets), from the raw readings", once: true, run: func(ctx context.Context) (int64, error) {
		n, src, b, err := h.aggregate(ctx, h.yearQuery("day"))
		if err == nil && src != "" {
			err = fmt.Errorf("answered from %q: the table already has a summary", src)
		}
		if err == nil && n < 300 {
			err = fmt.Errorf("only %d buckets", n)
		}
		return b, err
	}})
	add(op{name: "aggregate/month raw", detail: "count and average per month from the raw readings (12 buckets)", once: true, run: func(ctx context.Context) (int64, error) {
		_, _, b, err := h.aggregate(ctx, h.yearQuery("month"))
		return b, err
	}})
	if h.opt.M7.DB != nil {
		add(h.multi("ingest/throughput", "readings sent in batches of 10,000 by four writers, with interactive requests next to them", h.ingest))
	}
	if h.opt.M7.DB == nil {
		return ops // the rest needs the job table
	}
	add(h.multi("summary/first fill", "a summary by day and device is defined; the first fill runs next to interactive requests", h.summaryFill))
	add(op{name: "chart/year summary", detail: "the same request, answered from the summary table", run: func(ctx context.Context) (int64, error) {
		n, src, b, err := h.aggregate(ctx, h.yearQuery("day"))
		if err == nil && src != "summary" {
			err = fmt.Errorf("the answer came from %q, not from the summary", src)
		}
		if err == nil && n < 300 {
			err = fmt.Errorf("only %d buckets", n)
		}
		return b, err
	}})
	add(op{name: "aggregate/month summary", detail: "count and average per month from the summary (12 buckets)", run: func(ctx context.Context) (int64, error) {
		_, src, b, err := h.aggregate(ctx, h.yearQuery("month"))
		if err == nil && src != "summary" {
			err = fmt.Errorf("the answer came from %q, not from the summary", src)
		}
		return b, err
	}})
	add(h.multi("heavy/summary refresh", "every bucket of the summary is computed again, next to interactive requests", h.summaryRefresh))
	return ops
}

// summary is the summary table the first fill made.
var summaryTable struct {
	sync.Mutex
	id string
}

func (h *Harness) summaryID() string {
	summaryTable.Lock()
	defer summaryTable.Unlock()
	return summaryTable.id
}

func (h *Harness) summaryState(ctx context.Context, id string) (state, errText string, pending int, err error) {
	ts := h.m.Plan.TimeSeries
	var st struct {
		State         string `json:"state"`
		Error         string `json:"error"`
		PendingRanges int    `json:"pendingRanges"`
	}
	if err := h.getJSON(ctx, "/api/v1/bases/"+ts.BaseID+"/tables/"+id+"/summary", &st); err != nil {
		return "", "", 0, err
	}
	return st.State, st.Error, st.PendingRanges, nil
}

func (h *Harness) waitSummary(ctx context.Context, id string) error {
	return poll(ctx, time.Second, h.heavyTimeout(), func() (bool, error) {
		state, e, pending, err := h.summaryState(ctx, id)
		if err != nil {
			return false, err
		}
		if state == "failed" {
			return false, fmt.Errorf("the summary failed: %s", e)
		}
		return state == "current" && pending == 0, nil
	})
}

func (h *Harness) summaryFill(ctx context.Context) ([]Result, error) {
	ts := h.m.Plan.TimeSeries
	var made api.TableSummary
	body := map[string]any{
		"name": "Telemetry by day", "bucket": "day", "seriesFieldIds": []string{ts.DeviceField},
		"values": []map[string]any{
			{"fieldId": ts.TempField, "aggregates": []string{"avg", "min", "max"}},
			{"fieldId": ts.HumidityField, "aggregates": []string{"avg"}},
		},
	}
	probes := h.probes(true)
	return h.nextToJob(ctx, "summary first fill", "the first fill of a summary by day and device (the records of the time series are read once)", probes,
		func(ctx context.Context) (func(context.Context) error, error) {
			if err := h.sendJSON(ctx, http.MethodPost, "/api/v1/bases/"+ts.BaseID+"/tables/"+ts.TableID+"/summaries", body, &made, 200, 201); err != nil {
				return nil, err
			}
			summaryTable.Lock()
			summaryTable.id = made.ID.String()
			summaryTable.Unlock()
			return func(ctx context.Context) error { return h.waitSummary(ctx, made.ID.String()) }, nil
		})
}

func (h *Harness) summaryRefresh(ctx context.Context) ([]Result, error) {
	ts := h.m.Plan.TimeSeries
	id := h.summaryID()
	if id == "" {
		return []Result{{Op: "heavy/summary refresh", Status: "skipped", Error: "no summary: the first fill did not run"}}, nil
	}
	probes := h.probes(true)
	return h.nextToJob(ctx, "summary refresh", "every bucket of the summary computed again", probes,
		func(ctx context.Context) (func(context.Context) error, error) {
			since := time.Now()
			if err := h.sendJSON(ctx, http.MethodPost, "/api/v1/bases/"+ts.BaseID+"/tables/"+id+"/summary/refresh", nil, nil, 200, 202, 204); err != nil {
				return nil, err
			}
			return func(ctx context.Context) error {
				if err := h.heavyDone(ctx, id, since, "summary.refresh"); err != nil {
					return err
				}
				return h.waitSummary(ctx, id)
			}, nil
		})
}

// ---------------------------------------------------------------- ingest

// ingest sends readings to a table of its own, so that the table that is
// measured keeps its size: four writers post batches of 10,000 as NDJSON
// with an idempotency key each, as fast as the server lets them. Next to
// them a client lists the newest readings. The rate is that of all the time,
// including the time the writers waited because the bucket of the token was
// empty.
func (h *Harness) ingest(ctx context.Context) ([]Result, error) {
	ts := h.m.Plan.TimeSeries
	total := h.opt.M7.IngestRecords
	if total <= 0 {
		total = 200_000
	}
	total = min(total, max(h.main.Records, 20_000))
	const batch = 10_000
	batches := int((total + batch - 1) / batch)
	total = int64(batches) * batch

	// A table of its own, the same shape as the one measured.
	var devices string
	for _, t := range h.m.Tables {
		if t.Name == "Devices" {
			devices = t.ID
		}
	}
	var created struct {
		ID     string `json:"id"`
		Fields []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"fields"`
	}
	err := h.sendJSON(ctx, http.MethodPost, "/api/v1/bases/"+ts.BaseID+"/tables", map[string]any{
		"name": "Ingest target",
		"storage": map[string]any{
			"kind": "time_series", "timeFieldName": "Time", "partitionWidth": ts.PartitionWidth,
			"seriesFields": []map[string]any{{"name": "Device", "type": "reference", "options": map[string]any{"tableId": devices}}},
		},
	}, &created, 200, 201)
	if err != nil {
		return []Result{{Op: "ingest/throughput", Status: "failed", Error: err.Error()}}, nil
	}
	defer func() {
		_, _ = h.call(context.WithoutCancel(ctx), http.MethodDelete, "/api/v1/tables/"+created.ID, nil, 200, 204)
	}()

	devIDs := make([]string, 0, ts.Devices)
	for d := 0; d < ts.Devices; d++ {
		devIDs = append(devIDs, idString(h.m.Seed, saltDevices, int64(d)))
	}
	span := ts.End.Sub(ts.Start)
	line := func(buf *bytes.Buffer, i int64) {
		at := ts.Start.Add(time.Duration(float64(span) * float64(i) / float64(total)))
		buf.WriteString(`{"Time":"`)
		buf.WriteString(at.UTC().Format("2006-01-02T15:04:05.000Z"))
		buf.WriteString(`","Device":"`)
		buf.WriteString(devIDs[i%int64(len(devIDs))])
		buf.WriteString(`","Value":`)
		buf.WriteString(strconv.FormatFloat(15+8*math.Sin(float64(i)/1000), 'f', 1, 64))
		buf.WriteString("}\n")
	}

	var next, written, retries atomic.Int64
	var wg sync.WaitGroup
	var firstErr atomic.Value
	stopMem := h.rssWatch()
	t0 := time.Now()
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			for ctx.Err() == nil && firstErr.Load() == nil {
				b := int(next.Add(1)) - 1
				if b >= batches {
					return
				}
				buf.Reset()
				for i := int64(b) * batch; i < int64(b+1)*batch; i++ {
					line(&buf, i)
				}
				key := fmt.Sprintf("scale-%d-%d", t0.UnixNano(), b)
				for {
					req, _ := http.NewRequestWithContext(ctx, http.MethodPost, h.opt.URL+"/api/v1/bases/"+ts.BaseID+"/tables/"+created.ID+"/ingest", bytes.NewReader(buf.Bytes()))
					req.Header.Set("Authorization", "Bearer "+h.m.Token)
					req.Header.Set("Content-Type", "application/x-ndjson")
					req.Header.Set("Idempotency-Key", key)
					resp, err := h.api.Do(req)
					if err != nil {
						firstErr.CompareAndSwap(nil, err)
						return
					}
					body, _ := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusTooManyRequests {
						retries.Add(1)
						wait := time.Duration(max(1, atoi(resp.Header.Get("Retry-After")))) * time.Second
						select {
						case <-ctx.Done():
							return
						case <-time.After(wait):
						}
						continue
					}
					if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
						firstErr.CompareAndSwap(nil, fmt.Errorf("ingest: status %d: %s", resp.StatusCode, oneLine(string(body))))
						return
					}
					written.Add(batch)
					break
				}
			}
		}()
	}

	// Interactive requests while the writers run.
	ps := h.probes(true)
	probes := []probe{ps[0], ps[len(ps)-1]}
	during := map[string][]float64{}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
loop:
	for {
		for _, p := range probes {
			if ms, err := h.timed(func() error { return p.run(ctx) }); err == nil {
				during[p.name] = append(during[p.name], ms)
			}
			select {
			case <-done:
				break loop
			case <-time.After(h.pace()):
			}
		}
	}
	elapsed := time.Since(t0)
	rssStart, rssPeak := stopMem()
	res := Result{Op: "ingest/throughput", Status: "ok", Runs: 1, StartRSSMB: rssStart, PeakRSSMB: rssPeak}
	res.MedianMs, res.P95Ms, res.MinMs, res.MaxMs = float64(elapsed.Milliseconds()), float64(elapsed.Milliseconds()), float64(elapsed.Milliseconds()), float64(elapsed.Milliseconds())
	if e, _ := firstErr.Load().(error); e != nil {
		res.Status, res.Error = "failed", e.Error()
	}
	res.PerSecond = float64(written.Load()) / elapsed.Seconds()
	res.Detail = fmt.Sprintf("%d readings in %s, %.0f per second (waited %d times for the rate limit)", written.Load(), elapsed.Round(time.Millisecond), res.PerSecond, retries.Load())
	out := []Result{res}
	for _, p := range probes {
		r := Result{Op: "ingest/interactive/" + p.name, Status: "ok"}
		times := during[p.name]
		if len(times) == 0 {
			r.Status, r.Error = "skipped", "no request ran during the ingest"
		} else {
			sort.Float64s(times)
			r.Runs, r.MinMs, r.MaxMs = len(times), times[0], times[len(times)-1]
			r.MedianMs, r.P95Ms = percentile(times, 0.5), percentile(times, 0.95)
			r.Detail = fmt.Sprintf("while the readings were sent (%d requests)", len(times))
		}
		out = append(out, r)
	}
	return out, nil
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

func mustUUID(s string) (id uuid.UUID) {
	_ = id.UnmarshalText([]byte(s))
	return id
}

// ---------------------------------------------------- retention (destructive)

// retention sets a retention that removes the oldest partitions, runs the
// daily job now, and measures interactive requests while it runs. It removes
// records for good: it runs after the backup operations.
func (h *Harness) retention(ctx context.Context) ([]Result, error) {
	ts := h.m.Plan.TimeSeries
	// Keep everything but the first two months of the data.
	cutoff := ts.Start.AddDate(0, 2, 0)
	days := int(time.Since(cutoff).Hours()/24) + 1
	path := "/api/v1/bases/" + ts.BaseID + "/tables/" + ts.TableID + "/retention"
	var prev struct {
		Partitions int   `json:"partitions"`
		Records    int64 `json:"records"`
		Bytes      int64 `json:"bytes"`
	}
	_ = h.getJSON(ctx, path+"/preview?days="+strconv.Itoa(days), &prev)
	probes := h.probes(true)
	res, err := h.nextToJob(ctx, "retention drop", fmt.Sprintf("the partitions older than %d days are removed (the preview says %d partitions)", days, prev.Partitions), probes,
		func(ctx context.Context) (func(context.Context) error, error) {
			if err := h.sendJSON(ctx, http.MethodPut, path, map[string]any{"days": days, "confirm": ts.Name}, nil); err != nil {
				return nil, err
			}
			since := time.Now()
			if err := h.queueJob(ctx, "retention.run"); err != nil {
				return nil, err
			}
			return func(ctx context.Context) error { return h.heavyDone(ctx, ts.TableID, since, "retention.drop") }, nil
		})
	return res, err
}
