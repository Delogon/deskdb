package integration

// M8-P17, relationship suggestions: table health finds a column that names
// records of another table and a column that copies a linked field, and the
// field conversion turns them into a link and a lookup.

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

type relationsSetup struct {
	t                            *testing.T
	s                            *server
	admin                        *client
	ws                           api.WorkspaceInfo
	base                         api.Base
	customers, orders            api.Table
	name, city, customer, copied api.Field
}

var relationCustomers = [][2]string{
	{"Acme Corp", "Hamburg"}, {"Bluebird Ltd", "Leeds"}, {"Cobalt Works", "Lyon"}, {"Dune Logistics", "Porto"},
	{"Elm Studio", "Turin"}, {"Fjord AS", "Bergen"}, {"Granite Oy", "Turku"}, {"Harbor Inc", "Malmo"},
	{"Iris GmbH", "Graz"}, {"Juniper SA", "Gent"},
}

// setupRelations makes ten customers and twenty orders that name them by
// hand, one of them a customer that does not exist.
func setupRelations(t *testing.T, s *server) relationsSetup {
	t.Helper()
	r := relationsSetup{t: t, s: s}
	r.admin, r.ws = s.admin()
	r.base = createBase(r.admin, r.ws.ID, "Sales")
	r.customers = createTable(r.admin, r.base.ID, "Customers")
	r.city = addField(r.admin, r.customers.ID, "City", "text", nil)
	r.name = r.customers.Fields[0]
	var inputs []api.RecordInput
	for _, c := range relationCustomers {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{r.name.ID.String(): c[0], r.city.ID.String(): c[1]}})
	}
	addRecordsWith(r.admin, r.customers.ID, inputs)

	r.orders = createTable(r.admin, r.base.ID, "Orders")
	r.customer = addField(r.admin, r.orders.ID, "Customer", "text", nil)
	r.copied = addField(r.admin, r.orders.ID, "City", "text", nil)
	inputs = nil
	for i := range 20 {
		c := relationCustomers[i%len(relationCustomers)]
		name := c[0]
		if i%2 == 1 {
			name = "  " + strings.ToUpper(name)
		}
		inputs = append(inputs, api.RecordInput{Values: map[string]any{
			r.orders.Fields[0].ID.String(): "Order " + strconv.Itoa(i), r.customer.ID.String(): name, r.copied.ID.String(): c[1],
		}})
	}
	inputs[19].Values[r.customer.ID.String()] = "Zeta Unknown"
	inputs[19].Values[r.copied.ID.String()] = ""
	addRecordsWith(r.admin, r.orders.ID, inputs)
	return r
}

