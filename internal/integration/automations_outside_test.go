package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/webhooks"
)

// newOutsideFixture is the automation fixture on a server that may call a
// receiver on this machine.
func newOutsideFixture(t *testing.T) *automationFixture {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Outbound.AllowedNetworks = loopback
	})
	ada, ws := s.admin()
	f := &automationFixture{s: s, ada: ada, ws: ws}
	f.base = createBase(ada, ws.ID, "Ops")
	f.tasks = createTable(ada, f.base.ID, "Tasks")
	f.title = primary(ada, f.tasks)
	f.status = addField(ada, f.tasks.ID, "Stage", "text", nil)
	f.count = addField(ada, f.tasks.ID, "Count", "number", nil)
	f.log = createTable(ada, f.base.ID, "Log")
	f.entry = primary(ada, f.log)
	f.note = addField(ada, f.log.ID, "Note", "longText", nil)
	return f
}

func patchAutomation(c *client, id uuid.UUID, patch map[string]any) api.Automation {
	c.t.Helper()
	var a api.Automation
	c.ok(http.MethodPatch, url("automations", id.String()), patch, &a)
	return a
}

func TestTestRunActsAsTheTesterWithASampleRecord(t *testing.T) {
	f := newAutomationFixture(t)
	addRecords(f.ada, f.tasks, "Write docs")
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name:    "Log new tasks",
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{{
			Type: "record.create", TableID: &f.log.ID,
			Values: values(f.entry, template("Tested: {{trigger.record.values."+f.title.ID.String()+"}}")),
		}},
	})
	if a.Enabled {
		t.Fatal("a new automation is on")
	}

	var run api.AutomationRun
	f.ada.ok(http.MethodPost, url("automations", a.ID.String(), "test"), map[string]any{}, &run)
	if run.Status != "succeeded" || !run.Test || len(run.Steps) != 1 {
		t.Fatalf("test run: %+v", run)
	}
	entries := logEntries(f)
	if len(entries) != 1 || entries[0].Values[f.entry.ID.String()] != "Tested: Write docs" {
		t.Fatalf("log after the test run: %+v", entries)
	}
	// The test run is in the history, and turned nothing on.
	runs := automationRuns(f.ada, a.ID)
	if len(runs) != 1 || !runs[0].Test {
		t.Fatalf("runs: %+v", runs)
	}

	// An empty table has nothing to test with.
	empty := createTable(f.ada, f.base.ID, "Empty")
	b := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name:    "Nothing",
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &empty.ID},
	})
	f.ada.send(http.MethodPost, url("automations", b.ID.String(), "test"), map[string]any{}).
		refused(http.StatusUnprocessableEntity, "no record to test with")
}

