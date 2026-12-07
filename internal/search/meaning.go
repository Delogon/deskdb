package search

// M7-D16: search by meaning and hybrid search.
//
// Beyond the text search of search.go a base can be searched in two more modes
// (contracts section 10):
//
//   - meaning: the search text is embedded once and each table's fields that
//     have ready vectors are ranked by cosine distance (embeddings.Similar);
//   - hybrid: reciprocal rank fusion (k = 60) of the ranked records of the
//     text search and those of the search by meaning.
//
// Both answer with records only, in one ranked list: the names of tables,
// views and fields are what the text search is for. The lists of the tables
// are merged by rank, not by distance, because the models of two fields may
// differ and their distances mean different things. A hybrid search that
// cannot ask the provider (budget spent, provider down or slow, too many
// searches) answers with the text search and says why in the page's notice;
// a search by meaning alone refuses with a message.
//
// What the caller may not read in full is not used for ranking: the fields
// come from embeddings.ReadyFields, which leaves out what is hidden or only
// shown reduced, so the answer is that of an instance where those fields have
// no vectors. The answer has no other source of information about them.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/embeddings"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/ratelimit"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tables"
)

// The search modes.
const (
	ModeText    = "text"
	ModeMeaning = "meaning"
	ModeHybrid  = "hybrid"
)

// Notices of a hybrid search that answered with text results only.
const (
	NoticeBudget      = "budget"
	NoticeRateLimit   = "rate_limit"
	NoticeProvider    = "provider"
	NoticeModel       = "model"
	NoticeUnavailable = "unavailable"
)

// Bounds of a ranked search.
const (
	// rrfK is the constant of reciprocal rank fusion.
	rrfK = 60
	// maxRanked is how many results a ranked search reaches in all pages.
	maxRanked = 100
	// DefaultMeaningTimeout is how long a search waits for the provider.
	DefaultMeaningTimeout = 8 * time.Second
)

// Settings of the limits on searches by meaning. They spend the workspace's
// AI budget, so a member and an API token each have a cap.
const (
	KeyMeaningPerMinute    = "search.meaning_per_minute"
	KeyMeaningPerTokenHour = "search.meaning_per_token_hour"

	defaultMeaningPerMinute    = 20
	defaultMeaningPerTokenHour = 60
)

// DefineMeaningSettings declares the two limits.
func DefineMeaningSettings(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeyMeaningPerMinute, Kind: settings.KindInt, Default: int64(defaultMeaningPerMinute), Min: 1, Max: 6000,
		Description: "How many searches by meaning (which send the search text to the AI provider and spend the workspace's AI budget) one member may make per minute.",
	})
	s.Define(settings.Def{
		Key: KeyMeaningPerTokenHour, Kind: settings.KindInt, Default: int64(defaultMeaningPerTokenHour), Min: 1, Max: 100000,
		Description: "How many searches by meaning one API token may make per clock hour over MCP. Each spends the workspace's AI budget.",
	})
}

