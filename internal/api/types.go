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
	// Role and Capabilities are the caller's role in this base and what it
	// allows there, when the base is read on its own: a base role may differ
	// from the workspace role, and while a table or field rule narrows the
	// role in the base, its structure and shared views cannot be changed
	// (docs/PERMISSIONS.md).
	Role         string   `json:"role,omitempty" enum:"owner,admin,editor,commenter,viewer"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// BaseOverview is what the overview of a base lists: the base itself, its
// tables with their views, and what of the base is in the trash.
type BaseOverview struct {
	Base   Base            `json:"base"`
	Tables []TableOverview `json:"tables"`
	Trash  []TrashItem     `json:"trash"`
}

// TableOverview is one table in a base's overview: its metadata and the views
// its reader may open.
type TableOverview struct {
	ID        uuid.UUID `json:"id"`
	BaseID    uuid.UUID `json:"baseId"`
	Name      string    `json:"name"`
	Ordinal   int       `json:"ordinal"`
	Views     []View    `json:"views"`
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
	// PersonalData is true when the table is marked as personal data as a
	// whole: every field of it is personal, also future ones.
	PersonalData bool `json:"personalData,omitempty"`
	// HiddenPersonalFields counts the fields left out of Fields only because
	// they are personal data you may not see ("3 fields with personal data
	// are hidden from you"). Fields hidden by a rule are not counted.
	HiddenPersonalFields int `json:"hiddenPersonalFields,omitempty"`
	// Storage is how the table keeps its records (M7).
	Storage TableStorage `json:"storage"`
}

// TableStorage is a table's storage kind and the settings that go with it
// (M7-D07). A standard table has its kind and nothing else.
type TableStorage struct {
	Kind string `json:"kind" enum:"standard,time_series,summary"`
	// TimeFieldID is the time field of a time series: required on every
	// record, never edited, and what the record's id is made from.
	TimeFieldID *uuid.UUID `json:"timeFieldId,omitempty"`
	// SeriesFieldIDs are what a record is a reading of.
	SeriesFieldIDs []uuid.UUID `json:"seriesFieldIds,omitempty"`
	// PartitionWidth is how much time one partition covers.
	PartitionWidth string `json:"partitionWidth,omitempty" enum:"day,week,month,year"`
	// HistoryPerRecord: every create, edit and delete keeps an entry in the
	// record history. Writes through MCP always do.
	HistoryPerRecord bool `json:"historyPerRecord"`
	// Dedupe keeps one record per time (to the millisecond) and series.
	Dedupe bool `json:"dedupe"`
	// RetentionDays is null to keep the records forever.
	RetentionDays *int `json:"retentionDays"`
	// SummaryOf is the source time series of a summary table (M7-D14).
	SummaryOf *uuid.UUID `json:"summaryOf,omitempty"`
}

// NewTableStorage is the storage asked for when a table is created. The
// fields it names are created with the table.
type NewTableStorage struct {
	Kind string `json:"kind" enum:"standard,time_series" doc:"standard (default) or time_series."`
	// TimeFieldName names the time field; "Time" when empty.
	TimeFieldName string `json:"timeFieldName,omitempty" maxLength:"120"`
	// SeriesFields are created as the series fields, in order.
	SeriesFields []NewSeriesField `json:"seriesFields,omitempty" maxItems:"8"`
	// PartitionWidth is month when empty.
	PartitionWidth   string `json:"partitionWidth,omitempty" enum:"day,week,month,year"`
	HistoryPerRecord bool   `json:"historyPerRecord,omitempty"`
	Dedupe           bool   `json:"dedupe,omitempty"`
}

// NewSeriesField is one series field of a new time series.
type NewSeriesField struct {
	Name string `json:"name" maxLength:"120"`
	Type string `json:"type" enum:"text,singleSelect,number,reference"`
	// Options are the field type's options: the choices of a single select,
	// {"tableId": …} of a reference.
	Options map[string]any `json:"options,omitempty"`
}

// TableSummary is a table without its fields and views, for lists.
type TableSummary struct {
	ID        uuid.UUID `json:"id"`
	BaseID    uuid.UUID `json:"baseId"`
	Name      string    `json:"name"`
	Ordinal   int       `json:"ordinal"`
	CreatedAt time.Time `json:"createdAt"`
	// PersonalData is true when the table is marked as personal data.
	PersonalData bool `json:"personalData,omitempty"`
	// StorageKind is standard, time_series or summary (M7).
	StorageKind string `json:"storageKind,omitempty"`
}

// Field is one column of a table.
type Field struct {
	ID      uuid.UUID `json:"id"`
	TableID uuid.UUID `json:"tableId"`
	Name    string    `json:"name"`
	// Type is one of the field type ids, such as "text" or "singleSelect".
	Type string `json:"type"`
	// Options depend on the type, for example the choices of a select field
	// or the LinkFieldOptions of a link field.
	Options any `json:"options"`
	// Link is the configuration of a link field and empty for every other
	// type. It is the same object as Options, typed so a client can rely on
	// it: a record picker reads it to know which records it may offer.
	Link *LinkFieldOptions `json:"link,omitempty"`
	// Lookup describes a read-only projection of a linked field.
	Lookup  *LookupFieldOptions `json:"lookup,omitempty"`
	Ordinal int                 `json:"ordinal"`
	// IsPrimary marks the field whose value stands for the record elsewhere,
	// for example when the record is linked or listed.
	IsPrimary bool `json:"isPrimary"`
	ReadOnly  bool `json:"readOnly"`
	// Access is "read_only" when a field rule lets the caller's role only
	// read the field's values (docs/PERMISSIONS.md). ReadOnly is then true.
	Access            string   `json:"access,omitempty" enum:"read_only"`
	Description       string   `json:"description"`
	Required          bool     `json:"required"`
	Unique            bool     `json:"unique"`
	DefaultValue      any      `json:"defaultValue,omitempty"`
	ConversionTargets []string `json:"conversionTargets,omitempty"`
	Sortable          bool     `json:"sortable"`
	FilterOperators   []string `json:"filterOperators,omitempty"`
	// Virtual is true for a field whose value does not live in a column of the
	// record's own row. A link keeps its values in its own table, and a system
	// field shows a column every table already has.
	Virtual bool `json:"virtual"`
	// Conversion is set while a type conversion of this field runs in the
	// background (#79). The field keeps its old type and its values stay
	// readable until the swap.
	Conversion *FieldConversionProgress `json:"conversion,omitempty"`
	// PersonalData is the field's own flag. Personal is the effective
	// answer: the field is flagged, or its table is, or it reads personal
	// data and was not marked "not personal data". PersonalAccess says what
	// the requester gets: "clear", "masked" or "pseudonym" (a hidden field
	// is not listed to a requester who may not see it, so clients never see
	// "hidden"). PersonalHandling is what a flagged field gives requesters
	// who may not see it: "hidden" (default), "masked" or "pseudonym".
	PersonalData     bool   `json:"personalData,omitempty"`
	Personal         bool   `json:"personal,omitempty"`
	PersonalAccess   string `json:"personalAccess,omitempty" enum:"clear,hidden,masked,pseudonym"`
	PersonalHandling string `json:"personalHandling,omitempty" enum:"hidden,masked,pseudonym"`
	// NotPersonal is set on a computed field that reads personal data and
	// was marked, by an owner or admin, as not personal data.
	NotPersonal bool `json:"notPersonal,omitempty"`
}

// FieldConversionProgress is how far a background type conversion has come.
type FieldConversionProgress struct {
	ID      uuid.UUID `json:"id"`
	FieldID uuid.UUID `json:"fieldId"`
	// State is running, done, cancelled or failed.
	State string `json:"state" enum:"running,done,cancelled,failed"`
	// Phase is the step of a running conversion: backfill, sync or swap.
	Phase      string `json:"phase" enum:"backfill,sync,swap"`
	TargetType string `json:"targetType"`
	RowsDone   int64  `json:"rowsDone"`
	// RowsTotal is empty until the job has counted the rows.
	RowsTotal *int64 `json:"rowsTotal,omitempty"`
	// Error says why the conversion failed, or why the last attempt did
	// while the job waits to retry.
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// LookupFieldOptions names the link and target field and describes the result.
type LookupFieldOptions struct {
	LinkFieldID   uuid.UUID `json:"linkFieldId"`
	TargetFieldID uuid.UUID `json:"targetFieldId"`
	Mode          string    `json:"mode" enum:"first,last,count,join"`
	TargetType    string    `json:"targetType"`
	TargetOptions any       `json:"targetOptions,omitempty"`
}

// LinkFieldOptions is the configuration of a link field: which records it
// links to and what happens to the link when a linked record is deleted.
//
// The relation is directional. A link field on table A pointing at table B
// always holds the linked records on A's side, the array
// Values["<link field id>"]:
//
//   - "oneToMany": a record of A links to many records of B, and each record
//     of B belongs to at most one record of A. The database refuses a second
//     claim of the same linked record, so two records can never list it.
//   - "manyToMany": a record of A links to many records of B, and a record of
//     B may be listed by many records of A.
//
// A link whose target is its own table is a self-link; SelfLink reports it.
type LinkFieldOptions struct {
	TargetTableID  uuid.UUID `json:"targetTableId" doc:"Stable id of the table whose records are linked."`
	Relation       string    `json:"relation" enum:"oneToMany,manyToMany" doc:"How many records may take part on each side."`
	DeleteBehavior string    `json:"deleteBehavior" enum:"clearReference,blockDelete" doc:"What deleting a linked record does to the records that link to it."`
	SelfLink       bool      `json:"selfLink" doc:"True when the field links records of its own table."`
	Hierarchy      bool      `json:"hierarchy,omitempty" doc:"True for a self-link that holds at most one record (the parent) and may never close a loop. Walks and the descendant_of and ancestor_of filters use it."`
}

// DependencyImpact is one field affected by a change to a field or a table
// it reads. The ids are stable ids, so a link to the dependent survives a
// rename.
type DependencyImpact struct {
	FieldID uuid.UUID `json:"fieldId" doc:"Stable id of the dependent field."`
	Name    string    `json:"name"`
	// Type is the field type of the dependent: link, lookup, rollup or
	// formula.
	Type      string    `json:"type"`
	TableID   uuid.UUID `json:"tableId"`
	TableName string    `json:"tableName"`
	// Path is the chain of field ids from the changed field or table to this
	// one: the first id depends directly on what changed, the last is this
	// field.
	Path []uuid.UUID `json:"path"`
	// Via is what this field reads directly on the way: the changed field
	// or table for a direct reader, and the previous id of Path for a
	// transitive one. A field that reads a field of a changed table names
	// that field, which is what the table trash needs to explain.
	Via uuid.UUID `json:"via"`
}

// Impact is what a change to a field or a table touches. Both lists are
// ordered by table and then by field order, so the same schema always
// produces the same answer.
type Impact struct {
	// Direct lists the fields that read the changed field or table itself.
	Direct []DependencyImpact `json:"direct"`
	// Transitive lists the fields that depend on it through another
	// dependent field, breadth first.
	Transitive []DependencyImpact `json:"transitive"`
	// Total is the number of entries in both lists.
	Total int `json:"total"`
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
	// Impact lists the fields that read this field. A conversion is blocked
	// while any of them cannot compute with the new type, and the token
	// covers them, so a dependent added since the preview makes the
	// confirmation fail.
	Impact Impact `json:"impact"`
	// Background is true when the conversion is too large for one
	// transaction and runs as a background job (expand, backfill, contract).
	// Its token covers the field and its readers, not every value, and the
	// swap checks the required and unique rules again.
	Background bool `json:"background"`
	// Link is set for a conversion into a link field.
	Link *FieldConversionLink `json:"link,omitempty"`
}

// FieldConversionLink says how the values of a field match the records of the
// table it is to link to.
type FieldConversionLink struct {
	TargetTableID   uuid.UUID `json:"targetTableId"`
	TargetTableName string    `json:"targetTableName"`
	KeyFieldID      uuid.UUID `json:"keyFieldId"`
	KeyFieldName    string    `json:"keyFieldName"`
	// MatchedValues and UnmatchedValues count distinct values.
	MatchedValues   int `json:"matchedValues"`
	UnmatchedValues int `json:"unmatchedValues"`
	// Unmatched lists up to 50 of the values without exactly one record. It
	// is empty when either side holds personal data.
	Unmatched []string `json:"unmatched" nullable:"false"`
	Personal  bool     `json:"personal"`
	// NewRecords is how many records would be created for values that no
	// record has. Values that several records share are never created.
	NewRecords          int    `json:"newRecords"`
	CreateBlockedReason string `json:"createBlockedReason,omitempty"`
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
	// Kind is grid, kanban, calendar, gallery, form, list, chart, tree or network.
	Kind string `json:"kind" enum:"grid,kanban,calendar,gallery,form,list,chart,tree,network"`
	// Personal is true for a view that only its owner sees.
	Personal bool `json:"personal"`
	Locked   bool `json:"locked"`
	Config   any  `json:"config"`
	// PersonalNotice is true when the view filters, sorts, groups or colours
	// by personal data you may not see. Those parts are left out of Config, so
	// the view shows more than its author meant; the app says why.
	PersonalNotice bool `json:"personalNotice,omitempty"`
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
	// Errors says, by field id, why a computed field has no value for the
	// record: an operation failed on the record's own values, as a division
	// by zero does. Such a value is absent from Values, like a blank, and is
	// a blank everywhere else too: a filter, a sort, a group, a summary and
	// an export all see it as one. Errors is what tells it apart from a
	// genuine blank.
	Errors map[string]EvaluationError `json:"errors,omitempty"`
	// References names the record each reference field points at, by field
	// id (M7-D07): its label, or why there is none.
	References map[string]ReferenceTarget `json:"references,omitempty"`
}

// ReferenceTarget is the record a reference field points at.
type ReferenceTarget struct {
	ID uuid.UUID `json:"id"`
	// Label is the target's primary value as text, when State is "ok".
	Label string `json:"label,omitempty"`
	// State is "ok", "deleted" (gone or in the trash) or "hidden" (you may
	// not read the target's table).
	State string `json:"state" enum:"ok,deleted,hidden"`
}

// EvaluationError is why a computed field has no value for a record.
type EvaluationError struct {
	// Code is a stable name of the failure, which a client may translate:
	// "divisionByZero", "negativeSquareRoot" or "invalidPower".
	Code string `json:"code" enum:"divisionByZero,negativeSquareRoot,invalidPower"`
	// Message is one sentence for the user.
	Message string `json:"message"`
}

type Attachment struct {
	ID           uuid.UUID `json:"id"`
	Name         string    `json:"name"`
	ContentType  string    `json:"contentType"`
	Size         int64     `json:"size"`
	HasThumbnail bool      `json:"hasThumbnail"`
	UploadedAt   time.Time `json:"uploadedAt"`
	// SHA256 is the checksum of the stored file, in hex, as it was uploaded
	// (M5-S06: the scrub compares the stored bytes against it). Files stored
	// before it existed have none.
	SHA256 string `json:"sha256,omitempty"`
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
	// Total is set only when the query asked for it, and when the count could
	// be had in time.
	Total *int64 `json:"total,omitempty"`
	// CountKind says what Total is: "exact" is the number of matching
	// records; "capped" says that at least that many match (large tables stop
	// counting a filtered list at 10,000); "estimate" is the planner's
	// estimate of a large table that nothing filters.
	CountKind string `json:"countKind,omitempty" enum:"exact,capped,estimate"`
	// Matching is "words" when the search of this page compared whole words
	// and the beginnings of words through a full-text index (large tables),
	// and empty when it found any part of a word or the page was not searched.
	Matching string `json:"matching,omitempty" enum:"words"`
}

// SearchPage is one page of base search results, in a fixed order: the
// tables, then the views, the fields and the records, each where its table
// comes.
type SearchPage struct {
	Results    []SearchResult `json:"results"`
	NextCursor string         `json:"nextCursor,omitempty"`
	// Matching is "words" when a large table of the base was searched for
	// whole words and the beginnings of words through its full-text index,
	// and "substrings" when every table was searched for any part of a word.
	// It is empty when no record was searched.
	Matching string `json:"matching,omitempty" enum:"words,substrings"`
	// NotSearched lists the large tables whose records this page could not
	// search: the table has no ready full-text index and searching it
	// without one took too long.
	NotSearched []SearchSkipped `json:"notSearched,omitempty"`
	// Mode is the search that answered when it was not the text search: "meaning"
	// or "hybrid" (M7-D16). A hybrid search that fell back to the text
	// search says "text" and gives the reason in Notice.
	Mode string `json:"mode,omitempty" enum:"text,meaning,hybrid"`
	// Notice says why a hybrid search answered with text results only:
	// "budget" (the AI budget is spent), "rate_limit" (too many searches by
	// meaning), "provider" (the provider did not answer in time or failed),
	// "model" (the vectors were made with another model than the instance's
	// current one) or "unavailable" (AI is off for the workspace).
	Notice string `json:"notice,omitempty" enum:"budget,rate_limit,provider,model,unavailable"`
}

// SearchModes says which searches a caller has in a base (M7-D16).
type SearchModes struct {
	// Modes always holds "text"; "meaning" and "hybrid" are there when a
	// field the caller may read in full has ready vectors.
	Modes []string `json:"modes"`
	// MeaningPerMinute is how many searches by meaning one member may make
	// per minute.
	MeaningPerMinute int `json:"meaningPerMinute,omitempty"`
}

// SimilarRecords is the answer to "records like this one" (M7-D16).
type SimilarRecords struct {
	Results []SimilarRecord `json:"results"`
}

// SimilarRecord is a record near another by meaning.
type SimilarRecord struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	// Distance is the cosine distance of the nearest field: 0 for the same
	// direction, 2 for the opposite.
	Distance float32 `json:"distance"`
	// FieldID and Field name the field whose vectors are nearest.
	FieldID uuid.UUID `json:"fieldId"`
	Field   string    `json:"field"`
}

// SearchSkipped names a table whose records a search did not look at.
type SearchSkipped struct {
	TableID   uuid.UUID `json:"tableId"`
	TableName string    `json:"tableName"`
	// Reason is "index_building" while the full-text index is built, and
	// "no_index" when there is none.
	Reason string `json:"reason" enum:"index_building,no_index"`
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
	// MatchedBy says how a record was found by a search by meaning or a
	// hybrid search (M7-D16): by its text, by its meaning, or both.
	MatchedBy string `json:"matchedBy,omitempty" enum:"text,meaning,both"`
	// MatchedFieldID and MatchedField name the field that matched, where
	// that is known.
	MatchedFieldID *uuid.UUID `json:"matchedFieldId,omitempty"`
	MatchedField   string     `json:"matchedField,omitempty"`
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

// RecordGroupsResult is the answer of a grouping: the groups, and whether a
// large table stopped listing them.
type RecordGroupsResult struct {
	Groups []RecordGroup `json:"groups"`
	// Truncated is true when a level held more groups than the table lets one
	// request return (1,000 per level on a large table). The groups are the
	// first ones in the order of the grouping fields; filter to see the others.
	Truncated bool `json:"truncated"`
	// Limit is how many groups of each level this answer may hold; 0 for no limit.
	Limit int `json:"limit"`
}

// RecordGroup reports one group prefix and its aggregates.
type RecordGroup struct {
	Values []any `json:"values"`
	Count  int64 `json:"count"`
	// CountHidden is set, with a zero Count and no summaries, for a group
	// of fewer than five records when the grouping or the filter uses a
	// field with personal data in a reduced form: a count that small points
	// at a person (M6-A20).
	CountHidden bool           `json:"countHidden,omitempty"`
	Summaries   map[string]any `json:"summaries"`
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
	Records    []RecordInput `json:"records" minItems:"1" maxItems:"500" doc:"The records to create, at most 500 in one request."`
	FormViewID *uuid.UUID    `json:"formViewId,omitempty" doc:"Validate one submission against this saved form."`
}

// BulkRecordsRequest asks for every record matching a filter to be edited or
// deleted, as a job in batches under one change set (M7-D08). An empty filter
// and search select the whole table.
type BulkRecordsRequest struct {
	Kind           string         `json:"kind" enum:"update,delete" doc:"update sets Values on every matching record; delete moves them to the trash."`
	Filter         *Filter        `json:"filter,omitempty"`
	Search         string         `json:"search,omitempty" maxLength:"200"`
	SearchFieldIDs []uuid.UUID    `json:"searchFieldIds,omitempty"`
	Values         map[string]any `json:"values,omitempty" doc:"The values to set (update only)."`
}

// BulkJob is the progress of an edit or delete over a filter.
type BulkJob struct {
	// ID is the id of the job and of the change set it writes.
	ID      uuid.UUID `json:"id"`
	TableID uuid.UUID `json:"tableId"`
	Kind    string    `json:"kind" enum:"update,delete"`
	State   string    `json:"state" enum:"running,done,failed,cancelled"`
	// Total is how many records matched when the job started.
	Total int64 `json:"total"`
	// Done is how many records were changed so far.
	Done       int64      `json:"done"`
	Error      string     `json:"error,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// RecordsUpdate is the body of a bulk update.
