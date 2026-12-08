package cli

// M7-D18: deskdb schema apply. It makes a base look like a schema file as far
// as that is additive: tables, fields (and time series storage) the file has
// and the base lacks, and the hierarchy mark of a link field. Everything else
// is listed, never done: what needs a person in the app (retention, summary
// tables, search by meaning, converting a table) and what differs but is not
// additive (renames, type changes, removals).

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/Delogon/deskdb/internal/api"
)

// Step is one thing apply does.
type Step struct {
	Op     string `json:"op" enum:"create-table,create-field,mark-hierarchy"`
	Table  string `json:"table"`
	Field  string `json:"field,omitempty"`
	Detail string `json:"detail,omitempty"`
}

func (s Step) String() string {
	switch s.Op {
	case "create-table":
		return "+ table " + s.Table + stepDetail(s.Detail)
	case "create-field":
		return "+ field " + s.Table + "." + s.Field + stepDetail(s.Detail)
	}
	return "~ hierarchy " + s.Table + "." + s.Field
}

func stepDetail(d string) string {
	if d == "" {
		return ""
	}
	return " (" + d + ")"
}

// Plan is what apply would do and what it leaves.
type Plan struct {
	Steps []Step `json:"steps"`
	// NeedsPerson lists what only a person does, in the app.
	NeedsPerson []string `json:"needsPerson"`
	// Differs lists differences that are not additive: apply changes none.
	Differs []string `json:"notApplied"`
}

// bindIDs gives the objects of a file the ids of the live objects they match
// by name, where the file's own id is not in the base: a file written by hand
// or pulled from another base then diffs and applies by name.
func bindIDs(file, live SchemaFile) SchemaFile {
	out := file
	out.Tables = make([]SchemaTable, len(file.Tables))
	liveByID := map[string]SchemaTable{}
	liveByName := map[string]SchemaTable{}
	for _, t := range live.Tables {
		liveByID[t.ID] = t
		liveByName[strings.ToLower(t.Name)] = t
	}
	for i, t := range file.Tables {
		lt, ok := liveByID[t.ID]
		if !ok {
			if lt, ok = liveByName[strings.ToLower(t.Name)]; ok {
				t.ID = lt.ID
			}
		}
		if ok {
			byID := map[string]bool{}
			byName := map[string]string{}
			for _, f := range lt.Fields {
				byID[f.ID] = true
				byName[strings.ToLower(f.Name)] = f.ID
			}
			fields := make([]SchemaField, len(t.Fields))
			copy(fields, t.Fields)
			for j, f := range fields {
				if !byID[f.ID] {
					if id, ok := byName[strings.ToLower(f.Name)]; ok {
						fields[j].ID = id
					}
				}
			}
			t.Fields = fields
		}
		out.Tables[i] = t
	}
	return out
}

