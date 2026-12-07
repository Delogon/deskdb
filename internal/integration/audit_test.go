package integration

import (
	"context"
	"encoding/csv"
	"net/http"
	neturl "net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auditlog"
	"github.com/Delogon/deskdb/internal/authz"
)

// auditedBy is the audit action each endpoint of the role matrix records
// when it succeeds. Every case of roleCases is either here or in
// auditReadOnly, so a new endpoint has to decide what it records.
var auditedBy = map[string]audit.Action{
	"renameWorkspace":           audit.WorkspaceRename,
	"updateWorkspaceSecurity":   audit.WorkspaceSecurityUpdate,
	"updateWorkspaceSortLocale": audit.WorkspaceSortLocaleUpdate, // M5-S10
	"updateWorkspaceTimeZone":   audit.WorkspaceTimeZoneUpdate,
	"updateWorkspaceMember":     audit.MemberRoleChange,
	"removeWorkspaceMember":     audit.MemberRemove,
	"createInvitation":          audit.InvitationCreate,
	"createInvitationLink":      audit.InvitationCreate,
	"resendInvitation":          audit.InvitationResend,
	"revokeInvitation":          audit.InvitationRevoke,
	"createBase":                audit.BaseCreate,
	"updateBase":                audit.BaseUpdate,
	"trashBase":                 audit.BaseTrash,
	"exportBaseTemplate":        audit.BaseExport,
	"importBaseTemplate":        audit.BaseImport,
	"createTable":               audit.TableCreate,
	"reorderTables":             audit.TableReorder,
	"renameTable":               audit.TableRename,
	"duplicateTable":            audit.TableDuplicate,
	"trashTable":                audit.TableTrash,
	"createField":               audit.FieldCreate,
	"updateField":               audit.FieldUpdate,
	"reorderFields":             audit.FieldReorder,
	"duplicateField":            audit.FieldDuplicate,
	"trashField":                audit.FieldTrash,
	"confirmFieldConversion":    audit.FieldConvert,
	"addSelectOption":           audit.FieldAddOption,
	"mergeSelectOptions":        audit.FieldMergeOptions,
	"createRecords":             audit.RecordsCreate,
	"updateRecords":             audit.RecordsUpdate,
	"deleteRecords":             audit.RecordsDelete,
	"uploadAttachment":          audit.RecordsAttachments,
	"deleteAttachment":          audit.RecordsAttachments,
	"createView":                audit.ViewCreate,
	"updateView":                audit.ViewUpdate,
	"duplicateView":             audit.ViewDuplicate,
	"reorderViews":              audit.ViewReorder,
	"trashView":                 audit.ViewTrash,
	"publishViewLink":           audit.ShareLinkPublish,
	"revokeViewLink":            audit.ShareLinkRevoke,
	"publishForm":               audit.FormPublish,
	"revokeForm":                audit.FormRevoke,
	"importRecords":             audit.RecordsImport,
	"exportRecords":             audit.RecordsExport,
	"restoreFromTrash":          audit.TrashRestore,
	"restoreTrashedRecords":     audit.TrashRestore,
	"purgeFromTrash":            audit.TrashPurge,
	"exportAuditEvents":         audit.AuditExport,
	"createWebhook":             audit.WebhookCreate,
	"updateWebhook":             audit.WebhookUpdate,
	"deleteWebhook":             audit.WebhookDelete,
	"rotateWebhookSecret":       audit.WebhookSecretRotate,
	"redeliverWebhookDelivery":  audit.WebhookRedeliver,
	"setBaseRole":               audit.PermissionBaseRole,
	"setTablePermissions":       audit.PermissionTable,
	"createAutomation":          audit.AutomationCreate,
	"updateAutomation":          audit.AutomationUpdate,
	"deleteAutomation":          audit.AutomationDelete,
	"testAutomation":            audit.AutomationTest,
	"rotateAutomationWebhook":   audit.AutomationWebhookRotate,
	"createRecordComment":       audit.CommentCreate,
	"updateRecordComment":       audit.CommentUpdate,
	"deleteRecordComment":       audit.CommentDelete,
	"uploadCommentAttachment":   audit.CommentUpdate,
	"deleteCommentAttachment":   audit.CommentUpdate,
	"undoChange":                audit.ChangeUndo, // M6-A02
}

