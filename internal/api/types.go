package api

import (
	"time"

	"github.com/google/uuid"
)

// Base is one database: a named set of tables in a workspace.
type Base struct {
	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspaceId"`
	Name        string    `json:"name"`
	// Icon is a short name or emoji chosen by the user.
	Icon      string    `json:"icon"`
	Color     string    `json:"color"`
	CreatedAt time.Time `json:"createdAt"`
}

// Table holds records in rows and fields in columns.
type Table struct {
	ID        uuid.UUID `json:"id"`
	BaseID    uuid.UUID `json:"baseId"`
	Name      string    `json:"name"`
	Ordinal   int       `json:"ordinal"`
	Fields    []Field   `json:"fields"`
	Views     []View    `json:"views"`
	CreatedAt time.Time `json:"createdAt"`
}

// TableSummary is a table without its fields and views, for lists.
type TableSummary struct {
	ID        uuid.UUID `json:"id"`
	BaseID    uuid.UUID `json:"baseId"`
	Name      string    `json:"name"`
	Ordinal   int       `json:"ordinal"`
	CreatedAt time.Time `json:"createdAt"`
}

// Field is one column of a table.
type Field struct {
	ID      uuid.UUID `json:"id"`
	TableID uuid.UUID `json:"tableId"`
	Name    string    `json:"name"`
	// Type is one of the field type ids, such as "text" or "singleSelect".
	Type string `json:"type"`
	// Options depend on the type, for example the choices of a select field.
	Options any `json:"options"`
	Ordinal int `json:"ordinal"`
	// IsPrimary marks the field whose value stands for the record elsewhere,
	// for example when the record is linked or listed.
	IsPrimary         bool     `json:"isPrimary"`
	ReadOnly          bool     `json:"readOnly"`
	Description       string   `json:"description"`
	Required          bool     `json:"required"`
	Unique            bool     `json:"unique"`
	DefaultValue      any      `json:"defaultValue,omitempty"`
	ConversionTargets []string `json:"conversionTargets,omitempty"`
	Sortable          bool     `json:"sortable"`
	FilterOperators   []string `json:"filterOperators,omitempty"`
}

// FieldConversionPreview describes the effect of replacing a field's type.
type FieldConversionPreview struct {
	ConvertedRows  int64                   `json:"convertedRows"`
	EmptyRows      int64                   `json:"emptyRows"`
	LossyRows      int64                   `json:"lossyRows"`
	Samples        []FieldConversionSample `json:"samples"`
	DefaultCleared bool                    `json:"defaultCleared"`
	BlockedReason  string                  `json:"blockedReason,omitempty"`
	Token          string                  `json:"token"`
}

type FieldConversionSample struct {
	RecordID uuid.UUID `json:"recordId"`
	Before   *string   `json:"before"`
	After    *string   `json:"after"`
}

// View is one way of looking at a table. Config depends on the kind.
type View struct {
	ID      uuid.UUID `json:"id"`
	TableID uuid.UUID `json:"tableId"`
	Name    string    `json:"name"`
	// Kind is grid, kanban, calendar, gallery, form, or list.
	Kind string `json:"kind" enum:"grid,kanban,calendar,gallery,form,list"`
	// Personal is true for a view that only its owner sees.
	Personal bool `json:"personal"`
	Locked   bool `json:"locked"`
	Config   any  `json:"config"`
}

// Record is one row. Values are keyed by field id; an absent key is an empty
// value.
type Record struct {
	ID         uuid.UUID         `json:"id"`
	CreatedAt  time.Time         `json:"createdAt"`
	UpdatedAt  time.Time         `json:"updatedAt"`
	Values     map[string]any    `json:"values"`
	RowColor   string            `json:"rowColor,omitempty"`
	CellColors map[string]string `json:"cellColors,omitempty"`
}

type Attachment struct {
	ID           uuid.UUID `json:"id"`
	Name         string    `json:"name"`
	ContentType  string    `json:"contentType"`
	Size         int64     `json:"size"`
	HasThumbnail bool      `json:"hasThumbnail"`
	UploadedAt   time.Time `json:"uploadedAt"`
}

// Sort orders a query by one field. Direction is "asc" or "desc".
type Sort struct {
	FieldID   uuid.UUID `json:"fieldId"`
	Direction string    `json:"direction"`
}

// Filter is a filter tree. A group has operator "and" or "or" and args. A
// leaf has a fieldId, one of that field's operators and a value.
type Filter struct {
	Operator string     `json:"operator"`
	FieldID  *uuid.UUID `json:"fieldId,omitempty"`
	Value    any        `json:"value,omitempty"`
	Args     []Filter   `json:"args,omitempty"`
}

// Sort directions.
const (
	Ascending  = "asc"
	Descending = "desc"
)

