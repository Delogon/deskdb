package fieldtypes

import (
	"bytes"
	"encoding/json"
	"github.com/google/uuid"
)

// RollupOptions uses the same stable references and target metadata as lookup.
type RollupOptions = LookupOptions

type rollupType struct{ lookupType }

func newRollupType() rollupType {
	t := newLookupType()
	t.base = newBase(Rollup, false)
	t.operators = nil
	return rollupType{t}
}

func (rollupType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	var cfg RollupOptions
	if err := decodeOptions(raw, &cfg); err != nil {
		return nil, err
	}
	if cfg.LinkFieldID == uuid.Nil || cfg.TargetFieldID == uuid.Nil {
		return nil, invalid("Choose a link and a target field.")
	}
	switch cfg.Mode {
	case "count", "sum", "average", "min", "max", "all", "any", "concat", "uniqueCount":
	default:
		return nil, invalid("Choose a rollup aggregation.")
	}
	cfg.TargetType, cfg.TargetOptions = "", nil
	return json.Marshal(cfg)
}

// resultType follows derived metadata, so compatibility also holds for chains.
func resultType(typ ID, options json.RawMessage) ID {
	for typ == Lookup || typ == Rollup {
		var cfg LookupOptions
		if json.Unmarshal(options, &cfg) != nil {
			return ""
		}
		if typ == Lookup {
			switch cfg.Mode {
			case "count":
				return Number
			case "join":
				return Text
			}
		} else {
			switch cfg.Mode {
			case "count", "uniqueCount", "sum", "average", "min", "max":
				return Number
			case "all", "any":
				return Checkbox
			case "concat":
				return Text
			}
		}
		typ, options = cfg.TargetType, cfg.TargetOptions
	}
	if typ == Formula {
		// A formula is aggregated as what it computes.
		result, _ := formulaResult(options)
		return result.ID()
	}
	return typ
}

func prepareRollup(cfg RollupOptions, self FieldRef, fields []FieldRef) (FieldRef, error) {
	target, err := prepareLookup(cfg, self, fields)
	if err != nil {
		return FieldRef{}, err
	}
	typ := resultType(target.Type, target.Options)
	switch cfg.Mode {
	case "sum", "average", "min", "max":
		if typ != Number && typ != Rating && typ != AutoNumber {
			return FieldRef{}, invalid("Choose a numeric target field for this aggregation.")
		}
	case "all", "any":
		if typ != Checkbox {
			return FieldRef{}, invalid("Choose a checkbox target field for this aggregation.")
		}
	}
	return target, nil
}

func (rollupType) Prepare(raw json.RawMessage, self FieldRef, fields []FieldRef) (json.RawMessage, error) {
	var cfg RollupOptions
	if err := decodeOptions(raw, &cfg); err != nil {
		return nil, err
	}
	target, err := prepareRollup(cfg, self, fields)
	if err != nil {
		return nil, err
	}
	cfg.TargetType, cfg.TargetOptions = target.Type, target.Options
	return json.Marshal(cfg)
}

func (rollupType) Revalidate(raw json.RawMessage, self FieldRef, _ uuid.UUID, fields []FieldRef) error {
	var cfg RollupOptions
	if err := decodeOptions(raw, &cfg); err != nil {
		return err
	}
	target, err := prepareRollup(cfg, self, fields)
	if err != nil {
		return err
	}
	if cfg.TargetType != target.Type || !bytes.Equal(cfg.TargetOptions, target.Options) {
		return invalid("The target field's type or options changed.")
	}
	return nil
}
