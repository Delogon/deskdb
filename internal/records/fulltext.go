package records

// M7-D09: word search through full-text indexes.
//
// On a large table the search box and the base search compare words, not any
// part of a word: every word of the text must match a whole word or the
// beginning of one in a text field. The comparison is written so that the
// expression indexes built for it (internal/search/fulltext.go) are used.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// Matching says how a search compared its text.
const (
	// MatchingSubstrings is the search of small tables: any part of a word,
	// ignoring case.
	MatchingSubstrings = "substrings"
	// MatchingWords is the search of large tables with a full-text index:
	// whole words and the beginnings of words.
	MatchingWords = "words"
)

// WordSearch decides, for a table and the fields a search covers, whether the
// search uses the full-text indexes. The fields are the ones FullTextFields
// lists. It is set once at start (SetWordSearch).
type WordSearch interface {
	UseWords(ctx context.Context, t tables.Table, fields []tables.Field) bool
}

// SetWordSearch wires the choice between the two kinds of search. Nil keeps
// every search to the comparison of any part of a word. It is a setter
// because the full-text module is built on tables.
func (s *Service) SetWordSearch(w WordSearch) { s.words = w }

// planSearch decides how the search of q on t is compared, and for a word
// search turns the text into a query. The query is made in a statement of its
// own, so that the search statement carries it as a value: the planner then
// reads the frequency of the words from the statistics of the index and
// picks the index for rare words and the order of the ids for common ones.
func (s *Service) planSearch(ctx context.Context, tx pgx.Tx, t tables.Table, q Query) (Query, error) {
	if s.words == nil || strings.TrimSpace(q.Search) == "" {
		return q, nil
	}
	fields := FullTextFields(t, q.SearchFieldIDs)
	if len(fields) == 0 || !s.words.UseWords(ctx, t, fields) {
		return q, nil
	}
	query, err := wordsQuery(ctx, tx, strings.TrimSpace(q.Search))
	if err != nil {
		return q, err
	}
	q.searchWords, q.wordsQuery = true, query
	if query == "" {
		return q, nil
	}
	if q.wordsIDs, q.wordsFew, err = probeWords(ctx, tx, t, fields, query); err != nil {
		return q, err
	}
	return q, nil
}

// probeLimit is how many records a word search may match for the search to
// name them by id.
const probeLimit = 1000

// probeTimeout bounds the probe: a probe that does not finish in this time
// counts as "many matches".
const probeTimeout = 300 * time.Millisecond

// probeWords looks for the records the words match, with the full-text indexes
// and at most probeLimit+1 of them. The planner takes every prefix of a word
// for a common one (it has no statistics for prefixes), and for a search
// ordered by id with a limit it then walks the whole table in the order of
// the ids, filtering as it goes, which for a rare word is a scan of the table.
// A search with few matches therefore names its matches by id: the statement
// that reads the page gets an exact, small list. A search with many matches
// is left to the planner, which finds a page of them quickly.
func probeWords(ctx context.Context, tx pgx.Tx, t tables.Table, fields []tables.Field, query string) (ids []uuid.UUID, few bool, err error) {
	b := sqlbuilder.New()
	b.SQL("SELECT ").SQL(column(t, "id")).SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" WHERE ").SQL(matchesQuery(b, t, fields, query)).SQL(" LIMIT ").Param(int32(probeLimit + 1))
	sql, args := b.Build()
	// A probe that takes this long has found many matches.
	timedOut, err := db.WithinTimeout(ctx, tx, probeTimeout, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}, "enable_seqscan = off")
	switch {
	case timedOut:
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("records: probe a word search: %w", err)
	}
	return ids, len(ids) <= probeLimit, nil
}

