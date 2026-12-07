package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// SchemaVersion is the version of the schema file format this client writes
// and reads (docs/CLI.md, "The schema file"). A file with a higher version is
// refused rather than half understood.
const SchemaVersion = 1

// SchemaFile is the structure of one base: tables, fields, links and views,
// without records. Every object carries the id the server gave it, which is
// how a later diff tells a renamed field from a removed one and a new one.
//
// Keys this client does not know are kept when a file is read and written
// again (Extra), and the diff ignores them, so a later version can add
// storage kinds or other keys without breaking older clients.
type SchemaFile struct {
	Version int           `json:"version"`
	Base    SchemaBase    `json:"base"`
	Tables  []SchemaTable `json:"tables"`
	Extra   extras        `json:"-"`
}

// SchemaBase names the base the file was pulled from.
type SchemaBase struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Extra extras `json:"-"`
}

// SchemaTable is a table with its fields (in column order) and shared views.
type SchemaTable struct {
	ID     string        `json:"id"`
	Name   string        `json:"name"`
	Fields []SchemaField `json:"fields"`
	Views  []SchemaView  `json:"views"`
	// Storage is set for a table that is not an ordinary one (M7-D18).
	Storage *SchemaStorage `json:"storage,omitempty"`
	Extra   extras         `json:"-"`
}

// SchemaStorage is how a table keeps its records. Fields are named by their
// names, so that a file written by hand can say it before the fields have
// ids. Kind, time field, series fields, partition width, history and dedupe
// are what "schema apply" creates; retention and the source of a summary are
// recorded intent: apply lists them for a person to confirm in the app
// instead of doing them.
type SchemaStorage struct {
	Kind             string   `json:"kind"`
	TimeField        string   `json:"timeField,omitempty"`
	SeriesFields     []string `json:"seriesFields,omitempty"`
	PartitionWidth   string   `json:"partitionWidth,omitempty"`
	HistoryPerRecord bool     `json:"historyPerRecord,omitempty"`
	Dedupe           bool     `json:"dedupe,omitempty"`
	RetentionDays    *int     `json:"retentionDays,omitempty"`
	// SummaryOf names the table a summary table is computed from.
	SummaryOf string `json:"summaryOf,omitempty"`
	Extra     extras `json:"-"`
}

