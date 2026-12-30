package integration

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/templates"
)

// Page templates (M8-P13).

func init() {
	templatePath := func(f *roleFixture) string { return url("bases", f.base.ID.String(), "page-templates") }
	roleCases = append(roleCases,
		roleCase{"listPageTemplates", authz.ActionPageWrite, send(http.MethodGet, templatePath, nil)},
		roleCase{"createPageFromTemplate", authz.ActionPageWrite, func(f *roleFixture, c *client) response {
			// The first call creates the table, the later ones find it. Each
			// page goes to the trash again, so that the base does not fill up.
			r := c.send(http.MethodPost, templatePath(f)+"/team_directory", map[string]any{"createTables": true})
			if r.status == http.StatusCreated {
				var out struct{ Page pages.Page }
				r.into(&out)
				f.ada.send(http.MethodDelete, pagePath(out.Page.ID), nil).wantStatus(http.StatusNoContent)
			}
			return r
		}},
	)
	auditedBy["createPageFromTemplate"] = audit.PageCreate
	auditReadOnly = append(auditReadOnly, "listPageTemplates")
}

type madePage struct {
	Page          pages.Page
	CreatedTables []uuid.UUID
}

func templateChoices(c *client, baseID uuid.UUID, language string) templates.Choices {
	c.t.Helper()
	var out templates.Choices
	c.ok(http.MethodGet, url("bases", baseID.String(), "page-templates")+"?language="+language, nil, &out)
	return out
}

func fromTemplate(c *client, baseID uuid.UUID, id string, body map[string]any) response {
	c.t.Helper()
	return c.send(http.MethodPost, url("bases", baseID.String(), "page-templates", id), body)
}

// usable fails when the page has problems or one of its blocks gives no data.
func usable(c *client, p pages.Page) {
	c.t.Helper()
	got := getPage(c, p.ID)
	for _, problem := range got.Problems {
		c.t.Errorf("%s: %s", got.Name, problem.Message)
	}
	var out struct {
		Blocks map[string]struct {
			OK   bool
			Code string
		}
	}
	c.ok(http.MethodPost, pagePath(p.ID)+"/data", map[string]any{}, &out)
	for id, b := range out.Blocks {
		if !b.OK {
			c.t.Errorf("%s: block %s: %s", got.Name, id, b.Code)
		}
	}
}

func TestPageTemplatesCreateTheirTables(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Empty")
	viewer := s.member(ws.ID, "vic@example.org", "Vic", authz.RoleViewer)
	viewer.send(http.MethodGet, url("bases", base.ID.String(), "page-templates"), nil).wantStatus(http.StatusForbidden)
	fromTemplate(viewer, base.ID, "task_tracker", map[string]any{"createTables": true}).wantStatus(http.StatusForbidden)

	before := templateChoices(ada, base.ID, "de")
	if len(before.Templates) != 5 || !before.CanCreateTables {
		t.Fatalf("%+v", before)
	}
	for _, c := range before.Templates {
		if c.Fits || len(c.Creates) == 0 {
			t.Errorf("an empty base: %+v", c)
		}
	}
	// Without createTables nothing happens.
	count := len(listTables(ada, base.ID))
	fromTemplate(ada, base.ID, "crm", map[string]any{}).wantStatus(http.StatusUnprocessableEntity)
	fromTemplate(ada, base.ID, "nope", map[string]any{}).wantStatus(http.StatusUnprocessableEntity)
	if len(listTables(ada, base.ID)) != count || len(listPages(ada, base.ID)) != 0 {
		t.Fatal("a refused request left something behind")
	}

	for _, id := range templates.IDs() {
		var out madePage
		r := fromTemplate(ada, base.ID, id, map[string]any{"createTables": true, "language": "de"})
		r.wantStatus(http.StatusCreated)
		r.into(&out)
		// The CRM's contacts serve as the team, so nothing is missing there.
		if len(out.CreatedTables) == 0 && id != templates.TeamDirectory {
			t.Errorf("%s: no table", id)
		}
		usable(ada, out.Page)
	}
	after := templateChoices(ada, base.ID, "en")
	for _, c := range after.Templates {
		if !c.Fits || len(c.Creates) != 0 {
			t.Errorf("after: %+v", c)
		}
	}
	var names []string
	for _, table := range listTables(ada, base.ID) {
		names = append(names, table.Name)
	}
	for _, want := range []string{"Aufgaben", "Kontakte", "Geschäfte", "Artikel", "Messungen"} {
		if !slices.Contains(names, want) {
			t.Errorf("no table %s in %v", want, names)
		}
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, string(audit.TableCreate)); n < 5 {
		t.Errorf("%d tables in the audit log", n)
	}
}