// wordsQuery makes the to_tsquery text of the words of a search text: the
// words PostgreSQL's parser finds in it (the parser of the indexed text), each
// quoted and given the prefix marker, joined with AND. No part of the text is
// read as query syntax. Text without a word gives "", which matches nothing.
func wordsQuery(ctx context.Context, tx pgx.Tx, search string) (string, error) {
	var query *string
	err := tx.QueryRow(ctx, `
		SELECT string_agg('''' || replace(replace(w.lexeme, '\', '\\'), '''', '''''') || '''' || ':*', ' & ')
		FROM unnest(to_tsvector('simple', $1::text)) AS w`, search).Scan(&query)
	if err != nil {
		return "", fmt.Errorf("records: read the words of a search: %w", err)
	}
	if query == nil {
		return "", nil
	}
	return *query, nil
}

// FullTextFields lists the fields a word search covers: the text fields among
// ids (all fields of the table when ids is nil). Other types have no text a
// word index could hold: numbers, dates, options and people are found by the
// search of small tables only.
func FullTextFields(t tables.Table, ids []uuid.UUID) []tables.Field {
	var included map[uuid.UUID]bool
	if ids != nil {
		included = make(map[uuid.UUID]bool, len(ids))
		for _, id := range ids {
			included[id] = true
		}
	}
	var out []tables.Field
	for _, f := range t.Fields {
		if included != nil && !included[f.ID] {
			continue
		}
		if FullTextEligible(f) {
			out = append(out, f)
		}
	}
	return out
}

// FullTextEligible says whether a field's values are text a word index can
// hold: its column is text and holds what the person typed.
func FullTextEligible(f tables.Field) bool {
	if !f.HasColumn() {
		return false
	}
	switch f.Type {
	case fieldtypes.Text, fieldtypes.LongText, fieldtypes.Email, fieldtypes.URL, fieldtypes.Phone:
		return true
	}
	return false
}

// FullTextExpr is the text a field's index holds: the column, and for rich
// text its plain text, the same text the search of small tables compares. The
// index of a field is built over to_tsvector('simple', FullTextExpr(...)) and
// the search must write the same expression to use it.
func FullTextExpr(t tables.Table, f tables.Field) string {
	return fullTextExprOf(column(t, f.PhysicalName), f)
}

func fullTextExprOf(col string, f tables.Field) string {
	if f.Type == fieldtypes.LongText {
		var opts struct {
			Rich bool `json:"richText"`
		}
		_ = json.Unmarshal(f.Options, &opts)
		if opts.Rich {
			return "regexp_replace(" + col + ", '<[^>]*>', ' ', 'g')"
		}
	}
	return col
}

// FullTextVector is the indexed expression of a field, as a query on the
// table writes it.
func FullTextVector(t tables.Table, f tables.Field) string {
	return "to_tsvector('simple', " + FullTextExpr(t, f) + ")"
}

// FullTextIndexVector is the same expression with the bare column name, as an
// index definition writes it. A column qualified with the table's name would
// not resolve when the index is built on each partition of a time series.
// PostgreSQL compares the parsed expressions, so a query that writes
// FullTextVector still uses the index.
func FullTextIndexVector(f tables.Field) string {
	return "to_tsvector('simple', " + fullTextExprOf(sqlbuilder.New().Ident(f.PhysicalName).Text(), f) + ")"
}

// matchesQuery matches the records where every word of the query begins a
// word of one of the fields.
func matchesQuery(b *sqlbuilder.Builder, t tables.Table, fields []tables.Field, query string) string {
	param := b.Placeholder(query) + "::text"
	matches := make([]string, 0, len(fields))
	for _, f := range fields {
		matches = append(matches, FullTextVector(t, f)+" @@ to_tsquery('simple', "+param+")")
	}
	return sqlbuilder.Or(matches)
}

// wordsPredicate is the condition of a word search that planSearch prepared.
func wordsPredicate(b *sqlbuilder.Builder, t tables.Table, fields []tables.Field, q Query) string {
	switch {
	case len(fields) == 0 || q.wordsQuery == "":
		return "FALSE"
	case q.wordsFew:
		if len(q.wordsIDs) == 0 {
			return "FALSE"
		}
		return column(t, "id") + " = ANY(" + b.Placeholder(q.wordsIDs) + "::uuid[])"
	}
	return matchesQuery(b, t, fields, q.wordsQuery)
}
