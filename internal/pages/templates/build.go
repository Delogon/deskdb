package templates

import (
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/blocks"
	"github.com/Delogon/deskdb/internal/tables"
)

// builder writes the document of a template over the tables of a fit.
type builder struct {
	language string
	fit      Fit
	tables   map[uuid.UUID]tables.Table
	doc      pages.Document
}

// document is the page of a template for the tables of a complete fit.
func document(t template, fit Fit, list []tables.Table, language string) pages.Document {
	b := &builder{language: language, fit: fit, tables: map[uuid.UUID]tables.Table{},
		doc: pages.Document{Version: pages.DocumentVersion, Blocks: []pages.Block{}}}
	for _, table := range list {
		b.tables[table.ID] = table
	}
	t.build(b)
	return b.doc
}

func (b *builder) say(en, de string) string { return words{en, de}.in(b.language) }

func (b *builder) table(slot string) uuid.UUID { return b.fit.Tables[slot] }

// field is the id of "slot.field", or nil when the table has none.
func (b *builder) field(key string) uuid.UUID { return b.fit.Fields[key] }

// fields are the ids of those keys that the tables have.
func (b *builder) fields(keys ...string) []uuid.UUID {
	out := []uuid.UUID{}
	for _, key := range keys {
		if id, ok := b.fit.Fields[key]; ok {
			out = append(out, id)
		}
	}
	return out
}

func (b *builder) options(slot, key string) fieldtypes.SelectOptions {
	f, _ := b.tables[b.table(slot)].Field(b.field(slot + "." + key))
	o, _ := fieldtypes.SelectOptionsOf(f.Options)
	return o
}

func (b *builder) add(typ string, x, y, w, h int, props any) {
	raw, err := json.Marshal(props)
	if err != nil {
		panic("templates: " + err.Error()) // the props of a block always marshal
	}
	b.doc.Blocks = append(b.doc.Blocks, pages.Block{
		ID: fmt.Sprintf("b%d", len(b.doc.Blocks)+1), Type: typ, X: x, Y: y, W: w, H: h, Props: raw,
	})
}

func (b *builder) heading(y int, text string) {
	b.add("heading", 0, y, 12, 1, blocks.HeadingProps{Text: text, Level: 1})
}

func (b *builder) recordVariable(name, slot string) {
	id := b.table(slot)
	b.doc.Variables = append(b.doc.Variables, pages.Variable{Name: name, Type: pages.VarRecord, TableID: &id})
}

func cond(op fieldtypes.Operator, field uuid.UUID, value any) api.Filter {
	return api.Filter{Operator: string(op), FieldID: &field, Value: value}
}

func and(args ...api.Filter) *api.Filter { return &api.Filter{Operator: "and", Args: args} }

func variable(name string) map[string]any { return map[string]any{"var": name} }

func ascending(field uuid.UUID) []api.Sort {
	return []api.Sort{{FieldID: field, Direction: "asc"}}
}

func descending(field uuid.UUID) []api.Sort {
	return []api.Sort{{FieldID: field, Direction: "desc"}}
}