// PlanApply works out what apply does for a file and a live base.
func PlanApply(file, live SchemaFile) Plan {
	file = bindIDs(file, live)
	p := Plan{Steps: []Step{}, NeedsPerson: []string{}, Differs: []string{}}
	liveTables := map[string]SchemaTable{}
	for _, t := range live.Tables {
		liveTables[t.ID] = t
	}
	for _, t := range file.Tables {
		lt, exists := liveTables[t.ID]
		if !exists {
			detail := ""
			if t.Storage != nil && t.Storage.Kind != "" && t.Storage.Kind != "standard" {
				detail = strings.ReplaceAll(t.Storage.Kind, "_", " ")
			}
			p.Steps = append(p.Steps, Step{Op: "create-table", Table: t.Name, Detail: detail})
			if t.Storage != nil {
				if t.Storage.Kind == "summary" {
					p.NeedsPerson = append(p.NeedsPerson, fmt.Sprintf("table %s is a summary of %s: a person defines summary tables in the app", t.Name, t.Storage.SummaryOf))
					p.Steps = p.Steps[:len(p.Steps)-1]
					continue
				}
				if t.Storage.RetentionDays != nil {
					p.NeedsPerson = append(p.NeedsPerson, fmt.Sprintf("table %s: retention of %d days (needs the schema and delete rights and the admin role of the base, in the app)", t.Name, *t.Storage.RetentionDays))
				}
			}
			liveFields := map[string]bool{}
			for _, f := range defaultFieldsOf(t) {
				liveFields[strings.ToLower(f)] = true
			}
			for _, f := range t.Fields {
				if liveFields[strings.ToLower(f.Name)] && (f.Primary || isStorageField(t, f.Name)) || startsWith(t, f) {
					continue
				}
				p.Steps = append(p.Steps, Step{Op: "create-field", Table: t.Name, Field: f.Name, Detail: f.Type})
				if f.Embedding {
					p.NeedsPerson = append(p.NeedsPerson, fmt.Sprintf("field %s.%s: searchable by meaning (the field's settings in the app, needs an AI provider)", t.Name, f.Name))
				}
			}
			continue
		}
		// Storage: only the intent a person confirms, never a conversion.
		ls, fs := storageOrStandard(lt.Storage), storageOrStandard(t.Storage)
		if ls.Kind != fs.Kind {
			p.NeedsPerson = append(p.NeedsPerson, fmt.Sprintf("table %s: storage %s -> %s is a conversion: a person with the schema and delete rights and the admin role of the base starts it in the app", t.Name, ls.Kind, fs.Kind))
		} else if intText(ls.RetentionDays) != intText(fs.RetentionDays) {
			p.NeedsPerson = append(p.NeedsPerson, fmt.Sprintf("table %s: retention %s -> %s days (needs the schema and delete rights and the admin role of the base, in the app)", t.Name, intText(ls.RetentionDays), intText(fs.RetentionDays)))
		}
		if fs.SummaryOf != "" && ls.SummaryOf == "" && fs.Kind == ls.Kind {
			p.NeedsPerson = append(p.NeedsPerson, fmt.Sprintf("table %s: summary of %s: a person defines summary tables in the app", t.Name, fs.SummaryOf))
		}
		liveFields := map[string]SchemaField{}
		for _, f := range lt.Fields {
			liveFields[f.ID] = f
		}
		for _, f := range t.Fields {
			lf, ok := liveFields[f.ID]
			switch {
			case !ok:
				p.Steps = append(p.Steps, Step{Op: "create-field", Table: t.Name, Field: f.Name, Detail: f.Type})
				if f.Embedding {
					p.NeedsPerson = append(p.NeedsPerson, fmt.Sprintf("field %s.%s: searchable by meaning (the field's settings in the app, needs an AI provider)", t.Name, f.Name))
				}
			default:
				if f.Hierarchy && !lf.Hierarchy && f.Type == "link" {
					p.Steps = append(p.Steps, Step{Op: "mark-hierarchy", Table: t.Name, Field: f.Name})
				}
				if f.Embedding && !lf.Embedding {
					p.NeedsPerson = append(p.NeedsPerson, fmt.Sprintf("field %s.%s: searchable by meaning (the field's settings in the app, needs an AI provider)", t.Name, f.Name))
				}
			}
		}
	}
	// What differs and is not additive. Hierarchy and embedding were handled
	// above, storage too; the rest is for a person.
	matched := map[string]bool{}
	for _, t := range file.Tables {
		if lt, ok := liveTables[t.ID]; ok {
			matched[lt.Name] = true
		}
	}
	for _, ch := range DiffSchema(live, file) {
		if ch.Op == "add" || ch.Object == "base" || ch.Object == "table" && ch.Op == "remove" || ch.Op == "reorder" {
			continue
		}
		if ch.Table != "" && !matched[ch.Table] || ch.Table == "" && ch.Object == "field" {
			continue
		}
		if ch.Op == "change" && ch.Object == "table" {
			continue
		}
		if ch.Op == "change" && ch.Object == "field" {
			detail := []string{}
			for _, d := range ch.Detail {
				if !strings.HasPrefix(d, "hierarchy ") && !strings.HasPrefix(d, "embedding ") {
					detail = append(detail, d)
				}
			}
			if len(detail) == 0 {
				continue
			}
			ch.Detail = detail
		}
		if ch.Op == "remove" {
			p.Differs = append(p.Differs, ch.String()+" (apply never removes anything)")
			continue
		}
		p.Differs = append(p.Differs, ch.String())
	}
	return p
}

