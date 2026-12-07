package bigdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ------------------------------------------------------------ full text

// textTypes are the field types a full-text index is made for.
var textTypes = []string{"text", "longText", "email", "url", "phone"}

// fulltextOps measure the search of a large table before and after its
// full-text index (M7-D09): the search runs as it did before M7 (any part of
// a word, a scan) until every text field has an index, then through the
// index.
func (h *Harness) fulltextOps() []op {
	if len(h.m.Plan.Searches) == 0 || h.opt.M7.DB == nil {
		return nil
	}
	ops := []op{h.multi("fulltext/build", "the full-text indexes of the text fields are asked for, as DeskDB does for a large table, and built next to interactive requests", h.fulltextBuild)}
	for _, s := range h.m.Plan.Searches {
		text := s.Text
		ops = append(ops, op{name: "search/indexed/table/" + s.Name, detail: "the grid's search for " + text + " through the index", run: func(ctx context.Context) (int64, error) {
			a, err := h.query(ctx, map[string]any{"search": text})
			if err != nil {
				return a.bytes, err
			}
			var page struct {
				Matching string `json:"matching"`
			}
			_ = json.Unmarshal(a.body, &page)
			if page.Matching != "words" {
				return a.bytes, errors.New("the search did not use the full-text index (no \"matching\": \"words\" in the answer)")
			}
			return a.bytes, nil
		}})
		ops = append(ops, op{name: "search/indexed/base/" + s.Name, detail: "the search of the base for " + text + " through the index", run: func(ctx context.Context) (int64, error) {
			a, err := h.call(ctx, http.MethodGet, "/api/v1/bases/"+h.m.BaseID+"/search?limit=20&q="+url.QueryEscape(text), nil)
			return a.bytes, err
		}})
	}
	return ops
}