type RecordsUpdate struct {
	Records []RecordPatch `json:"records" minItems:"1" maxItems:"500" doc:"The records to change, at most 500 in one request."`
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
	// Suggestions are what DeskDB noticed about the shape of the data
	// (M7-D17). They hold numbers and column indexes, never a cell value.
	Suggestions ImportSuggestions `json:"suggestions"`
}

// ImportReasonView is one fact behind a suggestion: a code and its numbers.
type ImportReasonView struct {
	Code   string             `json:"code"`
	Values map[string]float64 `json:"values,omitempty"`
}

// ImportSuggestions are the proposals the preview makes about the whole file.
type ImportSuggestions struct {
	// TimeSeries is set when the file looks like a time series and the
	// caller may create a table.
	TimeSeries *ImportTimeSeriesSuggestion `json:"timeSeries,omitempty"`
	// Hierarchy is set when a column refers to another column of the file.
	Hierarchy *ImportHierarchySuggestion `json:"hierarchy,omitempty"`
	// References are the columns that name records of another table of the
	// base.
	References []ImportReferenceSuggestion `json:"references,omitempty"`
}

// ImportReferenceSuggestion says that a column of the file names records of
// another table.
type ImportReferenceSuggestion struct {
	Column          int       `json:"column"`
	TargetTableID   uuid.UUID `json:"targetTableId"`
	TargetTableName string    `json:"targetTableName"`
	KeyFieldName    string    `json:"keyFieldName"`
	// Distinct counts the column's different values, Matched those that name
	// exactly one record. Percent is Matched of Distinct.
	Distinct int  `json:"distinct"`
	Matched  int  `json:"matched"`
	Percent  int  `json:"percent"`
	List     bool `json:"list"`
	// Examples are up to five values of the file with no record. None when
	// the column or the key field holds personal data.
	Examples []string `json:"examples" nullable:"false"`
}

