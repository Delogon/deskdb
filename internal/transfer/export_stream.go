package transfer

// Export streams (M7-D08). An export reads the table in keyset pages and
// writes each page to the response before it reads the next, so the memory it
// needs does not depend on the size of the table, and it has no row cap: a
// table of ten million records exports in full. The one format with a limit
// of its own is the spreadsheet (XLSX), which holds at most 1,048,576 rows.

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/xuri/excelize/v2"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/views"
)

// MaxSpreadsheetRows is the most data rows an XLSX export holds: a worksheet
// has 1,048,576 rows, one of them the header.
const MaxSpreadsheetRows = 1_048_575

// spreadsheetRows is MaxSpreadsheetRows; tests lower it.
var spreadsheetRows = MaxSpreadsheetRows

// ExportPayload is the rendered download produced by Export.
type ExportPayload struct {
	Filename    string
	ContentType string
	Data        []byte
}

// ExportJob is an export that was authorised and recorded, ready to stream.
type ExportJob struct {
	Filename    string
	ContentType string
	run         func(ctx context.Context, w io.Writer) error
}

// Run writes the export to w, page by page.
func (j *ExportJob) Run(ctx context.Context, w io.Writer) error { return j.run(ctx, w) }

// Export renders all records matching the requested view/query into memory.
// It is for callers that need the bytes; the HTTP endpoint uses PrepareExport
// and streams.
func (s *Service) Export(ctx context.Context, actor auth.Actor, tableID uuid.UUID, req api.ExportRequest) (ExportPayload, error) {
	job, err := s.PrepareExport(ctx, actor, tableID, req)
	if err != nil {
		return ExportPayload{}, err
	}
	var buf bytes.Buffer
	if err := job.Run(ctx, &buf); err != nil {
		return ExportPayload{}, err
	}
	return ExportPayload{Filename: job.Filename, ContentType: job.ContentType, Data: buf.Bytes()}, nil
}