func (r relationsSetup) sample() {
	r.t.Helper()
	if _, err := r.s.app.TableHealth.RunSample(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

func (r relationsSetup) finding(c *client, kind string) *tablehealth.FindingView {
	r.t.Helper()
	return findingOfKind(findingsOf(c, r.base.ID, r.orders.ID), kind)
}

func (r relationsSetup) preview(field api.Field, target string, options any) api.FieldConversionPreview {
	r.t.Helper()
	var p api.FieldConversionPreview
	r.admin.ok(http.MethodPost, url("fields", field.ID.String(), "conversion", "preview"),
		map[string]any{"type": target, "options": options}, &p)
	return p
}

func (r relationsSetup) confirm(field api.Field, target string, options any, token string) response {
	r.t.Helper()
	return r.admin.send(http.MethodPost, url("fields", field.ID.String(), "conversion"),
		map[string]any{"type": target, "options": options, "token": token})
}

func relationLinked(t *testing.T, c *client, tableID, fieldID uuid.UUID) int {
	t.Helper()
	linked := 0
	for _, rec := range query(c, tableID, api.RecordsQuery{}).Records {
		if list, ok := rec.Values[fieldID.String()].([]any); ok && len(list) > 0 {
			linked++
		}
	}
	return linked
}

func TestRelationSuggestionsLinkAndLookup(t *testing.T) {
	r := setupRelations(t, start(t))
	r.sample()
	f := r.finding(r.admin, "links.reference_candidate")
	if f == nil {
		t.Fatal("no reference suggestion for the customer column")
	}
	if f.Fields[0].ID != r.customer.ID || f.Evidence["targetTableName"] != "Customers" ||
		f.Evidence["distinct"] != float64(11) || f.Evidence["unmatched"] != float64(1) || f.Evidence["percent"] != float64(90) {
		t.Fatalf("finding: %+v", f)
	}
	if raw, _ := json.Marshal(f); strings.Contains(string(raw), "Zeta") {
		t.Fatalf("a finding carries a cell value: %s", raw)
	}

	options := map[string]any{"targetTableId": r.customers.ID, "unmatched": "create"}
	p := r.preview(r.customer, "link", options)
	if p.Link == nil || p.ConvertedRows != 19 || p.LossyRows != 1 || p.Link.MatchedValues != 10 ||
		p.Link.UnmatchedValues != 1 || p.Link.NewRecords != 1 || !slices.Equal(p.Link.Unmatched, []string{"Zeta Unknown"}) ||
		p.Link.CreateBlockedReason != "" || p.Background {
		t.Fatalf("preview: %+v %+v", p, p.Link)
	}

	// A record added to the target makes the preview stale.
	addRecordsWith(r.admin, r.customers.ID, []api.RecordInput{{Values: map[string]any{r.name.ID.String(): "zeta unknown"}}})
	r.confirm(r.customer, "link", options, p.Token).wantStatus(http.StatusConflict)
	trashed := query(r.admin, r.customers.ID, api.RecordsQuery{}).Records
	for _, rec := range trashed {
		if rec.Values[r.name.ID.String()] == "zeta unknown" {
			r.admin.ok(http.MethodPost, url("tables", r.customers.ID.String(), "records", "delete"),
				map[string]any{"ids": []uuid.UUID{rec.ID}}, nil)
		}
	}

	p = r.preview(r.customer, "link", options)
	var got api.Field
	r.confirm(r.customer, "link", options, p.Token).into(&got)
	if got.ID != r.customer.ID || got.Type != "link" || got.Name != "Customer" {
		t.Fatalf("converted field: %+v", got)
	}
	if n := len(query(r.admin, r.customers.ID, api.RecordsQuery{}).Records); n != 11 {
		t.Fatalf("customers = %d, want the unknown one created", n)
	}
	if n := relationLinked(t, r.admin, r.orders.ID, r.customer.ID); n != 20 {
		t.Fatalf("linked orders = %d, want 20", n)
	}
	var kept int
	if err := r.s.pool.QueryRow(context.Background(), `SELECT count(*) FROM deskdb.fields
		WHERE table_id = $1 AND name = 'Customer (before conversion)' AND deleted_at IS NOT NULL AND type = 'text'`,
		r.orders.ID).Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("the old column is not in the trash: %d %v", kept, err)
	}

	r.sample()
	if r.finding(r.admin, "links.reference_candidate") != nil {
		t.Fatal("the converted field is still suggested")
	}
	l := r.finding(r.admin, "links.lookup_candidate")
	if l == nil || l.Fields[0].ID != r.copied.ID || l.Evidence["targetFieldName"] != "City" {
		t.Fatalf("lookup suggestion: %+v", l)
	}
	lookup := map[string]any{"linkFieldId": r.customer.ID, "targetFieldId": r.city.ID}
	p = r.preview(r.copied, "lookup", lookup)
	if p.ConvertedRows != 19 || p.EmptyRows != 1 || p.LossyRows != 0 {
		t.Fatalf("lookup preview: %+v", p)
	}
	r.confirm(r.copied, "lookup", lookup, p.Token).into(&got)
	if got.Type != "lookup" || got.Name != "City" {
		t.Fatalf("lookup field: %+v", got)
	}
	rec := query(r.admin, r.orders.ID, api.RecordsQuery{}).Records[0]
	if raw, _ := json.Marshal(rec.Values[r.copied.ID.String()]); !strings.Contains(string(raw), "Hamburg") {
		t.Fatalf("lookup value: %s", raw)
	}
}

func TestRelationSuggestionPermissionsAndPersonalData(t *testing.T) {
	r := setupRelations(t, start(t))
	// Personal values are matched and never shown.
	r.admin.ok(http.MethodPatch, url("fields", r.customer.ID.String()), map[string]any{"personalData": true}, nil)
	r.sample()
	if r.finding(r.admin, "links.reference_candidate") == nil {
		t.Fatal("personal values are still matched")
	}
	p := r.preview(r.customer, "link", map[string]any{"targetTableId": r.customers.ID})
	if p.Link == nil || !p.Link.Personal || len(p.Link.Unmatched) != 0 || p.Link.UnmatchedValues != 1 || len(p.Samples) != 0 {
		t.Fatalf("preview of personal values: %+v %+v", p, p.Link)
	}

	// A viewer who may not see the target table gets no suggestion about it.
	viewer := r.s.member(r.ws.ID, "vi@example.org", "Vi", authz.RoleViewer)
	r.admin.ok(http.MethodPut, url("tables", r.customers.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "hide"}, Fields: []api.FieldAccessRule{},
	}, nil)
	if f := r.finding(viewer, "links.reference_candidate"); f != nil {
		t.Fatalf("a viewer sees a suggestion about a hidden table: %+v", f)
	}
	// Someone without the schema right cannot preview.
	viewer.send(http.MethodPost, url("fields", r.customer.ID.String(), "conversion", "preview"),
		map[string]any{"type": "link", "options": map[string]any{"targetTableId": r.customers.ID}}).wantStatus(http.StatusForbidden)
}