// MeaningOptions builds a Meaning.
type MeaningOptions struct {
	Embeddings *embeddings.Service
	Settings   *settings.Store
	// Timeout is how long a search waits for the provider; zero selects
	// DefaultMeaningTimeout.
	Timeout time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Meaning holds what the modes beyond text need: the embeddings and the limits.
type Meaning struct {
	o       MeaningOptions
	now     func() time.Time
	timeout time.Duration

	mu     sync.Mutex
	member *ratelimit.Limiter
	// overridePerMinute and overridePerHour are set by tests (zero: use the
	// settings).
	overridePerMinute, overridePerHour int
	tokens                             map[uuid.UUID]*tokenHour
}

// tokenHour counts the meaning searches of one token in a clock hour.
type tokenHour struct {
	hour int64
	n    int
}

// NewMeaning creates it.
func NewMeaning(o MeaningOptions) *Meaning {
	m := &Meaning{o: o, now: o.Now, timeout: o.Timeout, tokens: map[uuid.UUID]*tokenHour{}}
	if m.now == nil {
		m.now = time.Now
	}
	if m.timeout <= 0 {
		m.timeout = DefaultMeaningTimeout
	}
	return m
}

// Meaning returns the modes beyond text, for tests.
func (s *Service) Meaning() *Meaning { return s.meaning }

// SetTimeout sets how long a search waits for the provider (tests).
func (m *Meaning) SetTimeout(d time.Duration) { m.timeout = d }

// SetLimits overrides the settings: searches per minute of a member and per
// hour of a token; zero keeps the setting (tests).
func (m *Meaning) SetLimits(perMinute, perTokenHour int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.overridePerMinute, m.overridePerHour = perMinute, perTokenHour
	m.member = nil
	clear(m.tokens)
}

func (m *Meaning) intSetting(ctx context.Context, key string, fallback int) int {
	if m.o.Settings == nil {
		return fallback
	}
	v, err := m.o.Settings.Int(ctx, key)
	if err != nil || v < 1 {
		return fallback
	}
	return int(v)
}

// PerMinute is how many searches by meaning a member may make per minute.
func (m *Meaning) PerMinute(ctx context.Context) int {
	m.mu.Lock()
	o := m.overridePerMinute
	m.mu.Unlock()
	if o > 0 {
		return o
	}
	return m.intSetting(ctx, KeyMeaningPerMinute, defaultMeaningPerMinute)
}

func (m *Meaning) perTokenHour(ctx context.Context) int {
	m.mu.Lock()
	o := m.overridePerHour
	m.mu.Unlock()
	if o > 0 {
		return o
	}
	return m.intSetting(ctx, KeyMeaningPerTokenHour, defaultMeaningPerTokenHour)
}

// allow takes one search by meaning from the member's limit and, for an API
// token, from the token's hourly cap. It says how long to wait when it
// refuses.
func (m *Meaning) allow(ctx context.Context, actor auth.Actor) (time.Duration, bool) {
	perMinute := m.PerMinute(ctx)
	perHour := m.perTokenHour(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.member == nil || m.member.PerMinute() != perMinute {
		m.member = ratelimit.New(perMinute, min(perMinute, 10))
	}
	if actor.TokenID != uuid.Nil {
		hour := m.now().Unix() / 3600
		t := m.tokens[actor.TokenID]
		if t == nil || t.hour != hour {
			if len(m.tokens) > 10_000 {
				// Entries of past hours are worthless; dropping only those keeps
				// the cap of every token that searched in this hour.
				maps.DeleteFunc(m.tokens, func(_ uuid.UUID, e *tokenHour) bool { return e.hour != hour })
			}
			t = &tokenHour{hour: hour}
			m.tokens[actor.TokenID] = t
		}
		if t.n >= perHour {
			next := time.Unix((hour+1)*3600, 0)
			return max(time.Second, next.Sub(m.now())), false
		}
	}
	state := m.member.Take(actor.UserID.String())
	if !state.OK {
		return state.RetryAfter, false
	}
	if actor.TokenID != uuid.Nil {
		m.tokens[actor.TokenID].n++
	}
	return 0, true
}

// SetMeaning wires the modes beyond text.
func (s *Service) SetMeaning(m *Meaning) { s.meaning = m }

// MeaningPerMinute is the member limit, for the usage view of the AI settings;
// zero when search by meaning is not wired.
func (s *Service) MeaningPerMinute(ctx context.Context) int {
	if s.meaning == nil {
		return 0
	}
	return s.meaning.PerMinute(ctx)
}

// ------------------------------------------------------------ the modes

// loadTables reads the tables of a base the caller sees, with the fields they
// see, in the order of the base.
func (s *Service) loadTables(ctx context.Context, tx pgx.Tx, actor auth.Actor, base api.Base) ([]tables.Table, error) {
	all, err := s.tables.LockTables(ctx, tx, base.ID)
	if err != nil {
		return nil, err
	}
	access, err := s.tables.AccessOf(ctx, tx, actor.UserID, base.WorkspaceID, base.ID)
	if err != nil {
		return nil, err
	}
	list := make([]tables.Table, 0, len(all))
	for _, t := range all {
		if !access.TableVisible(t.ID) {
			continue
		}
		if t.Fields, err = s.tables.FieldsOf(ctx, tx, t.ID); err != nil {
			return nil, err
		}
		list = append(list, access.Narrow(t))
	}
	return list, nil
}

// MeaningFields names, per table of a base, the fields the caller may search
// by meaning: ready vectors, and readable in full by the caller (the rule of
// embeddings.ReadyFields). A table without one is not in the map; without a
// model the map is empty. Agents read it to know where mode meaning reaches.
func (s *Service) MeaningFields(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (map[uuid.UUID][]uuid.UUID, error) {
	out := map[uuid.UUID][]uuid.UUID{}
	if s.meaning == nil {
		return out, nil
	}
	base, err := s.bases.Get(ctx, actor, baseID)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		list, err := s.loadTables(ctx, tx, actor, base)
		if err != nil {
			return err
		}
		ready, err := s.meaning.o.Embeddings.ReadyFields(ctx, tx, base.ID, list)
		if err != nil {
			return err
		}
		for id, fs := range ready {
			for _, f := range fs {
				out[id] = append(out[id], f.FieldID)
			}
		}
		return nil
	})
	return out, err
}

// Modes says which searches the caller has in a base: the text search always,
// the other two where a field they may read in full has ready vectors.
func (s *Service) Modes(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (api.SearchModes, error) {
	base, err := s.bases.Get(ctx, actor, baseID)
	if err != nil {
		return api.SearchModes{}, err
	}
	out := api.SearchModes{Modes: []string{ModeText}}
	if s.meaning == nil {
		return out, nil
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		list, err := s.loadTables(ctx, tx, actor, base)
		if err != nil {
			return err
		}
		ready, err := s.meaning.o.Embeddings.ReadyFields(ctx, tx, base.ID, list)
		if err != nil {
			return err
		}
		if len(ready) > 0 {
			out.Modes = append(out.Modes, ModeMeaning, ModeHybrid)
			out.MeaningPerMinute = s.meaning.PerMinute(ctx)
		}
		return nil
	})
	return out, err
}

// rankedCursor continues a ranked search at an offset of its list.
type rankedCursor struct {
	V string `json:"v"`
	M string `json:"m"`
	O int    `json:"o"`
}

const rankedMark = "ranked"

func encodeRanked(mode string, offset int) string {
	raw, _ := json.Marshal(rankedCursor{V: rankedMark, M: mode, O: offset})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// parseRanked reads a cursor of a ranked search. ok is false for any other.
func parseRanked(text string) (rankedCursor, bool) {
	if text == "" || len(text) > maxCursorBytes {
		return rankedCursor{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return rankedCursor{}, false
	}
	var c rankedCursor
	if err := json.Unmarshal(raw, &c); err != nil || c.V != rankedMark {
		return rankedCursor{}, false
	}
	return c, true
}

var errBadMode = kernel.Invalid("The search mode is text, meaning or hybrid.")

// byMeaning answers a search in the mode meaning or hybrid. handled is false
// when the text search is to answer (mode text, or the continuation of a text
// search a hybrid search fell back to).
func (s *Service) byMeaning(ctx context.Context, actor auth.Actor, base api.Base, q Query, term string, limit int) (api.SearchPage, bool, error) {
	mode := q.Mode
	switch mode {
	case "":
		mode = ModeText
	case ModeText, ModeMeaning, ModeHybrid:
	default:
		return api.SearchPage{}, true, errBadMode
	}
	rc, ranked := parseRanked(q.Cursor)
	if mode == ModeText {
		if ranked {
			return api.SearchPage{}, true, kernel.Invalid("The cursor belongs to another search mode.")
		}
		return api.SearchPage{}, false, nil
	}
	offset := 0
	if q.Cursor != "" {
		switch {
		case !ranked && mode == ModeHybrid:
			// The cursor of the text search a hybrid search fell back to.
			return api.SearchPage{}, false, nil
		case !ranked || rc.M != mode || rc.O < 0 || rc.O >= maxRanked:
			return api.SearchPage{}, true, kernel.Invalid("The cursor belongs to another search mode.")
		}
		offset = rc.O
	}
	if s.meaning == nil {
		return api.SearchPage{}, true, errNoMeaning
	}
	page, err := s.ranked(ctx, actor, base, mode, term, limit, offset)
	return page, true, err
}

var errNoMeaning = kernel.Conflict("Search by meaning is not available: no field you may read in full has been made searchable by meaning.")

// fallback is the answer of a hybrid search that could not ask the provider.
func (s *Service) fallback(ctx context.Context, actor auth.Actor, base api.Base, term string, limit int, notice string) (api.SearchPage, error) {
	page, err := s.Search(ctx, actor, base.ID, Query{Text: term, Limit: limit})
	if err != nil {
		return page, err
	}
	page.Mode, page.Notice = ModeText, notice
	return page, nil
}

// failure says what went wrong with the provider: the notice of a hybrid
// search and the refusal of a search by meaning. A nil refusal means the error
// is not the provider's and must be returned as it is.
func failure(ctx context.Context, err error) (notice string, refusal error) {
	var (
		nf *kernel.NotFoundError
		fb *kernel.ForbiddenError
		un *kernel.UnauthorizedError
		iv *kernel.InvalidError
	)
	switch {
	case errors.As(err, &nf), errors.As(err, &fb), errors.As(err, &un), errors.As(err, &iv):
		return "", nil
	case errors.Is(err, ai.ErrBudget):
		return NoticeBudget, err
	case errors.Is(err, ai.ErrNotEnabled), errors.Is(err, ai.ErrNotConfigured):
		return NoticeUnavailable, err
	case ai.IsProblem(err):
		return NoticeProvider, err
	case ctx.Err() != nil, errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return NoticeProvider, kernel.Conflict("The AI provider did not answer in time. Try again, or search by text.")
	}
	var cf *kernel.ConflictError
	if errors.As(err, &cf) {
		return NoticeModel, err
	}
	return "", nil
}

// candidate is a record of the ranked list, with where each side found it.
type candidate struct {
	table int
	id    uuid.UUID
	// mRank and tRank are the 1-based ranks in the table's meaning and text
	// lists; zero when that side did not find it.
	mRank, tRank int
	field        uuid.UUID // the field that matched; Nil when unknown
	score        float64
}

func (c *candidate) matchedBy() string {
	switch {
	case c.mRank > 0 && c.tRank > 0:
		return "both"
	case c.mRank > 0:
		return ModeMeaning
	default:
		return ModeText
	}
}

// ranked answers a search by meaning or a hybrid search.
func (s *Service) ranked(ctx context.Context, actor auth.Actor, base api.Base, mode, term string, limit, offset int) (api.SearchPage, error) {
	// First look: which fields can be searched, and nothing yet sent.
	var models []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		list, err := s.loadTables(ctx, tx, actor, base)
		if err != nil {
			return err
		}
		ready, err := s.meaning.o.Embeddings.ReadyFields(ctx, tx, base.ID, list)
		if err != nil {
			return err
		}
		for _, fields := range ready {
			for _, f := range fields {
				if !slices.Contains(models, f.Model) {
					models = append(models, f.Model)
				}
			}
		}
		return nil
	})
	if err != nil {
		return api.SearchPage{}, err
	}
	if len(models) == 0 {
		return api.SearchPage{}, errNoMeaning
	}
	slices.Sort(models)

	if wait, ok := s.meaning.allow(ctx, actor); !ok {
		if mode == ModeHybrid {
			return s.fallback(ctx, actor, base, term, limit, NoticeRateLimit)
		}
		return api.SearchPage{}, kernel.TooMany(wait)
	}

	// The search text goes to the provider once per model, outside any
	// transaction, and never waits longer than the timeout.
	ectx, cancel := context.WithTimeout(ctx, s.meaning.timeout)
	defer cancel()
	vectors := map[string][]float32{}
	var firstNotice string
	var firstRefusal error
	for _, model := range models {
		vec, err := s.meaning.o.Embeddings.EmbedQuery(ectx, actor, base.ID, model, term)
		if err == nil {
			vectors[model] = vec
			continue
		}
		notice, refusal := failure(ectx, err)
		if refusal == nil {
			return api.SearchPage{}, err
		}
		if firstRefusal == nil {
			firstNotice, firstRefusal = notice, refusal
		}
	}
	if len(vectors) == 0 {
		if mode == ModeHybrid {
			return s.fallback(ctx, actor, base, term, limit, firstNotice)
		}
		return api.SearchPage{}, firstRefusal
	}

	var page api.SearchPage
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		page, err = s.rankTables(ctx, tx, actor, base, mode, term, limit, offset, vectors)
		return err
	})
	if err != nil {
		return api.SearchPage{}, err
	}
	page.Mode = mode
	return page, nil
}