// PrepareExport checks that the caller may export, resolves the view and the
// fields, records the export in the audit log and returns the job that
// streams it. Nothing has been read from the table when it returns.
func (s *Service) PrepareExport(ctx context.Context, actor auth.Actor, tableID uuid.UUID, req api.ExportRequest) (*ExportJob, error) {
	switch req.Format {
	case "csv", "xlsx", "json":
	default:
		return nil, kernelInvalid("Choose an export format: csv, xlsx, or json.")
	}

	var t tables.Table
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var loadErr error
		t, loadErr = s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionExport)
		return loadErr
	})
	if err != nil {
		return nil, err
	}
	// A field the member gets in a reduced form is exported in that form (M6-A20).
	t = t.WithReduced()

	members, err := s.workspaces.MembersOf(ctx, t.WorkspaceID)
	if err != nil {
		return nil, err
	}

	filter := req.Filter
	sorts := req.Sorts
	search := req.Search
	var viewCfg *views.ExportConfig
	baseName := t.Name

	if req.ViewID != nil {
		cfg, err := s.views.GetExportConfig(ctx, actor, tableID, *req.ViewID)
		if err != nil {
			return nil, err
		}
		viewCfg = &cfg
		// A saved view may filter or sort by a field the member may not
		// see; the member gets the view without those parts.
		if filter == nil {
			filter = records.VisibleFilter(t, cfg.Filter)
		}
		if len(sorts) == 0 {
			sorts = records.VisibleSorts(t, cfg.Sorts)
		}
		if search == "" {
			search = cfg.Search
		}
		if cfg.Name != "" {
			baseName = t.Name + " - " + cfg.Name
		}
	}

	exportFields, err := resolveExportFields(t, req.FieldIDs, viewCfg)
	if err != nil {
		return nil, err
	}
	fieldIDs := make([]uuid.UUID, len(exportFields))
	searchIDs := make([]uuid.UUID, 0, len(exportFields))
	for i, f := range exportFields {
		fieldIDs[i] = f.ID
		if t.Access.Handling(f.ID) == "" {
			searchIDs = append(searchIDs, f.ID) // a reduced form cannot be searched
		}
	}
	locale := req.Locale
	if locale == "" {
		locale = "en"
	}
	memberLabels := buildMemberLabels(members)
	safeName := sanitizeExportFilename(baseName)

	query := records.Query{
		FieldIDs: fieldIDs, Filter: filter, Sorts: sorts, Search: search, SearchFieldIDs: searchIDs, Limit: exportPage,
	}
	if req.Format == "xlsx" {
		// A spreadsheet that cannot hold the table is refused up front when the
		// count is known to be too high; the file itself says where it was cut otherwise.
		first := query
		first.Limit, first.IncludeCount = 1, true
		page, err := s.records.Query(ctx, actor, tableID, first)
		if err != nil {
			return nil, err
		}
		if page.Total != nil && *page.Total > MaxSpreadsheetRows && page.CountKind != records.CountCapped {
			return nil, kernelInvalid(fmt.Sprintf(
				"A spreadsheet file holds at most %d rows and this export has about %d. Export as CSV, or filter the table first.",
				MaxSpreadsheetRows, *page.Total))
		}
	}

	// The export is recorded before the file is handed over. The number of
	// records is not known yet: a table is not counted to be exported.
	details := map[string]any{"table": t.Name, "format": req.Format, "fields": len(exportFields), "streamed": true}
	if req.ViewID != nil {
		details["viewId"] = req.ViewID.String()
	}
	personal := 0
	for _, f := range exportFields {
		if t.Access.IsPersonal(f.ID) {
			personal++
		}
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.RecordsExport,
			ObjectType: "table", ObjectID: t.ID.String(), Details: details,
		}); err != nil {
			return err
		}
		// An export that holds personal fields is an event of its own (M6-A19).
		if personal == 0 {
			return nil
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.PersonalExport,
			ObjectType: "table", ObjectID: t.ID.String(),
			Details: map[string]any{"kind": "export", "table": t.Name, "fields": personal},
		})
	})
	if err != nil {
		return nil, err
	}

	job := &ExportJob{}
	switch req.Format {
	case "csv":
		job.Filename, job.ContentType = safeName+".csv", "text/csv; charset=utf-8"
	case "xlsx":
		job.Filename, job.ContentType = safeName+".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	default:
		job.Filename, job.ContentType = safeName+".json", "application/json; charset=utf-8"
	}
	job.run = func(ctx context.Context, w io.Writer) error {
		sink, err := newRowSink(req, t, exportFields, locale, memberLabels, w)
		if err != nil {
			return err
		}
		cursor := ""
		for {
			q := query
			q.Cursor = cursor
			page, err := s.records.Query(ctx, actor, tableID, q)
			if err != nil {
				return err
			}
			for _, rec := range page.Records {
				if err := sink.Row(rec); err != nil {
					if err == errSpreadsheetFull {
						return sink.Close()
					}
					return err
				}
			}
			if page.NextCursor == "" {
				return sink.Close()
			}
			cursor = page.NextCursor
		}
	}
	return job, nil
}

// kernelInvalid is kernel.Invalid, named here so the file reads in one place.
func kernelInvalid(reason string) error { return kernel.Invalid(reason) }

// rowSink writes the rows of an export in one format as they come.
type rowSink interface {
	Row(rec api.Record) error
	// Close writes what follows the last row.
	Close() error
}

var errSpreadsheetFull = fmt.Errorf("transfer: the spreadsheet is full")

func newRowSink(req api.ExportRequest, t tables.Table, fields []tables.Field, locale string, members map[string]string, w io.Writer) (rowSink, error) {
	switch req.Format {
	case "csv":
		return newCSVSink(fields, locale, req.Delimiter, req.BOM, members, w)
	case "xlsx":
		return newXLSXSink(t.Name, fields, locale, members, w)
	default:
		return newJSONSink(fields, members, w)
	}
}

// ---------------------------------------------------------------- CSV

type csvSink struct {
	w       *csv.Writer
	fields  []tables.Field
	locale  string
	members map[string]string
	row     []string
	n       int
}

