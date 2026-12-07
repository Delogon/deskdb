package integration

// M7-D12: embedding fields. A fake OpenAI-compatible model answers with
// deterministic vectors (a bag of words hashed into 8 dimensions), so that a
// search can be checked against a brute-force ranking. The whole file needs
// pgvector in the test database; without it every test skips and says so
// (CI's go-pgvector job runs them).

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/embeddings"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/snapshots"
)

func init() {
	roleCases = append(roleCases,
		roleCase{"getFieldEmbedding", authz.ActionRead, send(http.MethodGet,
			func(f *roleFixture) string { return url("fields", f.main.ID.String(), "embedding") }, nil)},
		roleCase{"estimateFieldEmbedding", authz.ActionSchemaEdit, send(http.MethodGet,
			func(f *roleFixture) string { return url("fields", f.main.ID.String(), "embedding", "estimate") }, nil)},
	)
	auditReadOnly = append(auditReadOnly, "getFieldEmbedding", "estimateFieldEmbedding")
	for _, op := range []string{"enableFieldEmbedding", "disableFieldEmbedding", "pauseFieldEmbedding", "resumeFieldEmbedding"} {
		notInTheMatrix[op] = "needs pgvector and an AI provider; roles are checked in TestEmbeddingActionsFollowRoles"
	}
	auditedElsewhere[audit.EmbeddingEnabled] = "TestEmbeddingFieldIsBackfilledAndKeptCurrent"
	auditedElsewhere[audit.EmbeddingDisabled] = "TestEmbeddingVectorsGoWithTheField"
	auditedElsewhere[audit.EmbeddingBackfillFinished] = "TestEmbeddingFieldIsBackfilledAndKeptCurrent"
}

const embDims = 8

// fakeVector is the fake model's vector of a text: each word adds one to a
// dimension chosen by its hash; the result has length one.
func fakeVector(text string) []float32 {
	v := make([]float64, embDims)
	for _, w := range strings.Fields(strings.ToLower(text)) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(strings.Trim(w, ".,;:!?")))
		v[h.Sum32()%embDims]++
	}
	var n float64
	for _, x := range v {
		n += x * x
	}
	if n == 0 {
		v[0], n = 1, 1
	}
	out := make([]float32, embDims)
	for i, x := range v {
		out[i] = float32(x / math.Sqrt(n))
	}
	return out
}

func cosineDistance(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	return 1 - dot/math.Sqrt(na*nb)
}

type embFixture struct {
	s     *server
	admin *client
	ws    api.WorkspaceInfo
	base  api.Base
	table api.Table
	notes api.Field
	m     *fakeModel

	mu    sync.Mutex
	sent  []string
	fail  bool
	dims  int
	calls int
}

func newEmbFixture(t *testing.T) *embFixture {
	t.Helper()
	return newEmbFixtureOn(t, start(t))
}

func newEmbFixtureOn(t *testing.T, s *server) *embFixture {
	t.Helper()
	prepareVector(t, s)
	f := &embFixture{s: s, m: newFakeModel(t), dims: embDims}
	f.m.respond = f.answer
	f.admin, f.ws = s.admin()
	f.configureAI(t)
	f.base = createBase(f.admin, f.ws.ID, "Support")
	f.table = createTable(f.admin, f.base.ID, "Tickets")
	f.notes = addField(f.admin, f.table.ID, "Description", "longText", nil)
	f.table = getTable(f.admin, f.table.ID)
	return f
}

// pgvectorRequired is set by CI's go-pgvector job: a test database without
// pgvector then fails the tests that need it instead of skipping them.
func pgvectorRequired() bool { return os.Getenv("DESKDB_TEST_PGVECTOR") == "required" }

// prepareVector installs pgvector in the test database, or skips the test
// (fails it when DESKDB_TEST_PGVECTOR=required).
func prepareVector(t *testing.T, s *server) {
	t.Helper()
	if !s.vectorFiles() {
		if pgvectorRequired() {
			t.Fatal("DESKDB_TEST_PGVECTOR=required, but the test database has no pgvector")
		}
		t.Skip("the test database has no pgvector; search by meaning is tested in CI's go-pgvector job")
	}
	s.dropVector()
	s.superuser(`CREATE SCHEMA deskdb_ext`, `CREATE EXTENSION vector SCHEMA deskdb_ext`,
		`GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_app, deskdb_bases`)
	ctx := context.Background()
	if _, err := s.app.PgExt.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if !s.app.PgExt.VectorReady() {
		// A local pgvector older than DeskDB's minimum (0.8.0): the side
		// tables use its vector type instead of halfvec, and searches skip
		// the iterative scans. CI runs the real thing.
		t.Log("pgvector is older than DeskDB's minimum here; testing with its vector type")
		s.app.Embeddings.SetVectorReady(func() bool { return true })
	}
	s.app.Embeddings.SetRetryWait(10 * time.Millisecond)
}