// SchemaField is one field. Options holds what depends on the type: the
// choices of a select field, or the target of a link field (the table it
// links to, by id, and the field on the other side).
type SchemaField struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Primary     bool   `json:"primary,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Unique      bool   `json:"unique,omitempty"`
	Description string `json:"description,omitempty"`
	Default     any    `json:"default,omitempty"`
	Options     any    `json:"options,omitempty"`
	// Hierarchy marks a link field of a table to itself that holds the
	// parent of a record (M7-D18).
	Hierarchy bool `json:"hierarchy,omitempty"`
	// Embedding is true for a field that is searchable by meaning. A file
	// records it as intent: apply leaves the switching on to a person.
	Embedding bool   `json:"embedding,omitempty"`
	Extra     extras `json:"-"`
}

// SchemaView is a shared view; personal views are not part of a base's
// structure and are left out.
type SchemaView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Locked bool   `json:"locked,omitempty"`
	Config any    `json:"config,omitempty"`
	Extra  extras `json:"-"`
}

// extras are the keys of an object that this version does not know.
type extras map[string]json.RawMessage

func jsonKeys(t reflect.Type) map[string]bool {
	keys := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if name != "" && name != "-" {
			keys[name] = true
		}
	}
	return keys
}

func collectExtras(data []byte, known map[string]bool) (extras, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	var out extras
	for k, v := range raw {
		if !known[k] {
			if out == nil {
				out = extras{}
			}
			out[k] = v
		}
	}
	return out, nil
}

// withExtras appends the unknown keys, in sorted order, after the known ones.
func withExtras(known []byte, ex extras) ([]byte, error) {
	if len(ex) == 0 {
		return known, nil
	}
	keys := make([]string, 0, len(ex))
	for k := range ex {
		keys = append(keys, k)
	}
	sortStrings(keys)
	var buf bytes.Buffer
	buf.Write(bytes.TrimSuffix(known, []byte("}")))
	for _, k := range keys {
		kb, _ := json.Marshal(k)
		buf.WriteByte(',')
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(ex[k])
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func (s *SchemaFile) UnmarshalJSON(b []byte) error {
	type plain SchemaFile
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	ex, err := collectExtras(b, jsonKeys(reflect.TypeOf(p)))
	if err != nil {
		return err
	}
	p.Extra = ex
	*s = SchemaFile(p)
	return nil
}

func (s SchemaFile) MarshalJSON() ([]byte, error) {
	type plain SchemaFile
	b, err := json.Marshal(plain(s))
	if err != nil {
		return nil, err
	}
	return withExtras(b, s.Extra)
}

func (s *SchemaBase) UnmarshalJSON(b []byte) error {
	type plain SchemaBase
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	ex, err := collectExtras(b, jsonKeys(reflect.TypeOf(p)))
	if err != nil {
		return err
	}
	p.Extra = ex
	*s = SchemaBase(p)
	return nil
}

func (s SchemaBase) MarshalJSON() ([]byte, error) {
	type plain SchemaBase
	b, err := json.Marshal(plain(s))
	if err != nil {
		return nil, err
	}
	return withExtras(b, s.Extra)
}

func (s *SchemaTable) UnmarshalJSON(b []byte) error {
	type plain SchemaTable
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	ex, err := collectExtras(b, jsonKeys(reflect.TypeOf(p)))
	if err != nil {
		return err
	}
	p.Extra = ex
	*s = SchemaTable(p)
	return nil
}

func (s SchemaTable) MarshalJSON() ([]byte, error) {
	type plain SchemaTable
	b, err := json.Marshal(plain(s))
	if err != nil {
		return nil, err
	}
	return withExtras(b, s.Extra)
}

func (s *SchemaField) UnmarshalJSON(b []byte) error {
	type plain SchemaField
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	ex, err := collectExtras(b, jsonKeys(reflect.TypeOf(p)))
	if err != nil {
		return err
	}
	p.Extra = ex
	*s = SchemaField(p)
	return nil
}

func (s SchemaField) MarshalJSON() ([]byte, error) {
	type plain SchemaField
	b, err := json.Marshal(plain(s))
	if err != nil {
		return nil, err
	}
	return withExtras(b, s.Extra)
}

func (s *SchemaStorage) UnmarshalJSON(b []byte) error {
	type plain SchemaStorage
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	ex, err := collectExtras(b, jsonKeys(reflect.TypeOf(p)))
	if err != nil {
		return err
	}
	p.Extra = ex
	*s = SchemaStorage(p)
	return nil
}

func (s SchemaStorage) MarshalJSON() ([]byte, error) {
	type plain SchemaStorage
	b, err := json.Marshal(plain(s))
	if err != nil {
		return nil, err
	}
	return withExtras(b, s.Extra)
}

func (s *SchemaView) UnmarshalJSON(b []byte) error {
	type plain SchemaView
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	ex, err := collectExtras(b, jsonKeys(reflect.TypeOf(p)))
	if err != nil {
		return err
	}
	p.Extra = ex
	*s = SchemaView(p)
	return nil
}

func (s SchemaView) MarshalJSON() ([]byte, error) {
	type plain SchemaView
	b, err := json.Marshal(plain(s))
	if err != nil {
		return nil, err
	}
	return withExtras(b, s.Extra)
}

// ParseSchema reads a schema file and checks its version.
func ParseSchema(data []byte) (SchemaFile, error) {
	var s SchemaFile
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("the schema file is not valid: %w", err)
	}
	switch {
	case s.Version < 1:
		return s, fmt.Errorf("the schema file has no version; it is not a file written by \"deskdb schema pull\"")
	case s.Version > SchemaVersion:
		return s, fmt.Errorf("the schema file has version %d; this client reads up to version %d, so update the client", s.Version, SchemaVersion)
	}
	return s, nil
}

// SchemaFromTables builds the file of a base from its tables as the API
// returns them with their fields and views.
func SchemaFromTables(base api.Base, tables []api.Table) SchemaFile {
	s := SchemaFile{Version: SchemaVersion, Base: SchemaBase{ID: base.ID.String(), Name: base.Name}, Tables: []SchemaTable{}}
	for _, t := range tables {
		st := SchemaTable{ID: t.ID.String(), Name: t.Name, Fields: []SchemaField{}, Views: []SchemaView{}, Storage: storageOf(t)}
		for _, f := range t.Fields {
			sf := SchemaField{
				ID: f.ID.String(), Name: f.Name, Type: f.Type, Primary: f.IsPrimary,
				Required: f.Required, Unique: f.Unique, Description: f.Description,
				Default: f.DefaultValue, Options: f.Options,
			}
			sf.Options, sf.Hierarchy = splitHierarchy(f)
			st.Fields = append(st.Fields, sf)
		}
		for _, v := range t.Views {
			if v.Personal {
				continue
			}
			st.Views = append(st.Views, SchemaView{
				ID: v.ID.String(), Name: v.Name, Kind: v.Kind, Locked: v.Locked, Config: v.Config,
			})
		}
		s.Tables = append(s.Tables, st)
	}
	return s
}

// storageOf is the storage key of a table: nothing for an ordinary one.
func storageOf(t api.Table) *SchemaStorage {
	if t.Storage.Kind == "" || t.Storage.Kind == "standard" {
		return nil
	}
	name := func(id uuid.UUID) string {
		for _, f := range t.Fields {
			if f.ID == id {
				return f.Name
			}
		}
		return ""
	}
	st := &SchemaStorage{
		Kind: t.Storage.Kind, PartitionWidth: t.Storage.PartitionWidth, HistoryPerRecord: t.Storage.HistoryPerRecord,
		Dedupe: t.Storage.Dedupe, RetentionDays: t.Storage.RetentionDays,
	}
	if t.Storage.TimeFieldID != nil {
		st.TimeField = name(*t.Storage.TimeFieldID)
	}
	for _, id := range t.Storage.SeriesFieldIDs {
		st.SeriesFields = append(st.SeriesFields, name(id))
	}
	return st
}

// splitHierarchy moves the hierarchy option of a link field out of its
// options and into the field's own key.
func splitHierarchy(f api.Field) (any, bool) {
	if f.Type != "link" {
		return f.Options, false
	}
	m, ok := toMap(f.Options)
	if !ok || m == nil {
		return f.Options, false
	}
	h, _ := m["hierarchy"].(bool)
	delete(m, "hierarchy")
	return m, h
}