// ImportTimeSeriesSuggestion proposes importing the file into a new
// time series table.
type ImportTimeSeriesSuggestion struct {
	TimeColumn      int                `json:"timeColumn"`
	SeriesColumns   []int              `json:"seriesColumns" nullable:"false"`
	MeasureColumns  []int              `json:"measureColumns" nullable:"false"`
	Rows            int                `json:"rows"`
	Series          int                `json:"series"`
	IntervalSeconds float64            `json:"intervalSeconds"`
	FromMs          int64              `json:"fromMs"`
	ToMs            int64              `json:"toMs"`
	Reasons         []ImportReasonView `json:"reasons" nullable:"false"`
}

// ImportHierarchySuggestion proposes importing a column as a link to the
// parent record of the same file.
type ImportHierarchySuggestion struct {
	ParentColumn int  `json:"parentColumn"`
	KeyColumn    int  `json:"keyColumn"`
	WithParent   int  `json:"withParent"`
	Roots        int  `json:"roots"`
	Missing      int  `json:"missing"`
	Ambiguous    int  `json:"ambiguous"`
	Depth        int  `json:"depth"`
	Loop         bool `json:"loop"`
	// LoopRows are the data rows of a loop (1-based); the option is refused.
	LoopRows []int              `json:"loopRows,omitempty"`
	Reasons  []ImportReasonView `json:"reasons" nullable:"false"`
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
	// SuggestedPersonal says what the sample of the column looks like when
	// it looks like personal data: "email", "phone" or "iban". The import
	// proposes marking the field (M6-A20).
	SuggestedPersonal string `json:"suggestedPersonal,omitempty" enum:"email,phone,iban,address,national_id,birthdate,name,sensitive"`
	// SuggestedPersonalBy says what the proposal rests on: the values or the
	// column name (M7-D17).
	SuggestedPersonalBy string `json:"suggestedPersonalBy,omitempty" enum:"content,name"`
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
	// TimeSeries imports the file into a new time series table of the same
	// base instead of the table of the request (M7-D17).
	TimeSeries *ImportTimeSeriesPlan `json:"timeSeries,omitempty"`
	// Hierarchy adds a self-link marked as a hierarchy and fills it from a
	// column of the file (M7-D17). Append and replace only.
	Hierarchy *ImportHierarchyPlan `json:"hierarchy,omitempty"`
}