// configureAI points the workspace at the fake model.
func (f *embFixture) configureAI(t *testing.T) {
	configureAI(t, f.admin, f.m, map[string]any{"redact": false}).wantStatus(http.StatusOK)
	setWorkspaceAI(t, f.admin, f.ws.ID, true, 0).wantStatus(http.StatusOK)
}

// answer is the fake model: deterministic vectors, a failure on demand.
func (f *embFixture) answer(path string, body map[string]any) (int, string) {
	if !strings.HasSuffix(path, "/embeddings") {
		return http.StatusOK, chatAnswer("ok")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.fail {
		return http.StatusInternalServerError, `{"error":{"message":"down"}}`
	}
	var inputs []string
	for _, x := range body["input"].([]any) {
		inputs = append(inputs, x.(string))
	}
	f.sent = append(f.sent, inputs...)
	var data []string
	tokens := 0
	for i, text := range inputs {
		v := fakeVector(text)
		for len(v) < f.dims {
			v = append(v, 0)
		}
		parts := make([]string, len(v))
		for j, x := range v {
			parts[j] = fmt.Sprint(x)
		}
		data = append(data, fmt.Sprintf(`{"index":%d,"embedding":[%s]}`, i, strings.Join(parts, ",")))
		tokens += len(text)/4 + 1
	}
	return http.StatusOK, fmt.Sprintf(`{"data":[%s],"usage":{"prompt_tokens":%d}}`, strings.Join(data, ","), tokens)
}

func (f *embFixture) sentTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}

func (f *embFixture) setFail(on bool) {
	f.mu.Lock()
	f.fail = on
	f.mu.Unlock()
}

func (f *embFixture) path(fieldID uuid.UUID, rest ...string) string {
	return url(append([]string{"fields", fieldID.String(), "embedding"}, rest...)...)
}

func (f *embFixture) status(fieldID uuid.UUID) embeddings.EmbeddingStatus {
	var st embeddings.EmbeddingStatus
	f.admin.ok(http.MethodGet, f.path(fieldID), nil, &st)
	return st
}

func (f *embFixture) enable(fieldID uuid.UUID) embeddings.EmbeddingStatus {
	f.s.t.Helper()
	var st embeddings.EmbeddingStatus
	f.admin.ok(http.MethodPut, f.path(fieldID), map[string]any{"consent": true}, &st)
	return st
}

// waitState waits until the field's current vectors are in the state.
func (f *embFixture) waitState(fieldID uuid.UUID, state string) embeddings.EmbeddingStatus {
	f.s.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		st := f.status(fieldID)
		if st.State == state && st.Replacing == nil {
			return st
		}
		if time.Now().After(deadline) {
			f.s.t.Fatalf("timed out waiting for %s: %+v", state, st)
		}
		f.kick()
		time.Sleep(100 * time.Millisecond)
	}
}

// kick makes waiting embedding jobs due now.
func (f *embFixture) kick() {
	_, _ = f.s.pool.Exec(context.Background(), `UPDATE deskdb.jobs SET run_at = now() WHERE kind LIKE 'embedding.%' AND state IN ('queued', 'failed')`)
}