// rankTables builds the ranked list of a base and cuts the page out of it.
func (s *Service) rankTables(ctx context.Context, tx pgx.Tx, actor auth.Actor, base api.Base, mode, term string, limit, offset int, vectors map[string][]float32) (api.SearchPage, error) {
	page := api.SearchPage{Results: make([]api.SearchResult, 0, limit)}
	list, err := s.loadTables(ctx, tx, actor, base)
	if err != nil {
		return page, err
	}
	ready, err := s.meaning.o.Embeddings.ReadyFields(ctx, tx, base.ID, list)
	if err != nil {
		return page, err
	}
	var all []*candidate
	byKey := map[[2]string]*candidate{}
	add := func(table int, id uuid.UUID) *candidate {
		key := [2]string{list[table].ID.String(), id.String()}
		c := byKey[key]
		if c == nil {
			c = &candidate{table: table, id: id}
			byKey[key] = c
			all = append(all, c)
		}
		return c
	}
	for i, t := range list {
		// The meaning list of the table: one search per model.
		var hits []embeddings.Hit
		byModel := map[string][]uuid.UUID{}
		for _, f := range ready[t.ID] {
			if _, ok := vectors[f.Model]; ok {
				byModel[f.Model] = append(byModel[f.Model], f.FieldID)
			}
		}
		for _, model := range slices.Sorted(maps.Keys(byModel)) {
			found, err := s.meaning.o.Embeddings.Similar(ctx, tx, t, byModel[model], vectors[model], embeddings.MaxK, nil)
			if err != nil {
				var cf *kernel.ConflictError
				if errors.As(err, &cf) {
					// Vectors of another length than the query's: this
					// table is left out, as a table without vectors is.
					continue
				}
				return page, err
			}
			hits = append(hits, found...)
		}
		slices.SortStableFunc(hits, func(a, b embeddings.Hit) int {
			switch {
			case a.Distance < b.Distance:
				return -1
			case a.Distance > b.Distance:
				return 1
			}
			return strings.Compare(a.RecordID.String(), b.RecordID.String())
		})
		for rank, h := range hits {
			c := add(i, h.RecordID)
			c.mRank, c.field = rank+1, h.FieldID
		}
		if mode != ModeHybrid {
			continue
		}
		// The text list: the records the text search finds, in its order.
		textFields := records.FullTextFields(t, nil)
		q := records.Query{Search: term, SearchFieldIDs: readableFields(t), Limit: maxRanked}
		for _, f := range textFields {
			q.FieldIDs = append(q.FieldIDs, f.ID)
		}
		if p, ok := primary(t); ok && !slices.Contains(q.FieldIDs, p.ID) {
			q.FieldIDs = append(q.FieldIDs, p.ID)
		}
		found, searched, err := s.pageIn(ctx, tx, t, q)
		if err != nil {
			return page, err
		}
		if !searched {
			page.NotSearched = append(page.NotSearched, s.ft.skipped(ctx, t))
			continue
		}
		switch {
		case found.Matching == records.MatchingWords:
			page.Matching = records.MatchingWords
		case page.Matching == "":
			page.Matching = records.MatchingSubstrings
		}
		for rank, r := range found.Records {
			c := add(i, r.ID)
			c.tRank = rank + 1
			if c.mRank == 0 {
				c.field = matchedTextField(textFields, r, term)
			}
		}
	}

	for _, c := range all {
		if c.mRank > 0 {
			c.score += 1 / float64(rrfK+c.mRank)
		}
		if c.tRank > 0 {
			c.score += 1 / float64(rrfK+c.tRank)
		}
	}
	slices.SortFunc(all, func(a, b *candidate) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		}
		if ra, rb := bestRank(a), bestRank(b); ra != rb {
			return ra - rb
		}
		if a.table != b.table {
			return a.table - b.table
		}
		return strings.Compare(a.id.String(), b.id.String())
	})
	if len(all) > maxRanked {
		all = all[:maxRanked]
	}
	end := min(offset+limit, len(all))
	if offset >= len(all) {
		return page, nil
	}
	chosen := all[offset:end]
	if end < len(all) {
		page.NextCursor = encodeRanked(mode, end)
	}

	// Names of the records on the page: one query per table.
	labels := map[int]map[uuid.UUID]string{}
	for _, c := range chosen {
		if _, ok := labels[c.table]; ok {
			continue
		}
		var ids []uuid.UUID
		for _, d := range chosen {
			if d.table == c.table {
				ids = append(ids, d.id)
			}
		}
		l, err := s.records.Labels(ctx, tx, list[c.table].WithReduced(), ids)
		if err != nil {
			return page, err
		}
		labels[c.table] = l
	}
	for _, c := range chosen {
		t := list[c.table]
		name, ok := labels[c.table][c.id]
		if !ok {
			continue // trashed since the vectors were read
		}
		hit := api.SearchResult{Kind: kindRecord.name(), ID: c.id, Name: name, TableID: t.ID, TableName: t.Name, MatchedBy: c.matchedBy()}
		if c.field != uuid.Nil {
			if f, ok := t.Field(c.field); ok {
				id := f.ID
				hit.MatchedFieldID, hit.MatchedField = &id, f.Name
			}
		}
		page.Results = append(page.Results, hit)
	}
	return page, nil
}