func storageOrStandard(s *SchemaStorage) SchemaStorage {
	if s == nil {
		return SchemaStorage{Kind: "standard"}
	}
	st := *s
	if st.Kind == "" {
		st.Kind = "standard"
	}
	return st
}

// defaultFieldsOf are the fields a new table of the file's kind starts with
// that the file may keep as they are: its primary field, and for a time
// series the time and series fields.
func defaultFieldsOf(t SchemaTable) []string {
	var out []string
	for _, f := range t.Fields {
		if f.Primary {
			out = append(out, f.Name)
		}
	}
	if t.Storage != nil {
		out = append(out, t.Storage.TimeField)
		out = append(out, t.Storage.SeriesFields...)
		if t.Storage.Kind == "time_series" {
			out = append(out, "Value") // a new time series starts with this number field
		}
	}
	return out
}

// startsWith reports a field that a new ordinary table starts with and that
// has no options to differ in: the file's field of that name and type is the
// one the table already has.
func startsWith(t SchemaTable, f SchemaField) bool {
	if t.Storage != nil && t.Storage.Kind != "" && t.Storage.Kind != "standard" {
		return false
	}
	switch strings.ToLower(f.Name) + "/" + f.Type {
	case "notes/longText", "created/createdTime", "last modified/lastModifiedTime":
		return true
	}
	return false
}

func isStorageField(t SchemaTable, name string) bool {
	if t.Storage == nil {
		return false
	}
	if strings.EqualFold(t.Storage.TimeField, name) || t.Storage.Kind == "time_series" && strings.EqualFold(name, "Value") {
		return true
	}
	for _, s := range t.Storage.SeriesFields {
		if strings.EqualFold(s, name) {
			return true
		}
	}
	return false
}

func cmdSchemaApply(ctx context.Context, args []string, env Env) error {
	fs := newFlags("schema")
	asJSON := fs.Bool("json", false, "")
	dry := fs.Bool("dry-run", false, "")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return usagef("schema apply needs two arguments: the base and the schema file")
	}
	raw, err := os.ReadFile(pos[1])
	if err != nil {
		return err
	}
	file, err := ParseSchema(raw)
	if err != nil {
		return err
	}
	c, _, err := env.newClient()
	if err != nil {
		return err
	}
	base, err := c.resolveBase(ctx, pos[0])
	if err != nil {
		return err
	}
	live, err := c.pullSchema(ctx, base)
	if err != nil {
		return err
	}
	plan := PlanApply(file, live)
	var failures []string
	if !*dry {
		failures = c.applyPlan(ctx, base, file, live, plan)
	}
	if *asJSON {
		if err := printJSON(env.Stdout, map[string]any{"base": base.Name, "dryRun": *dry, "plan": plan, "failed": failures}); err != nil {
			return err
		}
	} else {
		printPlan(env, plan, *dry, failures)
	}
	if len(failures) > 0 {
		return fmt.Errorf("%d step(s) were refused by the server", len(failures))
	}
	return nil
}