// settle waits until no embedding job waits or runs.
func (f *embFixture) settle() {
	f.s.t.Helper()
	f.s.app.Relay.Flush(context.Background())
	deadline := time.Now().Add(60 * time.Second)
	for f.s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind LIKE 'embedding.%' AND state IN ('queued', 'running', 'failed')`) > 0 {
		if time.Now().After(deadline) {
			f.s.t.Fatal("embedding jobs did not finish")
		}
		f.kick()
		time.Sleep(50 * time.Millisecond)
	}
}

func (f *embFixture) side(fieldID uuid.UUID) string {
	var side string
	if err := f.s.pool.QueryRow(context.Background(), `SELECT side_table FROM deskdb.embedding_fields WHERE field_id = $1 AND state <> 'replacing'`, fieldID).Scan(&side); err != nil {
		f.s.t.Fatalf("side table of %s: %v", fieldID, err)
	}
	return side
}

func (f *embFixture) vectors(fieldID uuid.UUID) map[uuid.UUID]bool {
	schema, _ := f.s.physical(f.table.ID)
	rows, err := f.s.pool.Query(context.Background(), `SELECT id FROM `+pgx.Identifier{schema, f.side(fieldID)}.Sanitize())
	if err != nil {
		f.s.t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		f.s.t.Fatal(err)
	}
	out := map[uuid.UUID]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

func (f *embFixture) addNotes(texts ...string) []api.Record {
	inputs := make([]api.RecordInput, len(texts))
	main := primary(f.admin, f.table)
	for i, text := range texts {
		values := map[string]any{main.ID.String(): fmt.Sprintf("Ticket %d", i)}
		if text != "" {
			values[f.notes.ID.String()] = text
		}
		inputs[i] = api.RecordInput{Values: values}
	}
	return addRecordsWith(f.admin, f.table.ID, inputs)
}

func (f *embFixture) similar(actor auth.Actor, fieldIDs []uuid.UUID, query string, k int, where *api.Filter) []embeddings.Hit {
	f.s.t.Helper()
	ctx := context.Background()
	t, err := f.s.app.Tables.Get(ctx, actor, f.table.ID, authz.ActionRead)
	if err != nil {
		f.s.t.Fatal(err)
	}
	var hits []embeddings.Hit
	err = pgx.BeginFunc(ctx, f.s.pool, func(tx pgx.Tx) error {
		var err error
		hits, err = f.s.app.Embeddings.Similar(ctx, tx, t, fieldIDs, fakeVector(query), k, where)
		return err
	})
	if err != nil {
		f.s.t.Fatal(err)
	}
	return hits
}

// Enabling shows the estimate and the consent text, backfills the records
// with text (none for an empty value), and afterwards keeps the vectors
// current: a new or changed text is sent, an unchanged one is not, a deleted
// record loses its vector, and a failing provider never fails a write.
func TestEmbeddingFieldIsBackfilledAndKeptCurrent(t *testing.T) {
	f := newEmbFixture(t)
	recs := f.addNotes("printer is jammed again", "cannot log in to the portal", "", "the printer prints blank pages")

	var est embeddings.EmbeddingEstimate
	f.admin.ok(http.MethodGet, f.path(f.notes.ID, "estimate"), nil, &est)
	if !est.Available || est.Records != 3 || !est.Counted || est.Characters != int64(len("printer is jammed again")+len("cannot log in to the portal")+len("the printer prints blank pages")) {
		t.Fatalf("estimate = %+v", est)
	}
	if len(est.Sends) == 0 || !strings.Contains(strings.Join(est.Sends, " "), `"Description"`) {
		t.Fatalf("the consent text does not name the field: %q", est.Sends)
	}
	if len(f.sentTexts()) != 0 {
		t.Fatal("the estimate sent something")
	}

	// Without consent nothing happens.
	f.admin.send(http.MethodPut, f.path(f.notes.ID), map[string]any{"consent": false}).wantStatus(http.StatusUnprocessableEntity)

	st := f.enable(f.notes.ID)
	if !st.Enabled || st.Dimensions != embDims || st.Model != "test-embed" {
		t.Fatalf("after enabling: %+v", st)
	}
	st = f.waitState(f.notes.ID, embeddings.StateReady)
	f.settle()
	vecs := f.vectors(f.notes.ID)
	if len(vecs) != 3 || vecs[recs[2].ID] {
		t.Fatalf("vectors after the backfill: %v (record without text: %s)", vecs, recs[2].ID)
	}
	if st.RecordsTotal != 3 || st.RecordsDone != 3 {
		t.Errorf("progress = %d of %d", st.RecordsDone, st.RecordsTotal)
	}
	if n := auditCount(f.s, audit.EmbeddingEnabled); n != 1 {
		t.Errorf("embedding.enabled events = %d", n)
	}
	if n := auditCount(f.s, audit.EmbeddingBackfillFinished); n != 1 {
		t.Errorf("embedding.backfill.finished events = %d", n)
	}
	// The usage is counted under the embedding feature.
	if n := f.s.count(`SELECT count(*) FROM deskdb.ai_usage WHERE feature = 'embedding' AND workspace_id = $1`, f.ws.ID); n == 0 {
		t.Error("no embedding usage was recorded")
	}

	sentBefore := len(f.sentTexts())
	// A new record and a changed text are sent; a change of another field is not.
	added := f.addNotes("the portal shows an error")[0]
	f.admin.ok(http.MethodPatch, url("tables", f.table.ID.String(), "records"), map[string]any{"records": []map[string]any{
		{"id": recs[0].ID, "values": map[string]any{f.notes.ID.String(): "printer is jammed since monday"}},
		{"id": recs[1].ID, "values": map[string]any{primary(f.admin, f.table).ID.String(): "Login"}},
	}}, nil)
	f.settle()
	sent := f.sentTexts()[sentBefore:]
	slices.Sort(sent)
	if want := []string{"printer is jammed since monday", "the portal shows an error"}; !slices.Equal(sent, want) {
		t.Fatalf("sent after the changes: %q, want %q", sent, want)
	}
	if !f.vectors(f.notes.ID)[added.ID] {
		t.Error("the new record has no vector")
	}

	// A deleted record loses its vector.
	deleteRecords(f.admin, f.table.ID, recs[3].ID)
	f.settle()
	if f.vectors(f.notes.ID)[recs[3].ID] {
		t.Error("the deleted record kept its vector")
	}

	// The provider fails: the write succeeds at once, the field pauses.
	f.setFail(true)
	start := time.Now()
	f.addNotes("written while the model is down")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the write took %v", d)
	}
	f.settle()
	st = f.status(f.notes.ID)
	if st.State != embeddings.StatePaused || st.PausedReason != embeddings.ReasonProvider || st.LastError == "" {
		t.Fatalf("after provider failures: %+v", st)
	}
	if strings.Contains(st.LastError, "written while") {
		t.Fatal("the error holds the text that was sent")
	}
	// Resumed, the stale field looks at every record and sends only what changed.
	f.setFail(false)
	sentBefore = len(f.sentTexts())
	f.admin.ok(http.MethodPost, f.path(f.notes.ID, "resume"), nil, nil)
	f.waitState(f.notes.ID, embeddings.StateReady)
	if sent := f.sentTexts()[sentBefore:]; !slices.Equal(sent, []string{"written while the model is down"}) {
		t.Fatalf("sent after the resume: %q", sent)
	}
}

// The backfill stops at the workspace budget with a clear state, and goes on
// where it stopped once the budget allows.
func TestEmbeddingBackfillStopsAtTheBudget(t *testing.T) {
	f := newEmbFixture(t)
	var texts []string
	for i := range 150 {
		texts = append(texts, fmt.Sprintf("note number %d about something", i))
	}
	f.addNotes(texts...)
	// The probe and the first batch spend the budget.
	setWorkspaceAI(t, f.admin, f.ws.ID, true, 400).wantStatus(http.StatusOK)
	f.enable(f.notes.ID)
	st := f.waitState(f.notes.ID, embeddings.StatePaused)
	if st.PausedReason != embeddings.ReasonBudget || st.RecordsDone == 0 || st.RecordsDone >= 150 {
		t.Fatalf("at the budget: %+v", st)
	}
	done := len(f.vectors(f.notes.ID))
	sentBefore := len(f.sentTexts())

	setWorkspaceAI(t, f.admin, f.ws.ID, true, 0).wantStatus(http.StatusOK)
	f.admin.ok(http.MethodPost, f.path(f.notes.ID, "resume"), nil, nil)
	f.waitState(f.notes.ID, embeddings.StateReady)
	if n := len(f.vectors(f.notes.ID)); n != 150 {
		t.Fatalf("vectors after the resume = %d", n)
	}
	// Nothing embedded before the pause was sent again.
	if again := len(f.sentTexts()) - sentBefore; again != 150-done {
		t.Errorf("sent after the resume = %d, want %d", again, 150-done)
	}
}

// Similar ranks like a brute-force comparison, honours a filter, and ignores
// fields the caller may not read in full.
func TestEmbeddingSimilarMatchesBruteForce(t *testing.T) {
	f := newEmbFixture(t)
	words := []string{"printer", "portal", "login", "paper", "toner", "network", "password", "screen", "mouse", "cable"}
	points := addField(f.admin, f.table.ID, "Points", "number", nil)
	f.table = getTable(f.admin, f.table.ID)
	var inputs []api.RecordInput
	texts := map[string]string{}
	for i := range 60 {
		text := fmt.Sprintf("%s %s %s", words[i%10], words[(i*3)%10], words[(i*7+1)%10])
		texts[fmt.Sprint(i)] = text
		inputs = append(inputs, api.RecordInput{Values: map[string]any{
			primary(f.admin, f.table).ID.String(): fmt.Sprint(i), f.notes.ID.String(): text, points.ID.String(): i % 4,
		}})
	}
	recs := addRecordsWith(f.admin, f.table.ID, inputs)
	f.enable(f.notes.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)

	ada := aiActor(f.s)
	query := "printer paper toner"
	check := func(hits []embeddings.Hit, keep func(i int) bool, k int) {
		t.Helper()
		type cand struct {
			id uuid.UUID
			d  float64
		}
		var all []cand
		for i, r := range recs {
			if keep(i) {
				all = append(all, cand{r.ID, cosineDistance(fakeVector(texts[fmt.Sprint(i)]), fakeVector(query))})
			}
		}
		slices.SortFunc(all, func(a, b cand) int {
			if a.d < b.d {
				return -1
			}
			if a.d > b.d {
				return 1
			}
			return 0
		})
		if len(hits) != min(k, len(all)) {
			t.Fatalf("%d hits, want %d", len(hits), min(k, len(all)))
		}
		for i, h := range hits {
			// The stored vectors are half precision: compare distances, not ids.
			if math.Abs(float64(h.Distance)-all[i].d) > 0.01 {
				t.Fatalf("hit %d: distance %v, brute force %v", i, h.Distance, all[i].d)
			}
			if h.FieldID != f.notes.ID {
				t.Fatalf("hit %d names field %s", i, h.FieldID)
			}
		}
	}
	check(f.similar(ada, []uuid.UUID{f.notes.ID}, query, 10, nil), func(int) bool { return true }, 10)
	// With a filter: only records with 2 points.
	pid := points.ID
	where := &api.Filter{Operator: "eq", FieldID: &pid, Value: 2}
	hits := f.similar(ada, []uuid.UUID{f.notes.ID}, query, 10, where)
	check(hits, func(i int) bool { return i%4 == 2 }, 10)

	// A field hidden from editors is not used for them.
	f.admin.ok(http.MethodPut, url("tables", f.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: f.notes.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}},
	}, nil)
	f.s.member(f.ws.ID, "emb-editor@example.org", "Eve", authz.RoleEditor)
	eve := auth.Actor{UserID: userID(f.s, "emb-editor@example.org")}
	if hits := f.similar(eve, []uuid.UUID{f.notes.ID}, query, 10, nil); len(hits) != 0 {
		t.Fatalf("a hidden field was searched: %v", hits)
	}
	if hits := f.similar(ada, []uuid.UUID{f.notes.ID}, query, 10, nil); len(hits) != 10 {
		t.Fatalf("the owner got %d hits", len(hits))
	}
}

// A field flagged personal after its vectors exist: with the workspace option
// off they are dropped; with it on they stay and only those who see personal
// data in clear search them.
func TestEmbeddingPersonalFieldFollowsTheWorkspaceOption(t *testing.T) {
	f := newEmbFixture(t)
	f.addNotes("alpha beta", "gamma delta")
	f.enable(f.notes.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)
	ctx := context.Background()

	// Option on: the vectors stay, an editor without the permission does not search them.
	if _, err := f.s.owner().Exec(ctx, `UPDATE deskdb.workspaces SET ai_personal_data = true WHERE id = $1`, f.ws.ID); err != nil {
		t.Fatal(err)
	}
	f.admin.ok(http.MethodPatch, url("fields", f.notes.ID.String()), map[string]any{"personalData": true}, nil)
	f.settle()
	if st := f.status(f.notes.ID); !st.Enabled || !st.Personal || !st.PersonalAllowed {
		t.Fatalf("personal with the option on: %+v", st)
	}
	f.s.member(f.ws.ID, "emb-p-editor@example.org", "Pia", authz.RoleEditor)
	pia := auth.Actor{UserID: userID(f.s, "emb-p-editor@example.org")}
	if hits := f.similar(pia, []uuid.UUID{f.notes.ID}, "alpha", 5, nil); len(hits) != 0 {
		t.Fatalf("a member without the personal data permission searched the field: %v", hits)
	}
	if hits := f.similar(aiActor(f.s), []uuid.UUID{f.notes.ID}, "alpha", 5, nil); len(hits) != 2 {
		t.Fatalf("the owner got %d hits", len(hits))
	}

	// Option off: the next check drops the vectors.
	if _, err := f.s.owner().Exec(ctx, `UPDATE deskdb.workspaces SET ai_personal_data = false WHERE id = $1`, f.ws.ID); err != nil {
		t.Fatal(err)
	}
	f.admin.ok(http.MethodPatch, url("fields", f.notes.ID.String()), map[string]any{"description": "now off"}, nil)
	f.settle()
	if st := f.status(f.notes.ID); st.Enabled {
		t.Fatalf("personal with the option off: %+v", st)
	}
	// And enabling is refused.
	f.admin.send(http.MethodPut, f.path(f.notes.ID), map[string]any{"consent": true, "personalConfirmed": true}).wantStatus(http.StatusConflict)
}

// A member who gets a personal field as a pseudonym (M6-A20) does not search
// its clear text by meaning.
func TestEmbeddingPseudonymFieldIsNotSearched(t *testing.T) {
	f := newEmbFixture(t)
	f.notes = addField(f.admin, f.table.ID, "Subject", "text", nil)
	f.table = getTable(f.admin, f.table.ID)
	f.addNotes("alpha beta", "gamma delta")
	f.enable(f.notes.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)
	if _, err := f.s.owner().Exec(context.Background(), `UPDATE deskdb.workspaces SET ai_personal_data = true WHERE id = $1`, f.ws.ID); err != nil {
		t.Fatal(err)
	}
	f.admin.ok(http.MethodPatch, url("fields", f.notes.ID.String()), map[string]any{"personalData": true, "personalHandling": "pseudonym"}, nil)
	f.settle()
	f.s.member(f.ws.ID, "emb-ps-editor@example.org", "Pia", authz.RoleEditor)
	pia := auth.Actor{UserID: userID(f.s, "emb-ps-editor@example.org")}
	if hits := f.similar(pia, []uuid.UUID{f.notes.ID}, "alpha", 5, nil); len(hits) != 0 {
		t.Fatalf("a member who sees a pseudonym searched the clear text: %v", hits)
	}
	if hits := f.similar(aiActor(f.s), []uuid.UUID{f.notes.ID}, "alpha", 5, nil); len(hits) != 2 {
		t.Fatalf("the owner got %d hits", len(hits))
	}
}

// Deleting the field or switching it off drops the side table; a converted
// field loses it too.
func TestEmbeddingVectorsGoWithTheField(t *testing.T) {
	f := newEmbFixture(t)
	f.addNotes("one two", "three four")
	schema, _ := f.s.physical(f.table.ID)
	f.enable(f.notes.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)
	side := f.side(f.notes.ID)

	f.admin.send(http.MethodDelete, f.path(f.notes.ID), nil).wantStatus(http.StatusNoContent)
	if f.s.sqlTableExists(schema, side) || f.status(f.notes.ID).Enabled {
		t.Fatal("switched off, the side table is still there")
	}
	f.enable(f.notes.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)
	side = f.side(f.notes.ID)
	f.admin.send(http.MethodDelete, url("fields", f.notes.ID.String()), nil).wantStatus(http.StatusNoContent)
	f.settle()
	if f.s.sqlTableExists(schema, side) {
		t.Fatal("the field is deleted, its side table is still there")
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.embedding_fields WHERE field_id = $1`, f.notes.ID); n != 0 {
		t.Fatalf("%d rows left", n)
	}
	if n := auditCount(f.s, audit.EmbeddingDisabled); n != 2 {
		t.Errorf("embedding.disabled events = %d, want 2", n)
	}
}