// ImportTimeSeriesPlan names the columns of a new time series table.
type ImportTimeSeriesPlan struct {
	TableName     string `json:"tableName" maxLength:"120"`
	TimeColumn    int    `json:"timeColumn"`
	SeriesColumns []int  `json:"seriesColumns,omitempty" maxItems:"8"`
}

// ImportHierarchyPlan names the parent column and the column it refers to.
type ImportHierarchyPlan struct {
	ParentColumn int    `json:"parentColumn"`
	KeyColumn    int    `json:"keyColumn"`
	FieldName    string `json:"fieldName,omitempty" maxLength:"120"`
}

// ImportCreatedTable is the table an import made.
type ImportCreatedTable struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	TimeSeries bool      `json:"timeSeries"`
}

// ImportColumnMap maps one source column to an existing field, a new field, or skips it.
type ImportColumnMap struct {
	Index        int            `json:"index"`
	Action       string         `json:"action"`
	FieldID      *uuid.UUID     `json:"fieldId,omitempty"`
	FieldName    string         `json:"fieldName,omitempty"`
	FieldType    string         `json:"fieldType,omitempty"`
	FieldOptions map[string]any `json:"fieldOptions,omitempty"`
	// PersonalData marks the field the import creates as personal data, as
	// the preview proposes for a column that looks like it (M6-A20).
	PersonalData bool `json:"personalData,omitempty"`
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
	// ChangeID is the change set the import is, to read or undo. Absent when
	// nothing was imported.
	ChangeID *uuid.UUID `json:"changeId,omitempty"`
	// CreatedTable is the new time series table, when the plan asked for one.
	CreatedTable *ImportCreatedTable `json:"createdTable,omitempty"`
	// MissingParents lists rows whose parent is not in the file (at most
	// 100); MissingParentCount counts them all. Those rows are imported
	// without a parent.
	MissingParents     []ImportRowError `json:"missingParents,omitempty"`
	MissingParentCount int              `json:"missingParentCount,omitempty"`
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

// TokenGrant is what an API token may do in one workspace (M6-A01). The
// capabilities are groups of actions: read (always), records, schema, delete,
// manage, and the extra key personal. With baseIds the token reaches only
// those bases and everything in another base answers 404; without, it reaches
// every base of the workspace, also future ones. Either way the token never
// does more than its owner's current role in the workspace allows.
type TokenGrant struct {
	WorkspaceID  uuid.UUID   `json:"workspaceId"`
	BaseIDs      []uuid.UUID `json:"baseIds,omitempty" maxItems:"50" doc:"Limit the token to these bases. Leave out for every base of the workspace. A token limited to bases cannot hold manage."`
	Capabilities []string    `json:"capabilities" minItems:"1" maxItems:"6" enum:"read,records,schema,delete,manage,personal" doc:"read is required. manage only without baseIds. personal needs the permission yourself."`
}

// APIToken describes an API token. Its secret is shown only once, when it is
// created.
type APIToken struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	// Kind is personal (made by a person) or oauth (issued to a connected app).
	Kind string `json:"kind" enum:"personal,oauth"`
	// ClientName names the app of an oauth token.
	ClientName string       `json:"clientName,omitempty"`
	Grants     []TokenGrant `json:"grants"`
	// Hint is the end of the secret, so its owner can tell tokens apart.
	Hint       string     `json:"hint"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	// LastUsedVia is how the token was last used: api, mcp or cli.
	LastUsedVia string `json:"lastUsedVia,omitempty" enum:",api,mcp,cli"`
	// Calls24h is how many tool calls the token made through /mcp in the last
	// 24 hours, and LastTool the tool it called last. Both are kept in memory
	// and start again after a restart.
	Calls24h  int        `json:"calls24h"`
	LastTool  string     `json:"lastTool,omitempty"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
}

