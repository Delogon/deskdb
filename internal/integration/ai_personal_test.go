package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/ai/nl"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
)

// M6-A21: "Personal data may be sent to the AI provider", per workspace, off
// by default.

func init() {
	auditedElsewhere[audit.WorkspaceAIPersonalUpdate] = "TestAIPersonalDataSwitchIsAnOwnersAuditedChoice"
}

type aiWorkspaceState struct {
	Enabled      bool
	Host         string
	HostLocal    bool
	PersonalData bool
}

func aiState(c *client, wsID uuid.UUID) aiWorkspaceState {
	c.t.Helper()
	var st aiWorkspaceState
	c.ok(http.MethodGet, url("workspaces", wsID.String(), "ai"), nil, &st)
	return st
}

func setPersonalAI(c *client, wsID uuid.UUID, on bool, host string) response {
	body := map[string]any{"enabled": true, "monthlyTokenBudget": 0, "personalData": on}
	if host != "" {
		body["personalDataHost"] = host
	}
	return c.send(http.MethodPut, url("workspaces", wsID.String(), "ai"), body)
}

func TestAIPersonalDataSwitchIsAnOwnersAuditedChoice(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	m := newFakeModel(t)
	editor := s.member(ws.ID, "ed@example.org", "Ed", authz.RoleEditor)

	// Off by default; nothing to switch on without a provider.
	setWorkspaceAI(t, ada, ws.ID, true, 0).wantStatus(http.StatusOK)
	if aiState(ada, ws.ID).PersonalData {
		t.Fatal("personal data for the provider is on by default")
	}
	setPersonalAI(ada, ws.ID, true, "127.0.0.1").wantStatus(http.StatusConflict)
	configureAI(t, ada, m, nil).wantStatus(http.StatusOK)

	st := aiState(ada, ws.ID)
	if !st.HostLocal || st.Host == "" {
		t.Errorf("the dialog needs the host and whether it is on this network: %+v", st)
	}
	// Only an owner, and only for the host the dialog showed.
	setPersonalAI(editor, ws.ID, true, st.Host).wantStatus(http.StatusForbidden)
	setPersonalAI(ada, ws.ID, true, "").wantStatus(http.StatusUnprocessableEntity)
	setPersonalAI(ada, ws.ID, true, "elsewhere.example").wantStatus(http.StatusUnprocessableEntity)
	if aiState(ada, ws.ID).PersonalData {
		t.Fatal("a refused request switched it on")
	}
	setPersonalAI(ada, ws.ID, true, strings.ToUpper(st.Host)).wantStatus(http.StatusOK)
	if !aiState(ada, ws.ID).PersonalData {
		t.Fatal("the switch did not turn on")
	}
	// A request that does not mention it leaves it alone.
	setWorkspaceAI(t, ada, ws.ID, true, 0).wantStatus(http.StatusOK)
	if !aiState(ada, ws.ID).PersonalData {
		t.Error("an unrelated change switched personal data off")
	}
	setPersonalAI(ada, ws.ID, false, "").wantStatus(http.StatusOK)
	if aiState(ada, ws.ID).PersonalData {
		t.Error("the switch did not turn off")
	}

	var got []api.AuditEvent
	for _, e := range auditPage(ada, ws.ID, "").Events {
		if e.Action == string(audit.WorkspaceAIPersonalUpdate) {
			got = append(got, e)
		}
	}
	if len(got) != 2 || got[0].Details["enabled"] != false || got[1].Details["enabled"] != true || got[1].Details["host"] != st.Host {
		t.Errorf("audit events: %+v", got)
	}
}

func TestAIPersonalDataGoesOffWhenTheProviderChanges(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	olga := s.member(ws.ID, "olga@example.org", "Olga", authz.RoleOwner)
	first, second := newFakeModel(t), newFakeModel(t)
	configureAI(t, ada, first, nil).wantStatus(http.StatusOK)
	setWorkspaceAI(t, ada, ws.ID, true, 0).wantStatus(http.StatusOK)
	setPersonalAI(ada, ws.ID, true, aiState(ada, ws.ID).Host).wantStatus(http.StatusOK)

	// The same provider with another model and the key kept: still on.
	body := aiBody(first, map[string]any{"model": "other-model", "apiKey": nil})
	ada.send(http.MethodPut, url("admin", "ai"), body).wantStatus(http.StatusOK)
	if !aiState(ada, ws.ID).PersonalData {
		t.Fatal("a new model for the same provider switched personal data off")
	}

	// Another provider: off, in the audit log, and the other owner is told.
	configureAI(t, ada, second, nil).wantStatus(http.StatusOK)
	if aiState(ada, ws.ID).PersonalData {
		t.Fatal("personal data stays on after the provider changed")
	}
	found := false
	for _, e := range auditPage(ada, ws.ID, "").Events {
		if e.Action == string(audit.WorkspaceAIPersonalUpdate) && e.Details["reason"] == "provider_changed" && e.Details["enabled"] == false {
			found = true
		}
	}
	if !found {
		t.Error("no audit entry for the switch going off")
	}
	told := false
	for _, n := range inbox(olga, "").Items {
		if n.Kind == "aiPersonalOff" {
			told = true
		}
	}
	if !told {
		t.Errorf("the other owner was not told: %+v", inbox(olga, "").Items)
	}
}