// A model change embeds into a new side table and swaps when complete.
func TestEmbeddingModelChangeSwapsWhenComplete(t *testing.T) {
	f := newEmbFixture(t)
	f.addNotes("red apple", "green pear", "yellow banana")
	f.enable(f.notes.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)
	old := f.side(f.notes.ID)
	schema, _ := f.s.physical(f.table.ID)

	configureAI(t, f.admin, f.m, map[string]any{"redact": false, "embeddingModel": "test-embed-2"}).wantStatus(http.StatusOK)
	f.mu.Lock()
	f.dims = 12 // the new model's vectors are longer
	f.mu.Unlock()
	if st := f.status(f.notes.ID); st.Model != "test-embed" || st.CurrentModel != "test-embed-2" {
		t.Fatalf("after the model change: %+v", st)
	}
	st := f.enable(f.notes.ID)
	if st.Replacing == nil || st.Replacing.Model != "test-embed-2" {
		t.Fatalf("the re-embedding did not start: %+v", st)
	}
	st = f.waitState(f.notes.ID, embeddings.StateReady)
	if st.Model != "test-embed-2" || st.Dimensions != 12 {
		t.Fatalf("after the swap: %+v", st)
	}
	if f.s.sqlTableExists(schema, old) || f.side(f.notes.ID) == old {
		t.Fatal("the old side table is still there")
	}
	if len(f.vectors(f.notes.ID)) != 3 {
		t.Fatal("the new side table is not complete")
	}
}