// auditReadOnly are the endpoints of the matrix that change nothing and
// record nothing.
var auditReadOnly = []string{
	"getWorkspace", "getWorkspaceSortLocale", "getWorkspaceTimeZone", "listWorkspaceMembers", "listInvitations", "listBases", "getBase", "getBaseOverview", "searchBase",
	"listTables", "getTable", "listFields", "getField", "listViews", "getView", "getTableImpact",
	"getFieldImpact", "previewFieldConversion", "queryRecords", "queryRecordGroups",
	"queryRecordSummaries", "aggregateRecords", "getRecord", "listRecordHistory", "attachmentDownloadTicket",
	"readAttachment", "attachmentArchive", "previewImport", "listTrash", "listAuditEvents", "verifyAuditLog",
	"listWebhooks", "getWebhook", "listWebhookDeliveries", "getWebhookDelivery",
	"getBasePermissions",
	"listAutomations", "getAutomation", "listAutomationRuns",
	"listRecordComments", "listMentionableMembers", "commentAttachmentTicket", "readCommentAttachment",
	"listChanges", "getChange", // M6-A02
}

// auditedElsewhere are the actions recorded outside the role matrix, and the
// test that shows each one.
var auditedElsewhere = map[audit.Action]string{
	audit.AuthSetup:        "TestInstanceEventsStayOutOfTheWorkspaceLog",
	audit.AuthSignIn:       "TestInstanceEventsStayOutOfTheWorkspaceLog",
	audit.AuthSignInFailed: "TestInstanceEventsStayOutOfTheWorkspaceLog",
	audit.AuthSignOut:      "TestInstanceEventsStayOutOfTheWorkspaceLog",
	audit.APITokenCreate:   "TestInstanceEventsStayOutOfTheWorkspaceLog",
	audit.APITokenRevoke:   "TestInstanceEventsStayOutOfTheWorkspaceLog",
	audit.WorkspaceCreate:  "TestInstanceEventsStayOutOfTheWorkspaceLog",
	audit.MemberLeave:      "TestInstanceEventsStayOutOfTheWorkspaceLog",
	audit.AuthSignUp:       "sso_test.go",
	// #84 snapshots
	audit.SnapshotTake:             "TestSnapshotRestoreGivesBackTheSnapshotsData",
	audit.SnapshotRestore:          "TestSnapshotRestoreGivesBackTheSnapshotsData",
	audit.SnapshotFork:             "TestSnapshotForkIsIndependentOfItsSource",
	audit.SnapshotDelete:           "TestSnapshotForkIsIndependentOfItsSource",
	audit.SnapshotDailyFailed:      "TestDailySnapshotFailureStaysWithItsBase", // M4 review D6
	audit.FieldConvertStart:        "TestBackgroundConversionKeepsUpWithWrites",
	audit.FieldConvertCancel:       "TestBackgroundConversionCanBeCancelled",
	audit.FieldConvertFail:         "TestBackgroundConversionRollsBackWhenTheSwapIsRefused",
	audit.AuthIdentityLink:         "sso_test.go",
	audit.AuthIdentityUnlink:       "identity_test.go",
	audit.InvitationRequest:        "TestInvitationLinks",
	audit.InvitationAccept:         "TestAnEmailInvitationOpensAnAccountWhileRegistrationIsClosed",
	audit.SecretKeyAdd:             "secrets/store_test.go",
	audit.AuthFactorAdd:            "two_factor_test.go",
	audit.AuthFactorRemove:         "two_factor_test.go",
	audit.AuthRecoveryCodesReplace: "two_factor_test.go",
	audit.AuthReauthenticate:       "two_factor_test.go",
	audit.WebhookDisable:           "TestWebhooksAreDisabledAfterFailuresAndRedeliver",
	audit.AutomationEnable:         "TestAutomationChangesAreAudited",
	audit.AutomationDisable:        "TestAutomationChangesAreAudited",

	// #77 admin
	audit.AdminSettingUpdate:        "admin_test.go",
	audit.AdminUserGrantAdmin:       "admin_test.go",
	audit.AdminUserRevokeAdmin:      "admin_test.go",
	audit.AdminUserDisable:          "admin_test.go",
	audit.AdminUserEnable:           "admin_test.go",
	audit.AdminUserResetFactors:     "admin_test.go",
	audit.AdminUserPasswordReset:    "admin_test.go",
	audit.AdminWorkspaceQuotaUpdate: "admin_test.go",
	audit.AuthPasswordReset:         "admin_test.go",

	// #86 operations
	audit.AdminLogLevelChange:   "ops_test.go",
	audit.AdminJobRetry:         "ops_test.go",
	audit.AdminJobDiscard:       "ops_test.go",
	audit.AdminCollationReindex: "sorting_test.go", // M5-S10
	audit.AdminEmailPasswordSet: "ops_test.go",
	audit.AdminEmailTestSent:    "ops_test.go",

	// #83 backups
	audit.AdminBackupSecretUpdate: "backups_test.go",
	audit.AdminBackupRun:          "backups_test.go",
	audit.AdminBackupDownload:     "backups_test.go",
	// M5-S07 further backup targets
	audit.AdminBackupTargetCreate: "backup_targets_test.go",
	audit.AdminBackupTargetUpdate: "backup_targets_test.go",
	audit.AdminBackupTargetDelete: "backup_targets_test.go",
	audit.AdminBackupTargetTest:   "backup_targets_test.go",

	// M5-S03 recovery kit
	audit.RecoveryKitShow:    "recovery_kit_test.go",
	audit.RecoveryKitConfirm: "recovery_kit_test.go",
	audit.RecoveryKeyRotate:  "recovery_kit_test.go",
	// M5-S05 alerts
	audit.AdminAlertAcknowledge:    "alerts_test.go",
	audit.AdminAlertChannelsUpdate: "alerts_test.go",
	// M5-S08 disk-full guard
	audit.AdminBallastRelease: "diskguard_test.go",
}

