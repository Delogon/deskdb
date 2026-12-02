package transfer

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"

	"github.com/Delogon/deskdb/internal/kernel"
)

const (
	// MaxImportBytes bounds a single uploaded CSV/XLSX file or pasted payload.
	MaxImportBytes = 25 << 20 // 25 MiB
	maxImportRows  = 50000
	maxImportCols  = 200
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// ParsedSource is a normalized tabular dataset extracted from CSV, XLSX, or
// pasted spreadsheet text.
type ParsedSource struct {
	Format      string // "csv", "xlsx", "paste"
	Sheets      []string
	ActiveSheet string
	Delimiter   string // ",", ";", "\t"
	Locale      LocaleSettings
	HasHeader   bool
	Headers     []string
	Rows        [][]string
}

// ParseOptions overrides auto-detection when parsing an import payload.
type ParseOptions struct {
	Filename  string
	Delimiter string // "", "auto", ",", ";", "tab", "\t"
	Locale    string // "", "auto", "en", "de"
	DateOrder string // "", "auto", "ymd", "dmy", "mdy"
	Sheet     string
	HasHeader *bool
	IsPaste   bool
}

// parseSource decodes CSV, TSV/pasted text, or XLSX bytes into a ParsedSource.
func parseSource(data []byte, opts ParseOptions) (ParsedSource, error) {
	if len(data) == 0 {
		return ParsedSource{}, kernel.Invalid("Upload a CSV or XLSX file, or paste spreadsheet rows to import.")
	}
	if len(data) > MaxImportBytes {
		return ParsedSource{}, kernel.Invalid("The import file is too large (maximum 25 MiB).")
	}

	isXLSX := !opts.IsPaste && (strings.EqualFold(filepath.Ext(opts.Filename), ".xlsx") || isZIPHeader(data))
	var (
		rawRows     [][]string
		sheets      []string
		activeSheet string
		delimiter   string
		format      string
		err         error
	)
	if isXLSX {
		format = "xlsx"
		rawRows, sheets, activeSheet, err = parseXLSX(data, opts.Sheet)
		if err != nil {
			return ParsedSource{}, err
		}
	} else {
		if opts.IsPaste {
			format = "paste"
		} else {
			format = "csv"
		}
		rawRows, delimiter, err = parseCSV(data, opts.Delimiter)
		if err != nil {
			return ParsedSource{}, err
		}
	}

	rawRows = trimTrailingEmptyRows(rawRows)
	if len(rawRows) == 0 {
		return ParsedSource{}, kernel.Invalid("No rows were found in the import data.")
	}

	colCount := 0
	for _, r := range rawRows {
		if len(r) > colCount {
			colCount = len(r)
		}
	}
	if colCount == 0 {
		return ParsedSource{}, kernel.Invalid("No columns were found in the import data.")
	}
	if colCount > maxImportCols {
		return ParsedSource{}, kernel.Invalid("The import has too many columns (maximum 200).")
	}

	// Normalize row lengths to colCount.
	for i := range rawRows {
		if len(rawRows[i]) < colCount {
			padded := make([]string, colCount)
			copy(padded, rawRows[i])
			rawRows[i] = padded
		}
	}

	hasHeader := true
	if opts.HasHeader != nil {
		hasHeader = *opts.HasHeader
	}

	var headers []string
	var dataRows [][]string
	if hasHeader {
		headers = make([]string, colCount)
		for i, h := range rawRows[0] {
			clean := strings.TrimSpace(h)
			if clean == "" {
				clean = "Column " + strconv.Itoa(i+1)
			}
			headers[i] = clean
		}
		dataRows = rawRows[1:]
	} else {
		headers = make([]string, colCount)
		for i := range colCount {
			headers[i] = "Column " + strconv.Itoa(i+1)
		}
		dataRows = rawRows
	}

	if len(dataRows) > maxImportRows {
		return ParsedSource{}, kernel.Invalid("The import has too many rows (maximum 50,000).")
	}

	loc := detectLocale(dataRows, delimiter, opts.Locale, opts.DateOrder)

	return ParsedSource{
		Format:      format,
		Sheets:      sheets,
		ActiveSheet: activeSheet,
		Delimiter:   delimiter,
		Locale:      loc,
		HasHeader:   hasHeader,
		Headers:     headers,
		Rows:        dataRows,
	}, nil
}

func isZIPHeader(data []byte) bool {
	return len(data) >= 4 && data[0] == 'P' && data[1] == 'K' && data[2] == 0x03 && data[3] == 0x04
}

func trimTrailingEmptyRows(rows [][]string) [][]string {
	end := len(rows)
	for end > 0 && isEmptyRow(rows[end-1]) {
		end--
	}
	return rows[:end]
}

func isEmptyRow(row []string) bool {
	for _, cell := range row {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

func parseCSV(data []byte, delimOverride string) ([][]string, string, error) {
	data = bytes.TrimPrefix(data, utf8BOM)
	if !utf8.Valid(data) {
		return nil, "", kernel.Invalid("The CSV file must be encoded as UTF-8.")
	}
	// Normalize CRLF / CR line endings cleanly.
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	var sep rune
	switch delimOverride {
	case ",":
		sep = ','
	case ";":
		sep = ';'
	case "\t", "tab":
		sep = '\t'
	default:
		sep = detectDelimiter(text)
	}

	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = sep
	reader.LazyQuotes = true
	reader.FieldsPerRecord = -1

	var rows [][]string
	for {
		rec, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, "", kernel.Invalid("The CSV data could not be parsed: " + err.Error())
		}
		if len(rows) > maxImportRows+1 {
			return nil, "", kernel.Invalid("The import has too many rows (maximum 50,000).")
		}
		rows = append(rows, rec)
	}
	return rows, string(sep), nil
}

// detectDelimiter inspects up to 15 non-empty lines outside quoted strings and
// chooses between '\t', ';', and ','.
func detectDelimiter(text string) rune {
	candidates := []rune{'\t', ';', ','}
	lines := collectSampleLines(text, 15)
	if len(lines) == 0 {
		return ','
	}

	bestSep := ','
	bestScore := -1
	for _, sep := range candidates {
		counts := make([]int, 0, len(lines))
		total := 0
		for _, line := range lines {
			n := countUnquoted(line, sep)
			counts = append(counts, n)
			total += n
		}
		if total == 0 {
			continue
		}
		// Consistent column count across rows is the strongest delimiter signal.
		consistent := 0
		first := counts[0]
		if first > 0 {
			for _, c := range counts {
				if c == first {
					consistent++
				}
			}
		}
		score := consistent*100 + total
		// Slight tie-breaker preference for tabs (pasted spreadsheets) then semicolons.
		if sep == '\t' && consistent == len(lines) && first > 0 {
			score += 50
		}
		if sep == ';' && consistent == len(lines) && first > 0 {
			score += 10
		}
		if score > bestScore {
			bestScore = score
			bestSep = sep
		}
	}
	return bestSep
}

func collectSampleLines(text string, limit int) []string {
	var out []string
	var cur strings.Builder
	inQuotes := false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == '"' {
			inQuotes = !inQuotes
			cur.WriteByte(c)
			continue
		}
		if c == '\n' && !inQuotes {
			line := strings.TrimSpace(cur.String())
			cur.Reset()
			if line != "" {
				out = append(out, line)
				if len(out) >= limit {
					return out
				}
			}
			continue
		}
		cur.WriteByte(c)
	}
	if line := strings.TrimSpace(cur.String()); line != "" && len(out) < limit {
		out = append(out, line)
	}
	return out
}

func countUnquoted(line string, sep rune) int {
	inQuotes := false
	count := 0
	for _, r := range line {
		if r == '"' {
			inQuotes = !inQuotes
			continue
		}
		if !inQuotes && r == sep {
			count++
		}
	}
	return count
}

// parseXLSX reads a sheet from an XLSX workbook. Numeric cells are read from
// raw XML so arbitrary-precision decimals are preserved without float64 loss,
// while Excel date/time formatted numeric cells are converted to ISO dates.
func parseXLSX(data []byte, requestedSheet string) ([][]string, []string, string, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, nil, "", kernel.Invalid("The Excel (.xlsx) file could not be opened.")
	}
	defer func() { _ = f.Close() }()

	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, nil, "", kernel.Invalid("The Excel workbook has no sheets.")
	}
	activeSheet := sheets[0]
	if requestedSheet != "" {
		found := false
		for _, name := range sheets {
			if name == requestedSheet {
				activeSheet = name
				found = true
				break
			}
		}
		if !found {
			return nil, nil, "", kernel.Invalid("The selected worksheet was not found in the workbook.")
		}
	}

	props, _ := f.GetWorkbookProps()
	is1904 := props.Date1904 != nil && *props.Date1904

	// Cache styleID -> isDateFormat for fast lookup across all cells.
	dateStyleCache := make(map[int]bool)
	isDateCell := func(cellRef string) bool {
		styleID, err := f.GetCellStyle(activeSheet, cellRef)
		if err != nil || styleID == 0 {
			return false
		}
		if cached, ok := dateStyleCache[styleID]; ok {
			return cached
		}
		isDate := styleIsExcelDate(f, styleID)
		dateStyleCache[styleID] = isDate
		return isDate
	}

	rawRows, err := f.GetRows(activeSheet, excelize.Options{RawCellValue: true})
	if err != nil {
		return nil, nil, "", kernel.Invalid("Could not read rows from worksheet \"" + activeSheet + "\".")
	}
	if len(rawRows) > maxImportRows+1 {
		return nil, nil, "", kernel.Invalid("The import has too many rows (maximum 50,000).")
	}

	out := make([][]string, len(rawRows))
	for rIdx, row := range rawRows {
		if len(row) > maxImportCols {
			return nil, nil, "", kernel.Invalid("The import has too many columns (maximum 200).")
		}
		converted := make([]string, len(row))
		for cIdx, rawVal := range row {
			if rawVal == "" {
				continue
			}
			cellRef, err := excelize.CoordinatesToCellName(cIdx+1, rIdx+1)
			if err == nil {
				cellType, _ := f.GetCellType(activeSheet, cellRef)
				if cellType == excelize.CellTypeBool {
					if rawVal == "1" || strings.EqualFold(rawVal, "true") {
						converted[cIdx] = "true"
					} else {
						converted[cIdx] = "false"
					}
					continue
				}
				if (cellType == excelize.CellTypeUnset || cellType == excelize.CellTypeNumber || cellType == excelize.CellTypeFormula) && isDateCell(cellRef) {
					if serial, err := strconv.ParseFloat(rawVal, 64); err == nil && !math.IsNaN(serial) && !math.IsInf(serial, 0) {
						if t, err := excelize.ExcelDateToTime(serial, is1904); err == nil {
							t = t.UTC()
							_, frac := math.Modf(serial)
							if math.Abs(frac) < 1e-6 {
								converted[cIdx] = t.Format(time.DateOnly)
							} else {
								converted[cIdx] = t.Format(time.RFC3339)
							}
							continue
						}
					}
				}
			}
			converted[cIdx] = rawVal
		}
		out[rIdx] = converted
	}
	return out, sheets, activeSheet, nil
}