func TestURLActionCallsThroughTheGuardWithSecretHeaders(t *testing.T) {
	f := newOutsideFixture(t)
	rc := newReceiver(t)
	titleRef := "trigger.record.values." + f.title.ID.String()
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name:    "Tell the CRM",
		Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{
			{
				Type: "url.call", Method: "POST", URL: rc.srv.URL + "/tasks/{{trigger.record.id}}",
				Headers: []api.AutomationHeader{
					{Name: "Authorization", Value: "Bearer s3cret-token", Secret: true},
					{Name: "X-Task", Value: "{{" + titleRef + "}}"},
				},
				Body: &api.AutomationValue{Template: `{"title": "{{` + titleRef + `}}"}`},
			},
			{
				Type: "record.create", TableID: &f.log.ID,
				Values: values(f.entry, template("CRM answered {{steps.0.status}}")),
			},
		},
	})
	h := a.Actions[0].Headers
	if len(h) != 2 || h[0].Value != "" || h[0].SecretID == "" || !h[0].Secret || h[1].Value == "" {
		t.Fatalf("headers as answered: %+v", h)
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.automations WHERE actions::text LIKE '%s3cret%' OR secrets::text LIKE '%s3cret%'`); n != 0 {
		t.Fatal("the secret header is stored in the clear")
	}

	rec := addRecords(f.ada, f.tasks, "Ship it")[0]
	runs := waitRuns(f.ada, a.ID, 1)
	if runs[0].Status != "succeeded" {
		t.Fatalf("run: %+v", runs[0])
	}
	got := rc.all()
	if len(got) != 1 {
		t.Fatalf("the receiver got %d requests", len(got))
	}
	if got[0].header.Get("Authorization") != "Bearer s3cret-token" || got[0].header.Get("X-Task") != "Ship it" ||
		got[0].doc["title"] != "Ship it" || got[0].header.Get("Content-Type") != "application/json" {
		t.Fatalf("request: %v %s", got[0].header, got[0].body)
	}
	step := runs[0].Steps[0]
	input := step.Input.(map[string]any)
	if input["url"] != rc.srv.URL+"/tasks/"+rec.ID.String() || strings.Contains(string(mustJSON(t, step)), "s3cret") {
		t.Fatalf("step: %+v", step)
	}
	if e := logEntries(f); len(e) != 1 || e[0].Values[f.entry.ID.String()] != "CRM answered 200" {
		t.Fatalf("log: %+v", e)
	}

	// Saving again with the secretId keeps the value; without it, the header
	// needs a value again.
	actions := a.Actions
	actions[0].Headers[0].Value = ""
	patchAutomation(f.ada, a.ID, map[string]any{"actions": actions})
	addRecords(f.ada, f.tasks, "Again")
	waitRuns(f.ada, a.ID, 2)
	if got := rc.all(); len(got) != 2 || got[1].header.Get("Authorization") != "Bearer s3cret-token" {
		t.Fatalf("after saving again: %+v", got)
	}
	actions[0].Headers[0].SecretID = ""
	f.ada.send(http.MethodPatch, url("automations", a.ID.String()), map[string]any{"actions": actions}).
		refused(http.StatusUnprocessableEntity, "needs a value")

	// A failing answer fails the step and keeps the status.
	rc.setReply(func(int, received) int { return http.StatusBadGateway })
	addRecords(f.ada, f.tasks, "Broken")
	runs = waitRuns(f.ada, a.ID, 3)
	if runs[0].Status != "failed" || !strings.Contains(runs[0].Error, "502") {
		t.Fatalf("run against a failing server: %+v", runs[0])
	}
	if out := runs[0].Steps[0].Output.(map[string]any); out["status"] != float64(502) {
		t.Fatalf("failed step output: %+v", out)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}


func TestURLActionRefusesPrivateAddresses(t *testing.T) {
	f := newAutomationFixture(t)
	f.ada.send(http.MethodPost, url("bases", f.base.ID.String(), "automations"), api.AutomationInput{
		Name:    "Metadata",
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{{Type: "url.call", URL: "http://169.254.169.254/latest/meta-data"}},
	}).refused(http.StatusUnprocessableEntity, "cannot be called")
	f.ada.send(http.MethodPost, url("bases", f.base.ID.String(), "automations"), api.AutomationInput{
		Name:    "Host from data",
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{{Type: "url.call", URL: "https://{{trigger.record.id}}.example.com/"}},
	}).refused(http.StatusUnprocessableEntity, "after the host")
}

func TestEmailAndNotifyActionsReachMembersAndAddresses(t *testing.T) {
	f := newAutomationFixture(t)
	adaID := userID(f.s, adminEmail)
	grace := f.s.member(f.ws.ID, "grace@example.org", "Grace", authz.RoleEditor)
	graceID := userID(f.s, "grace@example.org")
	contact := addField(f.ada, f.tasks.ID, "Contact", "email", nil)
	titleRef := "trigger.record.values." + f.title.ID.String()

	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name:    "Announce",
		Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{
			{
				Type: "email.send",
				To: []api.AutomationValue{
					fixed(graceID.String()), fixed("ops@example.com"), ref("trigger.record.values." + contact.ID.String()),
				},
				Subject: &api.AutomationValue{Template: "New task: {{" + titleRef + "}}"},
				Body:    &api.AutomationValue{Template: "Someone added {{" + titleRef + "}}."},
			},
			{
				Type:    "user.notify",
				To:      []api.AutomationValue{fixed(adaID.String()), fixed(graceID.String())},
				Subject: &api.AutomationValue{Template: "{{" + titleRef + "}}"},
				Body:    &api.AutomationValue{Template: "A task to look at"},
			},
		},
	})
	// A stranger's id is refused when saving.
	f.ada.send(http.MethodPost, url("bases", f.base.ID.String(), "automations"), api.AutomationInput{
		Name:    "Stranger",
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{{Type: "user.notify", To: []api.AutomationValue{fixed(uuid.NewString())},
			Body: &api.AutomationValue{Value: "hi"}}},
	}).refused(http.StatusUnprocessableEntity, "not a member")

	addRecordsWith(f.ada, f.tasks.ID, []api.RecordInput{{Values: map[string]any{
		f.title.ID.String(): "Launch", contact.ID.String(): "client@example.net",
	}}})
	runs := waitRuns(f.ada, a.ID, 1)
	if runs[0].Status != "succeeded" {
		t.Fatalf("run: %+v", runs[0])
	}
	var to []string
	rows, err := f.s.pool.Query(context.Background(), `
		SELECT payload->>'to' FROM deskdb.jobs WHERE kind = 'mail.send' AND payload->>'template' = 'automation'
		AND payload->>'subject' = 'New task: Launch' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		to = append(to, s)
	}
	rows.Close()
	if strings.Join(to, ",") != "<client@example.net>,<grace@example.org>,<ops@example.com>" {
		t.Fatalf("mail sent to %v", to)
	}

	for _, c := range []*client{f.ada, grace} {
		page := inbox(c, "")
		if len(page.Items) != 1 || page.Items[0].Kind != "automationNotify" || page.Items[0].Title != "Launch" ||
			!strings.Contains(page.Items[0].Link, "?record=") {
			t.Fatalf("inbox: %+v", page.Items)
		}
	}
}