// failAudit makes every audit write of the action fail until the returned
// function is called, so a test can see what a failed write takes with it.
func failAudit(s *server) (fail func(audit.Action), stop func()) {
	s.t.Helper()
	ctx := context.Background()
	for _, stmt := range []string{
		`CREATE TABLE deskdb.test_audit_fail (action text PRIMARY KEY)`,
		`CREATE FUNCTION deskdb.test_audit_fail() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF EXISTS (SELECT 1 FROM deskdb.test_audit_fail WHERE action = NEW.action) THEN
				RAISE EXCEPTION 'audit write refused by the test';
			END IF;
			RETURN NEW;
		END $$`,
		`CREATE TRIGGER test_audit_fail BEFORE INSERT ON deskdb.audit_events
		 FOR EACH ROW EXECUTE FUNCTION deskdb.test_audit_fail()`,
	} {
		if _, err := s.owner().Exec(ctx, stmt); err != nil {
			s.t.Fatalf("install the failing audit trigger: %v", err)
		}
	}
	stop = func() {
		_, _ = s.owner().Exec(ctx, `DROP TRIGGER IF EXISTS test_audit_fail ON deskdb.audit_events`)
		_, _ = s.owner().Exec(ctx, `DROP FUNCTION IF EXISTS deskdb.test_audit_fail()`)
		_, _ = s.owner().Exec(ctx, `DROP TABLE IF EXISTS deskdb.test_audit_fail`)
	}
	s.t.Cleanup(stop)
	fail = func(a audit.Action) {
		s.t.Helper()
		if _, err := s.pool.Exec(ctx, `DELETE FROM deskdb.test_audit_fail`); err != nil {
			s.t.Fatal(err)
		}
		if a == "" {
			return
		}
		if _, err := s.pool.Exec(ctx, `INSERT INTO deskdb.test_audit_fail VALUES ($1)`, string(a)); err != nil {
			s.t.Fatal(err)
		}
	}
	return fail, stop
}

