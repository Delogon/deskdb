package fieldtypes

import (
	"encoding/json"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// Relations of a link field. A link always points from the table that has the
// field to the table its options name, and the two directions are not the
// same:
//
//   - RelationOneToMany: a record of this field's table links to many records
//     of the target table, and each target record belongs to at most one
//     record here. The field's own table is the "one" side: it holds the list,
//     and the database keeps every linked record in one list only.
//   - RelationManyToMany: a record here links to many targets, and a target
//     may be linked from many records here.
const (
	RelationOneToMany  = "oneToMany"
	RelationManyToMany = "manyToMany"
)

// What deleting a linked record does to the records that link to it.
const (
	// DeleteClearReference removes the link from the records that hold it, so
	// deleting a record never strands a reference.
	DeleteClearReference = "clearReference"
	// DeleteBlockDelete refuses the delete while another record links to the
	// record.
	DeleteBlockDelete = "blockDelete"
)

// MaxLinksPerRecord bounds the records one record may link to in one field.
const MaxLinksPerRecord = 1000

// linkType relates the records of two tables. It is the one type that stores
// no value of its own: the links live in deskdb.links, one row per edge, so a
// link keeps its order, is queryable from any PostgreSQL client, and can be
// enforced by the database.
type linkType struct{ base }

func newLinkType() linkType {
	// A link is neither sortable nor aggregatable, but its emptiness and the
	// records it names are filterable. records builds those predicates itself,
	// because one needs the record's id and not just a column.
	t := linkType{base: newBase(Link, false)}
	t.operators = append([]Operator{OpEq, OpNeq, OpIsEmpty, OpIsNotEmpty}, graphOperators...)
	return t
}

// Virtual reports that a link field has no column of its own.
func (linkType) Virtual() bool { return true }

// ColumnDefinition is empty: adding a link field changes no base table.
func (linkType) ColumnDefinition(json.RawMessage) string { return "" }

// ValidateOptions checks the configuration of a link: which table it points
// to, how many records may take part on each side, and what a delete of a
// linked record does. Whether the target table exists, is live and belongs to
// the same base is checked where the metadata is read.
func (linkType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	var given struct {
		TargetTableID  string `json:"targetTableId"`
		Relation       string `json:"relation"`
		DeleteBehavior string `json:"deleteBehavior"`
		Hierarchy      bool   `json:"hierarchy"`
	}
	if err := decodeOptions(raw, &given); err != nil {
		return nil, err
	}
	options := api.LinkFieldOptions{}
	id, err := uuid.Parse(strings.TrimSpace(given.TargetTableID))
	if err != nil || id == uuid.Nil {
		return nil, invalid("Choose the table whose records this field links to.")
	}
	options.TargetTableID = id
	options.Hierarchy = given.Hierarchy
	switch strings.TrimSpace(given.Relation) {
	case "", RelationManyToMany:
		options.Relation = RelationManyToMany
	case RelationOneToMany:
		options.Relation = RelationOneToMany
	default:
		return nil, invalid("A link is either one to many or many to many.")
	}
	switch strings.TrimSpace(given.DeleteBehavior) {
	case "", DeleteClearReference:
		options.DeleteBehavior = DeleteClearReference
	case DeleteBlockDelete:
		options.DeleteBehavior = DeleteBlockDelete
	default:
		return nil, invalid("Deleting a linked record either clears the reference or is blocked.")
	}
	return json.Marshal(options)
}

// Dependencies reports the table the link reads. The options were validated,
// so the target is a stable id; a self-link names the field's own table.
func (linkType) Dependencies(options json.RawMessage) (Dependencies, error) {
	var cfg api.LinkFieldOptions
	if err := decodeOptions(options, &cfg); err != nil {
		return Dependencies{}, err
	}
	return Dependencies{Tables: []uuid.UUID{cfg.TargetTableID}}, nil
}

// ValidateValue accepts the record ids to link to. The order is kept, an empty
// list clears the field, and the same record named twice is refused rather
// than silently merged.
func (linkType) ValidateValue(options json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	list, ok := linkIDList(value)
	if !ok {
		return nil, invalid("A link value is a list of record ids.")
	}
	ids := make([]string, 0, len(list))
	seen := make(map[uuid.UUID]bool, len(list))
	for _, entry := range list {
		text := strings.TrimSpace(entry)
		if text == "" {
			continue
		}
		id, err := uuid.Parse(text)
		if err != nil || id == uuid.Nil {
			return nil, invalid("A link names a record by its id.")
		}
		if seen[id] {
			return nil, invalid("A link cannot name the same record twice.")
		}
		seen[id] = true
		ids = append(ids, id.String())
	}
	if len(ids) == 0 {
		return nullJSON, nil
	}
	if len(ids) > MaxLinksPerRecord {
		return nil, invalid("A record can link to at most %d records in one field.", MaxLinksPerRecord)
	}
	if len(ids) > 1 && IsHierarchy(options) {
		return nil, invalid("A hierarchy field links to one record at most: the parent.")
	}
	return json.Marshal(ids)
}

// linkIDList reads a list of record ids, accepting a lone id as a list of one.
func linkIDList(value json.RawMessage) ([]string, bool) {
	var list []string
	if err := json.Unmarshal(value, &list); err == nil {
		return list, true
	}
	var single string
	if err := json.Unmarshal(value, &single); err == nil {
		return []string{single}, true
	}
	return nil, false
}

// Param refuses: a link is stored in deskdb.links, never as a value of the
// record's row. Every write path handles links before it gets here.
func (linkType) Param(json.RawMessage, json.RawMessage) (any, error) {
	return nil, invalid("A link is stored with its records, not as one of their values.")
}

// Decode turns stored ids into the canonical value of the field.
func (t linkType) Decode(options json.RawMessage, value any) (json.RawMessage, error) {
	switch raw := value.(type) {
	case nil:
		return nullJSON, nil
	case []byte:
		return t.ValidateValue(options, raw)
	case string:
		return t.ValidateValue(options, []byte(raw))
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		return t.ValidateValue(options, encoded)
	}
}

func (t linkType) SortParam(options, value json.RawMessage) (any, error) {
	return defaultSortParam(t, options, value)
}

// Filter refuses. A link predicate needs the record's own id, which a column
// expression cannot express; records builds these predicates itself.
func (linkType) Filter(*sqlbuilder.Builder, json.RawMessage, string, Operator, json.RawMessage) error {
	return invalid("A link field is filtered by the records it names.")
}