func TestPageTemplatesUseTheTablesThere(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Work")
	work := createTable(ada, base.ID, "Work")
	addField(ada, work.ID, "Who", "collaborator", nil)
	addField(ada, work.ID, "Deadline", "date", nil)

	count := len(listTables(ada, base.ID))
	c := templateChoices(ada, base.ID, "en").Templates[0]
	if !c.Fits || !slices.Equal(c.Uses, []string{"Work"}) {
		t.Fatalf("%+v", c)
	}
	var out madePage
	r := fromTemplate(ada, base.ID, "task_tracker", map[string]any{"name": "Mine", "access": "draft"})
	r.wantStatus(http.StatusCreated)
	r.into(&out)
	if out.Page.Name != "Mine" || out.Page.Access != "draft" || len(out.CreatedTables) != 0 || len(listTables(ada, base.ID)) != count {
		t.Fatalf("%+v", out)
	}
	usable(ada, out.Page)
	// The table of a slot can be named.
	fromTemplate(ada, base.ID, "task_tracker", map[string]any{"tables": map[string]any{"nope": work.ID}}).
		wantStatus(http.StatusUnprocessableEntity)
	fromTemplate(ada, base.ID, "inventory", map[string]any{"tables": map[string]any{"items": work.ID}}).
		wantStatus(http.StatusUnprocessableEntity)
}

func TestStarterBasesHaveTheirPage(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	for _, starter := range []string{"project-tracker", "crm", "inventory", "content-calendar"} {
		var base api.Base
		ada.ok(http.MethodPost, apiPrefix+"/workspaces/"+ws.ID.String()+"/bases",
			map[string]string{"name": starter, "template": starter}, &base)
		list := listPages(ada, base.ID)
		if len(list) != 1 || list[0].Access != "base" {
			t.Fatalf("%s: %+v", starter, list)
		}
		usable(ada, getPage(ada, list[0].ID))
	}
}

func TestMCPPageFromATemplate(t *testing.T) {
	f := newMCPPageFixture(t)
	args := map[string]any{"base": "CRM", "name": "Stock", "template": "inventory", "dry_run": true}
	if _, msg := f.schema.callRaw("deskdb_create_page", args); !strings.Contains(msg, "createTables") {
		t.Fatalf("without create_tables: %q", msg)
	}
	args["create_tables"] = true
	count := len(listTables(f.ada, f.base.ID))
	dry := data(f.schema.call("deskdb_create_page", args))
	if dry["dryRun"] != true || len(toolProblems(dry)) != 0 || f.stored() != 0 || len(listTables(f.ada, f.base.ID)) != count ||
		len(dry["createdTables"].([]any)) != 1 || !strings.Contains(string(toJSON(dry)), `"table":"Items"`) {
		t.Fatalf("dry run: %v", dry)
	}
	args["dry_run"] = false
	got := data(f.schema.call("deskdb_create_page", args))
	page := getPage(f.ada, uuid.MustParse(got["page"].(map[string]any)["id"].(string)))
	if page.Name != "Stock" || len(listTables(f.ada, f.base.ID)) != count+1 {
		t.Fatalf("%+v", page)
	}
	usable(f.ada, page)
	f.schema.call("deskdb_undo", map[string]any{"change_id": got["changeId"]})
	f.ada.send(http.MethodGet, pagePath(page.ID), nil).wantStatus(http.StatusNotFound)
	if _, msg := f.records.callRaw("deskdb_create_page", args); !strings.Contains(msg, "may not change pages") {
		t.Fatalf("a records token: %q", msg)
	}
}
