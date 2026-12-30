package templates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/tables"
)

// Service makes pages from templates.
type Service struct {
	pool   *pgxpool.Pool
	tables *tables.Service
	pages  *pages.Service
}

// New creates the service.
func New(pool *pgxpool.Pool, tablesSvc *tables.Service, pagesSvc *pages.Service) *Service {
	return &Service{pool: pool, tables: tablesSvc, pages: pagesSvc}
}

// Choice is one template as a base can use it.
type Choice struct {
	ID          string `json:"id" enum:"task_tracker,crm,inventory,time_series,team_directory"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Icon        string `json:"icon"`
	// Fits says that the base has every table the template needs.
	Fits bool `json:"fits"`
	// Uses are the names of the tables the page would show, Creates those of
	// the tables that are missing and would be created.
	Uses    []string `json:"uses" nullable:"false"`
	Creates []string `json:"creates" nullable:"false"`
}

// Choices are the templates of a base and what the person may do with them.
type Choices struct {
	Templates []Choice `json:"templates" nullable:"false"`
	// CanCreateTables says that the person may change the structure of the
	// base, so a template that does not fit can be used all the same.
	CanCreateTables bool `json:"canCreateTables"`
}

// Choices lists the templates for somebody who may create pages in the base.
// language is en or de; empty takes the person's own.
func (s *Service) Choices(ctx context.Context, actor auth.Actor, baseID uuid.UUID, language string) (Choices, error) {
	if err := s.pages.AuthorizeWrite(ctx, s.pool, actor, baseID); err != nil {
		return Choices{}, err
	}
	list, err := s.tables.TablesWithFields(ctx, s.pool, baseID)
	if err != nil {
		return Choices{}, err
	}
	language = s.languageOf(ctx, s.pool, actor, language)
	out := Choices{Templates: []Choice{}}
	var workspaceID uuid.UUID
	if err := s.pool.QueryRow(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1`, baseID).Scan(&workspaceID); err != nil {
		return Choices{}, fmt.Errorf("templates: read base: %w", err)
	}
	_, err = s.tables.AuthorizeBase(ctx, s.pool, actor, workspaceID, baseID, authz.ActionSchemaEdit, true)
	if err != nil && !kernel.AsForbidden(err) {
		return Choices{}, err
	}
	out.CanCreateTables = err == nil
	for _, fit := range Match(list) {
		t, _ := find(fit.Template)
		c := Choice{ID: t.id, Name: t.name.in(language), Description: t.about.in(language), Icon: t.icon,
			Fits: fit.Complete, Uses: []string{}, Creates: []string{}}
		taken := tableNames(list)
		for _, slot := range t.slots {
			if i := slices.IndexFunc(list, func(x tables.Table) bool { return x.ID == fit.Tables[slot.key] }); i >= 0 {
				c.Uses = append(c.Uses, list[i].Name)
			} else {
				c.Creates = append(c.Creates, free(taken, slot.table.in(language)))
			}
		}
		out.Templates = append(out.Templates, c)
	}
	return out, nil
}

// Request is a page to make from a template.
type Request struct {
	Template string
	// Name is the page's name; empty takes the template's.
	Name, Access string
	// Tables names the table of a slot, such as "tasks", instead of the one
	// that fits best.
	Tables map[string]uuid.UUID
	// CreateTables allows creating the tables that are missing.
	CreateTables bool
	// Language is en or de; empty takes the person's own.
	Language string
}

// Result is what came of a Request.
type Result struct {
	Page pages.Page
	// Created are the tables that were made, or with a dry run would be.
	Created []tables.Table
}