func TestRelationLinkInTheBackground(t *testing.T) {
	b := startBackground(t, 1300)
	codes := createTable(b.admin, b.table.BaseID, "Codes")
	var inputs []api.RecordInput
	for n := 1; n <= 500; n++ {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{codes.Fields[0].ID.String(): strconv.Itoa(n)}})
	}
	addRecordsWith(b.admin, codes.ID, inputs)
	h := holdAt(b, "backfill", 500, nil)
	options := map[string]any{"targetTableId": codes.ID, "unmatched": "create"}
	p := b.preview(b.code, "link", options)
	if !p.Background || p.ConvertedRows != 500 || p.LossyRows != 800 || p.Link.NewRecords != 800 {
		t.Fatalf("preview: %+v %+v", p, p.Link)
	}
	var got api.Field
	b.confirm(b.code, "link", options, p.Token).into(&got)
	if got.Type != "text" || got.Conversion == nil {
		t.Fatalf("field = %+v", got)
	}
	h.waitReached(t)
	// A record written during the backfill is linked too.
	addRecordsWith(b.admin, b.table.ID, []api.RecordInput{{Values: map[string]any{b.code.ID.String(): "7"}}})
	h.release()
	b.wait(b.code, "done")
	if f := fieldNamed(b.admin, getTable(b.admin, b.table.ID), "Code"); f.Type != "link" {
		t.Fatalf("field = %+v", f)
	}
	var links, records int
	if err := b.s.pool.QueryRow(context.Background(),
		`SELECT count(*), count(DISTINCT source_record_id) FROM deskdb.links WHERE field_id = $1`, b.code.ID).Scan(&links, &records); err != nil {
		t.Fatal(err)
	}
	if links != 1301 || records != 1301 {
		t.Fatalf("links = %d for %d records, want 1301", links, records)
	}
}

func TestImportSaysWhichColumnsNameRecords(t *testing.T) {
	r := setupRelations(t, start(t))
	inbox := createTable(r.admin, r.base.ID, "Inbox")
	var csv strings.Builder
	csv.WriteString("Ref\tClient\n")
	for i, c := range relationCustomers {
		csv.WriteString("R" + strconv.Itoa(i) + "\t" + c[0] + "\n")
	}
	csv.WriteString("R10\tNobody Ltd\n")
	refs := previewOf(t, r.admin, inbox.ID.String(), csv.String()).Suggestions.References
	if len(refs) != 1 || refs[0].Column != 1 || refs[0].TargetTableName != "Customers" || refs[0].Percent != 90 ||
		!slices.Equal(refs[0].Examples, []string{"Nobody Ltd"}) {
		t.Fatalf("references: %+v", refs)
	}

	editor := r.s.member(r.ws.ID, "ed@example.org", "Ed", authz.RoleEditor)
	r.admin.ok(http.MethodPut, url("tables", r.customers.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}, Fields: []api.FieldAccessRule{},
	}, nil)
	if refs := previewOf(t, editor, inbox.ID.String(), csv.String()).Suggestions.References; len(refs) != 0 {
		t.Fatalf("an import proposes a hidden table: %+v", refs)
	}
}