func bestRank(c *candidate) int {
	switch {
	case c.mRank > 0 && c.tRank > 0:
		return min(c.mRank, c.tRank)
	case c.mRank > 0:
		return c.mRank
	}
	return c.tRank
}

// matchedTextField names the first text field of a record that holds the
// search text, or failing that one of its words; Nil when none shows it (the
// match was by a word index or in a field not returned).
func matchedTextField(fields []tables.Field, r api.Record, term string) uuid.UUID {
	needle := strings.ToLower(term)
	words := strings.Fields(needle)
	value := func(f tables.Field) string {
		s, _ := r.Values[f.ID.String()].(string)
		return strings.ToLower(s)
	}
	for _, f := range fields {
		if v := value(f); v != "" && strings.Contains(v, needle) {
			return f.ID
		}
	}
	for _, f := range fields {
		v := value(f)
		if v == "" {
			continue
		}
		all := true
		for _, w := range words {
			if !strings.Contains(v, w) {
				all = false
				break
			}
		}
		if all {
			return f.ID
		}
	}
	for _, f := range fields {
		v := value(f)
		for _, w := range words {
			if v != "" && strings.Contains(v, w) {
				return f.ID
			}
		}
	}
	return uuid.Nil
}

// ---------------------------------------------------- similar records

// SimilarTo returns the records most like one, by the vectors already stored
// for it (no call to the provider), nearest first, at most limit. Only fields
// the caller reads in full are used.
func (s *Service) SimilarTo(ctx context.Context, actor auth.Actor, tableID, recordID uuid.UUID, limit int) (api.SimilarRecords, error) {
	out := api.SimilarRecords{Results: []api.SimilarRecord{}}
	if limit <= 0 {
		limit = 10
	}
	if limit > maxLimit {
		return out, kernel.Invalid(fmt.Sprintf("Ask for between 1 and %d records.", maxLimit))
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead)
		if err != nil {
			return err
		}
		if _, found, err := s.records.Label(ctx, tx, t.WithReduced(), recordID); err != nil {
			return err
		} else if !found {
			return kernel.NotFound("record")
		}
		if s.meaning == nil {
			return nil
		}
		hits, err := s.meaning.o.Embeddings.SimilarToRecord(ctx, tx, t, recordID, limit+5)
		if err != nil {
			return err
		}
		ids := make([]uuid.UUID, len(hits))
		for i, h := range hits {
			ids[i] = h.RecordID
		}
		labels, err := s.records.Labels(ctx, tx, t.WithReduced(), ids)
		if err != nil {
			return err
		}
		for _, h := range hits {
			name, ok := labels[h.RecordID]
			if !ok {
				continue
			}
			f, _ := t.Field(h.FieldID)
			out.Results = append(out.Results, api.SimilarRecord{ID: h.RecordID, Name: name, Distance: h.Distance, FieldID: h.FieldID, Field: f.Name})
			if len(out.Results) == limit {
				break
			}
		}
		return nil
	})
	return out, err
}
