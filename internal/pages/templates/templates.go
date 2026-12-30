// Package templates has the built-in pages (M8-P13): five documents with
// placeholders for tables and fields, how they are matched to the tables of a
// base, and how a page is made from one, creating the tables that are missing.
//
// match.go and build.go are pure; service.go goes through the tables and
// pages services, so that permissions, the audit log and history apply.
package templates

import (
	"slices"
	"strings"

	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// The languages a template speaks. English is the fallback.
const (
	English = "en"
	German  = "de"
)

// words is a name in both languages.
type words struct{ en, de string }

func (w words) in(language string) string {
	if strings.HasPrefix(strings.ToLower(language), German) {
		return w.de
	}
	return w.en
}

// The ids of the templates. ContentCalendar is the page of a starter base and
// is not offered.
const (
	TaskTracker     = "task_tracker"
	CRM             = "crm"
	Inventory       = "inventory"
	TimeSeries      = "time_series"
	TeamDirectory   = "team_directory"
	ContentCalendar = "content_calendar"
)

// template is one built-in page: the tables it needs and what it shows of them.
type template struct {
	id, icon    string
	name, about words
	slots       []slot
	build       func(*builder)
	hidden      bool
	// minScore and byName say when a fit is meant enough to be suggested
	// (Fit.Meant): the least Score, and whether the name of the first slot's
	// table has to say what it is.
	minScore int
	byName   bool
}

// slot is a placeholder for a table.
type slot struct {
	key   string
	table words
	// hints are words in a table's name that make it the likelier choice.
	hints []string
	// timeSeries says that the table is a time series; no other slot takes one.
	timeSeries bool
	fields     []fieldSlot
}

// fieldSlot is a placeholder for a field.
type fieldSlot struct {
	key  string
	name words
	// typ is the type of the field when it is created, and also are further
	// types of an existing field that do.
	typ  fieldtypes.ID
	also []fieldtypes.ID
	// primary takes the table's primary field, whatever its type.
	primary bool
	// optional fields may be missing from a table that is used as it is; a
	// table that is created has them too.
	optional bool
	// hints are words in a field's name. With needsHint only such a field
	// does, or one that otherwise accepts.
	hints     []string
	needsHint bool
	// alsoWithout accepts a field that no hint names: the options of the
	// select say what it is.
	alsoWithout func(options fieldtypes.SelectOptions) bool
	options     []option
	// link is the slot whose table a link field points at.
	link string
	// format is the format of a number field that is created.
	format string
}

type option struct {
	name  words
	color string
}

// IDs are the ids of the templates that can be chosen, in the order they are
// offered.
func IDs() []string {
	var out []string
	for _, t := range all {
		if !t.hidden {
			out = append(out, t.id)
		}
	}
	return out
}

func find(id string) (template, bool) {
	i := slices.IndexFunc(all, func(t template) bool { return t.id == id })
	if i < 0 {
		return template{}, false
	}
	return all[i], true
}

var (
	doneWords   = []string{"done", "complete", "closed", "erledigt", "fertig", "abgeschlossen"}
	statusHints = []string{"status", "state", "stand"}
)

// doneOption is the option that means a task is finished: one that says so,
// else the last.
func doneOption(options fieldtypes.SelectOptions) (fieldtypes.SelectOption, bool) {
	for _, o := range options {
		if named(o.Name, doneWords) {
			return o, true
		}
	}
	if len(options) < 2 {
		return fieldtypes.SelectOption{}, false
	}
	return options[len(options)-1], true
}

var (
	nameField = fieldSlot{key: "name", name: words{"Name", "Name"}, typ: fieldtypes.Text, primary: true}

	emailField = fieldSlot{key: "email", name: words{"Email", "E-Mail"}, typ: fieldtypes.Email,
		also: []fieldtypes.ID{fieldtypes.Text}, hints: []string{"mail"}, needsHint: true,
		alsoWithout: func(fieldtypes.SelectOptions) bool { return false }}

	phoneField = fieldSlot{key: "phone", name: words{"Phone", "Telefon"}, typ: fieldtypes.Phone,
		hints: []string{"phone", "telefon", "mobil"}, optional: true}

	contentStatus = fieldSlot{key: "status", name: words{"Status", "Status"}, typ: fieldtypes.SingleSelect,
		hints: statusHints, options: []option{
			{words{"Idea", "Idee"}, "#a3a3a3"}, {words{"Draft", "Entwurf"}, "#3b82f6"}, {words{"Published", "Veröffentlicht"}, "#22c55e"}}}
)

var all = []template{
	{
		id: TaskTracker, icon: "✅", minScore: 24,
		name:  words{"Task tracker", "Aufgabenübersicht"},
		about: words{"My open tasks, all tasks by status, what is overdue, and a button to mark a task done.", "Meine offenen Aufgaben, alle Aufgaben nach Status, was überfällig ist und eine Schaltfläche zum Erledigen."},
		slots: []slot{{
			key: "tasks", table: words{"Tasks", "Aufgaben"}, hints: []string{"task", "todo", "to do", "aufgabe", "ticket", "issue"},
			fields: []fieldSlot{
				nameField,
				{key: "status", name: words{"Status", "Status"}, typ: fieldtypes.SingleSelect, hints: statusHints, needsHint: true,
					alsoWithout: func(o fieldtypes.SelectOptions) bool {
						return slices.ContainsFunc(o, func(x fieldtypes.SelectOption) bool { return named(x.Name, doneWords) })
					},
					options: []option{
						{words{"To do", "Offen"}, "#a3a3a3"}, {words{"In progress", "In Arbeit"}, "#3b82f6"}, {words{"Done", "Erledigt"}, "#22c55e"}}},
				{key: "assignee", name: words{"Assignee", "Zuständig"}, typ: fieldtypes.Collaborator,
					hints: []string{"assign", "owner", "responsible", "zuständig", "verantwort", "bearbeit"}},
				{key: "due", name: words{"Due date", "Fällig am"}, typ: fieldtypes.Date, also: []fieldtypes.ID{fieldtypes.DateTime},
					hints: []string{"due", "deadline", "fällig", "termin", "frist"}},
			},
		}},
		build: taskTracker,
	},
	{
		id: CRM, icon: "🤝", minScore: 40,
		name:  words{"Small CRM", "Kleines CRM"},
		about: words{"A pipeline board, deals by month and a form for new contacts.", "Eine Pipeline-Tafel, Geschäfte je Monat und ein Formular für neue Kontakte."},
		slots: []slot{
			{
				key: "contacts", table: words{"Contacts", "Kontakte"}, hints: []string{"contact", "kontakt", "customer", "kunde", "lead"},
				fields: []fieldSlot{nameField, emailField, phoneField},
			},
			{
				key: "deals", table: words{"Deals", "Geschäfte"}, hints: []string{"deal", "opportunit", "sales", "geschäft", "verkauf", "angebot"},
				fields: []fieldSlot{
					nameField,
					{key: "stage", name: words{"Stage", "Phase"}, typ: fieldtypes.SingleSelect,
						hints: []string{"stage", "pipeline", "phase", "stufe"}, needsHint: true, options: []option{
							{words{"Lead", "Interessent"}, "#a3a3a3"}, {words{"Offer", "Angebot"}, "#3b82f6"},
							{words{"Won", "Gewonnen"}, "#22c55e"}, {words{"Lost", "Verloren"}, "#ef4444"}}},
					{key: "close", name: words{"Close date", "Abschlussdatum"}, typ: fieldtypes.Date, also: []fieldtypes.ID{fieldtypes.DateTime},
						hints: []string{"close", "abschluss", "date", "datum"}},
					{key: "value", name: words{"Value", "Wert"}, typ: fieldtypes.Number, optional: true, needsHint: true,
						hints: []string{"value", "amount", "price", "wert", "betrag", "summe", "umsatz"}},
					{key: "contact", name: words{"Contact", "Kontakt"}, typ: fieldtypes.Link, link: "contacts", optional: true,
						hints: []string{"contact", "kontakt", "customer", "kunde"}},
				},
			},
		},
		build: crm,
	},
	{
		id: Inventory, icon: "📦", byName: true,
		name:  words{"Inventory", "Lagerbestand"},
		about: words{"Items that run low and a button to restock the selected one.", "Artikel, die knapp werden, und eine Schaltfläche, um den ausgewählten aufzufüllen."},
		slots: []slot{{
			key: "items", table: words{"Items", "Artikel"}, hints: []string{"item", "inventory", "product", "stock", "artikel", "lager", "produkt"},
			fields: []fieldSlot{
				nameField,
				{key: "quantity", name: words{"Quantity", "Bestand"}, typ: fieldtypes.Number, needsHint: true, format: "integer",
					hints: []string{"quantity", "qty", "stock", "on hand", "bestand", "menge", "anzahl"}},
				{key: "sku", name: words{"SKU", "Artikelnummer"}, typ: fieldtypes.Text, optional: true,
					hints: []string{"sku", "artikelnummer", "code"}, needsHint: true},
			},
		}},
		build: inventory,
	},
	{
		id: TimeSeries, icon: "📈",
		name:  words{"Monitor", "Messwerte"},
		about: words{"The latest readings of a time series table and a chart by hour.", "Die neuesten Werte einer Zeitreihentabelle und ein Diagramm je Stunde."},
		slots: []slot{{
			key: "readings", table: words{"Readings", "Messungen"}, timeSeries: true,
			fields: []fieldSlot{
				{key: "time", name: words{"Time", "Zeit"}, typ: fieldtypes.DateTime, primary: true},
				{key: "series", name: words{"Sensor", "Sensor"}, typ: fieldtypes.Text, also: []fieldtypes.ID{fieldtypes.SingleSelect}, optional: true},
				{key: "value", name: words{"Value", "Wert"}, typ: fieldtypes.Number},
			},
		}},
		build: monitor,
	},
	{
		id: TeamDirectory, icon: "👥", byName: true,
		name:  words{"Team directory", "Teamverzeichnis"},
		about: words{"People as cards, with the details of the one you choose.", "Personen als Karten, mit den Angaben zur ausgewählten Person."},
		slots: []slot{{
			key: "people", table: words{"Team", "Team"}, hints: []string{"team", "people", "staff", "employee", "member", "mitarbeit", "person"},
			fields: []fieldSlot{
				nameField,
				emailField,
				{key: "role", name: words{"Role", "Funktion"}, typ: fieldtypes.Text, optional: true, needsHint: true,
					also:  []fieldtypes.ID{fieldtypes.SingleSelect},
					hints: []string{"role", "title", "position", "department", "funktion", "rolle", "abteilung"}},
				phoneField,
				{key: "photo", name: words{"Photo", "Foto"}, typ: fieldtypes.Attachment, optional: true},
			},
		}},
		build: teamDirectory,
	},
	{
		id: ContentCalendar, icon: "🗓️", hidden: true,
		name: words{"Content overview", "Inhaltsübersicht"},
		slots: []slot{{
			key: "content", table: words{"Content", "Inhalte"},
			fields: []fieldSlot{
				nameField,
				contentStatus,
				{key: "date", name: words{"Publish date", "Veröffentlichung"}, typ: fieldtypes.Date},
			},
		}},
		build: contentCalendar,
	},
}