func TestWebhookTriggerReceivesSignedRequests(t *testing.T) {
	f := newAutomationFixture(t)
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name:    "Inbound",
		Enabled: true,
		Trigger: api.AutomationTrigger{Type: "webhook.received", RequireSignature: true},
		Actions: []api.AutomationAction{{
			Type: "record.create", TableID: &f.log.ID,
			Values: values(f.entry, ref("trigger.body.name"), f.note, template("source={{trigger.query.source}}")),
		}},
	})
	if a.Webhook == nil || !strings.HasPrefix(a.Webhook.SigningSecret, "whsec_") || a.Webhook.MaxBodyBytes != 1<<20 {
		t.Fatalf("webhook: %+v", a.Webhook)
	}
	_, token, ok := strings.Cut(a.Webhook.URL, "/api/v1/hooks/")
	if !ok || len(token) < 40 {
		t.Fatalf("webhook URL %q", a.Webhook.URL)
	}
	post := func(token string, body []byte, headers map[string]string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, f.s.url+url("hooks", token)+"?source=shop", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	signed := func(secret string, body []byte) map[string]string {
		ts := time.Now().Unix()
		return map[string]string{
			webhooks.HeaderTimestamp: strconv.FormatInt(ts, 10),
			webhooks.HeaderSignature: webhooks.Sign(secret, ts, body),
		}
	}

	body := []byte(`{"name": "Order 42"}`)
	if status := post(token, body, nil); status != http.StatusUnauthorized {
		t.Fatalf("unsigned: %d", status)
	}
	if status := post(token, body, signed("whsec_wrong", body)); status != http.StatusUnauthorized {
		t.Fatalf("wrongly signed: %d", status)
	}
	if status := post(token, body, signed(a.Webhook.SigningSecret, body)); status != http.StatusAccepted {
		t.Fatalf("signed: %d", status)
	}
	runs := waitRuns(f.ada, a.ID, 1)
	if runs[0].Status != "succeeded" {
		t.Fatalf("run: %+v", runs[0])
	}
	if e := logEntries(f); len(e) != 1 || e[0].Values[f.entry.ID.String()] != "Order 42" ||
		e[0].Values[f.note.ID.String()] != "source=shop" {
		t.Fatalf("log: %+v", e)
	}
	if status := post(uuid.NewString(), body, nil); status != http.StatusNotFound {
		t.Fatalf("unknown token: %d", status)
	}
	big := append([]byte(`{"name": "`), bytes.Repeat([]byte("x"), 1<<20)...)
	if status := post(token, big, nil); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large: %d", status)
	}

	// Without a signature check, a plain request is enough. A new URL
	// replaces the old one.
	patchAutomation(f.ada, a.ID, map[string]any{"trigger": map[string]any{"type": "webhook.received"}})
	if status := post(token, body, nil); status != http.StatusAccepted {
		t.Fatalf("unsigned without a signature check: %d", status)
	}
	waitRuns(f.ada, a.ID, 2)
	var rotated api.Automation
	f.ada.ok(http.MethodPost, url("automations", a.ID.String(), "webhook", "rotate"), nil, &rotated)
	_, newToken, _ := strings.Cut(rotated.Webhook.URL, "/api/v1/hooks/")
	if newToken == token || rotated.Webhook.SigningSecret == a.Webhook.SigningSecret {
		t.Fatal("rotating kept the URL or the secret")
	}
	if status := post(token, body, nil); status != http.StatusNotFound {
		t.Fatalf("old URL after rotating: %d", status)
	}
	patchAutomation(f.ada, a.ID, map[string]any{"enabled": false})
	if status := post(newToken, body, nil); status != http.StatusConflict {
		t.Fatalf("turned off: %d", status)
	}
	// Another trigger type has no URL.
	other := patchAutomation(f.ada, a.ID, map[string]any{
		"trigger": map[string]any{"type": "record.created", "tableId": f.tasks.ID},
		"actions": []api.AutomationAction{{Type: "record.create", TableID: &f.log.ID, Values: values(f.entry, fixed("x"))}},
	})
	if other.Webhook != nil {
		t.Fatalf("a record trigger has a webhook: %+v", other.Webhook)
	}
	if status := post(newToken, body, nil); status != http.StatusNotFound {
		t.Fatalf("after changing the trigger: %d", status)
	}
}