func newCSVSink(fields []tables.Field, locale, delimOverride string, bomOverride *bool, members map[string]string, out io.Writer) (*csvSink, error) {
	useBOM := locale == "de"
	if bomOverride != nil {
		useBOM = *bomOverride
	}
	if useBOM {
		if _, err := out.Write(utf8BOM); err != nil {
			return nil, err
		}
	}
	sep := ','
	if locale == "de" {
		sep = ';'
	}
	switch delimOverride {
	case ",":
		sep = ','
	case ";":
		sep = ';'
	case "tab", "\t":
		sep = '\t'
	}
	w := csv.NewWriter(out)
	w.Comma = sep
	w.UseCRLF = true
	headers := make([]string, len(fields))
	for i, f := range fields {
		headers[i] = f.Name
	}
	if err := w.Write(headers); err != nil {
		return nil, err
	}
	return &csvSink{w: w, fields: fields, locale: locale, members: members, row: make([]string, len(fields))}, nil
}

func (c *csvSink) Row(rec api.Record) error {
	for i, f := range c.fields {
		c.row[i] = formatExportText(rec.Values[f.ID.String()], f, c.locale, c.members)
	}
	if err := c.w.Write(c.row); err != nil {
		return err
	}
	c.n++
	if c.n%exportPage == 0 {
		// A page is on its way before the next one is read.
		c.w.Flush()
		return c.w.Error()
	}
	return nil
}

func (c *csvSink) Close() error {
	c.w.Flush()
	return c.w.Error()
}