// TestEveryCataloguedActionIsRecorded drives every endpoint of the role
// matrix as an owner and checks the event it records. It then makes that
// event's write fail and checks the request fails with it: the event is
// written on the request's own path, inside its transaction, so a change is
// never made without its event.
func TestEveryCataloguedActionIsRecorded(t *testing.T) {
	f := newRoleFixture(t)
	owner := f.members[authz.RoleOwner]
	ownerID := userID(f.s, "role-owner@example.org")

	seen := map[audit.Action]bool{}
	for _, rc := range roleCases {
		action, audited := auditedBy[rc.op]
		if !audited {
			if !slices.Contains(auditReadOnly, rc.op) {
				t.Errorf("%s is neither in auditedBy nor in auditReadOnly", rc.op)
			}
			continue
		}
		if _, ok := audit.Lookup(action); !ok {
			t.Errorf("%s records %s, which is not catalogued", rc.op, action)
		}
		const q = `SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND actor_id = $2 AND workspace_id = $3`
		before := f.s.count(q, string(action), ownerID, f.ws.ID)
		if r := rc.do(f, owner); r.status < 200 || r.status > 299 {
			t.Errorf("%s: status %d: %s", rc.op, r.status, r.body)
			continue
		}
		if after := f.s.count(q, string(action), ownerID, f.ws.ID); after <= before {
			t.Errorf("%s recorded no %s event", rc.op, action)
		}
		seen[action] = true
	}

	fail, stop := failAudit(f.s)
	for _, rc := range roleCases {
		action, audited := auditedBy[rc.op]
		if !audited {
			continue
		}
		if rc.op == "deleteAttachment" {
			continue // its preparation uploads a file, which records the same action
		}
		fail(action)
		if r := rc.do(f, owner); r.status != http.StatusInternalServerError {
			t.Errorf("%s succeeded (%d) although its %s event could not be written: %s", rc.op, r.status, action, r.body)
		}
	}
	fail("")
	stop()

	for _, def := range audit.Catalogue() {
		if def.Reserved || seen[def.Action] {
			continue
		}
		if _, ok := auditedElsewhere[def.Action]; !ok {
			t.Errorf("%s is catalogued but no test records it", def.Action)
		}
	}
	assertNoSecretsInTheLog(t, f.s)
}

// TestAFailedAuditWriteUndoesTheChange checks, for a few changes, that the
// change is gone when its event cannot be written.
func TestAFailedAuditWriteUndoesTheChange(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	field := addField(ada, table.ID, "Remarks", "text", nil)
	view := createView(ada, table.ID, "Board")
	record := addRecords(ada, table, "First")[0]
	s.addAccount("grace@example.org", "Grace")
	graceID := userID(s, "grace@example.org")
	if _, err := s.pool.Exec(context.Background(),
		`INSERT INTO deskdb.memberships (workspace_id, user_id, role) VALUES ($1, $2, 'viewer')`, ws.ID, graceID); err != nil {
		t.Fatal(err)
	}

	fail, _ := failAudit(s)
	steps := []struct {
		action    audit.Action
		do        func() response
		unchanged func() bool
	}{
		{audit.WorkspaceRename, func() response {
			return ada.send(http.MethodPatch, url("workspaces", ws.ID.String()), map[string]string{"name": "Renamed"})
		}, func() bool { return s.count(`SELECT count(*) FROM deskdb.workspaces WHERE name = 'Renamed'`) == 0 }},
		{audit.MemberRoleChange, func() response {
			return ada.send(http.MethodPatch, url("workspaces", ws.ID.String(), "members", graceID.String()), map[string]string{"role": "admin"})
		}, func() bool {
			return s.count(`SELECT count(*) FROM deskdb.memberships WHERE user_id = $1 AND role = 'viewer'`, graceID) == 1
		}},
		{audit.TableCreate, func() response {
			return ada.send(http.MethodPost, url("bases", base.ID.String(), "tables"), map[string]string{"name": "Ghost"})
		}, func() bool { return s.count(`SELECT count(*) FROM deskdb.tables WHERE name = 'Ghost'`) == 0 }},
		{audit.FieldTrash, func() response {
			return ada.send(http.MethodDelete, url("fields", field.ID.String()), nil)
		}, func() bool {
			return s.count(`SELECT count(*) FROM deskdb.fields WHERE id = $1 AND deleted_at IS NULL`, field.ID) == 1
		}},
		{audit.ShareLinkPublish, func() response {
			return ada.send(http.MethodPost, url("views", view.ID.String(), "link"), map[string]any{})
		}, func() bool { return s.count(`SELECT count(*) FROM deskdb.view_links`) == 0 }},
		{audit.RecordsDelete, func() response {
			return ada.send(http.MethodPost, url("tables", table.ID.String(), "records", "delete"), map[string]any{"ids": []uuid.UUID{record.ID}})
		}, func() bool { return getRecord(ada, table.ID, record.ID).status == http.StatusOK }},
	}
	for _, step := range steps {
		fail(step.action)
		if r := step.do(); r.status != http.StatusInternalServerError {
			t.Errorf("%s: status %d, want 500: %s", step.action, r.status, r.body)
		}
		if !step.unchanged() {
			t.Errorf("%s: the change stayed although its event was not written", step.action)
		}
	}
	fail("")
	// With the log working again, the same change goes through.
	ada.send(http.MethodPatch, url("workspaces", ws.ID.String()), map[string]string{"name": "Renamed"}).wantStatus(http.StatusOK)
}