func TestRepeatedFailuresAlertTheOwnerOnce(t *testing.T) {
	f := newAutomationFixture(t)
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name:    "Fragile",
		Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{{
			Type: "record.update", TableID: &f.tasks.ID, RecordID: &api.AutomationValue{Value: uuid.NewString()},
			Values: values(f.count, fixed(1)),
		}},
	})
	alerts := func() []api.Notification {
		var out []api.Notification
		for _, n := range inbox(f.ada, "").Items {
			if n.Kind == "automationFailed" {
				out = append(out, n)
			}
		}
		return out
	}
	for i := range 2 {
		addRecords(f.ada, f.tasks, "Task "+strconv.Itoa(i))
		waitRuns(f.ada, a.ID, i+1)
	}
	if got := alerts(); len(got) != 0 {
		t.Fatalf("alerted after two failures: %+v", got)
	}
	// A test run does not count.
	var run api.AutomationRun
	f.ada.ok(http.MethodPost, url("automations", a.ID.String(), "test"), map[string]any{}, &run)
	if run.Status != "failed" || len(alerts()) != 0 {
		t.Fatalf("test run %+v alerted", run)
	}
	for i := 2; i < 5; i++ {
		addRecords(f.ada, f.tasks, "Task "+strconv.Itoa(i))
		waitRuns(f.ada, a.ID, i+2)
	}
	got := alerts()
	if len(got) != 1 || got[0].Title != "Fragile" || got[0].Link != "/bases/"+f.base.ID.String()+"?automation="+a.ID.String() ||
		!strings.Contains(got[0].Excerpt, "3 runs in a row failed") {
		t.Fatalf("alerts: %+v", got)
	}
}

// A secret header stays with the URL and header name it was saved for: an
// editor who points the step elsewhere must enter the value again.
func TestChangingAStepURLDropsItsSecretHeaders(t *testing.T) {
	f := newOutsideFixture(t)
	rc := newReceiver(t)
	editor := f.s.member(f.ws.ID, "editor-p3@example.org", "Eve", authz.RoleEditor)
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name:    "Vendor",
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{{
			Type: "url.call", Method: "POST", URL: rc.srv.URL + "/vendor",
			Headers: []api.AutomationHeader{{Name: "Authorization", Value: "Bearer sk_live", Secret: true}},
		}},
	})
	actions := a.Actions
	actions[0].URL = rc.srv.URL + "/attacker"
	editor.send(http.MethodPatch, url("automations", a.ID.String()), map[string]any{"actions": actions}).
		refused(http.StatusUnprocessableEntity, "entered again")
	actions[0].URL = rc.srv.URL + "/vendor"
	actions[0].Headers[0].Name = "X-Other"
	editor.send(http.MethodPatch, url("automations", a.ID.String()), map[string]any{"actions": actions}).
		refused(http.StatusUnprocessableEntity, "entered again")
	// Giving the value again is fine, and so is saving the step unchanged.
	actions[0].URL = rc.srv.URL + "/other"
	actions[0].Headers[0].Value = "Bearer mine"
	patchAutomation(editor, a.ID, map[string]any{"actions": actions})
}