// Only those with the schema right may switch search by meaning on or off.
func TestEmbeddingActionsFollowRoles(t *testing.T) {
	f := newEmbFixture(t)
	f.addNotes("one")
	editor := f.s.member(f.ws.ID, "emb-r-editor@example.org", "Ed", authz.RoleEditor)
	viewer := f.s.member(f.ws.ID, "emb-r-viewer@example.org", "Vi", authz.RoleViewer)
	stranger := f.s.stranger("emb-stranger@example.org", "St")
	body := map[string]any{"consent": true}
	viewer.send(http.MethodPut, f.path(f.notes.ID), body).wantStatus(http.StatusForbidden)
	stranger.send(http.MethodPut, f.path(f.notes.ID), body).wantStatus(http.StatusNotFound)
	viewer.send(http.MethodGet, f.path(f.notes.ID, "estimate"), nil).wantStatus(http.StatusForbidden)
	viewer.send(http.MethodGet, f.path(f.notes.ID), nil).wantStatus(http.StatusOK)
	editor.send(http.MethodPut, f.path(f.notes.ID), body).wantStatus(http.StatusOK)
	for _, op := range []string{"pause", "resume"} {
		viewer.send(http.MethodPost, f.path(f.notes.ID, op), nil).wantStatus(http.StatusForbidden)
		stranger.send(http.MethodPost, f.path(f.notes.ID, op), nil).wantStatus(http.StatusNotFound)
	}
	editor.ok(http.MethodPost, f.path(f.notes.ID, "pause"), nil, nil)
	if st := f.status(f.notes.ID); st.State != embeddings.StatePaused || st.PausedReason != embeddings.ReasonPerson {
		t.Fatalf("after the pause: %+v", st)
	}
	editor.ok(http.MethodPost, f.path(f.notes.ID, "resume"), nil, nil)
	f.waitState(f.notes.ID, embeddings.StateReady)
	viewer.send(http.MethodDelete, f.path(f.notes.ID), nil).wantStatus(http.StatusForbidden)
	stranger.send(http.MethodDelete, f.path(f.notes.ID), nil).wantStatus(http.StatusNotFound)
	editor.send(http.MethodDelete, f.path(f.notes.ID), nil).wantStatus(http.StatusNoContent)
}