// APITokenCreate is the body that creates an API token.
type APITokenCreate struct {
	Name          string       `json:"name" minLength:"1" maxLength:"80" doc:"A name that says what the token is for."`
	ExpiresInDays int          `json:"expiresInDays" minimum:"1" maximum:"366" doc:"Days until the token stops working."`
	Grants        []TokenGrant `json:"grants" minItems:"1" maxItems:"50" doc:"What the token may do, per workspace."`
}

// APITokenCreated is a new token with its secret, which is never shown again.
type APITokenCreated struct {
	Token APIToken `json:"token"`
	// Secret goes in the Authorization header: `Authorization: Bearer <secret>`.
	Secret string `json:"secret"`
}

// RecordHistoryPage is a page of one record's history, newest first.
type RecordHistoryPage struct {
	Entries []RecordHistoryEntry `json:"entries"`
	// NextCursor continues with older entries. It is absent on the last page.
	NextCursor string `json:"nextCursor,omitempty"`
}

// RecordHistoryEntry is one write to a record.
type RecordHistoryEntry struct {
	ID     string `json:"id"`
	Action string `json:"action" enum:"create,update,delete,restore,link,unlink,comment" doc:"What the write did. A write that only added or removed linked records is a link or an unlink. A comment is someone commenting on the record; it changes no value."`
	Source string `json:"source" enum:"web,api,import,automation,form,mcp,page" doc:"What the write came through."`
	// Actor is who made the write. It is absent for an anonymous form and
	// for an account that no longer exists.
	Actor *RecordHistoryActor `json:"actor,omitempty"`
	At    time.Time           `json:"at"`
	// Changes lists the fields the write changed that the caller can see, in
	// the table's order.
	Changes []RecordHistoryChange `json:"changes"`
	// ChangeID is the change set the write was part of, and ChangeRecords how
	// many records that change touched. Both are absent for a write from
	// before change sets and for a comment.
	ChangeID      *uuid.UUID `json:"changeId,omitempty"`
	ChangeRecords int        `json:"changeRecords,omitempty"`
}