func printPlan(env Env, p Plan, dry bool, failures []string) {
	out := env.Stdout
	head := "Applied:"
	if dry {
		head = "Would apply:"
	}
	if len(p.Steps) == 0 {
		_, _ = fmt.Fprintln(out, "Nothing to create: the base has every table and field of the file.")
	} else {
		_, _ = fmt.Fprintln(out, head)
		for _, s := range p.Steps {
			_, _ = fmt.Fprintln(out, "  "+s.String())
		}
	}
	if len(failures) > 0 {
		_, _ = fmt.Fprintln(out, "Refused by the server:")
		for _, f := range failures {
			_, _ = fmt.Fprintln(out, "  ! "+f)
		}
	}
	if len(p.NeedsPerson) > 0 {
		_, _ = fmt.Fprintln(out, "A person has to confirm these in the app (apply does not do them):")
		for _, s := range p.NeedsPerson {
			_, _ = fmt.Fprintln(out, "  - "+s)
		}
	}
	if len(p.Differs) > 0 {
		_, _ = fmt.Fprintln(out, "Differs, not applied (apply only adds):")
		for _, s := range p.Differs {
			_, _ = fmt.Fprintln(out, "  "+s)
		}
	}
}

// applyPlan carries out the steps. It makes the tables first (ordinary ones
// before time series, so that a reference has its target), then the fields
// of each table in one batch (POST /tables/{id}/schema-changes), which the
// server applies all or nothing. A refused table or batch is reported with
// each of its steps and does not stop the others.
func (c *Client) applyPlan(ctx context.Context, base api.Base, file, live SchemaFile, plan Plan) []string {
	var failures []string
	fail := func(s Step, err error) {
		failures = append(failures, fmt.Sprintf("%s: %v", strings.TrimSpace(s.String()), err))
	}
	file = bindIDs(file, live)
	// Ids of tables by file id and by lower-case name, for links and references.
	liveID := map[string]string{}
	for _, t := range live.Tables {
		liveID[strings.ToLower(t.Name)] = t.ID
	}
	fileName := map[string]string{}
	for _, t := range file.Tables {
		fileName[t.ID] = t.Name
	}
	tableOf := map[string]SchemaTable{}
	for _, t := range file.Tables {
		tableOf[strings.ToLower(t.Name)] = t
	}
	resolve := func(fileTableID string) string {
		if id, ok := liveID[strings.ToLower(fileName[fileTableID])]; ok {
			return id
		}
		return fileTableID
	}
	fieldsOptions := func(f SchemaField) any {
		m, ok := toMap(f.Options)
		if !ok || m == nil {
			m = map[string]any{}
		}
		switch f.Type {
		case "link":
			if id, ok := m["targetTableId"].(string); ok {
				m["targetTableId"] = resolve(id)
			}
			delete(m, "selfLink")
			if f.Hierarchy {
				m["hierarchy"] = true
			}
		case "reference":
			if id, ok := m["tableId"].(string); ok {
				m["tableId"] = resolve(id)
			}
		}
		if len(m) == 0 {
			return nil
		}
		return m
	}

	// One batch of field changes per table, in the order the steps name
	// the tables.
	type batch struct {
		tableID string
		steps   []Step
		changes []map[string]any
		adds    []map[string]any
	}
	var order []string
	batches := map[string]*batch{}
	batchOf := func(table string) *batch {
		key := strings.ToLower(table)
		b, ok := batches[key]
		if !ok {
			b = &batch{tableID: liveID[key]}
			batches[key] = b
			order = append(order, key)
		}
		return b
	}

	for _, series := range []bool{false, true} {
		for _, s := range plan.Steps {
			t, ok := tableOf[strings.ToLower(s.Table)]
			if s.Op != "create-table" || !ok {
				continue
			}
			if (t.Storage != nil && t.Storage.Kind == "time_series") != series {
				continue
			}
			body := map[string]any{"name": t.Name}
			if series {
				st := map[string]any{"kind": "time_series", "timeFieldName": t.Storage.TimeField, "partitionWidth": t.Storage.PartitionWidth,
					"historyPerRecord": t.Storage.HistoryPerRecord, "dedupe": t.Storage.Dedupe}
				var sf []map[string]any
				for _, name := range t.Storage.SeriesFields {
					for _, f := range t.Fields {
						if strings.EqualFold(f.Name, name) {
							entry := map[string]any{"name": f.Name, "type": f.Type}
							if o := fieldsOptions(f); o != nil {
								entry["options"] = o
							}
							sf = append(sf, entry)
						}
					}
				}
				st["seriesFields"] = sf
				body["storage"] = st
			}
			var made api.Table
			if err := c.JSON(ctx, http.MethodPost, "/bases/"+base.ID.String()+"/tables", nil, body, &made); err != nil {
				fail(s, err)
				continue
			}
			// The table starts with fields of its own: keep what the file
			// names, rename the primary field, drop the rest.
			keep := map[string]bool{}
			for _, f := range t.Fields {
				if isStorageField(t, f.Name) || startsWith(t, f) {
					keep[strings.ToLower(f.Name)] = true
				}
			}
			var prim SchemaField
			for _, f := range t.Fields {
				if f.Primary {
					prim = f
				}
			}
			liveID[strings.ToLower(t.Name)] = made.ID.String()
			for _, f := range made.Fields {
				switch {
				case f.IsPrimary && prim.Name != "" && !strings.EqualFold(f.Name, prim.Name):
					// The rename of the primary field goes with the table's batch.
					b := batchOf(t.Name)
					b.steps = append(b.steps, s)
					b.changes = append(b.changes, map[string]any{"fieldId": f.ID.String(), "name": prim.Name})
				case !f.IsPrimary && !keep[strings.ToLower(f.Name)]:
					_ = c.JSON(ctx, http.MethodDelete, "/fields/"+f.ID.String(), nil, nil, nil)
				}
			}
		}
	}
	// Fields, after every table exists: links may point at a new table, and
	// a hierarchy needs its own table.
	for _, s := range plan.Steps {
		t, ok := tableOf[strings.ToLower(s.Table)]
		if !ok || s.Op == "create-table" {
			continue
		}
		var field SchemaField
		for _, f := range t.Fields {
			if strings.EqualFold(f.Name, s.Field) {
				field = f
			}
		}
		b := batchOf(s.Table)
		switch s.Op {
		case "create-field":
			add := map[string]any{"name": field.Name, "type": field.Type, "required": field.Required, "unique": field.Unique, "description": field.Description}
			if o := fieldsOptions(field); o != nil {
				add["options"] = o
			}
			if field.Default != nil {
				add["defaultValue"] = field.Default
			}
			b.adds = append(b.adds, add)
		case "mark-hierarchy":
			// Only the hierarchy flag is added to the options the field has
			// now: the file's other options (such as what deleting a linked
			// record does) are not applied by this step.
			opts := map[string]any{}
			for _, lt := range live.Tables {
				for _, lf := range lt.Fields {
					if lf.ID == field.ID {
						if m, ok := toMap(lf.Options); ok && m != nil {
							opts = m
						}
					}
				}
			}
			opts["hierarchy"] = true
			b.changes = append(b.changes, map[string]any{"fieldId": field.ID, "options": opts})
		default:
			continue
		}
		b.steps = append(b.steps, s)
	}
	for _, key := range order {
		b := batches[key]
		if b.tableID == "" {
			b.tableID = liveID[key]
		}
		if b.tableID == "" { // the table was refused: its fields cannot be made
			for _, s := range b.steps {
				if s.Op != "create-table" {
					fail(s, fmt.Errorf("the table %s does not exist", s.Table))
				}
			}
			continue
		}
		body := map[string]any{}
		if len(b.changes) > 0 {
			body["changes"] = b.changes
		}
		if len(b.adds) > 0 {
			body["adds"] = b.adds
		}
		if err := c.JSON(ctx, http.MethodPost, "/tables/"+b.tableID+"/schema-changes", nil, body, nil); err != nil {
			for _, s := range b.steps {
				fail(s, err)
			}
		}
	}
	return failures
}
