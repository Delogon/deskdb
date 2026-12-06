package nl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// Limits that keep a prompt small however big the table is.
const (
	maxFields       = 150
	maxOptions      = 100
	maxDescription  = 200
	maxSampleChars  = 40
	samplesPerField = 5
	sampleRows      = 50
)

// load returns the table as the person may see it (a hidden field is not in
// it) and the AI client of the feature, or the problem that stops the feature:
// the table is not theirs, AI is off, not opted in, or over budget. No request
// has been made to the model yet.
func (s *Service) load(ctx context.Context, actor auth.Actor, tableID uuid.UUID, feature ai.Feature) (tables.Table, *ai.Client, error) {
	t, err := s.tables.Get(ctx, actor, tableID, authz.ActionRead)
	if err != nil {
		return tables.Table{}, nil, err
	}
	cl, err := s.ai.ForBase(ctx, actor, t.WorkspaceID, t.BaseID, feature)
	if err != nil {
		return tables.Table{}, nil, err
	}
	return t, cl, nil
}

// promptField is one field as the model sees it. Every string in it was
// written by a person of the workspace and is data.
type promptField struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Operators   []string `json:"operators,omitempty"`
	Options     []string `json:"options,omitempty"`
	Returns     string   `json:"returns,omitempty"`
	Description string   `json:"description,omitempty"`
	Samples     []string `json:"samples,omitempty"`

	field tables.Field
}

func clip(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n]) + "…"
}

// selectOptions lists the option names of a select field, and maps names
// (lower case) and ids to ids.
func selectOptions(f tables.Field) (names []string, byName map[string]string) {
	var o struct {
		Options []fieldtypes.SelectOption `json:"options"`
	}
	_ = json.Unmarshal(f.Options, &o)
	byName = map[string]string{}
	for _, opt := range o.Options {
		if len(names) < maxOptions {
			names = append(names, opt.Name)
		}
		byName[strings.ToLower(strings.TrimSpace(opt.Name))] = opt.ID
		byName[opt.ID] = opt.ID
	}
	return names, byName
}

// sampled reports whether example values may be taken from a field of this
// type: short scalars only.
func sampled(id fieldtypes.ID) bool {
	switch id {
	case fieldtypes.Text, fieldtypes.Email, fieldtypes.URL, fieldtypes.Phone,
		fieldtypes.Number, fieldtypes.Rating, fieldtypes.Date, fieldtypes.DateTime:
		return true
	}
	return false
}

// withSamples adds up to five example values to the fields of fs, when an
// admin switched samples on. The values are read as the person, through the
// records service, so a field the person may not see yields none; a field the
// AI layer refuses (personal data the workspace keeps from the provider) is
// left out (unless the workspace allows it and the person sees them in
// clear), and the returned client has been told which fields it draws from.
// The bool says whether samples are on.
func (s *Service) withSamples(ctx context.Context, actor auth.Actor, cl *ai.Client, t tables.Table, fs []*promptField) (*ai.Client, bool, error) {
	on, err := s.settings.Bool(ctx, KeySamples)
	if err != nil || !on {
		return cl, false, err
	}
	var ids []uuid.UUID
	index := map[uuid.UUID]int{}
	for i, f := range fs {
		if !sampled(f.field.Type) {
			continue
		}
		next, err := cl.WithFields(ctx, f.field.ID)
		if errors.Is(err, ai.ErrPersonalData) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		cl = next
		ids = append(ids, f.field.ID)
		index[f.field.ID] = i
	}
	if len(ids) == 0 {
		return cl, true, nil
	}
	page, err := s.records.Query(ctx, actor, t.ID, records.Query{FieldIDs: ids, Limit: sampleRows})
	if err != nil {
		return nil, false, err
	}
	// Where the workspace allows personal data for the provider, a personal
	// field's samples are sent as they are: redaction leaves them alone.
	var personal map[uuid.UUID]bool
	if cl.PersonalAllowed() {
		flagged, err := cl.PersonalOf(ctx, ids)
		if err != nil {
			return nil, false, err
		}
		personal = map[uuid.UUID]bool{}
		for _, id := range flagged {
			personal[id] = true
		}
	}
	var kept []string
	seen := map[uuid.UUID]map[string]bool{}
	for _, rec := range page.Records {
		for id, i := range index {
			text := sampleText(rec.Values[id.String()])
			if text == "" || seen[id][text] || len(fs[i].Samples) >= samplesPerField {
				continue
			}
			if seen[id] == nil {
				seen[id] = map[string]bool{}
			}
			seen[id][text] = true
			fs[i].Samples = append(fs[i].Samples, text)
			if personal[id] {
				kept = append(kept, text)
			}
		}
	}
	if len(kept) > 0 {
		cl = cl.KeepValues(kept...)
	}
	return cl, true, nil
}

func sampleText(v any) string {
	switch x := v.(type) {
	case string:
		return clip(x, maxSampleChars)
	case json.Number:
		return x.String()
	case float64, int, int64:
		return fmt.Sprint(x)
	}
	return ""
}

// samplesLine is what a call declares when samples are on.
const samplesLine = "up to five example values per field, from fields you may see; personal fields only where the workspace allows personal data for the AI provider"

// sendsLines says what a call of the feature sends, for Client.Describe and
// the notice the person reads before the first use.
func sendsLines(feature ai.Feature, samples bool) []string {
	lines := []string{"your sentence", "today's date"}
	switch feature {
	case ai.FeatureFormula:
		lines = append(lines, "the names and types of the table's fields and the descriptions you wrote for them",
			"the list of formula functions and how a formula is written")
	default:
		lines = append(lines, "the names and types of the table's fields, the options of select fields and the descriptions you wrote for them",
			"the filter operators each field offers")
	}
	if samples {
		return append(lines, samplesLine)
	}
	return append(lines, "no record values")
}

// declare adds sample values to fs when they are on, and tells the client
// what the call sends.
func (s *Service) declare(ctx context.Context, actor auth.Actor, feature ai.Feature, cl *ai.Client, t tables.Table, fs []*promptField) (*ai.Client, error) {
	cl, on, err := s.withSamples(ctx, actor, cl, t, fs)
	if err != nil {
		return nil, err
	}
	return cl.Sends(sendsLines(feature, on)...), nil
}

func (s *Service) today() string { return s.now().UTC().Format("2006-01-02 (Monday)") }