// A base backup carries the side table. Restored onto a server with pgvector
// the vectors come back; without it the restore pauses the field.
func TestEmbeddingBackupAndRestore(t *testing.T) {
	f := newEmbFixture(t)
	ctx := context.Background()
	f.addNotes("north", "south")
	f.enable(f.notes.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)
	side := f.side(f.notes.ID)
	path, _ := writeArchive(t, f.s.engine(t.TempDir()), backup.OneBase(f.base.ID))

	eng := f.s.engine(t.TempDir())
	eng.OnSideTablesSkipped = app.EmbeddingsRestoreHook
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{Replace: true}); err != nil {
		t.Fatalf("restore with pgvector: %v", err)
	}
	if st := f.status(f.notes.ID); st.State != embeddings.StateReady || len(f.vectors(f.notes.ID)) != 2 {
		t.Fatalf("after a restore with pgvector: %+v", st)
	}

	f.s.superuser(`DROP EXTENSION vector CASCADE`)
	res, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{Replace: true})
	if err != nil {
		t.Fatalf("restore without pgvector: %v", err)
	}
	if len(res.SideTablesSkipped) != 1 || !strings.HasSuffix(res.SideTablesSkipped[0], side) {
		t.Fatalf("skipped = %v", res.SideTablesSkipped)
	}
	if st := f.status(f.notes.ID); st.State != embeddings.StatePaused || st.PausedReason != embeddings.ReasonExtension {
		t.Fatalf("after a restore without pgvector: %+v", st)
	}
}

