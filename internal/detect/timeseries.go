package detect

import (
	"slices"
	"strings"
	"time"
)

// What a table has to look like before DeskDB proposes a time series.
const (
	// TimeSeriesMinRows is the least number of rows of a proposal: below it
	// an ordinary table is as fast and has no limits.
	TimeSeriesMinRows = 10_000
	// timeSeriesMaxColumns bounds the work: a sensor log is narrow.
	timeSeriesMaxColumns = 40
	// A column with fewer distinct values than this, each repeating at
	// least minRepeat times on average, is a series candidate.
	seriesMaxDistinct = 1000
	minRepeat         = 10
	// maxSeriesCandidates bounds the search over combinations (2^n).
	maxSeriesCandidates = 6
	// regularShare is the share of gaps between readings of one series that
	// must lie within half to one and a half times the usual gap.
	regularShare = 0.8
	// orderShare is the share of consecutive rows that must not go back in
	// time, unless the times are mostly distinct.
	orderShare    = 0.8
	distinctShare = 0.5
	// futureWindow is how far ahead a time may be (timeseries.future_window_days).
	futureWindow = 730 * 24 * time.Hour
)

// TimeSeries is a proposal to create a table as a time series.
type TimeSeries struct {
	// TimeColumn, SeriesColumns and MeasureColumns are column indexes.
	TimeColumn     int   `json:"timeColumn"`
	SeriesColumns  []int `json:"seriesColumns"`
	MeasureColumns []int `json:"measureColumns"`
	// OtherColumns are low-cardinality columns that are kept as fields of
	// their own and are not series fields.
	OtherColumns []int `json:"otherColumns"`
	Rows         int   `json:"rows"`
	// Series is how many series the rows make up (1 without series columns).
	Series int `json:"series"`
	// IntervalSeconds is the usual gap between two readings of one series.
	IntervalSeconds float64 `json:"intervalSeconds"`
	// FromMs and ToMs are the first and last time, in Unix milliseconds.
	FromMs  int64    `json:"fromMs"`
	ToMs    int64    `json:"toMs"`
	Reasons []Reason `json:"reasons"`
}

// seriesIDWords are words of a column name that say a whole number names a
// thing and is not a measurement.
var seriesIDWords = map[string]bool{
	"id": true, "device": true, "sensor": true, "node": true, "station": true, "meter": true, "channel": true,
	"line": true, "machine": true, "unit": true, "zone": true, "site": true, "plant": true, "tag": true,
	"gerät": true, "geraet": true, "zähler": true, "zaehler": true, "messstelle": true, "anlage": true,
	"kanal": true, "maschine": true, "standort": true, "sensorid": true, "deviceid": true,
}

// TimeSeriesOf looks at a whole table (rows, with columns) and proposes a
// time series when it is one: at least 10,000 rows, one date-and-time column
// that is never empty and that runs mostly forward or has many distinct
// values, number columns that measure, optional columns that repeat and name
// the series, one reading about every so often per series, and nothing else
// in it. now is the clock the future limit of a time series is measured
// against. It returns nil when anything is off: precision comes first, and
// a table that merely has a date is not a time series.
func TimeSeriesOf(rows int, cols []Column, now time.Time) *TimeSeries {
	if rows < TimeSeriesMinRows || len(cols) < 2 || len(cols) > timeSeriesMaxColumns {
		return nil
	}
	timeIdx := -1
	for i, c := range cols {
		switch c.Kind {
		case KindDateTime:
			if timeIdx >= 0 {
				return nil // two date-and-time columns: which one is the reading's time?
			}
			timeIdx = i
		case KindOther:
			return nil // a long text, a checkbox, an e-mail, a date: not a log
		}
	}
	if timeIdx < 0 || cols[timeIdx].Time == nil || cols[timeIdx].At == nil {
		return nil
	}
	times := make([]int64, rows)
	for r := range rows {
		if strings.TrimSpace(cols[timeIdx].At(r)) == "" {
			return nil // never empty
		}
		ms, ok := cols[timeIdx].Time(r)
		if !ok {
			return nil
		}
		times[r] = ms
	}
	from, to := slices.Min(times), slices.Max(times)
	if from < 0 || to > now.Add(futureWindow).UnixMilli() || to <= from {
		return nil
	}
	forward, distinct := orderOf(times)
	if forward < orderShare && distinct < distinctShare {
		return nil
	}

	var measures, series, others []int
	type candidate struct {
		col   int
		codes []int32
		n     int
	}
	var cands []candidate
	for i, c := range cols {
		if i == timeIdx {
			continue
		}
		switch c.Kind {
		case KindNumber:
			if c.Number == nil || !numbersParse(c, rows) {
				return nil
			}
			if isSeriesNumber(c, rows) {
				if codes, n, ok := encode(c, rows); ok {
					cands = append(cands, candidate{i, codes, n})
					continue
				}
			}
			measures = append(measures, i)
		case KindText:
			codes, n, ok := encode(c, rows)
			if !ok {
				return nil // many different words: ids, names, notes
			}
			cands = append(cands, candidate{i, codes, n})
		}
	}
	if len(measures) == 0 {
		return nil
	}
	if len(cands) > maxSeriesCandidates {
		slices.SortStableFunc(cands, func(a, b candidate) int { return a.n - b.n })
		for _, c := range cands[maxSeriesCandidates:] {
			others = append(others, c.col)
		}
		cands = cands[:maxSeriesCandidates]
	}

	order := make([]int, rows)
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		switch {
		case times[a] < times[b]:
			return -1
		case times[a] > times[b]:
			return 1
		}
		return 0
	})

	best := struct {
		subset  int
		share   float64
		gap     float64
		groups  int
		decided bool
	}{}
	for subset := 0; subset < 1<<len(cands); subset++ {
		share, gap, groups := regularity(times, order, cands2codes(cands, subset, func(c candidate) []int32 { return c.codes }), rows)
		if groups == 0 || rows/groups < minRepeat || gap <= 0 {
			continue
		}
		better := !best.decided || share > best.share+1e-9 ||
			(share > best.share-1e-9 && popcount(subset) < popcount(best.subset))
		if better {
			best.subset, best.share, best.gap, best.groups, best.decided = subset, share, gap, groups, true
		}
	}
	if !best.decided || best.share < regularShare {
		return nil
	}
	for i, c := range cands {
		if best.subset&(1<<i) != 0 {
			series = append(series, c.col)
		} else {
			others = append(others, c.col)
		}
	}
	slices.Sort(series)
	slices.Sort(others)

	ts := &TimeSeries{
		TimeColumn: cols[timeIdx].Index, SeriesColumns: indexes(cols, series), MeasureColumns: indexes(cols, measures),
		OtherColumns: indexes(cols, others), Rows: rows, Series: best.groups, IntervalSeconds: best.gap / 1000,
		FromMs: from, ToMs: to,
	}
	ts.Reasons = []Reason{
		reason("rows", "rows", rows),
		reason("time_complete", "rows", rows),
		reason("forward", "percent", round1(forward*100)),
		reason("interval", "seconds", ts.IntervalSeconds, "series", ts.Series, "regularPercent", round1(best.share*100)),
		reason("measures", "count", len(measures)),
	}
	if len(series) > 0 {
		ts.Reasons = append(ts.Reasons, reason("series", "series", ts.Series, "perSeries", rows/ts.Series))
	}
	return ts
}

