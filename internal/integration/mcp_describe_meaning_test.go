package integration

// M7-D18 with M7-D14 and M7-D16: describe_base names the fields a search by
// meaning reaches (only those the token's person reads in full), and says how
// far a summary table is computed.

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/embeddings"
	"github.com/Delogon/deskdb/internal/testutil"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

func TestMCPDescribeBaseNamesTheFieldsSearchableByMeaning(t *testing.T) {
	f := newEmbFixture(t)
	enableMCP(f.admin)
	internal := addField(f.admin, f.table.ID, "Internal", "longText", nil)
	f.table = getTable(f.admin, f.table.ID)
	main := primary(f.admin, f.table)
	addRecordsWith(f.admin, f.table.ID, []api.RecordInput{{Values: map[string]any{
		main.ID.String(): "T1", f.notes.ID.String(): "printer jam", internal.ID.String(): "reboot the printer",
	}}})
	scoped := createGrantToken(f.admin, "scoped", api.TokenGrant{WorkspaceID: f.ws.ID, BaseIDs: []uuid.UUID{f.base.ID}, Capabilities: []string{"read"}})
	all := createGrantToken(f.admin, "all", api.TokenGrant{WorkspaceID: f.ws.ID, Capabilities: []string{"read"}})
	editor := f.s.member(f.ws.ID, "reader@example.org", "Reader", authz.RoleEditor)
	hidden := createGrantToken(editor, "editor", api.TokenGrant{WorkspaceID: f.ws.ID, Capabilities: []string{"read"}})
	describe := func(secret string) map[string]any {
		return mcpClient{t: t, s: f.s, token: secret}.call("deskdb_describe_base", map[string]any{"base": "Support"})
	}

	// Without vectors no field is searchable by meaning, and the word is absent.
	if tb := tableOf(describe(all.Secret), "Tickets"); tb["searchableByMeaning"] != nil {
		t.Errorf("before any vectors: %v", tb)
	}
	f.enable(f.notes.ID)
	f.enable(internal.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)
	f.waitState(internal.ID, embeddings.StateReady)
	f.settle()

	for name, secret := range map[string]string{"all bases": all.Secret, "one base": scoped.Secret} {
		got := strs(tableOf(describe(secret), "Tickets")["searchableByMeaning"])
		if !slices.Equal(got, []string{"Description", "Internal"}) {
			t.Errorf("%s: searchable by meaning %v", name, got)
		}
	}

	// A person who may not read a field in full has no hint about its vectors.
	f.admin.ok(http.MethodPut, url("tables", f.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: internal.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}},
	}, nil)
	res := describe(hidden.Secret)
	tb := tableOf(res, "Tickets")
	if got := strs(tb["searchableByMeaning"]); !slices.Equal(got, []string{"Description"}) {
		t.Errorf("the editor: searchable by meaning %v", got)
	}
	if strings.Contains(strings.ToLower(res["hint"].(string)+fmt.Sprint(tb)), "internal") {
		t.Errorf("the hidden field shows in the editor's description: %v", tb)
	}
	if got := strs(tableOf(describe(all.Secret), "Tickets")["searchableByMeaning"]); !slices.Equal(got, []string{"Description", "Internal"}) {
		t.Errorf("the owner: %v", got)
	}
}

func TestMCPDescribeBaseSaysHowCurrentASummaryIs(t *testing.T) {
	f := newShapesFixture(t)
	readings := f.readings(48)
	var made api.TableSummary
	f.ada.ok(http.MethodPost, retentionURL(readings.ID, f.base.ID, "/summaries"), manage.SummaryInput{
		Name: "Readings by day", Bucket: "day", Series: []uuid.UUID{fieldNamed(f.ada, readings, "Sensor").ID},
		Values: []manage.SummaryPick{{FieldID: fieldNamed(f.ada, readings, "Value").ID, Aggregates: []string{"avg"}}},
	}, &made)

	for name, m := range map[string]mcpClient{"full": f.full, "read": f.read, "scoped": f.scoped} {
		tb := tableOf(m.call("deskdb_describe_base", map[string]any{"base": "Plant"}), "Readings by day")
		if tb["storage"] != "summary" || tb["summaryOf"] != "Readings" {
			t.Fatalf("%s: the summary is %v", name, tb)
		}
		line, _ := tb["timeSeries"].(map[string]any)
		if line["summaryState"] == nil {
			t.Errorf("%s: no state for the summary: %v", name, tb)
		}
	}
	// Once filled, the state is current and says up to when.
	var line map[string]any
	testutil.EventuallyState(t, 30*time.Second, "the summary to be current", func() (bool, string) {
		if err := f.s.app.Summaries.Refresh(t.Context(), made.ID); err != nil {
			t.Fatal(err)
		}
		line, _ = tableOf(f.read.call("deskdb_describe_base", map[string]any{"base": "Plant"}), "Readings by day")["timeSeries"].(map[string]any)
		return line["summaryState"] == "current", fmt.Sprintf("it stays %v", line)
	})
	up, err := time.Parse(time.RFC3339, line["currentUpTo"].(string))
	if err != nil || up.Before(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("current up to %v (%v)", line["currentUpTo"], err)
	}
}