func taskTracker(b *builder) {
	tasks := b.table("tasks")
	status, due, assignee := b.field("tasks.status"), b.field("tasks.due"), b.field("tasks.assignee")
	done, _ := doneOption(b.options("tasks", "status"))
	b.recordVariable("task", "tasks")
	b.doc.Variables = append(b.doc.Variables, pages.Variable{Name: "status", Type: pages.VarSelect, TableID: &tasks, FieldID: &status})

	b.heading(0, b.say("My tasks", "Meine Aufgaben"))
	b.add("metric", 0, 1, 3, 2, blocks.MetricProps{
		Label: b.say("Overdue", "Überfällig"), TableID: tasks, Aggregate: blocks.Aggregate{Fn: "count"},
		Filter: and(cond(fieldtypes.OpLt, due, variable(pages.VarToday)), cond(fieldtypes.OpNeq, status, done.ID)),
	})
	b.add("filter", 3, 1, 3, 1, blocks.FilterProps{Variable: "status"})
	b.add(blocks.TypeButton, 9, 1, 3, 1, blocks.ButtonProps{
		Label: b.say("Mark done", "Als erledigt markieren"), Style: "primary", TableID: &tasks, Record: "task",
		Action: blocks.ButtonAction{Type: blocks.ButtonUpdateRecord, Values: []blocks.ButtonValue{{FieldID: status, Value: done.ID}}},
	})
	b.add("list", 0, 3, 12, 7, blocks.ListProps{
		TableID: tasks, Title: b.say("My open tasks", "Meine offenen Aufgaben"),
		FieldIDs: b.fields("tasks.name", "tasks.status", "tasks.due"), Sort: ascending(due), Editable: true, Select: "task",
		Filter: and(cond(fieldtypes.OpEq, assignee, variable(pages.VarMe)), cond(fieldtypes.OpNeq, status, done.ID),
			cond(fieldtypes.OpEq, status, variable("status"))),
	})
	b.add("board", 0, 10, 12, 8, blocks.BoardProps{
		TableID: tasks, Title: b.say("All tasks by status", "Alle Aufgaben nach Status"), GroupFieldID: status,
		FieldIDs: b.fields("tasks.assignee", "tasks.due"), Sort: ascending(due), Editable: true, Select: "task",
	})
}

func crm(b *builder) {
	deals, contacts := b.table("deals"), b.table("contacts")
	closeDate := b.field("deals.close")

	b.heading(0, b.say("Sales pipeline", "Vertriebspipeline"))
	b.add("board", 0, 1, 12, 8, blocks.BoardProps{
		TableID: deals, Title: b.say("Pipeline", "Pipeline"), GroupFieldID: b.field("deals.stage"),
		FieldIDs: b.fields("deals.value", "deals.close", "deals.contact"), Sort: ascending(closeDate), Editable: true,
	})
	total, title := blocks.Aggregate{Fn: "count"}, b.say("Deals by month", "Geschäfte je Monat")
	if value, ok := b.fit.Fields["deals.value"]; ok {
		total, title = blocks.Aggregate{Fn: "sum", FieldID: &value}, b.say("Deal value by month", "Wert der Geschäfte je Monat")
	}
	b.add("chart", 0, 9, 7, 7, blocks.ChartProps{
		Title: title, TableID: deals, Type: "bar", GroupBy: closeDate, Bucket: "month", Values: []blocks.Aggregate{total},
	})
	form := []blocks.FormBlockField{}
	listed := map[uuid.UUID]bool{}
	for _, id := range b.fields("contacts.name", "contacts.email", "contacts.phone") {
		form, listed[id] = append(form, blocks.FormBlockField{FieldID: id}), true
	}
	// A form has to ask for what the table requires.
	for _, f := range b.tables[contacts].Fields {
		if f.Required && fieldtypes.IsNull(f.DefaultValue) && !f.IsReadOnly() && f.Type != fieldtypes.Attachment && !listed[f.ID] {
			form = append(form, blocks.FormBlockField{FieldID: f.ID})
		}
	}
	b.add("form", 7, 9, 5, 7, blocks.FormProps{
		TableID: contacts, Title: b.say("New contact", "Neuer Kontakt"), Fields: form,
		SubmitLabel: b.say("Add contact", "Kontakt anlegen"), After: "message",
		Message: b.say("The contact was added.", "Der Kontakt wurde angelegt."),
	})
}

// The stock that counts as low and what restocking sets, until somebody
// changes them in the page's variables.
const (
	lowStock  = 10
	restockTo = 50
)

