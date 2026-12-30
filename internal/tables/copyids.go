package tables

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/formulas"
	"github.com/Delogon/deskdb/internal/kernel"
)

// CopyIDs says which identifiers a copy has in place of its source's. A
// duplication builds one and hands it to everything that copies a
// configuration naming fields by id, so that the copy's configurations name
// the copy's own fields.
//
// Two modules use it: the views module rewrites each copied view
// configuration, and the table module rewrites the options of each copied
// field. A field type whose options name other fields of the same table, as a
// lookup, rollup or formula will, is thereby served without further change:
// the walk reaches a field id wherever in the document it sits.
//
// Only identifiers in the maps are replaced. Everything else is left alone: a
// select option keeps its own id, and a link to another table of the base goes
// on naming that table. A copy that also needs new record ids, for the edges a
// link field stores between records, adds a Records map here and the callers
// hand the same value on.
type CopyIDs struct {
	// Fields maps each field of the source to the field of the copy.
	Fields map[uuid.UUID]uuid.UUID
	// Tables maps the source table to the copy. A reference a table holds to
	// itself, as a link from a table to its own records, becomes a reference to
	// the copy; a reference to any other table is not in the map and stays.
	Tables map[uuid.UUID]uuid.UUID
	// Records maps each record of a duplicated table to the record of its copy.
	// Portable imports use a separate record mapping for each target table.
	Records map[uuid.UUID]uuid.UUID
	// Views maps each shared view of a template to the view the import made.
	// The import of the views fills it; pages name views by id. Remap does
	// not use it: no field or view names a view.
	Views map[uuid.UUID]uuid.UUID
}

// Remap returns raw with every identifier in the maps replaced by its copy.
// The document keeps its shape and every other value, and a number is written
// again exactly as it was read. A document that names nothing in the maps is
// returned as it was, byte for byte.
func (ids CopyIDs) Remap(raw json.RawMessage) (json.RawMessage, error) {
	if fieldtypes.IsNull(raw) {
		return raw, nil
	}
	var document any
	if err := kernel.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("decode identifiers: %w", err)
	}
	remapped, changed := ids.value(document)
	if !changed {
		return raw, nil
	}
	out, err := json.Marshal(remapped)
	if err != nil {
		return nil, fmt.Errorf("encode identifiers: %w", err)
	}
	return out, nil
}

// value walks decoded JSON and reports whether it replaced anything.
func (ids CopyIDs) value(value any) (any, bool) {
	switch item := value.(type) {
	case map[string]any:
		// Keys are walked too: a configuration keys some things by field id,
		// as the column widths of a grid.
		out := make(map[string]any, len(item))
		changed := false
		for key, entry := range item {
			mappedKey, keyChanged := ids.string(key)
			mapped, valueChanged := ids.value(entry)
			changed = changed || keyChanged || valueChanged
			out[mappedKey] = mapped
		}
		return out, changed
	case []any:
		changed := false
		for i, entry := range item {
			mapped, itemChanged := ids.value(entry)
			item[i] = mapped
			changed = changed || itemChanged
		}
		return item, changed
	case string:
		return ids.string(item)
	default:
		return value, false
	}
}

// string replaces one identifier, and leaves every other string alone.
func (ids CopyIDs) string(s string) (string, bool) {
	id, err := uuid.Parse(s)
	if err != nil {
		return s, false
	}
	if mapped, ok := ids.Fields[id]; ok {
		return mapped.String(), true
	}
	if mapped, ok := ids.Tables[id]; ok {
		return mapped.String(), true
	}
	if mapped, ok := ids.Records[id]; ok {
		return mapped.String(), true
	}
	return s, false
}

// recordIDs lists the Records map as two parallel slices: the sources in
// id order, and the copy of each in its place.
func (ids CopyIDs) recordIDs() (sources, copies []uuid.UUID) {
	if len(ids.Records) == 0 {
		return nil, nil
	}
	sources = make([]uuid.UUID, 0, len(ids.Records))
	for id := range ids.Records {
		sources = append(sources, id)
	}
	slices.SortFunc(sources, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	copies = make([]uuid.UUID, len(sources))
	for i, id := range sources {
		copies[i] = ids.Records[id]
	}
	return sources, copies
}

// remapOptions returns the options of a field of table t as its copy has
// them: every identifier in the maps is replaced, and so are the field
// tokens inside a formula's text.
//
// A lookup or a rollup carries the options of its target field inside its
// own. When that target is a formula of the copied table, as it is behind a
// self-link, the formula text inside names copied fields too, and the copy
// would otherwise be left describing the source's.
func (ids CopyIDs) remapOptions(t Table, f Field) (json.RawMessage, error) {
	options, err := ids.Remap(f.Options)
	if err != nil {
		return nil, err
	}
	switch f.Type {
	case fieldtypes.Formula:
		return ids.RemapFormulaOptions(f.Options)
	case fieldtypes.Lookup, fieldtypes.Rollup:
		var cfg fieldtypes.LookupOptions
		if err := kernel.Unmarshal(f.Options, &cfg); err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(t.Fields, func(other Field) bool {
			return other.ID == cfg.TargetFieldID && other.Type == fieldtypes.Formula
		}) {
			return options, nil
		}
		embedded, err := ids.RemapFormulaOptions(cfg.TargetOptions)
		if err != nil {
			return nil, err
		}
		if err := kernel.Unmarshal(options, &cfg); err != nil {
			return nil, err
		}
		cfg.TargetOptions = embedded
		return json.Marshal(cfg)
	}
	return options, nil
}

// RemapFormulaOptions also rewrites canonical field references in the formula text.
func (ids CopyIDs) RemapFormulaOptions(raw json.RawMessage) (json.RawMessage, error) {
	mapped, err := ids.Remap(raw)
	if err != nil {
		return nil, err
	}
	var options map[string]json.RawMessage
	if err := json.Unmarshal(mapped, &options); err != nil {
		return nil, err
	}
	var source string
	if err := json.Unmarshal(options["formula"], &source); err != nil {
		return nil, err
	}
	rewritten, err := formulas.RemapReferences(source, ids.Fields)
	if err != nil {
		return nil, err
	}
	if rewritten == source {
		return mapped, nil
	}
	options["formula"], err = json.Marshal(rewritten)
	if err != nil {
		return nil, err
	}
	return json.Marshal(options)
}
