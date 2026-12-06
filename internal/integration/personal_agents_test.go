package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

// M6-A21: personal data on the agent paths. A token without the capability
// personal asks for personal data in every way /mcp offers; nothing personal
// comes back, and what the agent is told lets it say so instead of guessing.

const refusal = "This connection may not see personal data. Its owner can allow it in DeskDB."

// agent makes an MCP client with a token of the client's owner.
func (h *personalBase) agent(c *client, caps ...string) mcpClient {
	created := createGrantToken(c, "agent "+strings.Join(caps, "+"), api.TokenGrant{WorkspaceID: h.ws.ID, Capabilities: caps})
	return mcpClient{t: h.s.t, s: h.s, token: created.Secret}
}

// everything runs the same calls through a client and returns what came back,
// whole, errors included.
func (h *personalBase) attack(m mcpClient) map[string]string {
	t := h.s.t
	t.Helper()
	call := func(name string, args map[string]any) string {
		r := m.rawPost("tools/call", map[string]any{"name": name, "arguments": args}, nil)
		r.wantStatus(http.StatusOK)
		return string(r.body)
	}
	people := func(extra map[string]any) map[string]any {
		args := map[string]any{"base": "HR", "table": "People"}
		for k, v := range extra {
			args[k] = v
		}
		return args
	}
	rec := h.person.ID.String()
	return map[string]string{
		"describe":      call("deskdb_describe_base", map[string]any{"base": "HR", "detail": "full"}),
		"query":         call("deskdb_query_records", people(nil)),
		"fields":        call("deskdb_query_records", people(map[string]any{"fields": []string{"Salary", "Name"}})),
		"filter":        call("deskdb_query_records", people(map[string]any{"filter": map[string]any{"operator": "gt", "field": "Salary", "value": 900000}})),
		"filterBonus":   call("deskdb_query_records", people(map[string]any{"filter": map[string]any{"operator": "eq", "field": "Bonus", "value": 1975308}})),
		"sort":          call("deskdb_query_records", people(map[string]any{"sorts": []map[string]any{{"field": "Salary", "direction": "desc"}}})),
		"search":        call("deskdb_query_records", people(map[string]any{"search": "987654"})),
		"searchTool":    call("deskdb_search", map[string]any{"base": "HR", "text": "987654"}),
		"searchCode":    call("deskdb_search", map[string]any{"base": "HR", "text": personalCode}),
		"aggregate":     call("deskdb_aggregate", people(map[string]any{"metrics": []map[string]any{{"operator": "sum", "field": "Salary"}}})),
		"aggregateBy":   call("deskdb_aggregate", people(map[string]any{"groupBy": []string{"Salary"}})),
		"rollupTeams":   call("deskdb_query_records", map[string]any{"base": "HR", "table": "Teams"}),
		"get":           call("deskdb_get_record", people(map[string]any{"record": rec})),
		"history":       call("deskdb_record_history", people(map[string]any{"record": rec})),
		"vault":         call("deskdb_query_records", map[string]any{"base": "HR", "table": "Vault"}),
		"formulaCheck":  call("deskdb_check_expression", map[string]any{"base": "HR", "table": "People", "expression": "{Salary} * 2"}),
		"unknownTable?": call("deskdb_query_records", map[string]any{"base": "HR", "table": "People", "fields": []string{"Vault code"}}),
	}
}