// Use makes a page from a template, with the tables that are missing, all or
// nothing. A dry run does the same and takes it back.
func (s *Service) Use(ctx context.Context, actor auth.Actor, baseID uuid.UUID, in Request, dryRun bool) (Result, error) {
	t, ok := find(in.Template)
	if !ok || t.hidden {
		return Result{}, kernel.Invalid(fmt.Sprintf("There is no template %q. Choose one of: %s.", in.Template, strings.Join(IDs(), ", ")))
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("templates: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// The right to write pages comes first: nothing is said about the tables
	// to anybody else.
	if err := s.pages.AuthorizeWrite(ctx, tx, actor, baseID); err != nil {
		return Result{}, err
	}
	list, err := s.tables.TablesWithFields(ctx, tx, baseID)
	if err != nil {
		return Result{}, err
	}
	language := s.languageOf(ctx, tx, actor, in.Language)
	fit, err := fitFor(t, list, in.Tables)
	if err != nil {
		return Result{}, err
	}
	var out Result
	if !fit.Complete {
		specs, err := plan(t, &fit, list, language)
		if err != nil {
			return Result{}, err
		}
		if !in.CreateTables {
			names := make([]string, len(specs))
			for i, spec := range specs {
				names[i] = spec.Name
			}
			return Result{}, kernel.Invalid(fmt.Sprintf(
				"No table of this base fits the template for %s. Set createTables to create it, or add the fields it needs.", strings.Join(names, " and ")))
		}
		if out.Created, err = s.tables.CreateSetTx(ctx, tx, actor, baseID, specs); err != nil {
			return Result{}, err
		}
		list = append(list, out.Created...)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = t.name.in(language)
	}
	doc := document(t, fit, list, language)
	out.Page, err = s.pages.CreateTx(ctx, tx, actor, baseID,
		pages.CreateInput{Name: name, Icon: t.icon, Access: in.Access, Document: &doc}, dryRun)
	if err != nil || dryRun {
		return out, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("templates: %w", err)
	}
	s.tables.CreatedSet(ctx, out.Created)
	return out, nil
}

// fitFor is the fit of one template with the tables the request names.
func fitFor(t template, list []tables.Table, pinned map[string]uuid.UUID) (Fit, error) {
	for key, id := range pinned {
		if !slices.ContainsFunc(t.slots, func(s slot) bool { return s.key == key }) {
			keys := make([]string, len(t.slots))
			for i, s := range t.slots {
				keys[i] = s.key
			}
			return Fit{}, kernel.Invalid(fmt.Sprintf("The template has no table %q. Its tables are: %s.", key, strings.Join(keys, ", ")))
		}
		if !slices.ContainsFunc(list, func(x tables.Table) bool { return x.ID == id }) {
			return Fit{}, kernel.NotFound("table")
		}
	}
	fit := matchTemplate(t, list, pinned)
	for _, key := range fit.Missing {
		if _, ok := pinned[key]; ok {
			return Fit{}, kernel.Invalid(fmt.Sprintf("The table named for %q lacks a field the template needs.", key))
		}
	}
	return fit, nil
}

// plan describes the tables that fit lacks, and puts their ids and fields into
// it.
func plan(t template, fit *Fit, list []tables.Table, language string) ([]tables.NewTable, error) {
	var out []tables.NewTable
	taken := tableNames(list)
	for _, slot := range t.slots {
		if _, ok := fit.Tables[slot.key]; ok {
			continue
		}
		spec := tables.NewTable{ID: kernel.NewID(), Name: free(taken, slot.table.in(language))}
		fit.Tables[slot.key] = spec.ID
		var series []uuid.UUID
		var at uuid.UUID
		for i, want := range slot.fields {
			f := tables.NewField{ID: kernel.NewID(), Name: want.name.in(language), Type: want.typ, IsPrimary: i == 0}
			options, err := optionsOf(want, fit.Tables, language)
			if err != nil {
				return nil, err
			}
			f.Options = options
			if slot.timeSeries {
				switch want.key {
				case "time":
					at, f.Required = f.ID, true
				case "series":
					series = append(series, f.ID)
				}
			}
			fit.Fields[slot.key+"."+want.key] = f.ID
			spec.Fields = append(spec.Fields, f)
		}
		if slot.timeSeries {
			spec.Storage = tables.Storage{Kind: tables.StorageTimeSeries, TimeFieldID: &at, SeriesFieldIDs: series, PartitionWidth: "month"}
		}
		out = append(out, spec)
	}
	fit.Missing, fit.Complete = nil, true
	return out, nil
}

// optionsOf are the options of a field that is created.
func optionsOf(want fieldSlot, found map[string]uuid.UUID, language string) (json.RawMessage, error) {
	switch {
	case want.link != "":
		return json.Marshal(map[string]any{"targetTableId": found[want.link]})
	case want.typ == fieldtypes.Number:
		format := want.format
		if format == "" {
			format = "decimal"
		}
		return json.Marshal(map[string]any{"format": format})
	case len(want.options) > 0:
		options := make(fieldtypes.SelectOptions, len(want.options))
		for i, o := range want.options {
			id, err := kernel.NewShortID(10)
			if err != nil {
				return nil, err
			}
			options[i] = fieldtypes.SelectOption{ID: id, Name: o.name.in(language), Color: o.color}
		}
		return json.Marshal(map[string]any{"options": options})
	}
	return nil, nil
}

func tableNames(list []tables.Table) map[string]bool {
	out := map[string]bool{}
	for _, t := range list {
		out[strings.ToLower(t.Name)] = true
	}
	return out
}

// free is name, with a number when a table has it already, and takes it.
func free(taken map[string]bool, name string) string {
	out := name
	for n := 2; taken[strings.ToLower(out)]; n++ {
		out = fmt.Sprintf("%s %d", name, n)
	}
	taken[strings.ToLower(out)] = true
	return out
}

// languageOf is the language asked for, else the person's own, else English.
func (s *Service) languageOf(ctx context.Context, q db.Querier, actor auth.Actor, asked string) string {
	if asked != "" {
		return asked
	}
	var own string
	err := q.QueryRow(ctx, `SELECT locale FROM deskdb.users WHERE id = $1`, actor.UserID).Scan(&own)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) || own == "" {
		return English
	}
	return own
}

// starters are the templates of the starter bases (bases.TableStarter), with
// the tables each slot takes there.
var starters = map[string]struct {
	template string
	tables   map[string]string
}{
	"project-tracker":  {TaskTracker, map[string]string{"tasks": "Tasks"}},
	"crm":              {CRM, map[string]string{"contacts": "Contacts", "deals": "Deals"}},
	"inventory":        {Inventory, map[string]string{"items": "Items"}},
	"content-calendar": {ContentCalendar, map[string]string{"content": "Content"}},
}

// StarterPageTx gives a new starter base its page, in the transaction that
// creates it.
func (s *Service) StarterPageTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, seed bases.TableSeed, starter string) error {
	want, ok := starters[starter]
	if !ok {
		return nil
	}
	t, _ := find(want.template)
	list, err := s.tables.TablesWithFields(ctx, tx, seed.BaseID)
	if err != nil {
		return err
	}
	pinned := map[string]uuid.UUID{}
	for slot, name := range want.tables {
		for _, table := range list {
			if table.Name == name {
				pinned[slot] = table.ID
			}
		}
	}
	language := s.languageOf(ctx, tx, actor, "")
	fit := matchTemplate(t, list, pinned)
	if !fit.Complete {
		return fmt.Errorf("templates: the starter %s does not fit its page: %v", starter, fit.Missing)
	}
	doc := document(t, fit, list, language)
	_, err = s.pages.CreateTx(ctx, tx, actor, seed.BaseID, pages.CreateInput{Name: t.name.in(language), Icon: t.icon, Document: &doc}, false)
	return err
}
