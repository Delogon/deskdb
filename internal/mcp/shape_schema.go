package mcp

// M7-D18: what the schema tool (M6-A16) may do with the data shapes of M7.
// It may create a time-series table and mark a hierarchy field, both
// additive. It cannot set retention, define summaries, enable search by
// meaning or convert a table, and says who can.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

const (
	refuseRetention = "Retention is not set through MCP: it deletes records for good and cannot be undone. " +
		"A person who has the schema and delete rights and is an admin of the base sets it in the app, in the settings of the time-series table. " +
		"Tell them which table and how many days you suggest."
	refuseSummary = "Summary tables are not defined through MCP. A person with the schema right defines one in the app, from a time-series table, " +
		"and DeskDB keeps it up to date. Until then deskdb_aggregate with a bucket answers the same question from the time series."
	refuseEmbedding = "Search by meaning is not switched on through MCP: it sends the text of a field to an AI provider, which costs money and " +
		"may involve personal data. A person with the schema right switches it on in the field's settings in the app, after the workspace has an AI provider."
	refuseConversion = "A table is not converted through MCP: converting it to a time series gives its records new ids and runs as a background job. " +
		"A person who has the schema and delete rights and is an admin of the base starts it in the app, from the table's menu."
)

// shapeRefusals are the arguments of the schema tools that do not exist
// because the thing is not done through MCP. A model that tries one is told
// what was refused, why and who can do it, instead of "unknown argument".
var shapeRefusals = map[string]string{
	"retention_days": refuseRetention, "retention": refuseRetention,
	"summary": refuseSummary, "summaries": refuseSummary, "summary_of": refuseSummary,
	"embedding": refuseEmbedding, "embeddings": refuseEmbedding, "searchable_by_meaning": refuseEmbedding,
	"convert": refuseConversion, "convert_to": refuseConversion,
}

// shapeRefusal returns the explanation for a refused argument, or "".
func shapeRefusal(err error) string {
	msg := err.Error()
	const mark = `unknown field "`
	i := strings.Index(msg, mark)
	if i < 0 {
		return ""
	}
	name, _, ok := strings.Cut(msg[i+len(mark):], `"`)
	if !ok {
		return ""
	}
	return shapeRefusals[name]
}

// storageSpec asks for the storage of a new table. Everything in it is fixed
// at creation, which is why creating is allowed and changing is not.
type storageSpec struct {
	Kind             string       `json:"kind" enum:"standard,time_series" desc:"standard (the default) or time_series: a table of readings that arrive over time (sensor values, events, prices). Its records are ordered and found by time, and it can hold hundreds of millions of them."`
	TimeField        string       `json:"time_field,omitempty" desc:"time_series only: name of the date and time field every reading has. It cannot be edited after a reading is written. Default 'Time'."`
	SeriesFields     []seriesSpec `json:"series_fields,omitempty" desc:"time_series only, at most 8: what a reading is a reading of, such as the device or the stock. Together with the time they identify a reading."`
	PartitionWidth   string       `json:"partition_width,omitempty" enum:"day,week,month,year" desc:"time_series only: how much time one partition covers. Default month; day for very dense data, year for sparse data."`
	Dedupe           bool         `json:"dedupe,omitempty" desc:"time_series only: keep one record per time (to the millisecond) and series, so that sending the same readings twice changes nothing."`
	HistoryPerRecord bool         `json:"history_per_record,omitempty" desc:"time_series only: keep the change history of each record. Off by default; writes through MCP keep history either way."`
}

// seriesSpec is one series field of a new time series.
type seriesSpec struct {
	Name        string   `json:"name" desc:"Name of the field."`
	Type        string   `json:"type" enum:"text,singleSelect,number,reference" desc:"text; singleSelect (with choices); number (whole numbers only); reference (with reference_to): points at one record of a standard table, such as the device."`
	Choices     []string `json:"choices,omitempty" desc:"singleSelect only: the names of the options."`
	ReferenceTo string   `json:"reference_to,omitempty" desc:"reference only: name or id of a standard table of the same base."`
}

