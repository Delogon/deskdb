package tables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/formulas"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
)

// This file is the portable template: a base as a document that another base
// is made from. The built-in starters of templates.go are fixed and trusted;
// a document comes from a client, so everything in it is checked before it
// becomes a base, and the whole import runs in the transaction that creates
// the base, so a refusal leaves nothing behind. The document and its policy,
// what it carries and what it never does, are documented in docs/TEMPLATES.md.

// Bounds of a template, checked before anything is written.
const (
	maxTemplateTables  = 200
	maxTemplateRecords = 50000
)

// ---------------------------------------------------------------- export

// ExportTemplate returns a base as a template document. It checks nothing
// about who asks: the caller serves a request and must be a member of the
// base's workspace itself. With includeRecords every table also carries its
// records, reduced to what a document may hold: the values users set, with
// links to records of the template, and no files, members or computed values.
//
// Everything is read in one snapshot, so the document shows the base as it
// was at one moment, not half of one change and half of the next.
func (s *Service) ExportTemplate(ctx context.Context, actor auth.Actor, baseID uuid.UUID, includeRecords bool) (api.Template, error) {
	// The transaction writes nothing, but it is not read-only: reading the
	// records of a table takes the table's shared schema lock, which a
	// read-only transaction may not take.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return api.Template{}, fmt.Errorf("tables: export: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var name, icon, color string
	if err := tx.QueryRow(ctx,
		`SELECT name, icon, color FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).
		Scan(&name, &icon, &color); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return api.Template{}, kernel.NotFound("base")
		}
		return api.Template{}, fmt.Errorf("tables: export: read base: %w", err)
	}
	doc := api.Template{
		Version: api.TemplateVersion, Name: name, Icon: icon, Color: color, IncludesRecords: includeRecords,
	}

	rows, err := tx.Query(ctx, `SELECT `+tableColumns+liveTable+`
		AND t.base_id = $1 ORDER BY t.ordinal, t.created_at, t.id`, baseID)
	if err != nil {
		return api.Template{}, fmt.Errorf("tables: export: read tables: %w", err)
	}
	live := []Table{}
	for rows.Next() {
		t, err := scanTable(rows)
		if err != nil {
			rows.Close()
			return api.Template{}, err
		}
		live = append(live, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return api.Template{}, fmt.Errorf("tables: export: read tables: %w", err)
	}

	for _, t := range live {
		if t.Fields, err = loadFields(ctx, tx, t.ID); err != nil {
			return api.Template{}, err
		}
		table, err := exportTable(ctx, tx, t)
		if err != nil {
			return api.Template{}, err
		}
		if includeRecords {
			if table.Records, err = s.exportRecords(ctx, tx, t); err != nil {
				return api.Template{}, err
			}
		}
		doc.Tables = append(doc.Tables, table)
	}
	if s.pages != nil {
		if doc.Pages, err = s.pages.ExportTx(ctx, tx, actor, baseID); err != nil {
			return api.Template{}, err
		}
	}
	return doc, nil
}

// exportTable turns a table with its fields into its document form, with the
// shared views of the table. A personal view belongs to one user, and a
// document names no user, so it is left out.
func exportTable(ctx context.Context, q db.Querier, t Table) (api.TemplateTable, error) {
	out := api.TemplateTable{ID: t.ID, Name: t.Name, PersonalData: t.PersonalData}
	if t.IsTimeSeries() { // M7-D07
		st := storageToAPI(t.Storage)
		out.Storage = &st
	}
	for _, f := range t.Fields {
		field := api.TemplateField{
			ID: f.ID, Name: f.Name, Type: string(f.Type), Options: f.Options,
			Description: f.Description, IsPrimary: f.IsPrimary, Required: f.Required, Unique: f.Unique,
			DefaultValue: f.DefaultValue, PersonalData: f.PersonalData, NotPersonal: f.NotPersonal,
		}
		// The default of a collaborator field names a member of the workspace.
		if f.Type == fieldtypes.Collaborator || fieldtypes.IsNull(field.DefaultValue) {
			field.DefaultValue = nil
		}
		if fieldtypes.IsNull(field.Options) {
			field.Options = nil
		}
		out.Fields = append(out.Fields, field)
	}

	views, err := q.Query(ctx, `
		SELECT id, name, kind, locked, config FROM deskdb.views
		WHERE table_id = $1 AND deleted_at IS NULL AND owner_user_id IS NULL
		ORDER BY ordinal, created_at, id`, t.ID)
	if err != nil {
		return api.TemplateTable{}, fmt.Errorf("tables: export: read views: %w", err)
	}
	defer views.Close()
	for views.Next() {
		var (
			id     uuid.UUID
			name   string
			kind   string
			locked bool
			config json.RawMessage
		)
		if err := views.Scan(&id, &name, &kind, &locked, &config); err != nil {
			return api.TemplateTable{}, fmt.Errorf("tables: export: read views: %w", err)
		}
		portable, err := portableConfig(t, config)
		if err != nil {
			return api.TemplateTable{}, err
		}
		out.Views = append(out.Views, api.TemplateView{ID: id, Name: name, Kind: kind, Locked: locked, Config: portable})
	}
	if err := views.Err(); err != nil {
		return api.TemplateTable{}, fmt.Errorf("tables: export: read views: %w", err)
	}
	return out, nil
}

// exportRecords reads the records of a table in the form a document holds.
func (s *Service) exportRecords(ctx context.Context, tx pgx.Tx, t Table) ([]api.TemplateRecord, error) {
	if s.records == nil {
		return nil, fmt.Errorf("tables: export: records are not configured")
	}
	rows, err := s.records.RowsTx(ctx, tx, t)
	if err != nil {
		return nil, err
	}
	out := make([]api.TemplateRecord, 0, len(rows))
	for _, r := range rows {
		values := make(map[string]json.RawMessage, len(r.Values))
		for key, value := range r.Values {
			id, err := uuid.Parse(key)
			if err != nil {
				continue
			}
			f, ok := t.Field(id)
			if !ok || !s.portableValue(f) {
				continue
			}
			raw, err := json.Marshal(value)
			if err != nil {
				return nil, fmt.Errorf("tables: export: encode a value of %q: %w", f.Name, err)
			}
			values[key] = raw
		}
		out = append(out, api.TemplateRecord{ID: r.ID, Values: values})
	}
	return out, nil
}

// portableValue reports whether a value of the field may be in a document:
// one a user set, as opposed to one the server derives, one that is a file,
// or one that names a member of the workspace. A link is portable, because
// the records it names are in the template too.
func (s *Service) portableValue(f Field) bool {
	typ, known := s.types.Get(f.Type)
	return known && portableType(typ)
}

// portableConfig removes from a view configuration what names members of the
// workspace: the filter clauses, and the colour rules, that compare a
// collaborator field with a user. Everything else stays as it was stored.
func portableConfig(t Table, raw json.RawMessage) (json.RawMessage, error) {
	if fieldtypes.IsNull(raw) {
		return nil, nil
	}
	var doc map[string]any
	if err := kernel.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("tables: export: read a view configuration: %w", err)
	}
	isMember := func(value any) bool {
		text, _ := value.(string)
		id, err := uuid.Parse(text)
		if err != nil {
			return false
		}
		f, ok := t.Field(id)
		return ok && f.Type == fieldtypes.Collaborator
	}
	changed := false
	if filter, ok := doc["filter"]; ok {
		kept, drop, altered := portableFilter(isMember, filter)
		changed = changed || drop || altered
		if drop {
			delete(doc, "filter")
		} else {
			doc["filter"] = kept
		}
	}
	if rules, ok := doc["colorRules"].([]any); ok {
		kept := make([]any, 0, len(rules))
		for _, rule := range rules {
			item, ok := rule.(map[string]any)
			if !ok {
				kept = append(kept, rule)
				continue
			}
			if isMember(item["fieldId"]) {
				changed = true
				continue
			}
			if filter, ok := item["filter"]; ok {
				stripped, drop, altered := portableFilter(isMember, filter)
				if drop {
					changed = true
					continue
				}
				changed = changed || altered
				item["filter"] = stripped
			}
			kept = append(kept, item)
		}
		doc["colorRules"] = kept
	}
	if !changed {
		return raw, nil
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("tables: export: write a view configuration: %w", err)
	}
	return out, nil
}

// portableFilter walks a filter tree and returns it without the leaves that
// name a member. drop is true when nothing of it is left, and altered when
// something was taken out below it. A tree that names no member is returned
// as it was.
func portableFilter(isMember func(any) bool, node any) (out any, drop, altered bool) {
	item, ok := node.(map[string]any)
	if !ok {
		return node, false, false
	}
	if args, ok := item["args"].([]any); ok {
		kept := make([]any, 0, len(args))
		for _, arg := range args {
			child, childDrop, childAltered := portableFilter(isMember, arg)
			altered = altered || childDrop || childAltered
			if !childDrop {
				kept = append(kept, child)
			}
		}
		if len(kept) == 0 {
			return nil, true, true
		}
		if !altered {
			return item, false, false
		}
		// The caller's tree is left as it was: a copy carries the clauses
		// that stay.
		copied := make(map[string]any, len(item))
		for key, value := range item {
			copied[key] = value
		}
		copied["args"] = kept
		return copied, false, true
	}
	if isMember(item["fieldId"]) {
		return nil, true, true
	}
	return item, false, false
}

// ---------------------------------------------------------------- import

// plannedField is a field of a template with what the import prepared for it.
type plannedField struct {
	def     api.TemplateField
	typ     fieldtypes.Type
	options json.RawMessage
	// reads names the fields that read others and have to be stored before
	// this one, as positions in the template's order of such fields.
	reads []int
}

// plannedTable is a table of a template with its fields split into those the
// import creates with the table and those that read a field or a table.
type plannedTable struct {
	def    api.TemplateTable
	fields []plannedField
	// plain are the positions of the fields that read nothing.
	plain []int
	// created is the table once it exists.
	created Table
	// inputs hold the validated record references for this table, using the
	// IDs allocated for the import.
	inputs []api.RecordInput
}

// plannedNode names one field by table and position.
type plannedNode struct {
	table, field int
}

// templatePlan is a checked template with the identifiers the import gives
// its tables, fields and records, and the order to create the fields in.
type templatePlan struct {
	ids    CopyIDs
	tables []plannedTable
	// order lists the fields that read others, each after everything it reads.
	order []plannedNode
	// records has the new record ids by table, and links the same by the link
	// field whose target the records are in. Both are keyed by the template's
	// ids and empty when the import takes no records.
	records, links map[uuid.UUID]map[uuid.UUID]uuid.UUID
}

// ImportTemplateTx installs a template in the transaction that creates its
// base. The caller has checked access to the workspace and written the base
// row and its schema; seed names them.
//
// The document is checked as a whole before anything is written: every
// identifier, every type and option, and every reference a field makes to
// another. Then the tables are created with the fields that read nothing, the
// fields that read others follow in the order of what they read, so a lookup
// meets its link and a formula meets the fields it computes from, and the
// views, the pages and, with includeRecords, the records come last. The field types and
// the views check themselves again as they are stored, and the database
// checks the rest; any refusal rolls back the whole base.
//
// Everything gets a fresh identifier. CopyIDs maps table and field references,
// and each table has its own mapping for record references.
//
// It returns how many records it stored.
func (s *Service) ImportTemplateTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, seed bases.TableSeed, doc api.Template, includeRecords bool) (int, error) {
	plan, err := s.planTemplate(doc, includeRecords)
	if err != nil {
		return 0, err
	}

	for i := range plan.tables {
		table := &plan.tables[i]
		initial := make([]NewField, 0, len(table.plain))
		for _, index := range table.plain {
			f := &table.fields[index]
			if f.typ.ID() == fieldtypes.Reference {
				// It names another table, which may come later (M7-D07).
				continue
			}
			options, err := plan.ids.Remap(f.options)
			if err != nil {
				return 0, fmt.Errorf("tables: import: options of %q: %w", f.def.Name, err)
			}
			initial = append(initial, plan.newField(f, options))
		}
		storage, err := remapStorage(storageFromAPI(table.def.Storage), plan.ids.Fields)
		if err != nil {
			return 0, fmt.Errorf("tables: import: table %q: %w", table.def.Name, err)
		}
		table.created, err = s.createTableTx(ctx, tx, plan.ids.Tables[table.def.ID], seed.BaseID, seed.WorkspaceID, seed.SchemaName,
			table.def.Name, initial, false, storage)
		if err != nil {
			return 0, fmt.Errorf("tables: import: table %q: %w", table.def.Name, err)
		}
		if table.def.PersonalData {
			if _, err := tx.Exec(ctx, `UPDATE deskdb.tables SET personal_data = true WHERE id = $1`, table.created.ID); err != nil {
				return 0, fmt.Errorf("tables: import: mark table %q: %w", table.def.Name, err)
			}
			table.created.PersonalData = true
		}
	}

	// M7-D07: the reference fields, once every table exists.
	for i := range plan.tables {
		table := &plan.tables[i]
		for _, index := range table.plain {
			f := &table.fields[index]
			if f.typ.ID() != fieldtypes.Reference {
				continue
			}
			options, err := plan.ids.Remap(f.options)
			if err != nil {
				return 0, fmt.Errorf("tables: import: options of %q: %w", f.def.Name, err)
			}
			if table.created.Fields, err = s.addFieldTx(ctx, tx, table.created, table.created.Fields, plan.newField(f, options)); err != nil {
				return 0, fmt.Errorf("tables: import: field %q in %q: %w", f.def.Name, table.def.Name, err)
			}
		}
	}

	for _, node := range plan.order {
		table := &plan.tables[node.table]
		f := &table.fields[node.field]
		options, err := plan.ids.Remap(f.options)
		if f.typ.ID() == fieldtypes.Formula {
			options, err = plan.ids.RemapFormulaOptions(f.options)
		}
		if err != nil {
			return 0, fmt.Errorf("tables: import: options of %q in %q: %w", f.def.Name, table.def.Name, err)
		}
		table.created.Fields, err = s.addFieldTx(ctx, tx, table.created, table.created.Fields, plan.newField(f, options))
		if err != nil {
			return 0, fmt.Errorf("tables: import: field %q in %q: %w", f.def.Name, table.def.Name, err)
		}
	}

	// The fields were stored out of order; the template's order is the one
	// the table shows.
	for i := range plan.tables {
		table := &plan.tables[i]
		for index, f := range table.fields {
			if _, err := tx.Exec(ctx, `UPDATE deskdb.fields SET ordinal = $2 WHERE id = $1`,
				plan.ids.Fields[f.def.ID], index); err != nil {
				return 0, fmt.Errorf("tables: import: order the fields of %q: %w", table.def.Name, err)
			}
		}
		if table.created.Fields, err = loadFields(ctx, tx, table.created.ID); err != nil {
			return 0, err
		}
		pending, err := storagePending(ctx, tx, table.created)
		if err != nil {
			return 0, err
		}
		if pending { // M7-D07
			if err := s.finishTimeSeriesTx(ctx, tx, table.created); err != nil {
				return 0, fmt.Errorf("tables: import: table %q: %w", table.def.Name, err)
			}
			if table.created.Fields, err = loadFields(ctx, tx, table.created.ID); err != nil {
				return 0, err
			}
		}
		if s.views != nil {
			if err := s.views.ImportTx(ctx, tx, table.created, table.def.Views, plan.ids); err != nil {
				return 0, err
			}
		}
	}
	if s.pages != nil {
		if err := s.pages.ImportTx(ctx, tx, actor, seed, doc.Pages, PageIDs{CopyIDs: plan.ids, Records: plan.records, Links: plan.links}); err != nil {
			return 0, err
		}
	}
	if !includeRecords {
		return 0, nil
	}
	var batches []RecordBatch
	for _, table := range plan.tables {
		if len(table.inputs) > 0 {
			batches = append(batches, RecordBatch{Table: table.created, Inputs: table.inputs})
		}
	}
	if len(batches) == 0 {
		return 0, nil
	}
	// The records of a template are one change (M6-A02).
	ctx, _ = history.EnsureChange(history.WithSource(ctx, history.SourceImport), history.KindImport, batches[0].Table.ID)
	return s.records.CreateBatchesTx(ctx, tx, actor, batches)
}

// newField is what addFieldTx receives for a planned field. The default of a
// collaborator field is dropped: it names a member, and a member of the
// workspace that exported is nobody in the one that imports.
func (plan templatePlan) newField(f *plannedField, options json.RawMessage) NewField {
	defaultValue := f.def.DefaultValue
	if f.typ.ID() == fieldtypes.Collaborator {
		defaultValue = nil
	}
	return NewField{
		ID: plan.ids.Fields[f.def.ID], Name: f.def.Name, Description: f.def.Description, Type: f.typ.ID(),
		Options: options, IsPrimary: f.def.IsPrimary, Required: f.def.Required, Unique: f.def.Unique,
		DefaultValue: defaultValue, PersonalData: f.def.PersonalData, NotPersonal: f.def.NotPersonal,
	}
}

// planTemplate checks a document and prepares everything the import needs:
// the fresh identifiers, the validated options, and the creation order.
func (s *Service) planTemplate(doc api.Template, includeRecords bool) (templatePlan, error) {
	plan := templatePlan{ids: CopyIDs{
		Fields: map[uuid.UUID]uuid.UUID{}, Tables: map[uuid.UUID]uuid.UUID{}, Views: map[uuid.UUID]uuid.UUID{},
	}, records: map[uuid.UUID]map[uuid.UUID]uuid.UUID{}, links: map[uuid.UUID]map[uuid.UUID]uuid.UUID{}}
	if doc.Version != api.TemplateVersion {
		return plan, kernel.Invalid(fmt.Sprintf(
			"The template is of version %d, and this server reads version %d.", doc.Version, api.TemplateVersion))
	}
	if len(doc.Tables) == 0 {
		return plan, kernel.Invalid("The template has no tables.")
	}
	if len(doc.Tables) > maxTemplateTables {
		return plan, kernel.Invalid(fmt.Sprintf("A template can have at most %d tables.", maxTemplateTables))
	}

	// Every identifier is checked and replaced before anything is read from
	// the document, so a reference can only be to something in the document.
	tableIndex := make(map[uuid.UUID]int, len(doc.Tables))
	plan.tables = make([]plannedTable, len(doc.Tables))
	for i := range doc.Tables {
		def := &doc.Tables[i]
		table := &plan.tables[i]
		if def.ID == uuid.Nil {
			return plan, kernel.Invalid(fmt.Sprintf("Table %d has no identifier.", i+1))
		}
		if _, taken := plan.ids.Tables[def.ID]; taken {
			return plan, kernel.Invalid("Two tables in the template have the same identifier.")
		}
		name, err := naming.Clean(def.Name)
		if err != nil {
			return plan, fmt.Errorf("Table %d: %w", i+1, err)
		}
		def.Name = name
		plan.ids.Tables[def.ID] = kernel.NewID()
		tableIndex[def.ID] = i
		table.def = *def

		if len(def.Fields) == 0 {
			return plan, kernel.Invalid(fmt.Sprintf("The table %q has no fields.", def.Name))
		}
		if len(def.Fields) > maxFields {
			return plan, kernel.Invalid(fmt.Sprintf("The table %q has more than %d fields.", def.Name, maxFields))
		}
		names := make(map[string]bool, len(def.Fields))
		for j := range def.Fields {
			fd := &def.Fields[j]
			if fd.ID == uuid.Nil {
				return plan, kernel.Invalid(fmt.Sprintf("A field in %q has no identifier.", def.Name))
			}
			if _, taken := plan.ids.Fields[fd.ID]; taken {
				return plan, kernel.Invalid("Two fields in the template have the same identifier.")
			}
			if _, taken := plan.ids.Tables[fd.ID]; taken {
				return plan, kernel.Invalid("A field and a table in the template have the same identifier.")
			}
			fieldName, err := naming.Clean(fd.Name)
			if err != nil {
				return plan, fmt.Errorf("a field in %q: %w", def.Name, err)
			}
			if names[strings.ToLower(fieldName)] {
				return plan, kernel.Invalid(fmt.Sprintf("Two fields in %q have the same name %q.", def.Name, fieldName))
			}
			names[strings.ToLower(fieldName)] = true
			fd.Name = fieldName
			typ, known := s.types.Get(fieldtypes.ID(fd.Type))
			if !known {
				return plan, kernel.Invalid(fmt.Sprintf("The field %q in %q is of an unknown type %q.", fieldName, def.Name, fd.Type))
			}
			options, err := typ.ValidateOptions(fd.Options)
			if err != nil {
				return plan, fmt.Errorf("the options of %q in %q: %w", fieldName, def.Name, err)
			}
			plan.ids.Fields[fd.ID] = kernel.NewID()
			table.fields = append(table.fields, plannedField{def: *fd, typ: typ, options: options})
		}
	}

	// Which fields read others, and what each of them reads.
	var nodes []plannedNode
	nodeIndex := map[plannedNode]int{}
	for i := range plan.tables {
		table := &plan.tables[i]
		for j := range table.fields {
			if _, computed := table.fields[j].typ.(fieldtypes.Dependent); !computed {
				table.plain = append(table.plain, j)
				continue
			}
			nodeIndex[plannedNode{table: i, field: j}] = len(nodes)
			nodes = append(nodes, plannedNode{table: i, field: j})
		}
	}
	for _, node := range nodes {
		f := &plan.tables[node.table].fields[node.field]
		reads, err := s.templateReads(plan.tables, node.table, node.field, tableIndex)
		if err != nil {
			return plan, err
		}
		for _, read := range reads {
			f.reads = append(f.reads, nodeIndex[read])
		}
	}
	var err error
	if plan.order, err = orderTemplate(plan.tables, nodes); err != nil {
		return plan, err
	}

	if includeRecords {
		if err := planRecords(&plan, tableIndex); err != nil {
			return plan, err
		}
	}
	return plan, nil
}

// templateReads lists the fields that read others and have to be stored
// before the field at ti, fi can be. A link reads a table, which exists once
// the tables are made, so it reads no field. A lookup or rollup reads its
// link, and names a field of the table that link points at. A formula reads
// the fields its references name, which are all in its own table. Anything a
// reference names that the template does not have is refused here, before a
// field of the base exists.
func (s *Service) templateReads(plan []plannedTable, ti, fi int, tableIndex map[uuid.UUID]int) ([]plannedNode, error) {
	table := &plan[ti]
	f := &table.fields[fi]
	var reads []plannedNode
	// add notes a field this one reads, when that field reads others itself.
	add := func(node plannedNode) {
		if _, computed := plan[node.table].fields[node.field].typ.(fieldtypes.Dependent); computed {
			reads = append(reads, node)
		}
	}
	switch f.typ.ID() {
	case fieldtypes.Link:
		var cfg api.LinkFieldOptions
		if err := kernel.Unmarshal(f.options, &cfg); err != nil {
			return nil, kernel.Invalid("The link options are not valid.")
		}
		if _, ok := tableIndex[cfg.TargetTableID]; !ok {
			return nil, kernel.Invalid(fmt.Sprintf("The link %q in %q points at a table that is not in the template.", f.def.Name, table.def.Name))
		}
	case fieldtypes.Lookup, fieldtypes.Rollup:
		var cfg fieldtypes.LookupOptions
		if err := kernel.Unmarshal(f.options, &cfg); err != nil {
			return nil, kernel.Invalid("The options are not valid.")
		}
		link, ok := fieldIn(table, cfg.LinkFieldID)
		if !ok || table.fields[link].typ.ID() != fieldtypes.Link {
			return nil, kernel.Invalid(fmt.Sprintf(
				"The field %q in %q reads a link that is not a link field of the same table.", f.def.Name, table.def.Name))
		}
		var linkOptions api.LinkFieldOptions
		_ = kernel.Unmarshal(table.fields[link].options, &linkOptions)
		target, ok := tableIndex[linkOptions.TargetTableID]
		if !ok {
			return nil, kernel.Invalid(fmt.Sprintf("The link %q in %q points at a table that is not in the template.",
				table.fields[link].def.Name, table.def.Name))
		}
		position, ok := fieldIn(&plan[target], cfg.TargetFieldID)
		if !ok {
			return nil, kernel.Invalid(fmt.Sprintf(
				"The field %q in %q reads a field that is not in the table its link points at.", f.def.Name, table.def.Name))
		}
		reads = append(reads, plannedNode{table: ti, field: link})
		add(plannedNode{table: target, field: position})
	case fieldtypes.Formula:
		var cfg fieldtypes.FormulaOptions
		if err := kernel.Unmarshal(f.options, &cfg); err != nil {
			return nil, kernel.Invalid("The formula options are not valid.")
		}
		references, err := formulas.References(cfg.Formula)
		if err != nil {
			return nil, kernel.Invalid(err.Error())
		}
		for _, ref := range references {
			position, ok := resolveReference(table, ref)
			if !ok {
				return nil, kernel.Invalid(fmt.Sprintf(
					"The formula %q in %q references a field that the table does not have.", f.def.Name, table.def.Name))
			}
			if position == fi {
				return nil, kernel.Invalid(fmt.Sprintf("%q cannot depend on itself.", f.def.Name))
			}
			add(plannedNode{table: ti, field: position})
		}
	}
	return reads, nil
}

// fieldIn finds a field of a table by the identifier the document has for it.
func fieldIn(table *plannedTable, id uuid.UUID) (int, bool) {
	for i := range table.fields {
		if table.fields[i].def.ID == id {
			return i, true
		}
	}
	return 0, false
}

// resolveReference finds the field a formula reference names, by identifier
// or, as the formula compiler does, by name.
func resolveReference(table *plannedTable, ref string) (int, bool) {
	for i := range table.fields {
		if strings.EqualFold(table.fields[i].def.Name, ref) || table.fields[i].def.ID.String() == ref {
			return i, true
		}
	}
	return 0, false
}

// orderTemplate puts the fields that read others in an order in which each
// comes after everything it reads, keeping the template's order wherever
// that is possible. Fields that read each other in a loop cannot be stored
// at all, and are refused.
func orderTemplate(plan []plannedTable, nodes []plannedNode) ([]plannedNode, error) {
	remaining := make([]int, len(nodes))
	readers := make([][]int, len(nodes))
	for i, node := range nodes {
		for _, read := range plan[node.table].fields[node.field].reads {
			remaining[i]++
			readers[read] = append(readers[read], i)
		}
	}
	ready := []int{}
	for i, count := range remaining {
		if count == 0 {
			ready = append(ready, i)
		}
	}
	order := make([]plannedNode, 0, len(nodes))
	for len(ready) > 0 {
		next := ready[0]
		ready = ready[1:]
		order = append(order, nodes[next])
		for _, reader := range readers[next] {
			remaining[reader]--
			if remaining[reader] == 0 {
				at := sort.SearchInts(ready, reader)
				ready = slices.Insert(ready, at, reader)
			}
		}
	}
	if len(order) != len(nodes) {
		for i, node := range nodes {
			if remaining[i] > 0 {
				f := plan[node.table].fields[node.field]
				return nil, kernel.Invalid(fmt.Sprintf("%q in %q would depend on itself.", f.def.Name, plan[node.table].def.Name))
			}
		}
	}
	return order, nil
}

// planRecords checks the records the import carries and gives each a fresh
// identifier. A record may only hold values a document may hold, for fields
// of its own table, and a link may only name records of the table it points
// at, as they are in the template.
func planRecords(plan *templatePlan, tableIndex map[uuid.UUID]int) error {
	total := 0
	recordIDs := make([]map[uuid.UUID]uuid.UUID, len(plan.tables))
	for i, table := range plan.tables {
		if len(table.def.Records) == 0 {
			continue
		}
		ids := make(map[uuid.UUID]uuid.UUID, len(table.def.Records))
		// Increasing IDs keep the template's record order.
		fresh := kernel.NewIDs(len(table.def.Records))
		for j, record := range table.def.Records {
			if record.ID == uuid.Nil {
				return kernel.Invalid(fmt.Sprintf("A record in %q has no identifier.", table.def.Name))
			}
			if _, taken := ids[record.ID]; taken {
				return kernel.Invalid(fmt.Sprintf("Two records in %q have the same identifier.", table.def.Name))
			}
			ids[record.ID] = fresh[j]
		}
		recordIDs[i] = ids
		plan.records[table.def.ID] = ids
		total += len(ids)
	}
	if total > maxTemplateRecords {
		return kernel.Invalid(fmt.Sprintf("A template can carry at most %d records.", maxTemplateRecords))
	}
	for i := range plan.tables {
		table := &plan.tables[i]
		linkTargets := make(map[uuid.UUID]map[uuid.UUID]uuid.UUID)
		for _, f := range table.fields {
			if f.typ.ID() != fieldtypes.Link {
				continue
			}
			var cfg api.LinkFieldOptions
			_ = kernel.Unmarshal(f.options, &cfg) // templateReads validated the target.
			linkTargets[f.def.ID] = recordIDs[tableIndex[cfg.TargetTableID]]
			plan.links[f.def.ID] = linkTargets[f.def.ID]
		}
		for _, record := range table.def.Records {
			values, err := remapRecordValues(plan.ids.Fields, table, record, linkTargets)
			if err != nil {
				return err
			}
			id := recordIDs[i][record.ID]
			table.inputs = append(table.inputs, api.RecordInput{ID: &id, Values: values})
		}
		if len(linkTargets) > 0 {
			table.def.Views = slices.Clone(table.def.Views)
			for j := range table.def.Views {
				view := &table.def.Views[j]
				config, err := remapViewLinkFilters(view.Config, linkTargets)
				if err != nil {
					return fmt.Errorf("tables: import: view %q in %q: %w", view.Name, table.def.Name, err)
				}
				view.Config = config
			}
		}
	}
	return nil
}

// remapRecordValues rewrites field keys and links. Other values keep their
// original JSON, even when they contain text that looks like an identifier.
func remapRecordValues(fields map[uuid.UUID]uuid.UUID, table *plannedTable, record api.TemplateRecord, linkTargets map[uuid.UUID]map[uuid.UUID]uuid.UUID) (map[string]any, error) {
	values := make(map[string]any, len(record.Values))
	for key, value := range record.Values {
		id, err := uuid.Parse(key)
		if err != nil {
			return nil, kernel.Invalid(fmt.Sprintf("A record in %q has a value keyed by something that is not a field id.", table.def.Name))
		}
		position, ok := fieldIn(table, id)
		if !ok {
			return nil, kernel.Invalid(fmt.Sprintf("A record in %q has a value for a field that is not in the table.", table.def.Name))
		}
		f := &table.fields[position]
		if !portableType(f.typ) {
			return nil, kernel.Invalid(fmt.Sprintf("A record in %q has a value for %q, which a template cannot carry.", table.def.Name, f.def.Name))
		}
		newKey := fields[id].String()
		if f.typ.ID() != fieldtypes.Link {
			values[newKey] = value
			continue
		}
		links, err := remapRecordLinks(table.def.Name, f.def.Name, value, linkTargets[id])
		if err != nil {
			return nil, err
		}
		values[newKey] = links
	}
	return values, nil
}

func remapRecordLinks(tableName, fieldName string, value json.RawMessage, target map[uuid.UUID]uuid.UUID) ([]uuid.UUID, error) {
	var linked []string
	if err := json.Unmarshal(value, &linked); err != nil {
		var single string
		if err := json.Unmarshal(value, &single); err != nil {
			return nil, kernel.Invalid(fmt.Sprintf("The field %q in %q has a value that is not a list of record ids.", fieldName, tableName))
		}
		linked = []string{single}
	}
	remapped := make([]uuid.UUID, len(linked))
	for i, entry := range linked {
		id, err := uuid.Parse(strings.TrimSpace(entry))
		mapped, ok := target[id]
		if err != nil || !ok {
			return nil, kernel.Invalid(fmt.Sprintf("A record in %q links through %q to a record that is not in the template.", tableName, fieldName))
		}
		remapped[i] = mapped
	}
	return remapped, nil
}

// remapViewLinkFilters keeps saved link filters and colour rules pointing at
// the imported records, using the target table of each filter's link field.
func remapViewLinkFilters(raw json.RawMessage, linkTargets map[uuid.UUID]map[uuid.UUID]uuid.UUID) (json.RawMessage, error) {
	if fieldtypes.IsNull(raw) {
		return raw, nil
	}
	var config map[string]any
	if err := kernel.Unmarshal(raw, &config); err != nil {
		return nil, kernel.Invalid("The view configuration is not valid.")
	}
	changed := remapLinkFilter(config["filter"], linkTargets)
	if rules, ok := config["colorRules"].([]any); ok {
		for _, rule := range rules {
			if rule, ok := rule.(map[string]any); ok && remapLinkFilter(rule["filter"], linkTargets) {
				changed = true
			}
		}
	}
	if !changed {
		return raw, nil
	}
	return json.Marshal(config)
}

func remapLinkFilter(node any, linkTargets map[uuid.UUID]map[uuid.UUID]uuid.UUID) bool {
	filter, ok := node.(map[string]any)
	if !ok {
		return false
	}
	operator, _ := filter["operator"].(string)
	switch operator {
	case "and", "or":
		args, _ := filter["args"].([]any)
		changed := false
		for _, arg := range args {
			changed = remapLinkFilter(arg, linkTargets) || changed
		}
		return changed
	case string(fieldtypes.OpEq), string(fieldtypes.OpNeq):
	default:
		return false
	}
	field, _ := filter["fieldId"].(string)
	fieldID, err := uuid.Parse(field)
	if err != nil {
		return false
	}
	value, _ := filter["value"].(string)
	recordID, err := uuid.Parse(strings.TrimSpace(value))
	if err != nil {
		return false
	}
	if mapped, ok := linkTargets[fieldID][recordID]; ok {
		filter["value"] = mapped.String()
		return true
	}
	return false
}

// portableType reports whether a value of the type may be in a document. A
// link's value may, because the records it names are in the template too.
func portableType(typ fieldtypes.Type) bool {
	switch {
	case typ.ReadOnly() || typ.IsSystem(), typ.ID() == fieldtypes.Attachment, typ.ID() == fieldtypes.Collaborator:
		return false
	}
	return true
}