// A duplicated base (a snapshot fork) has its own vectors, for its own record ids.
func TestEmbeddingDuplicatedBaseCarriesTheVectors(t *testing.T) {
	dataDir := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = dataDir
		cfg.Limits.RequestsPerMinute = 1000000
	})
	f := newEmbFixtureOn(t, s)
	f.addNotes("east wind", "west wind")
	f.enable(f.notes.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)

	var run snapshots.SnapshotRun
	f.admin.ok(http.MethodPost, url("bases", f.base.ID.String(), "snapshots"), map[string]string{"name": "Copy"}, &run)
	if run = waitSnapRun(t, f.admin, run.ID); run.State != "done" {
		t.Fatalf("snapshot: %+v", run)
	}
	f.admin.ok(http.MethodPost, url("snapshots", run.SnapshotID.String(), "fork"), map[string]any{"name": "Support copy"}, &run)
	if run = waitSnapRun(t, f.admin, run.ID); run.State != "done" || run.ResultBaseID == nil {
		t.Fatalf("fork: %+v", run)
	}
	copyTable := getTable(f.admin, firstNamed(f.admin, *run.ResultBaseID, "Tickets"))
	notes := fieldNamed(f.admin, copyTable, "Description")
	if st := f.status(notes.ID); st.State != embeddings.StateReady {
		t.Fatalf("the copy's field: %+v", st)
	}
	recs := recordsOf(f.admin, copyTable.ID)
	schema, _ := f.s.physical(copyTable.ID)
	var side string
	if err := s.pool.QueryRow(context.Background(), `SELECT side_table FROM deskdb.embedding_fields WHERE field_id = $1`, notes.ID).Scan(&side); err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if s.count(`SELECT count(*) FROM `+pgx.Identifier{schema, side}.Sanitize()+` WHERE id = $1`, r.ID) != 1 {
			t.Fatalf("record %s of the copy has no vector", r.ID)
		}
	}
}

func firstNamed(c *client, baseID uuid.UUID, name string) uuid.UUID {
	c.t.Helper()
	for _, tb := range listTables(c, baseID) {
		if tb.Name == name {
			return tb.ID
		}
	}
	c.t.Fatalf("no table %q", name)
	return uuid.Nil
}