func indexes(cols []Column, positions []int) []int {
	out := make([]int, len(positions))
	for i, p := range positions {
		out[i] = cols[p].Index
	}
	return out
}

func round1(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

func popcount(x int) int {
	n := 0
	for ; x != 0; x &= x - 1 {
		n++
	}
	return n
}

// cands2codes picks the code slices of the candidates in the subset.
func cands2codes[T any](cands []T, subset int, codes func(T) []int32) [][]int32 {
	var out [][]int32
	for i, c := range cands {
		if subset&(1<<i) != 0 {
			out = append(out, codes(c))
		}
	}
	return out
}

// orderOf gives the share of consecutive rows that do not go back in time and
// the share of rows with a time of their own.
func orderOf(times []int64) (forward, distinct float64) {
	if len(times) < 2 {
		return 1, 1
	}
	ok := 0
	for i := 1; i < len(times); i++ {
		if times[i] >= times[i-1] {
			ok++
		}
	}
	seen := make(map[int64]struct{}, len(times))
	for _, t := range times {
		seen[t] = struct{}{}
	}
	return float64(ok) / float64(len(times)-1), float64(len(seen)) / float64(len(times))
}

// numbersParse checks that every filled cell of a number column is a number.
func numbersParse(c Column, rows int) bool {
	filled := 0
	for r := range rows {
		if strings.TrimSpace(c.At(r)) == "" {
			continue
		}
		filled++
		if _, ok := c.Number(r); !ok {
			return false
		}
	}
	return filled > 0
}

// isSeriesNumber says whether a number column names things: whole numbers,
// few of them, repeating, in a column that is named like an identity.
func isSeriesNumber(c Column, rows int) bool {
	named := false
	for _, w := range splitWords(c.Name) {
		if seriesIDWords[w] {
			named = true
		}
	}
	if !named {
		return false
	}
	for r := range rows {
		if strings.TrimSpace(c.At(r)) == "" {
			return false
		}
		if v, ok := c.Number(r); !ok || v != float64(int64(v)) {
			return false
		}
	}
	return true
}

// encode gives every distinct filled value of a column a small code (empty
// cells get -1) and the number of codes. ok is false when the column has too
// many distinct values to name series.
func encode(c Column, rows int) (codes []int32, n int, ok bool) {
	codes = make([]int32, rows)
	dict := make(map[string]int32)
	for r := range rows {
		v := strings.TrimSpace(c.At(r))
		if v == "" {
			codes[r] = -1
			continue
		}
		code, seen := dict[v]
		if !seen {
			if len(dict) >= seriesMaxDistinct {
				return nil, 0, false
			}
			code = int32(len(dict))
			dict[v] = code
		}
		codes[r] = code
	}
	if len(dict) == 0 || rows/len(dict) < minRepeat {
		return nil, 0, false
	}
	return codes, len(dict), true
}

// regularity walks the rows in time order and, for each group named by the
// codes, collects the gaps between consecutive rows. It returns the share of
// gaps within half to one and a half times the median gap, the median gap in
// milliseconds, and the number of groups.
func regularity(times []int64, order []int, codes [][]int32, rows int) (share, median float64, groups int) {
	last := make(map[uint64]int64)
	gaps := make([]int64, 0, rows)
	for _, r := range order {
		var key uint64
		for _, c := range codes {
			key = key*1024 + uint64(c[r]+1)
		}
		if prev, ok := last[key]; ok {
			gaps = append(gaps, times[r]-prev)
		}
		last[key] = times[r]
	}
	groups = len(last)
	if len(gaps) < rows/2 {
		return 0, 0, groups
	}
	sorted := slices.Clone(gaps)
	slices.Sort(sorted)
	m := float64(sorted[len(sorted)/2])
	if m <= 0 {
		return 0, 0, groups
	}
	within := 0
	for _, g := range gaps {
		if f := float64(g); f >= 0.5*m && f <= 1.5*m {
			within++
		}
	}
	return float64(within) / float64(len(gaps)), m, groups
}