// indexCount counts the managed indexes of a kind of the main table by state.
func (h *Harness) indexCount(ctx context.Context, kind string) (ready, building, failed int, errText string, err error) {
	var e *string
	err = h.opt.M7.DB.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE state = 'ready'), count(*) FILTER (WHERE state = 'building'),
		       count(*) FILTER (WHERE state = 'failed'), max(error)
		FROM deskdb.managed_indexes WHERE table_id = $1::uuid AND kind = $2`, h.main.ID, kind).Scan(&ready, &building, &failed, &e)
	if e != nil {
		errText = *e
	}
	return
}

func (h *Harness) fulltextBuild(ctx context.Context) ([]Result, error) {
	want := 0
	for _, f := range h.main.Fields {
		if slices.Contains(textTypes, f.Type) {
			want++
		}
	}
	if want == 0 {
		return []Result{{Op: "heavy/fulltext index build", Status: "skipped", Error: "the table has no text field"}}, nil
	}
	probes := h.probes(true)
	return h.nextToJob(ctx, "fulltext index build", fmt.Sprintf("%d full-text indexes (one per text field) are built", want), probes,
		func(ctx context.Context) (func(context.Context) error, error) {
			if err := h.queueJob(ctx, "search.fulltext"); err != nil {
				return nil, err
			}
			return func(ctx context.Context) error {
				started := time.Now()
				return poll(ctx, 2*time.Second, h.heavyTimeout(), func() (bool, error) {
					ready, building, failed, e, err := h.indexCount(ctx, "fulltext")
					if err != nil {
						return false, err
					}
					if failed > 0 {
						return false, fmt.Errorf("an index build failed: %s", e)
					}
					if ready+building == 0 && time.Since(started) > 3*time.Minute {
						return false, errors.New("no index was asked for after three minutes: the table is not large (storage.large_rows) or automatic indexes are off")
					}
					return ready >= want && building == 0, nil
				})
			}, nil
		})
}

// -------------------------------------------------------- meaning (fake model)

// FakeEmbedder is an embedding provider that answers like the OpenAI
// endpoint: the vector of a text is its words, each added to a dimension
// chosen by its hash, scaled to length one. The same text always gets the same
// vector, no real provider is involved, and nothing leaves the machine.
type FakeEmbedder struct {
	Dims  int
	srv   *http.Server
	ln    net.Listener
	calls atomic.Int64
	texts atomic.Int64
}

// StartFakeEmbedder listens on a free local port.
func StartFakeEmbedder(dims int) (*FakeEmbedder, error) {
	if dims <= 0 {
		dims = 256
	}
	ln, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		return nil, err
	}
	f := &FakeEmbedder{Dims: dims, ln: ln}
	mux := http.NewServeMux()
	mux.HandleFunc("/", f.serve)
	f.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = f.srv.Serve(ln) }()
	return f, nil
}

// URL is the endpoint to configure: the base of the /v1 paths.
func (f *FakeEmbedder) URL() string { return "http://" + f.ln.Addr().String() + "/v1" }

// Close stops it.
func (f *FakeEmbedder) Close() { _ = f.srv.Close() }

// Texts is how many texts it has embedded.
func (f *FakeEmbedder) Texts() int64 { return f.texts.Load() }

// Vector is the fake vector of a text.
func (f *FakeEmbedder) Vector(text string) []float32 { return fakeVector(text, f.Dims) }

func (f *FakeEmbedder) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	w.Header().Set("Content-Type", "application/json")
	if !strings.HasSuffix(r.URL.Path, "/embeddings") {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
		return
	}
	var req struct {
		Input []string `json:"input"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
		return
	}
	f.calls.Add(1)
	f.texts.Add(int64(len(req.Input)))
	var b strings.Builder
	b.WriteString(`{"data":[`)
	tokens := 0
	for i, text := range req.Input {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"index":%d,"embedding":[`, i)
		for j, x := range fakeVector(text, f.Dims) {
			if j > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, "%.6g", x)
		}
		b.WriteString("]}")
		tokens += len(text)/4 + 1
	}
	fmt.Fprintf(&b, `],"usage":{"prompt_tokens":%d}}`, tokens)
	_, _ = io.WriteString(w, b.String())
}

// fakeVector adds one to a dimension chosen by the hash of each word and
// scales the result to length one.
func fakeVector(text string, dims int) []float32 {
	v := make([]float64, dims)
	for _, w := range strings.Fields(strings.ToLower(text)) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(strings.Trim(w, ".,;:!?\"'()")))
		v[h.Sum32()%uint32(dims)]++
	}
	var n float64
	for _, x := range v {
		n += x * x
	}
	if n == 0 {
		v[0], n = 1, 1
	}
	out := make([]float32, dims)
	for i, x := range v {
		out[i] = float32(x / math.Sqrt(n))
	}
	return out
}

var embedder struct {
	sync.Mutex
	e *FakeEmbedder
}

// Close stops what the harness started (the fake model).
func (h *Harness) Close() {
	embedder.Lock()
	defer embedder.Unlock()
	if embedder.e != nil {
		embedder.e.Close()
		embedder.e = nil
	}
}

// meaningOps: search by meaning, exact and indexed (M7-D12, D16). The model
// is a fake one that the harness starts; the setting of the workspace is made
// through the admin API like a person does.
func (h *Harness) meaningOps() []op {
	mp := h.m.Plan.Meaning
	if mp == nil || !h.opt.M7.Meaning || h.opt.M7.DB == nil || h.main.Records > cmpDefault(h.opt.M7.MeaningMaxRecords, 1_000_000) {
		return nil
	}
	search := func(ctx context.Context) (int64, error) {
		a, err := h.call(ctx, http.MethodGet, "/api/v1/bases/"+h.m.BaseID+"/search?mode=meaning&limit=10&q="+url.QueryEscape(mp.Query), nil)
		if err != nil {
			return a.bytes, err
		}
		var page struct {
			Results []json.RawMessage `json:"results"`
		}
		if err := json.Unmarshal(a.body, &page); err != nil {
			return a.bytes, err
		}
		if len(page.Results) == 0 {
			return a.bytes, errors.New("the search by meaning found nothing")
		}
		return a.bytes, nil
	}
	ops := []op{
		h.multi("embedding/backfill", "the field is made searchable by meaning: every record's text goes to the (fake) model and its vector is stored, next to interactive requests", h.embeddingBackfill),
		{name: "meaning/search", detail: "search of the base by meaning, over the vectors as they are (exact search up to the threshold, the index above it)", run: search},
	}
	ops = append(ops, op{name: "meaning/similar", detail: "the records most like one record, from its own vectors (no call to the model)", run: func(ctx context.Context) (int64, error) {
		a, err := h.call(ctx, http.MethodGet, "/api/v1/tables/"+mp.TableID+"/records/"+h.m.Plan.ByID+"/similar", nil)
		return a.bytes, err
	}})
	return ops
}

func cmpDefault(v, d int64) int64 {
	if v <= 0 {
		return d
	}
	return v
}

func (h *Harness) startEmbedder(ctx context.Context) (*FakeEmbedder, error) {
	embedder.Lock()
	defer embedder.Unlock()
	if embedder.e != nil {
		return embedder.e, nil
	}
	e, err := StartFakeEmbedder(h.opt.M7.EmbedDims)
	if err != nil {
		return nil, err
	}
	embedder.e = e
	// The workspace's provider is the fake model, as an admin sets it.
	if err := h.adminJSON(ctx, http.MethodPut, "/api/v1/admin/ai", map[string]any{
		"endpoint": e.URL(), "model": "scale-model", "embeddingModel": "scale-embed", "monthlyTokenBudget": 0,
		"redact": false, "confirmPrivateHost": true, "apiKey": "scale-test-key-not-a-secret",
	}, nil, 200); err != nil {
		return nil, fmt.Errorf("configure the AI provider: %w", err)
	}
	if err := h.adminJSON(ctx, http.MethodPut, "/api/v1/workspaces/"+h.m.WorkspaceID+"/ai", map[string]any{"enabled": true, "monthlyTokenBudget": 0}, nil, 200); err != nil {
		return nil, fmt.Errorf("switch the workspace's AI on: %w", err)
	}
	// The searches of the harness are many: lift the per-member limit.
	if err := h.adminJSON(ctx, http.MethodPatch, "/api/v1/admin/settings", map[string]any{"values": map[string]any{"search.meaning_per_minute": 6000}}, nil, 200); err != nil {
		return nil, fmt.Errorf("raise the limit of searches by meaning: %w", err)
	}
	return e, nil
}

func (h *Harness) embeddingBackfill(ctx context.Context) ([]Result, error) {
	mp := h.m.Plan.Meaning
	if _, err := h.startEmbedder(ctx); err != nil {
		return []Result{{Op: "heavy/embedding backfill", Status: "failed", Error: err.Error()}}, nil
	}
	path := "/api/v1/fields/" + mp.Field + "/embedding"
	var st struct {
		Available   bool   `json:"available"`
		MissingText string `json:"missingText"`
	}
	if err := h.getJSON(ctx, path, &st); err != nil {
		return []Result{{Op: "heavy/embedding backfill", Status: "failed", Error: err.Error()}}, nil
	}
	if !st.Available {
		return []Result{{Op: "heavy/embedding backfill", Status: "skipped", Error: "search by meaning is not available: " + st.MissingText}}, nil
	}
	probes := h.probes(true)
	out, err := h.nextToJob(ctx, "embedding backfill", fmt.Sprintf("the vectors of %d records (%d dimensions, a fake model)", h.main.Records, cmpInt(h.opt.M7.EmbedDims, 256)), probes,
		func(ctx context.Context) (func(context.Context) error, error) {
			if err := h.sendJSON(ctx, http.MethodPut, path, map[string]any{"consent": true}, nil, 200); err != nil {
				return nil, err
			}
			return func(ctx context.Context) error {
				return poll(ctx, 2*time.Second, h.heavyTimeout(), func() (bool, error) {
					var s struct {
						State        string `json:"state"`
						LastError    string `json:"lastError"`
						PausedReason string `json:"pausedReason"`
					}
					if err := h.getJSON(ctx, path, &s); err != nil {
						return false, err
					}
					if s.State == "failed" || s.State == "paused" {
						return false, fmt.Errorf("the backfill is %s (%s %s)", s.State, s.PausedReason, s.LastError)
					}
					return s.State == "ready", nil
				})
			}, nil
		})
	if err != nil {
		return out, err
	}
	// Above the threshold DeskDB asks for an index by itself once the vectors
	// are there; the time until it is ready, next to interactive requests, is
	// one more heavy job.
	if h.main.Records > h.exactRows(ctx) {
		more, err := h.nextToJob(ctx, "vector index build", "the approximate index over the vectors (HNSW)", probes,
			func(ctx context.Context) (func(context.Context) error, error) {
				return func(ctx context.Context) error {
					return poll(ctx, 2*time.Second, h.heavyTimeout(), func() (bool, error) {
						ready, building, failed, e, err := h.indexCount(ctx, "vector")
						if err != nil {
							return false, err
						}
						if failed > 0 {
							return false, fmt.Errorf("the index build failed: %s", e)
						}
						return ready > 0 && building == 0, nil
					})
				}, nil
			})
		if err == nil {
			out = append(out, more...)
		}
	}
	return out, nil
}

// exactRows is the setting embeddings.exact_rows: up to this many vectors the
// search is exact.
func (h *Harness) exactRows(ctx context.Context) int64 {
	var all struct {
		Items []struct {
			Key   string `json:"key"`
			Value any    `json:"value"`
		} `json:"items"`
	}
	if err := h.adminJSON(ctx, http.MethodGet, "/api/v1/admin/settings", nil, &all); err != nil {
		return 50_000
	}
	for _, it := range all.Items {
		if it.Key == "embeddings.exact_rows" {
			if f, ok := it.Value.(float64); ok {
				return int64(f)
			}
		}
	}
	return 50_000
}

func cmpInt(v, d int) int {
	if v <= 0 {
		return d
	}
	return v
}