func renderCSV(fields []tables.Field, recs []api.Record, locale, delimOverride string, bomOverride *bool, members map[string]string) ([]byte, error) {
	var buf bytes.Buffer
	sink, err := newCSVSink(fields, locale, delimOverride, bomOverride, members, &buf)
	if err != nil {
		return nil, err
	}
	for _, rec := range recs {
		if err := sink.Row(rec); err != nil {
			return nil, err
		}
	}
	if err := sink.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ---------------------------------------------------------------- JSON

type jsonSink struct {
	w       io.Writer
	fields  []tables.Field
	keys    [][]byte
	members map[string]string
	buf     bytes.Buffer
	n       int
}

func newJSONSink(fields []tables.Field, members map[string]string, w io.Writer) (*jsonSink, error) {
	keys := make([][]byte, len(fields))
	for i, f := range fields {
		k, err := json.Marshal(f.Name)
		if err != nil {
			return nil, err
		}
		keys[i] = k
	}
	if _, err := w.Write([]byte{'['}); err != nil {
		return nil, err
	}
	return &jsonSink{w: w, fields: fields, keys: keys, members: members}, nil
}

func (j *jsonSink) Row(rec api.Record) error {
	if j.n > 0 {
		j.buf.WriteByte(',')
	}
	j.buf.WriteByte('{')
	for i, field := range j.fields {
		if i > 0 {
			j.buf.WriteByte(',')
		}
		j.buf.Write(j.keys[i])
		j.buf.WriteByte(':')
		val, err := marshalExportJSONValue(rec.Values[field.ID.String()], field, j.members)
		if err != nil {
			return err
		}
		j.buf.Write(val)
	}
	j.buf.WriteByte('}')
	j.n++
	if j.buf.Len() >= 64<<10 {
		return j.flush()
	}
	return nil
}

func (j *jsonSink) flush() error {
	_, err := j.w.Write(j.buf.Bytes())
	j.buf.Reset()
	return err
}

func (j *jsonSink) Close() error {
	j.buf.WriteString("]\n")
	return j.flush()
}

// ---------------------------------------------------------------- XLSX

type xlsxSink struct {
	f       *excelize.File
	sw      *excelize.StreamWriter
	out     io.Writer
	fields  []tables.Field
	locale  string
	members map[string]string
	date    int
	dateT   int
	rows    int
}

func newXLSXSink(sheetTitle string, fields []tables.Field, locale string, members map[string]string, out io.Writer) (*xlsxSink, error) {
	f := excelize.NewFile()
	sheet := sanitizeSheetName(sheetTitle)
	if err := f.SetSheetName("Sheet1", sheet); err != nil {
		sheet = "Sheet1"
	}
	headerStyle, _ := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	dateFmt := "yyyy-mm-dd"
	dateTimeFmt := "yyyy-mm-dd hh:mm:ss"
	if locale == "de" {
		dateFmt = "dd.mm.yyyy"
		dateTimeFmt = "dd.mm.yyyy hh:mm:ss"
	}
	dateStyle, _ := f.NewStyle(&excelize.Style{CustomNumFmt: &dateFmt})
	dateTimeStyle, _ := f.NewStyle(&excelize.Style{CustomNumFmt: &dateTimeFmt})
	sw, err := f.NewStreamWriter(sheet)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	header := make([]any, len(fields))
	for i, field := range fields {
		header[i] = excelize.Cell{StyleID: headerStyle, Value: field.Name}
	}
	if err := sw.SetRow("A1", header); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &xlsxSink{f: f, sw: sw, out: out, fields: fields, locale: locale, members: members, date: dateStyle, dateT: dateTimeStyle}, nil
}

func (x *xlsxSink) Row(rec api.Record) error {
	if x.rows >= spreadsheetRows {
		// The limit of a worksheet: the file says where it ends.
		note := fmt.Sprintf("The export stops here: a spreadsheet file holds at most %d rows. Export as CSV to get every record.", spreadsheetRows)
		cell, _ := excelize.CoordinatesToCellName(1, x.rows+2)
		if err := x.sw.SetRow(cell, []any{note}); err != nil {
			return err
		}
		x.rows++
		return errSpreadsheetFull
	}
	cells := make([]any, len(x.fields))
	for i, field := range x.fields {
		cells[i] = x.cell(field, rec.Values[field.ID.String()])
	}
	cell, _ := excelize.CoordinatesToCellName(1, x.rows+2)
	if err := x.sw.SetRow(cell, cells); err != nil {
		return err
	}
	x.rows++
	return nil
}

func (x *xlsxSink) cell(field tables.Field, val any) any {
	field = exportResultField(field)
	if val == nil {
		return nil
	}
	switch field.Type {
	case fieldtypes.Number, fieldtypes.AutoNumber, fieldtypes.Rating:
		rawNum := rawExactString(val)
		if rawNum == "" {
			return nil
		}
		// Preserve exact precision: write as Excel numeric only when it fits
		// IEEE 754 without losing a single digit; otherwise store as exact text.
		if n, ok := exactFloat64(rawNum); ok {
			return n
		}
		return rawNum
	case fieldtypes.Checkbox:
		if b, ok := val.(bool); ok {
			return b
		}
		return nil
	case fieldtypes.Date:
		if s, ok := val.(string); ok {
			if t, err := time.Parse(time.DateOnly, s); err == nil {
				return excelize.Cell{StyleID: x.date, Value: t}
			}
		}
	case fieldtypes.DateTime, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime:
		if s, ok := val.(string); ok {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				return excelize.Cell{StyleID: x.dateT, Value: t.UTC()}
			}
		}
	}
	return formatExportText(val, field, x.locale, x.members)
}

func (x *xlsxSink) Close() error {
	defer func() { _ = x.f.Close() }()
	if err := x.sw.Flush(); err != nil {
		return err
	}
	return x.f.Write(x.out)
}

func renderXLSX(sheetTitle string, fields []tables.Field, recs []api.Record, locale string, members map[string]string) ([]byte, error) {
	var buf bytes.Buffer
	sink, err := newXLSXSink(sheetTitle, fields, locale, members, &buf)
	if err != nil {
		return nil, err
	}
	for _, rec := range recs {
		if err := sink.Row(rec); err != nil {
			return nil, err
		}
	}
	if err := sink.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func renderJSON(fields []tables.Field, recs []api.Record, members map[string]string) ([]byte, error) {
	var buf bytes.Buffer
	sink, err := newJSONSink(fields, members, &buf)
	if err != nil {
		return nil, err
	}
	for _, rec := range recs {
		if err := sink.Row(rec); err != nil {
			return nil, err
		}
	}
	if err := sink.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