// Exact search at the threshold: how long a search over embeddings.exact_rows
// vectors of 1,536 dimensions takes, and how much disk they use, for both
// profiles (20,000 on pi, 50,000 on standard). Set DESKDB_EMBEDDING_TIMING=1
// to run it; it logs the numbers.
func TestEmbeddingExactSearchAtTheThreshold(t *testing.T) {
	if os.Getenv("DESKDB_EMBEDDING_TIMING") == "" {
		t.Skip("set DESKDB_EMBEDDING_TIMING=1 to measure exact search at the threshold")
	}
	f := newEmbFixture(t)
	f.addNotes("seed")
	f.mu.Lock()
	f.dims = 1536
	f.mu.Unlock()
	f.enable(f.notes.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)
	ctx := context.Background()
	schema, physical := f.s.physical(f.table.ID)
	side := pgx.Identifier{schema, f.side(f.notes.ID)}.Sanitize()
	var typ string
	if err := f.s.pool.QueryRow(ctx, `SELECT format_type(atttypid, atttypmod) FROM pg_attribute WHERE attrelid = $1::regclass AND attname = 'vec'`, side).Scan(&typ); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{int(kernel.EmbeddingExactRowsPi), int(kernel.EmbeddingExactRowsStandard)} {
		// Records and random vectors, made in SQL.
		if _, err := f.s.pool.Exec(ctx, `TRUNCATE `+side); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.pool.Exec(ctx, `INSERT INTO `+pgx.Identifier{schema, physical}.Sanitize()+` (id) SELECT uuidv7() FROM generate_series(1, $1 - (SELECT count(*) FROM `+pgx.Identifier{schema, physical}.Sanitize()+`))`, n); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.pool.Exec(ctx, `INSERT INTO `+side+` (id, content_hash, model, vec)
			SELECT id, '\x00', 'test-embed', (SELECT array_agg(random())::real[] FROM generate_series(1, 1536) WHERE t.id IS NOT NULL)::`+strings.Replace(typ, "(1536)", "", 1)+`
			FROM `+pgx.Identifier{schema, physical}.Sanitize()+` t`); err != nil {
			t.Fatal(err)
		}
		_, _ = f.s.pool.Exec(ctx, `ANALYZE `+side)
		var bytes int64
		_ = f.s.pool.QueryRow(ctx, `SELECT pg_total_relation_size($1::regclass)`, side).Scan(&bytes)
		q := make([]float32, 1536)
		for i := range q {
			q[i] = float32(i%7) / 7
		}
		tbl, err := f.s.app.Tables.Get(ctx, aiActor(f.s), f.table.ID, authz.ActionRead)
		if err != nil {
			t.Fatal(err)
		}
		var times []time.Duration
		for range 5 {
			startAt := time.Now()
			err := pgx.BeginFunc(ctx, f.s.pool, func(tx pgx.Tx) error {
				_, err := f.s.app.Embeddings.Similar(ctx, tx, tbl, []uuid.UUID{f.notes.ID}, q, 10, nil)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			times = append(times, time.Since(startAt))
		}
		slices.Sort(times)
		t.Logf("exact search over %d vectors of 1536 dimensions (%s): first %v, median %v; side table %d MB",
			n, typ, times[len(times)-1], times[len(times)/2], bytes>>20)
	}
}

// Above embeddings.exact_rows the advisor builds an HNSW index on the side
// table, named after it, and searches (with a filter too) use it.
func TestEmbeddingLargeFieldGetsAnIndex(t *testing.T) {
	f := newEmbFixture(t)
	ctx := context.Background()
	if err := f.s.app.Settings.Update(ctx, aiActor(f.s).UserID, map[string]any{embeddings.KeyExactRows: 1000}); err != nil {
		t.Fatal(err)
	}
	points := addField(f.admin, f.table.ID, "Points", "number", nil)
	f.table = getTable(f.admin, f.table.ID)
	words := []string{"printer", "portal", "login", "paper", "toner", "network", "password", "screen"}
	var inputs []api.RecordInput
	for i := range 1100 {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{
			f.notes.ID.String(): fmt.Sprintf("%s %s %d", words[i%8], words[(i/8)%8], i),
			points.ID.String():  i % 50,
		}})
		if len(inputs) == 100 {
			addRecordsWith(f.admin, f.table.ID, inputs)
			inputs = nil
		}
	}
	f.enable(f.notes.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)
	side := f.side(f.notes.ID)
	deadline := time.Now().Add(90 * time.Second)
	for f.s.count(`SELECT count(*) FROM deskdb.managed_indexes WHERE kind = 'vector' AND state = 'ready' AND index_name LIKE $1 || '\_%'`, side) != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("no ready vector index: %v", f.s.count(`SELECT count(*) FROM deskdb.managed_indexes`))
		}
		f.kick()
		_, _ = f.s.pool.Exec(ctx, `UPDATE deskdb.jobs SET run_at = now() WHERE kind LIKE 'advisor.%' AND state IN ('queued', 'failed')`)
		time.Sleep(200 * time.Millisecond)
	}
	pid := points.ID
	hits := f.similar(aiActor(f.s), []uuid.UUID{f.notes.ID}, "printer paper", 10, &api.Filter{Operator: "eq", FieldID: &pid, Value: 7})
	if len(hits) == 0 || len(hits) > 10 {
		t.Fatalf("%d hits with the index and a filter", len(hits))
	}
	for i := 1; i < len(hits); i++ {
		if hits[i].Distance < hits[i-1].Distance {
			t.Fatal("the hits are not sorted by distance")
		}
	}
}