// GridColorRule colors all cells or one field whenever its filter matches.
type GridColorRule struct {
	FieldID *uuid.UUID `json:"fieldId,omitempty"`
	Color   string     `json:"color"`
	Filter  *Filter    `json:"filter"`
}

// CalendarWindow limits a query to events overlapping a visible calendar period.
// Both forms of each boundary represent midnight in the viewer's time zone.
type CalendarWindow struct {
	StartFieldID   uuid.UUID  `json:"startFieldId"`
	EndFieldID     *uuid.UUID `json:"endFieldId,omitempty"`
	FromDate       string     `json:"fromDate"`
	BeforeDate     string     `json:"beforeDate"`
	FromDateTime   string     `json:"fromDateTime"`
	BeforeDateTime string     `json:"beforeDateTime"`
}

// RecordsQuery selects a page of records.
type RecordsQuery struct {
	// FieldIds limits the values returned to these fields.
	FieldIds       []uuid.UUID     `json:"fieldIds,omitempty"`
	Sorts          []Sort          `json:"sorts,omitempty"`
	Filter         *Filter         `json:"filter,omitempty"`
	Search         string          `json:"search,omitempty" maxLength:"200"`
	SearchFieldIds []uuid.UUID     `json:"searchFieldIds,omitempty"`
	ColorByFieldID *uuid.UUID      `json:"colorByFieldId,omitempty"`
	ColorRules     []GridColorRule `json:"colorRules,omitempty" maxItems:"20"`
	CalendarWindow *CalendarWindow `json:"calendarWindow,omitempty"`
	// Limit is the page size, 1 to 500. The default is 200.
	Limit int `json:"limit,omitempty"`
	// Cursor comes from the previous page's nextCursor.
	Cursor string `json:"cursor,omitempty"`
	// IncludeCount also returns how many records match.
	IncludeCount bool `json:"includeCount,omitempty"`
}

// RecordsPage is one page of records.
type RecordsPage struct {
	Records    []Record `json:"records"`
	NextCursor string   `json:"nextCursor,omitempty"`
	// Total is set only when the query asked for it.
	Total *int64 `json:"total,omitempty"`
}

// SearchPage is one page of base search results, in a fixed order: the
// tables, then the views, the fields and the records, each where its table
// comes.
type SearchPage struct {
	Results    []SearchResult `json:"results"`
	NextCursor string         `json:"nextCursor,omitempty"`
}

// SearchResult is one match of a base search.
type SearchResult struct {
	// Kind is what matched: a table, a view, a field or a record.
	Kind string `json:"kind" enum:"table,view,field,record"`
	// ID is the id of the table, view, field or record.
	ID uuid.UUID `json:"id"`
	// Name is the name of the table, view or field, or the title of the record:
	// the value of its table's primary field.
	Name string `json:"name"`
	// TableID and TableName say where the match is. For a table they name it.
	TableID   uuid.UUID `json:"tableId"`
	TableName string    `json:"tableName"`
	// Detail is the kind of a view or the type of a field.
	Detail string `json:"detail,omitempty"`
	// Personal is set for a view that only the viewer sees.
	Personal bool `json:"personal,omitempty"`
}

// ColumnSummary chooses one aggregate for a field.
type ColumnSummary struct {
	FieldID  uuid.UUID `json:"fieldId"`
	Operator string    `json:"operator"`
}

type RecordSummariesQuery struct {
	Columns        []ColumnSummary `json:"columns" minItems:"1" maxItems:"300"`
	Filter         *Filter         `json:"filter,omitempty"`
	Search         string          `json:"search,omitempty" maxLength:"200"`
	SearchFieldIDs []uuid.UUID     `json:"searchFieldIds,omitempty"`
}

// RecordGroupsQuery requests summaries for prefixes of a grouping.
type RecordGroupsQuery struct {
	GroupFields    []uuid.UUID `json:"groupFields" minItems:"1" maxItems:"3"`
	SummaryFields  []uuid.UUID `json:"summaryFields,omitempty"`
	Filter         *Filter     `json:"filter,omitempty"`
	Search         string      `json:"search,omitempty" maxLength:"200"`
	SearchFieldIDs []uuid.UUID `json:"searchFieldIds,omitempty"`
}

// RecordGroup reports one group prefix and its aggregates.
type RecordGroup struct {
	Values    []any          `json:"values"`
	Count     int64          `json:"count"`
	Summaries map[string]any `json:"summaries"`
}

// RecordInput creates one record. The id may be chosen by the client, which
// lets it show the record before the server confirms it.
type RecordInput struct {
	ID     *uuid.UUID     `json:"id,omitempty"`
	Values map[string]any `json:"values"`
}

// RecordPatch updates one record. Only the given values change.
type RecordPatch struct {
	ID     uuid.UUID      `json:"id"`
	Values map[string]any `json:"values"`
}