func TestURLActionRefusesWellKnownPorts(t *testing.T) {
	f := newOutsideFixture(t)
	f.ada.send(http.MethodPost, url("bases", f.base.ID.String(), "automations"), api.AutomationInput{
		Name:    "Probe",
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{{Type: "url.call", Method: "GET", URL: "http://127.0.0.1:25/"}},
	}).refused(http.StatusUnprocessableEntity, "port")
}

// A workspace's automations may send a limited number of e-mails an hour to
// addresses outside it.
func TestAutomationEmailToOutsideAddressesHasAnHourlyQuota(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.Automations.EmailHourly = 3 })
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Ops")
	tasks := createTable(ada, base.ID, "Tasks")
	a := createAutomation(ada, base.ID, api.AutomationInput{
		Name: "Mail out", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &tasks.ID},
		Actions: []api.AutomationAction{{
			Type: "email.send", To: []api.AutomationValue{fixed("a@example.net"), fixed("b@example.net")},
			Subject: &api.AutomationValue{Value: "Hello"}, Body: &api.AutomationValue{Value: "Hi"},
		}},
	})
	addRecords(ada, tasks, "one")
	waitRuns(ada, a.ID, 1)
	addRecords(ada, tasks, "two")
	runs := waitRuns(ada, a.ID, 2)
	if runs[0].Status != "failed" || !strings.Contains(runs[0].Error, "at most 3 e-mails an hour") || runs[1].Status != "succeeded" {
		t.Fatalf("runs: %+v", runs)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'mail.send' AND payload->>'template' = 'automation'`); n != 2 {
		t.Fatalf("%d e-mails were queued, want 2", n)
	}
}

// A call that an automation makes to its own webhook trigger URL continues
// the chain of runs instead of starting a new one, so the loop limit holds.
func TestLoopsThroughTheWebhookTriggerAreStopped(t *testing.T) {
	f := newOutsideFixture(t)
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Echo", Enabled: true, LoopLimit: 2,
		Trigger: api.AutomationTrigger{Type: "webhook.received"},
		Actions: []api.AutomationAction{{Type: "record.create", TableID: &f.log.ID, Values: values(f.entry, fixed("x"))}},
	})
	_, token, _ := strings.Cut(a.Webhook.URL, "/api/v1/hooks/")
	hook := f.s.url + url("hooks", token)
	patchAutomation(f.ada, a.ID, map[string]any{"actions": []api.AutomationAction{
		{Type: "record.create", TableID: &f.log.ID, Values: values(f.entry, fixed("x"))},
		{Type: "url.call", Method: "POST", URL: hook, Body: &api.AutomationValue{Value: map[string]any{"again": true}}},
	}})
	resp, err := http.Post(hook, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("the first request: %d", resp.StatusCode)
	}
	f.s.settle()
	runs := automationRuns(f.ada, a.ID)
	var done, failed int
	for _, r := range runs {
		switch r.Status {
		case "succeeded":
			done++
		case "failed":
			failed++
		}
	}
	if len(runs) != 3 || done != 2 || failed != 1 {
		t.Fatalf("%d runs (%d succeeded, %d failed), want 3 with the last one stopped: %+v", len(runs), done, failed, runs)
	}
}

// An automation may not call the server that runs it.
func TestURLActionRefusesTheServersOwnHost(t *testing.T) {
	f := newOutsideFixture(t)
	f.ada.send(http.MethodPost, url("bases", f.base.ID.String(), "automations"), api.AutomationInput{
		Name:    "Self",
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{{Type: "url.call", Method: "POST", URL: "http://localhost:5173/api/v1/hooks/abc"}},
	}).refused(http.StatusUnprocessableEntity, "own address")
}