func TestAnAgentWithoutTheCapabilityGetsNothingPersonal(t *testing.T) {
	h := newPersonalBase(t)
	enableMCP(h.ada)
	// A change to the salary gives the history a personal entry to hide.
	updateRecords(h.ada, h.people.ID, api.RecordPatch{ID: h.person.ID, Values: map[string]any{h.salary.ID.String(): 987654, h.note.ID.String(): "changed"}})

	m := h.agent(h.ada, "read")
	got := h.attack(m)
	for what, body := range got {
		for _, secret := range []string{personalSalary, personalBonus, personalCode} {
			if strings.Contains(body, secret) {
				t.Errorf("%s leaks %q: %s", what, secret, body)
			}
		}
	}
	// The ordinary parts still work.
	if !strings.Contains(got["query"], "changed") {
		t.Errorf("the query lost the visible note field: %s", got["query"])
	}

	// A request that names a personal field is answered with what the owner
	// can do, for every way of naming it.
	for _, what := range []string{"fields", "filter", "filterBonus", "sort", "unknownTable?"} {
		if !strings.Contains(got[what], refusal) {
			t.Errorf("%s: no word on what the owner can do: %s", what, got[what])
		}
	}
	// Reading the records says that fields were left out.
	for _, what := range []string{"query", "get"} {
		if !strings.Contains(got[what], refusal) || !strings.Contains(got[what], "do not report") {
			t.Errorf("%s: no hint that personal fields were left out: %s", what, got[what])
		}
	}
	// The description marks the fields and says how this token gets them. The
	// owner may see personal data, so the hidden fields are named.
	var d struct {
		Tables []struct {
			Table  string
			Fields []struct {
				Name           string
				Personal       bool
				PersonalAccess string
			}
		}
	}
	// The owner may see personal data, so the hidden fields are named.
	res := m.call("deskdb_describe_base", map[string]any{"base": "HR"})
	if err := json.Unmarshal(toJSON(map[string]any{"tables": res["data"].(map[string]any)["tables"]}), &d); err != nil {
		t.Fatal(err)
	}
	access := map[string]string{}
	for _, tbl := range d.Tables {
		for _, f := range tbl.Fields {
			if f.Personal {
				access[tbl.Table+"."+f.Name] = f.PersonalAccess
			}
		}
	}
	for _, want := range []string{"People.Salary", "People.Bonus", "People.Vault", "People.Vault code", "Teams.Payroll"} {
		if access[want] != "hidden" {
			t.Errorf("%s: personalAccess = %q, want hidden (all: %v)", want, access[want], access)
		}
	}
	if _, ok := access["People.Band"]; ok {
		t.Errorf("the band is marked not personal: %v", access)
	}

	// The export of the token, which is what the command line uses.
	plain := &client{t: t, base: h.s.url, http: &http.Client{Transport: bearerTransport{m.token}}}
	h.noSecret(t, "the export for the agent's token",
		plain.send(http.MethodPost, url("tables", h.people.ID.String(), "export"), api.ExportRequest{Format: "csv"}).body)
}

func TestAnAgentWithTheCapabilityAndItsOwnerSeeThem(t *testing.T) {
	h := newPersonalBase(t)
	enableMCP(h.ada)
	m := h.agent(h.ada, "read", "personal")
	res := m.call("deskdb_query_records", map[string]any{"base": "HR", "table": "People"})
	if body := string(toJSON(res)); !strings.Contains(body, personalSalary) || strings.Contains(body, refusal) {
		t.Errorf("a token with the capability: %s", body)
	}
	d := string(toJSON(m.call("deskdb_describe_base", map[string]any{"base": "HR", "detail": "full"})))
	if !strings.Contains(d, `"personalAccess":"clear"`) {
		t.Errorf("the description does not say the fields are clear: %s", d)
	}
}

func TestAnOwnerWithoutThePermissionDoesNotLearnTheFieldNames(t *testing.T) {
	h := newPersonalBase(t)
	enableMCP(h.ada)
	editor := h.roles[authz.RoleEditor]
	// The token has the capability, but its owner loses the permission.
	h.setPermission(true, "hr-editor@example.org", true)
	m := h.agent(editor, "read", "personal")
	h.setPermission(true, "hr-editor@example.org", false)
	for what, body := range h.attack(m) {
		// What the editor may not see is as unknown as any other field.
		for _, secret := range []string{personalSalary, personalBonus, personalCode} {
			if strings.Contains(body, secret) {
				t.Errorf("%s leaks %q: %s", what, secret, body)
			}
		}
		if what == "describe" || what == "query" || what == "get" || what == "vault" || what == "rollupTeams" {
			for _, name := range []string{"Salary", "Payroll", "Vault code"} {
				if strings.Contains(body, name) {
					t.Errorf("%s names %q to someone who may not know it exists: %s", what, name, body)
				}
			}
		}
		if what == "fields" && strings.Contains(body, refusal) {
			t.Errorf("an unnamed field is refused as personal data: %s", body)
		}
	}
	// It still learns that fields were left out.
	if body := h.attack(m)["query"]; !strings.Contains(body, "personal field(s) are left out") {
		t.Errorf("no count of left-out fields: %s", body)
	}
}