// RecordsCreate is the body of a bulk create.
type RecordsCreate struct {
	Records    []RecordInput `json:"records"`
	FormViewID *uuid.UUID    `json:"formViewId,omitempty" doc:"Validate one submission against this saved form."`
}

// RecordsUpdate is the body of a bulk update.
type RecordsUpdate struct {
	Records []RecordPatch `json:"records"`
}

// TrashItem is something in the trash that can be restored.
type TrashItem struct {
	// ID identifies the trash entry itself.
	ID        uuid.UUID  `json:"id"`
	Kind      string     `json:"kind"`
	ObjectID  uuid.UUID  `json:"objectId"`
	ParentID  *uuid.UUID `json:"parentId,omitempty"`
	Label     string     `json:"label"`
	DeletedAt time.Time  `json:"deletedAt"`
}

// RealtimeTicket authorises one WebSocket connection.
type RealtimeTicket struct {
	Ticket string `json:"ticket"`
	// ExpiresIn is how long the ticket stays valid, in seconds.
	ExpiresIn int `json:"expiresIn"`
}

// ImportPreview describes a parsed CSV, XLSX, or pasted dataset before import.
type ImportPreview struct {
	Format           string                `json:"format"`
	Sheets           []string              `json:"sheets,omitempty"`
	ActiveSheet      string                `json:"activeSheet,omitempty"`
	Delimiter        string                `json:"delimiter,omitempty"`
	Locale           string                `json:"locale"`
	DecimalSeparator string                `json:"decimalSeparator"`
	DateOrder        string                `json:"dateOrder"`
	HasHeader        bool                  `json:"hasHeader"`
	TotalRows        int                   `json:"totalRows"`
	Columns          []ImportPreviewColumn `json:"columns"`
	SampleRows       [][]string            `json:"sampleRows"`
}

// ImportPreviewColumn describes one detected source column and its suggested mapping.
type ImportPreviewColumn struct {
	Index           int            `json:"index"`
	Header          string         `json:"header"`
	InferredType    string         `json:"inferredType"`
	InferredOptions map[string]any `json:"inferredOptions,omitempty"`
	SuggestedAction string         `json:"suggestedAction"`
	SuggestedField  *uuid.UUID     `json:"suggestedFieldId,omitempty"`
	SampleValues    []string       `json:"sampleValues"`
}

// ImportPlan defines how a source file or pasted table is imported into a table.
type ImportPlan struct {
	Mode        string            `json:"mode"`
	MatchField  *uuid.UUID        `json:"matchFieldId,omitempty"`
	HasHeader   bool              `json:"hasHeader"`
	Delimiter   string            `json:"delimiter,omitempty"`
	Locale      string            `json:"locale,omitempty"`
	DateOrder   string            `json:"dateOrder,omitempty"`
	Sheet       string            `json:"sheet,omitempty"`
	SkipInvalid bool              `json:"skipInvalid,omitempty"`
	Columns     []ImportColumnMap `json:"columns"`
}

// ImportColumnMap maps one source column to an existing field, a new field, or skips it.
type ImportColumnMap struct {
	Index        int            `json:"index"`
	Action       string         `json:"action"`
	FieldID      *uuid.UUID     `json:"fieldId,omitempty"`
	FieldName    string         `json:"fieldName,omitempty"`
	FieldType    string         `json:"fieldType,omitempty"`
	FieldOptions map[string]any `json:"fieldOptions,omitempty"`
}

// ImportRowError reports a validation or conversion failure on one input row.
type ImportRowError struct {
	Row     int    `json:"row"`
	Column  string `json:"column,omitempty"`
	Message string `json:"message"`
}

// ImportResult reports the outcome of an import operation.
type ImportResult struct {
	Applied       bool             `json:"applied"`
	Created       int              `json:"created"`
	Updated       int              `json:"updated"`
	Deleted       int              `json:"deleted"`
	Skipped       int              `json:"skipped"`
	CreatedFields []Field          `json:"createdFields,omitempty"`
	Errors        []ImportRowError `json:"errors,omitempty"`
}

// ExportRequest specifies how to export the current table or view.
type ExportRequest struct {
	Format    string      `json:"format" enum:"csv,xlsx,json"`
	ViewID    *uuid.UUID  `json:"viewId,omitempty"`
	FieldIDs  []uuid.UUID `json:"fieldIds,omitempty"`
	Filter    *Filter     `json:"filter,omitempty"`
	Sorts     []Sort      `json:"sorts,omitempty"`
	Search    string      `json:"search,omitempty"`
	Locale    string      `json:"locale,omitempty" enum:",en,de"`
	Delimiter string      `json:"delimiter,omitempty" enum:",,,;,tab"`
	BOM       *bool       `json:"bom,omitempty"`
}