func inventory(b *builder) {
	items, quantity := b.table("items"), b.field("items.quantity")
	b.recordVariable("item", "items")
	b.doc.Variables = append(b.doc.Variables,
		pages.Variable{Name: "lowStock", Type: pages.VarNumber, Default: json.RawMessage(fmt.Sprint(lowStock))},
		pages.Variable{Name: "restockTo", Type: pages.VarNumber, Default: json.RawMessage(fmt.Sprint(restockTo))})
	low := cond(fieldtypes.OpLte, quantity, variable("lowStock"))

	b.heading(0, b.say("Stock", "Lager"))
	b.add("metric", 0, 1, 3, 2, blocks.MetricProps{
		Label: b.say("Items running low", "Knappe Artikel"), TableID: items, Aggregate: blocks.Aggregate{Fn: "count"}, Filter: &low,
	})
	b.add(blocks.TypeButton, 9, 1, 3, 1, blocks.ButtonProps{
		Label: b.say("Restock", "Auffüllen"), Style: "primary", TableID: &items, Record: "item",
		Confirm: b.say("Set the stock of the selected item to the restock level?", "Den Bestand des ausgewählten Artikels auf die Auffüllmenge setzen?"),
		Action:  blocks.ButtonAction{Type: blocks.ButtonUpdateRecord, Values: []blocks.ButtonValue{{FieldID: quantity, Value: variable("restockTo")}}},
	})
	columns := b.fields("items.name", "items.sku", "items.quantity")
	b.add("list", 0, 3, 12, 7, blocks.ListProps{
		TableID: items, Title: b.say("Low stock", "Niedriger Bestand"), FieldIDs: columns, Filter: &low,
		Sort: ascending(quantity), Editable: true, Select: "item",
	})
	b.add("list", 0, 10, 12, 7, blocks.ListProps{
		TableID: items, Title: b.say("All items", "Alle Artikel"), FieldIDs: columns, Editable: true, Select: "item",
	})
}

func monitor(b *builder) {
	readings, at, value := b.table("readings"), b.field("readings.time"), b.field("readings.value")
	chart := blocks.ChartProps{
		Title: b.say("Average by hour, last week", "Mittel je Stunde, letzte Woche"), TableID: readings, Type: "line",
		GroupBy: at, Bucket: "hour", Range: "week", Values: []blocks.Aggregate{{Fn: "average", FieldID: &value}},
	}
	// Only a text or select field can split a chart into series.
	if series, ok := b.fit.Fields["readings.series"]; ok {
		chart.SplitBy = &series
	}
	b.heading(0, b.say("Monitor", "Messwerte"))
	b.add("chart", 0, 1, 12, 7, chart)
	b.add("list", 0, 8, 12, 8, blocks.ListProps{
		TableID: readings, Title: b.say("Latest values", "Neueste Werte"),
		FieldIDs: b.fields("readings.time", "readings.series", "readings.value"), Sort: descending(at), PageSize: 20,
	})
}

func teamDirectory(b *builder) {
	people := b.table("people")
	b.recordVariable("person", "people")
	b.heading(0, b.say("Team", "Team"))
	gallery := blocks.GalleryProps{TableID: people, FieldIDs: b.fields("people.role", "people.email", "people.phone"), Select: "person"}
	record := blocks.RecordProps{
		TableID: people, Record: "person", Title: b.say("Details", "Angaben"),
		FieldIDs: b.fields("people.name", "people.role", "people.email", "people.phone"),
	}
	if photo, ok := b.fit.Fields["people.photo"]; ok {
		gallery.ImageFieldID, record.ImageFieldID = &photo, &photo
	}
	b.add("gallery", 0, 1, 8, 10, gallery)
	b.add("record", 8, 1, 4, 10, record)
}

func contentCalendar(b *builder) {
	content, date := b.table("content"), b.field("content.date")
	b.heading(0, b.say("Content", "Inhalte"))
	b.add("board", 0, 1, 12, 7, blocks.BoardProps{
		TableID: content, GroupFieldID: b.field("content.status"), FieldIDs: b.fields("content.date"),
		Sort: ascending(date), Editable: true,
	})
	b.add("list", 0, 8, 12, 7, blocks.ListProps{
		TableID: content, Title: b.say("By publish date", "Nach Veröffentlichung"),
		FieldIDs: b.fields("content.name", "content.status", "content.date"), Sort: ascending(date), Editable: true,
	})
}
