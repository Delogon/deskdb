// Package bigdata makes large tables for scale tests and measures what the
// server does with them.
//
// The generator creates a base through the normal services (the same calls
// the API makes: a base, tables, fields), and then fills the tables with
// PostgreSQL's COPY, which is the only way to get millions of records into a
// database in minutes. Four shapes exist, each deterministic from a seed:
//
//   - readings: time, device (a link), three numbers and a status, with late
//     and out-of-order rows (the time-series shape);
//   - orders: text, numbers, selects, dates and a link to customers (the
//     large standard table);
//   - organisation: a tree of nodes and a network of links between them (the
//     graph shape);
//   - articles: titles and long text in English and German (the shape for
//     search and for embeddings).
//
// The harness (Harness) then runs a fixed list of operations through the HTTP
// API of a running server and records median and 95th percentile times and
// the server's peak memory.
//
// Nothing here is linked into the release binary: only the development build
// of `deskdb` (cmd/deskdb/dev_seed_large.go, tag dev) and tests import it.
// docs/SCALE.md describes how to run it.
package bigdata

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/api"
)

// Shape names a kind of table to generate.
type Shape string

const (
	Readings     Shape = "readings"
	Orders       Shape = "orders"
	Organisation Shape = "organisation"
	Articles     Shape = "articles"
)

// Shapes lists every shape.
var Shapes = []Shape{Readings, Orders, Organisation, Articles}

// ParseShape reads a shape name.
func ParseShape(s string) (Shape, error) {
	for _, shape := range Shapes {
		if string(shape) == strings.ToLower(strings.TrimSpace(s)) {
			return shape, nil
		}
	}
	return "", fmt.Errorf("unknown shape %q (readings, orders, organisation or articles)", s)
}

// ManifestVersion is the layout of Manifest.
const ManifestVersion = 1

// Manifest says what a Seed made, and what the harness should do with it.
// It is written as JSON by `deskdb dev seed-large` and read by the harness.
type Manifest struct {
	Version     int       `json:"version"`
	Shape       Shape     `json:"shape"`
	Seed        int64     `json:"seed"`
	Records     int64     `json:"records"`
	Created     time.Time `json:"created"`
	WorkspaceID string    `json:"workspaceId"`
	BaseID      string    `json:"baseId"`
	// Account and Token are how the harness signs in: a personal access token
	// for the API, and the password for the admin operations (backup).
	Email    string `json:"email"`
	Password string `json:"password"`
	Token    string `json:"token"`
	// Tables lists every table the shape made. Main is the one the harness
	// measures.
	Tables []TableInfo `json:"tables"`
	Main   string      `json:"main"`
	Plan   Plan        `json:"plan"`
	// LoadSeconds is the time of the whole generation (schema, COPY, VACUUM
	// ANALYZE); RecordsPerSecond the speed of the COPY of the main table
	// (with its links, which go in at the same time).
	LoadSeconds      float64 `json:"loadSeconds"`
	RecordsPerSecond float64 `json:"recordsPerSecond"`
}

// TableInfo describes a generated table.
type TableInfo struct {
	Name    string `json:"name"`
	ID      string `json:"id"`
	Records int64  `json:"records"`
	Links   int64  `json:"links,omitempty"`
	// LoadSeconds is the time of the COPY of the table and its links.
	LoadSeconds      float64              `json:"loadSeconds"`
	RecordsPerSecond float64              `json:"recordsPerSecond"`
	Fields           map[string]FieldInfo `json:"fields"`
}

// FieldInfo is a field of a generated table.
type FieldInfo struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Options json.RawMessage `json:"options,omitempty"`
}

// Plan is what the harness runs for a shape: which sorts, filters and
// searches are interesting, what a new record looks like. The shape knows
// its data, so it knows which filter selects a few records and which selects
// many.
type Plan struct {
	Sorts   []SortPlan   `json:"sorts"`
	Filters []FilterPlan `json:"filters"`
	// Searches are texts to look for: Rare ones are in a few records, common
	// ones in many.
	Searches []SearchPlan `json:"searches"`
	// Group is the aggregate: group by these fields, sum those.
	GroupFields   []string `json:"groupFields"`
	SummaryFields []string `json:"summaryFields"`
	// Summary is the column summary of the footer of the grid.
	Summary []api.ColumnSummary `json:"summary"`
	// Insert is the values of the records the harness adds, keyed by field id;
	// Update is what it changes them to.
	Insert map[string]any `json:"insert"`
	Update map[string]any `json:"update"`
}

// SortPlan is a sort the harness lists the table by. Cursor is a cursor that
// continues in the middle of the table, made from the data when it was
// loaded, so that a deep page costs one request and not thousands.
type SortPlan struct {
	Name      string `json:"name"`
	FieldID   string `json:"fieldId"`
	Direction string `json:"direction"`
	Cursor    string `json:"cursor,omitempty"`
}

// FilterPlan is a filter. Selectivity is a rough share of the records it
// matches, for the reader of the report only.
type FilterPlan struct {
	Name        string     `json:"name"`
	Filter      api.Filter `json:"filter"`
	Selectivity string     `json:"selectivity"`
}

// SearchPlan is a text to search for.
type SearchPlan struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// MainTable returns the table the harness measures.
func (m *Manifest) MainTable() (TableInfo, bool) {
	for _, t := range m.Tables {
		if t.Name == m.Main {
			return t, true
		}
	}
	return TableInfo{}, false
}