// assertNoSecretsInTheLog fails when an event holds a session or token id,
// an API token or a share link token.
func assertNoSecretsInTheLog(t *testing.T, s *server) {
	t.Helper()
	if n := s.count(`
		SELECT count(*) FROM deskdb.audit_events e
		WHERE e.details::text LIKE '%dsk\_%' OR e.object_id LIKE 'dsk\_%'
		   OR EXISTS (SELECT 1 FROM deskdb.sessions ss
		              WHERE (e.object_id = ss.id::text OR e.details::text LIKE '%' || ss.id::text || '%'))
		   OR e.details::text ~* '"[a-z]*(password|secret|session|cookie)[a-z]*"\s*:'`); n != 0 {
		t.Errorf("%d audit events hold a token, session id or secret", n)
	}
}

func auditPage(c *client, workspaceID uuid.UUID, query string) api.AuditEventPage {
	c.t.Helper()
	var page api.AuditEventPage
	c.ok(http.MethodGet, url("workspaces", workspaceID.String(), "audit")+query, nil, &page)
	return page
}

func actions(page api.AuditEventPage) []string {
	out := make([]string, len(page.Events))
	for i, e := range page.Events {
		out[i] = e.Action
	}
	return out
}

func TestTheAuditLogIsFilteredAndPaged(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	adaID := userID(s, adminEmail)
	grace := s.member(ws.ID, "grace@example.org", "Grace", authz.RoleEditor)
	graceID := userID(s, "grace@example.org")

	base := createBase(ada, ws.ID, "Projects")
	table := createTable(grace, base.ID, "Tasks")
	addField(grace, table.ID, "Remarks", "text", nil)
	addField(ada, table.ID, "Due", "date", nil)
	ada.send(http.MethodPatch, url("tables", table.ID.String()), map[string]string{"name": "Todo"}).wantStatus(http.StatusOK)

	// Newest first, with who did it.
	all := auditPage(ada, ws.ID, "")
	if len(all.Events) < 5 || all.Events[0].Action != "table.rename" {
		t.Fatalf("events = %v", actions(all))
	}
	if a := all.Events[0].Actor; a == nil || a.ID != adaID || a.Name != adminName || a.Email != adminEmail {
		t.Fatalf("actor = %+v", a)
	}
	if all.Events[0].Details["name"] != "Todo" || all.Events[0].ObjectID != table.ID.String() {
		t.Fatalf("event = %+v", all.Events[0])
	}

	// By actor.
	for _, e := range auditPage(ada, ws.ID, "?actor="+graceID.String()).Events {
		if e.Actor == nil || e.Actor.ID != graceID {
			t.Fatalf("the actor filter let through %+v", e)
		}
	}
	// By action, exactly or by group.
	if got := actions(auditPage(ada, ws.ID, "?action=field.create")); len(got) != 2 {
		t.Fatalf("field.create = %v", got)
	}
	if got := actions(auditPage(ada, ws.ID, "?action=table.")); !slices.Equal(got, []string{"table.rename", "table.create"}) {
		t.Fatalf("table. = %v", got)
	}
	// By object.
	if got := actions(auditPage(ada, ws.ID, "?objectType=table&objectId="+table.ID.String())); !slices.Equal(got, []string{"table.rename", "table.create"}) {
		t.Fatalf("by object = %v", got)
	}
	// By time: nothing in the future, everything since an hour ago.
	future := neturl.QueryEscape(time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	past := neturl.QueryEscape(time.Now().Add(-time.Hour).UTC().Format(time.RFC3339))
	if got := auditPage(ada, ws.ID, "?from="+future); len(got.Events) != 0 {
		t.Fatalf("from the future = %v", actions(got))
	}
	if got := auditPage(ada, ws.ID, "?from="+past+"&to="+future); len(got.Events) != len(all.Events) {
		t.Fatalf("the last hour = %d events, want %d", len(got.Events), len(all.Events))
	}
	ada.send(http.MethodGet, url("workspaces", ws.ID.String(), "audit")+"?from=yesterday", nil).refused(http.StatusUnprocessableEntity, "RFC 3339")
	ada.send(http.MethodGet, url("workspaces", ws.ID.String(), "audit")+"?actor=ada", nil).refused(http.StatusUnprocessableEntity, "user id")

	// Paging walks every event once.
	var walked []string
	cursor := ""
	for range 20 {
		q := "?limit=2"
		if cursor != "" {
			q += "&cursor=" + cursor
		}
		page := auditPage(ada, ws.ID, q)
		for _, e := range page.Events {
			walked = append(walked, e.ID)
		}
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	if len(walked) != len(all.Events) {
		t.Fatalf("paging walked %d events, want %d", len(walked), len(all.Events))
	}
	for i, e := range all.Events {
		if walked[i] != e.ID {
			t.Fatalf("paging order differs at %d", i)
		}
	}

	// An editor may not read the log; a stranger does not see the workspace.
	grace.send(http.MethodGet, url("workspaces", ws.ID.String(), "audit"), nil).refused(http.StatusForbidden, "role")
	grace.send(http.MethodGet, url("workspaces", ws.ID.String(), "audit", "export"), nil).refused(http.StatusForbidden, "role")
	stranger := s.stranger("eve@example.org", "Eve")
	stranger.send(http.MethodGet, url("workspaces", ws.ID.String(), "audit"), nil).wantStatus(http.StatusNotFound)
}

func TestTheAuditLogExportsAsCSV(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	adaID := userID(s, adminEmail)
	createBase(ada, ws.ID, "=HYPERLINK(\"http://evil\")")
	createBase(ada, ws.ID, "Plain")

	r := ada.send(http.MethodGet, url("workspaces", ws.ID.String(), "audit", "export")+"?action=base.create", nil)
	r.wantStatus(http.StatusOK)
	if ct := r.header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cd := r.header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(r.body), "\xef\xbb\xbf"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0][2] != "action" || rows[1][2] != "base.create" || rows[1][4] != adminName {
		t.Fatalf("rows = %v", rows)
	}
	if !strings.Contains(rows[1][10], "Plain") || !strings.Contains(rows[2][10], "HYPERLINK") {
		t.Fatalf("details = %q, %q", rows[1][10], rows[2][10])
	}

	// The export is itself audited, with its filter and size.
	page := auditPage(ada, ws.ID, "?action=audit.export")
	if len(page.Events) != 1 || page.Events[0].Actor == nil || page.Events[0].Actor.ID != adaID ||
		page.Events[0].Details["action"] != "base.create" || page.Events[0].Details["events"] != float64(2) {
		t.Fatalf("export events = %+v", page.Events)
	}

	// A cell that starts like a formula is defused.
	s.addAccount("formula@example.org", "=1+1")
	evil := s.signIn("formula@example.org")
	if _, err := s.pool.Exec(context.Background(),
		`INSERT INTO deskdb.memberships (workspace_id, user_id, role) VALUES ($1, $2, 'editor')`,
		ws.ID, userID(s, "formula@example.org")); err != nil {
		t.Fatal(err)
	}
	createBase(evil, ws.ID, "By formula")
	r = ada.send(http.MethodGet, url("workspaces", ws.ID.String(), "audit", "export")+"?action=base.create", nil)
	rows, err = csv.NewReader(strings.NewReader(string(r.body))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if rows[1][4] != "'=1+1" {
		t.Fatalf("actor name cell = %q, want it defused", rows[1][4])
	}
}

func TestInstanceEventsStayOutOfTheWorkspaceLog(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()

	// A failed and a good sign-in, a sign-out, a token made and revoked.
	s.browser().send(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": adminEmail, "password": "wrong"}).wantStatus(http.StatusUnauthorized)
	other := s.browser()
	other.ok(http.MethodPost, apiPrefix+"/auth/sign-in", map[string]string{"email": adminEmail, "password": password}, nil)
	other.send(http.MethodPost, apiPrefix+"/auth/sign-out", nil).wantStatus(http.StatusNoContent)
	created := createToken(ada, "CI", accessRead, ws.ID)
	ada.send(http.MethodDelete, url("tokens", created.Token.ID.String()), nil).wantStatus(http.StatusNoContent)

	// A new workspace, and a member who leaves.
	var second api.WorkspaceInfo
	ada.ok(http.MethodPost, url("workspaces"), map[string]string{"name": "Second"}, &second)
	grace := s.member(ws.ID, "grace@example.org", "Grace", authz.RoleViewer)
	grace.send(http.MethodPost, url("workspaces", ws.ID.String(), "leave"), nil).wantStatus(http.StatusNoContent)

	for action, want := range map[audit.Action]int{
		audit.AuthSetup: 1, audit.AuthSignInFailed: 1, audit.AuthSignOut: 1,
		audit.APITokenCreate: 1, audit.APITokenRevoke: 1,
	} {
		if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, string(action)); n != want {
			t.Errorf("%s: %d events, want %d", action, n, want)
		}
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'auth.sign_in' AND workspace_id IS NULL`); n < 2 {
		t.Errorf("sign-ins: %d events", n)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'workspace.create' AND workspace_id = $1`, second.ID); n != 1 {
		t.Errorf("workspace.create: %d events", n)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'member.leave' AND workspace_id = $1`, ws.ID); n != 1 {
		t.Errorf("member.leave: %d events", n)
	}

	// The workspace log shows its own events and none of the instance's.
	for _, e := range auditPage(ada, ws.ID, "?limit=200").Events {
		def, ok := audit.Lookup(audit.Action(e.Action))
		if !ok || (def.Scope == audit.ScopeInstance && def.Action != audit.AuthSetup) {
			t.Errorf("the workspace log shows %s", e.Action)
		}
	}
	if got := auditPage(ada, second.ID, "").Events; len(got) != 1 || got[0].Action != "workspace.create" {
		t.Errorf("the second workspace shows %v", got)
	}
	assertNoSecretsInTheLog(t, s)
}

func TestAuditRetentionPrunesOldEvents(t *testing.T) {
	s := start(t)
	_, ws := s.admin()
	ctx := context.Background()
	// M5-S13: retention removes the oldest rows of the chain up to the first
	// one that is within the retention, so the log starts empty and the old
	// events are written oldest first.
	if _, err := s.owner().Exec(ctx, `TRUNCATE deskdb.audit_events, deskdb.audit_anchors, deskdb.audit_prunes`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO deskdb.audit_events (workspace_id, action, created_at)
		SELECT $1, 'workspace.rename', now() - make_interval(days => d) + interval '12 hours'
		FROM generate_series(40, 1, -1) AS d`, ws.ID); err != nil {
		t.Fatal(err)
	}
	before := s.count(`SELECT count(*) FROM deskdb.audit_events`)

	// Zero keeps everything.
	if n, err := auditlog.Prune(ctx, s.owner(), 0, time.Now()); err != nil || n != 0 {
		t.Fatalf("prune with 0: %d, %v", n, err)
	}
	n, err := auditlog.Prune(ctx, s.owner(), 30*24*time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 10 || s.count(`SELECT count(*) FROM deskdb.audit_events`) != before-10 {
		t.Fatalf("pruned %d events, want the 10 older than 30 days", n)
	}
	if s.count(`SELECT count(*) FROM deskdb.audit_events WHERE created_at < now() - interval '30 days'`) != 0 {
		t.Fatal("an event older than the retention is left")
	}

	// The job is scheduled daily.
	if n := s.count(`SELECT count(*) FROM deskdb.job_schedules WHERE name = $1`, auditlog.RetentionSchedule); n != 1 {
		t.Fatalf("retention schedules = %d, want 1", n)
	}
}