// timeSeriesStorage turns the spec into what the tables service takes, or
// says what is wrong with it.
func (e *Env) timeSeriesStorage(ctx context.Context, base api.Base, s storageSpec, probs *problems) *api.NewTableStorage {
	if s.Kind != "time_series" {
		probs.add("storage.kind '%s' is not available: use 'time_series', or leave 'storage' out for an ordinary table.", s.Kind)
		return nil
	}
	out := &api.NewTableStorage{
		Kind: s.Kind, TimeFieldName: strings.TrimSpace(s.TimeField), PartitionWidth: s.PartitionWidth,
		HistoryPerRecord: s.HistoryPerRecord, Dedupe: s.Dedupe,
	}
	if len(s.SeriesFields) > 8 {
		probs.add("storage.series_fields: a time series has at most 8 series fields, there are %d.", len(s.SeriesFields))
	}
	names := map[string]bool{}
	if out.TimeFieldName == "" {
		names["time"] = true
	} else {
		names[strings.ToLower(out.TimeFieldName)] = true
	}
	for i, sf := range s.SeriesFields {
		where := at("storage.series_fields", i)
		name := strings.TrimSpace(sf.Name)
		if name == "" {
			probs.add("%s: 'name' is empty.", where)
			continue
		}
		if names[strings.ToLower(name)] {
			probs.add("%s: the name '%s' is already used in this table.", where, name)
		}
		names[strings.ToLower(name)] = true
		series := api.NewSeriesField{Name: name, Type: sf.Type}
		switch sf.Type {
		case "text", "number":
			if len(sf.Choices) > 0 || sf.ReferenceTo != "" {
				probs.add("%s, field '%s': 'choices' and 'reference_to' do not go with type %s.", where, name, sf.Type)
			}
		case "singleSelect":
			if len(sf.Choices) == 0 {
				probs.add("%s, field '%s': a singleSelect series field needs 'choices'.", where, name)
			}
			opts := make([]map[string]string, len(sf.Choices))
			for j, c := range sf.Choices {
				opts[j] = map[string]string{"name": c, "color": selectColors[j%len(selectColors)]}
			}
			series.Options = map[string]any{"options": opts}
		case "reference":
			t, err := e.findTable(ctx, base, sf.ReferenceTo)
			if err != nil {
				msg, _ := toolErrorText(err)
				probs.add("%s, field '%s': reference_to: %s A reference points at a standard table of the same base.", where, name, msg)
				continue
			}
			series.Options = map[string]any{"tableId": t.ID.String()}
		default:
			probs.add("%s, field '%s': a series field is text, singleSelect, number or reference, not '%s'.", where, name, sf.Type)
		}
		out.SeriesFields = append(out.SeriesFields, series)
	}
	return out
}

// createTimeSeries creates the table with its storage and then adds the
// other fields the agent asked for. A refusal of one of those fields is
// reported with what was made.
func (e *Env) createTimeSeries(ctx context.Context, base api.Base, name string, st *api.NewTableStorage, extra []tables.NewField, specs []fieldSpec) (Result, error) {
	created, err := e.Tables.CreateWithStorage(ctx, e.Actor, base.ID, name, st)
	if err != nil {
		return Result{}, err
	}
	out := createTableAnswer{TableID: created.ID, Table: created.Name, Base: base.Name}
	for _, f := range created.Fields {
		out.Fields = append(out.Fields, createdField{ID: f.ID, Name: f.Name, Type: f.Type, Primary: f.IsPrimary})
	}
	for i, nf := range extra {
		f, err := e.Tables.AddField(ctx, e.Actor, created.ID, nf)
		if err != nil {
			msg, ok := toolErrorText(err)
			if !ok {
				return Result{}, err
			}
			return Result{}, UserErrorf("The time-series table '%s' was created (its id is %s), but the field '%s' (%s) was refused: %s "+
				"The fields before it are in the table. deskdb_describe_base shows the table; deskdb_change_fields adds the rest.",
				created.Name, created.ID, specs[i].Name, at("fields", i), msg)
		}
		out.Fields = append(out.Fields, createdField{ID: f.ID, Name: f.Name, Type: f.Type})
	}
	out.Note = "The table is a time series: its records are readings found by time, with ids made from the time. Write readings with " +
		"deskdb_create_records (the time field is required; at most 100 per call). " + schemaNote
	return Object(out), nil
}

// markHierarchy sets the hierarchy option of a link field of the table to
// itself. Only turning it on is additive; the service checks that the links
// that exist hold one parent each and form no loop.
func (e *Env) markHierarchy(ctx context.Context, t tables.Table, f tables.Field) error {
	if f.Type != fieldtypes.Link {
		return UserErrorf("'%s' is a %s field: only a link field of the table to itself can be a hierarchy. "+
			"Add one with deskdb_change_fields: type link, link_to this table, hierarchy true.", f.Name, f.Type)
	}
	if fieldtypes.IsHierarchy(f.Options) {
		return nil
	}
	var o map[string]any
	if err := json.Unmarshal(f.Options, &o); err != nil {
		return UserErrorf("The link field '%s' has options that cannot be read.", f.Name)
	}
	if target, _ := o["targetTableId"].(string); target != t.ID.String() {
		return UserErrorf("A hierarchy links a table to itself, but '%s' links to another table. "+
			"Add a new link field with link_to '%s' and hierarchy true instead.", f.Name, t.Name)
	}
	o["hierarchy"] = true
	raw, _ := json.Marshal(o)
	_, err := e.Tables.UpdateField(ctx, e.Actor, f.ID, tables.FieldChanges{Options: raw})
	return err
}

// hierarchyOff is the answer to a request to remove a hierarchy.
const hierarchyOff = "A hierarchy is not removed through MCP: a person does that in the app, in the field's settings."