// RecordHistoryActor names who made a write.
type RecordHistoryActor struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// RecordHistoryChange is one field's value before and after a write.
type RecordHistoryChange struct {
	FieldID uuid.UUID `json:"fieldId"`
	// FieldName is the field's name now, so a renamed field shows its new name.
	FieldName string `json:"fieldName"`
	// FieldType is the field's type when the write happened. A value keeps
	// reading the way it was written after the field's type changes.
	FieldType string             `json:"fieldType"`
	Old       RecordHistoryValue `json:"old"`
	New       RecordHistoryValue `json:"new"`
}

// RecordHistoryValue is a value as it was, ready to show.
type RecordHistoryValue struct {
	// Value is the value in the same form as a record's values, or null.
	Value any `json:"value"`
	// Items names what a link, attachment, select or collaborator value lists:
	// the linked records by their primary value, the files by name, the options
	// by name and colour, and the members by name.
	Items []RecordHistoryItem `json:"items,omitempty"`
}

// RecordHistoryItem is one thing a value lists.
type RecordHistoryItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Color string `json:"color,omitempty"`
}

// AuditEventPage is one page of a workspace's audit log, newest first.
type AuditEventPage struct {
	Events []AuditEvent `json:"events"`
	// NextCursor continues with older events. It is absent on the last page.
	NextCursor string `json:"nextCursor,omitempty"`
}

// AuditEvent is one entry of the audit log. docs/AUDIT.md lists the actions
// and what their details hold.
type AuditEvent struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Action string    `json:"action" doc:"What happened, such as member.role_change. See docs/AUDIT.md."`
	// Actor is who did it. It is absent for an anonymous form response, for
	// work the server did itself and for an account that no longer exists.
	Actor      *AuditActor    `json:"actor,omitempty"`
	ObjectType string         `json:"objectType"`
	ObjectID   string         `json:"objectId"`
	IP         string         `json:"ip"`
	UserAgent  string         `json:"userAgent"`
	Details    map[string]any `json:"details"`
}

// AuditActor is the account that caused an audit event.
type AuditActor struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
}
