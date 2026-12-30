package transfer

// M7-D17: what the import preview proposes about the shape of a file. The
// detection is in internal/detect; this file hands it the parsed columns and
// turns what it finds into the API's types. A suggestion holds numbers and
// column indexes, never a cell value.

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/tables"
)

// detectColumns wraps the columns of a parsed file for internal/detect.
func detectColumns(src ParsedSource, inferred []api.ImportPreviewColumn) []detect.Column {
	cols := make([]detect.Column, len(src.Headers))
	for i, h := range src.Headers {
		at := func(row int) string {
			if row < len(src.Rows) && i < len(src.Rows[row]) {
				return src.Rows[row][i]
			}
			return ""
		}
		c := detect.Column{Index: i, Name: h, At: at}
		switch inferred[i].InferredType {
		case "dateTime":
			c.Kind = detect.KindDateTime
			c.Time = func(row int) (int64, bool) {
				iso, _, err := parseLocaleDateTime(at(row), src.Locale)
				if err != nil {
					return 0, false
				}
				t, err := time.Parse(time.RFC3339Nano, iso)
				if err != nil {
					return 0, false
				}
				return t.UnixMilli(), true
			}
		case "number":
			c.Kind = detect.KindNumber
			c.Number = func(row int) (float64, bool) {
				p, err := parseLocaleNumber(strings.TrimSpace(at(row)), src.Locale)
				if err != nil {
					return 0, false
				}
				f, err := strconv.ParseFloat(p.Canonical, 64)
				return f, err == nil
			}
		case "text", "singleSelect":
			c.Kind = detect.KindText
		}
		cols[i] = c
	}
	return cols
}

func reasonViews(rs []detect.Reason) []api.ImportReasonView {
	out := make([]api.ImportReasonView, len(rs))
	for i, r := range rs {
		out[i] = api.ImportReasonView{Code: r.Code, Values: r.Values}
	}
	return out
}

// suggest makes the file-level proposals the caller may act on: a time series
// when they may create tables, a hierarchy when they may change the schema.
func (s *Service) suggest(ctx context.Context, actor auth.Actor, t tables.Table, src ParsedSource,
	inferred []api.ImportPreviewColumn, now time.Time,
) api.ImportSuggestions {
	var out api.ImportSuggestions
	out.References = s.relationSuggestions(ctx, actor, t, src, inferred) // M8-P17
	rows := len(src.Rows)
	if rows < 3 || len(src.Headers) < 2 {
		return out
	}
	cols := detectColumns(src, inferred)
	if s.tables.CanCreateTimeSeries(ctx, actor, t.BaseID) {
		if ts := detect.TimeSeriesOf(rows, cols, now); ts != nil {
			out.TimeSeries = &api.ImportTimeSeriesSuggestion{
				TimeColumn: ts.TimeColumn, SeriesColumns: ts.SeriesColumns, MeasureColumns: ts.MeasureColumns,
				Rows: ts.Rows, Series: ts.Series, IntervalSeconds: ts.IntervalSeconds,
				FromMs: ts.FromMs, ToMs: ts.ToMs, Reasons: reasonViews(ts.Reasons),
			}
		}
	}
	if authz.New(s.pool).CheckIn(ctx, actor.UserID, t.WorkspaceID, t.BaseID, authz.ActionSchemaEdit) == nil {
		if h := detect.HierarchyOf(rows, cols); h != nil {
			out.Hierarchy = &api.ImportHierarchySuggestion{
				ParentColumn: h.ParentColumn, KeyColumn: h.KeyColumn, WithParent: h.WithParent, Roots: h.Roots,
				Missing: h.Missing, Ambiguous: h.Ambiguous, Depth: h.Depth, Loop: h.Loop, LoopRows: h.LoopRows,
				Reasons: reasonViews(h.Reasons),
			}
		}
	}
	return out
}