func TestAIPersonalSamplesGoOnlyWhereAllowedAndOnlyForThoseWhoSeeThem(t *testing.T) {
	n := newNLFixture(t)
	mail := addField(n.admin, n.table.ID, "Contact", "email", nil)
	var inputs []api.RecordInput
	for _, owner := range []string{"Ana", "Ben", "Cleo"} {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{
			n.f["Name"].ID.String(): "Task " + owner, n.f["Owner"].ID.String(): owner,
			mail.ID.String(): strings.ToLower(owner) + "@example.org",
		}})
	}
	addRecordsWith(n.admin, n.table.ID, inputs)
	n.answer(reply("x", match("all", conds(cond("Owner", "eq", "Ana")))))
	if err := n.s.app.Settings.Update(t.Context(), aiActor(n.s).UserID, map[string]any{nl.KeySamples: true}); err != nil {
		t.Fatal(err)
	}
	n.admin.ok(http.MethodPatch, url("fields", n.f["Owner"].ID.String()), map[string]any{"personalData": true}, nil)
	n.admin.ok(http.MethodPatch, url("fields", mail.ID.String()), map[string]any{"personalData": true}, nil)
	editor := n.s.member(n.ws.ID, "ed@example.org", "Ed", authz.RoleEditor)

	prompt := func(c *client) string {
		t.Helper()
		n.suggest(c, "owned by ana").wantStatus(http.StatusOK)
		return n.model.lastPrompt()
	}
	// Off (the default): no personal value, whoever asks; names and types are sent.
	if p := prompt(n.admin); strings.Contains(p, `"Ben"`) || strings.Contains(p, "@example.org") || !strings.Contains(p, `"Owner"`) {
		t.Errorf("the switch is off, the prompt is:\n%s", p)
	}

	// On: values of personal fields go for the owner, and e-mail addresses in
	// them stay as they are, while the redaction of everything else stays.
	setPersonalAI(n.admin, n.ws.ID, true, aiState(n.admin, n.ws.ID).Host).wantStatus(http.StatusOK)
	p := prompt(n.admin)
	if !strings.Contains(p, `"Ben"`) || !strings.Contains(p, "ben@example.org") {
		t.Errorf("the switch is on and the owner sees the values, the prompt is:\n%s", p)
	}
	n.suggest(n.admin, "contact ana@example.org or call 0049 170 1234567").wantStatus(http.StatusOK)
	if p := n.model.lastPrompt(); strings.Contains(p, "0049 170 1234567") || strings.Contains(p, "[PHONE_") == false {
		t.Errorf("the rest of the request is not redacted:\n%s", p)
	}

	// A person who may not see them never causes them to be sent.
	if p := prompt(editor); strings.Contains(p, `"Ben"`) || strings.Contains(p, "@example.org") {
		t.Errorf("personal values were sent for a person who may not see them:\n%s", p)
	}
}

func TestAIWithFieldsRefusesPersonalFieldsForSomeoneWhoMayNotSeeThem(t *testing.T) {
	n := newNLFixture(t)
	n.admin.ok(http.MethodPatch, url("fields", n.f["Owner"].ID.String()), map[string]any{"personalData": true}, nil)
	n.s.member(n.ws.ID, "ed@example.org", "Ed", authz.RoleEditor)
	setPersonalAI(n.admin, n.ws.ID, true, aiState(n.admin, n.ws.ID).Host).wantStatus(http.StatusOK)
	ctx := t.Context()
	for who, email := range map[string]string{"owner": adminEmail, "editor": "ed@example.org"} {
		cl, err := n.s.app.AI.For(ctx, auth.Actor{UserID: userID(n.s, email)}, n.ws.ID, ai.FeatureFilter)
		if err != nil {
			t.Fatal(err)
		}
		_, err = cl.WithFields(ctx, n.f["Owner"].ID)
		if (who == "owner") != (err == nil) {
			t.Errorf("%s: %v", who, err)
		}
	}
}