// styleIsExcelDate reports whether an Excel cell style ID represents a date or
// date-time number format.
func styleIsExcelDate(f *excelize.File, styleID int) bool {
	if f.Styles == nil || f.Styles.CellXfs == nil || styleID < 0 || styleID >= len(f.Styles.CellXfs.Xf) {
		return false
	}
	xf := f.Styles.CellXfs.Xf[styleID]
	if xf.NumFmtID == nil {
		return false
	}
	id := *xf.NumFmtID
	// Built-in Excel date / time formats (OOXML §18.8.30).
	if (id >= 14 && id <= 22) || (id >= 45 && id <= 47) {
		return true
	}
	// Custom numFmt string.
	if f.Styles.NumFmts != nil {
		for _, nf := range f.Styles.NumFmts.NumFmt {
			if nf.NumFmtID == id {
				return looksLikeDateFormatCode(nf.FormatCode)
			}
		}
	}
	return false
}

func looksLikeDateFormatCode(code string) bool {
	// Strip quoted literals and bracketed conditions/colors like [Red] or [$-407].
	var b strings.Builder
	inQuote := false
	inBracket := false
	for i := 0; i < len(code); i++ {
		c := code[i]
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		if c == '[' {
			inBracket = true
			continue
		}
		if c == ']' {
			inBracket = false
			continue
		}
		if !inBracket {
			b.WriteByte(c)
		}
	}
	lower := strings.ToLower(b.String())
	hasY := strings.Contains(lower, "yy")
	hasD := strings.Contains(lower, "d")
	hasH := strings.Contains(lower, "h")
	return (hasY && hasD) || (hasH && strings.Contains(lower, "m"))
}
