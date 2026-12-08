package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
)

// The role matrix, driven through HTTP. Every endpoint that acts in a
// workspace is listed in roleCases with the action it checks. Each case is
// tried once by a member of every role and once by a stranger:
//
//   - a role the action allows must succeed (2xx);
//   - a role it does not allow must get 403, because the member can see the
//     object it asked about;
//   - a stranger must get 404, as if the object did not exist.
//
// A later issue that adds an endpoint adds a case here, and
// TestEveryEndpointIsInTheRoleMatrix fails until it does.

// roleFixture is a workspace with something of every kind in it, made by
// its first owner, and one member of each role.
type roleFixture struct {
	s       *server
	ada     *client // the first owner, who prepares what a case acts on
	ws      api.WorkspaceInfo
	base    api.Base
	table   api.Table
	main    api.Field
	number  api.Field
	tags    api.Field
	files   api.Field
	record  api.Record
	grid    api.View
	form    api.View
	members map[authz.Role]*client
	n       int
}

// name returns a name nobody used yet in this test.
func (f *roleFixture) name(prefix string) string {
	f.n++
	return fmt.Sprintf("%s %d", prefix, f.n)
}

// member adds an account to a workspace with a role and signs it in.
func (s *server) member(workspaceID uuid.UUID, email, name string, role authz.Role) *client {
	s.t.Helper()
	s.addAccount(email, name)
	if _, err := s.pool.Exec(context.Background(), `
		INSERT INTO deskdb.memberships (workspace_id, user_id, role)
		SELECT $1, id, $3 FROM deskdb.users WHERE email = $2`, workspaceID, email, role); err != nil {
		s.t.Fatalf("add %s as %s: %v", email, role, err)
	}
	return s.signIn(email)
}

func newRoleFixture(t *testing.T) *roleFixture {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = t.TempDir()
		// The matrix sends some thousand requests from one address.
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
		cfg.Limits.SignInPerMinute = 1_000_000
		// Webhooks deliver to a receiver on this machine.
		cfg.Outbound.AllowedNetworks = loopback
		cfg.MetricsToken = metricsSecret // authz_matrix_test.go
	})
	ada, ws := s.admin()
	f := &roleFixture{s: s, ada: ada, ws: ws}
	f.base = createBase(ada, ws.ID, "Projects")
	f.table = createTable(ada, f.base.ID, "Tasks")
	f.main = primary(ada, f.table)
	f.number = addField(ada, f.table.ID, "Priority", "number", nil)
	f.tags = addField(ada, f.table.ID, "Tags", "multiSelect",
		map[string]any{"options": []map[string]any{{"name": "Bug"}, {"name": "Idea"}}})
	f.files = addField(ada, f.table.ID, "Files", "attachment", nil)
	f.record = addRecords(ada, f.table, "First")[0]
	f.grid = createView(ada, f.table.ID, "Board")
	ada.ok(http.MethodPost, url("tables", f.table.ID.String(), "views"),
		map[string]any{"name": "Intake", "kind": "form"}, &f.form)
	f.attach(ada)

	f.members = map[authz.Role]*client{}
	for _, role := range authz.Roles {
		f.members[role] = s.member(ws.ID, "role-"+string(role)+"@example.org", strings.ToUpper(string(role[:1]))+string(role[1:]), role)
	}
	return f
}

func (f *roleFixture) filesPath() string {
	return url("tables", f.table.ID.String(), "records", f.record.ID.String(), "fields", f.files.ID.String(), "attachments")
}

// attach uploads a file to the fixture record as c.
func (f *roleFixture) attach(c *client) api.Attachment {
	c.t.Helper()
	var file api.Attachment
	r := uploadAttachment(c, f.filesPath(), "notes.txt", []byte("some notes"))
	r.wantStatus(http.StatusCreated)
	r.into(&file)
	return file
}

// trashed puts a fresh field in the trash and returns its entry.
func (f *roleFixture) trashed() api.TrashItem {
	field := addField(f.ada, f.table.ID, f.name("Old"), "text", nil)
	f.ada.send(http.MethodDelete, url("fields", field.ID.String()), nil).wantStatus(http.StatusNoContent)
	return trashItem(f.ada, f.ws.ID, "field", field.ID)
}

// sharedViews lists the ids of the views of the fixture table everyone sees.
func (f *roleFixture) sharedViews() []uuid.UUID {
	var ids []uuid.UUID
	for _, v := range getTable(f.ada, f.table.ID).Views {
		if !v.Personal {
			ids = append(ids, v.ID)
		}
	}
	return ids
}

// roleCase is one endpoint and the action it checks. do sends the request as
// c, preparing as the first owner whatever the request uses up.
type roleCase struct {
	op     string
	action authz.Action
	do     func(f *roleFixture, c *client) response
}

// send is a roleCase body for a request that needs nothing prepared.
func send(method string, path func(f *roleFixture) string, body func(f *roleFixture) any) func(*roleFixture, *client) response {
	return func(f *roleFixture, c *client) response {
		var b any
		if body != nil {
			b = body(f)
		}
		return c.send(method, path(f), b)
	}
}

var roleCases = []roleCase{
	// Workspaces and members.
	{"renameWorkspace", authz.ActionWorkspaceUpdate, send(http.MethodPatch,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String()) },
		func(*roleFixture) any { return map[string]string{"name": "Home"} })},
	{"getWorkspace", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String()) }, nil)},
	{"listWorkspaceMembers", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "members") }, nil)},
	{"updateWorkspaceMember", authz.ActionMembersManage, func(f *roleFixture, c *client) response {
		email := f.name("target") + "@example.org"
		f.s.member(f.ws.ID, strings.ReplaceAll(email, " ", ""), "Target", authz.RoleViewer)
		id := userID(f.s, strings.ReplaceAll(email, " ", ""))
		return c.send(http.MethodPatch, url("workspaces", f.ws.ID.String(), "members", id.String()), map[string]string{"role": "commenter"})
	}},
	{"updateWorkspaceSecurity", authz.ActionSecurityManage, send(http.MethodPut,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "security") },
		func(*roleFixture) any { return api.WorkspaceSecurity{RequireTwoFactor: false} })},
	{"getWorkspaceSortLocale", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "sort-locale") }, nil)},
	{"updateWorkspaceSortLocale", authz.ActionWorkspaceUpdate, send(http.MethodPut,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "sort-locale") },
		func(*roleFixture) any { return api.WorkspaceSortLocale{Locale: "und"} })},
	{"getWorkspaceTimeZone", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "time-zone") }, nil)},
	{"updateWorkspaceTimeZone", authz.ActionWorkspaceUpdate, send(http.MethodPut,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "time-zone") },
		func(*roleFixture) any { return api.WorkspaceTimeZone{TimeZone: "UTC"} })},
	{"removeWorkspaceMember", authz.ActionMembersManage, func(f *roleFixture, c *client) response {
		email := strings.ReplaceAll(f.name("target")+"@example.org", " ", "")
		f.s.member(f.ws.ID, email, "Target", authz.RoleEditor)
		return c.send(http.MethodDelete, url("workspaces", f.ws.ID.String(), "members", userID(f.s, email).String()), nil)
	}},

	// Invitations.
	{"listInvitations", authz.ActionMembersManage, send(http.MethodGet,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "invitations") }, nil)},
	{"createInvitation", authz.ActionMembersManage, func(f *roleFixture, c *client) response {
		email := strings.ReplaceAll(f.name("invitee")+"@example.org", " ", "")
		return c.send(http.MethodPost, url("workspaces", f.ws.ID.String(), "invitations"),
			map[string]string{"email": email, "role": "editor"})
	}},
	{"createInvitationLink", authz.ActionMembersManage, send(http.MethodPost,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "invitation-links") },
		func(*roleFixture) any { return map[string]any{"role": "viewer", "maxUses": 3} })},
	{"resendInvitation", authz.ActionMembersManage, func(f *roleFixture, c *client) response {
		inv := f.invite()
		f.s.backdateInvitation(inv.ID)
		return c.send(http.MethodPost, url("workspaces", f.ws.ID.String(), "invitations", inv.ID.String(), "resend"), nil)
	}},
	{"revokeInvitation", authz.ActionMembersManage, func(f *roleFixture, c *client) response {
		inv := f.invite()
		return c.send(http.MethodDelete, url("workspaces", f.ws.ID.String(), "invitations", inv.ID.String()), nil)
	}},
	// Granular permissions.
	{"getBasePermissions", authz.ActionMembersManage, send(http.MethodGet,
		func(f *roleFixture) string { return url("bases", f.base.ID.String(), "permissions") }, nil)},
	{"setBaseRole", authz.ActionMembersManage, func(f *roleFixture, c *client) response {
		email := strings.ReplaceAll(f.name("based")+"@example.org", " ", "")
		f.s.member(f.ws.ID, email, "Based", authz.RoleViewer)
		return c.send(http.MethodPut, url("bases", f.base.ID.String(), "members", userID(f.s, email).String(), "role"),
			api.BaseRoleRequest{Role: "editor"})
	}},
	{"setTablePermissions", authz.ActionMembersManage, send(http.MethodPut,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "permissions") },
		func(*roleFixture) any {
			return api.TableAccessRequest{
				Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
				Fields: []api.FieldAccessRule{},
			}
		})},

	// Bases.
	{"listBases", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "bases") }, nil)},
	{"createBase", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, url("workspaces", f.ws.ID.String(), "bases"), map[string]string{"name": f.name("Base")})
	}},
	{"getBase", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("bases", f.base.ID.String()) }, nil)},
	{"updateBase", authz.ActionSchemaEdit, send(http.MethodPatch,
		func(f *roleFixture) string { return url("bases", f.base.ID.String()) },
		func(*roleFixture) any { return map[string]string{"name": "Projects"} })},
	{"trashBase", authz.ActionSchemaDelete, func(f *roleFixture, c *client) response {
		b := createBase(f.ada, f.ws.ID, f.name("Doomed"))
		return c.send(http.MethodDelete, url("bases", b.ID.String()), nil)
	}},
	{"getBaseOverview", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("bases", f.base.ID.String(), "overview") }, nil)},
	{"searchBase", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("bases", f.base.ID.String(), "search") + "?q=First" }, nil)},
	{"exportBaseTemplate", authz.ActionExport, send(http.MethodGet,
		func(f *roleFixture) string { return url("bases", f.base.ID.String(), "template") }, nil)},
	{"importBaseTemplate", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		doc, _, _ := exportTemplate(f.ada, f.base.ID, false)
		return c.send(http.MethodPost, url("workspaces", f.ws.ID.String(), "bases", "import"),
			api.ImportBaseRequest{Template: doc, Name: f.name("Imported")})
	}},

	// Tables.
	{"listTables", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("bases", f.base.ID.String(), "tables") }, nil)},
	{"createTable", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, url("bases", f.base.ID.String(), "tables"), map[string]string{"name": f.name("Table")})
	}},
	{"reorderTables", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		var ids []uuid.UUID
		for _, t := range listTables(f.ada, f.base.ID) {
			ids = append(ids, t.ID)
		}
		return c.send(http.MethodPut, url("bases", f.base.ID.String(), "tables", "order"), map[string]any{"ids": ids})
	}},
	{"getTable", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("tables", f.table.ID.String()) }, nil)},
	{"listFields", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "fields") }, nil)},
	{"getField", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("fields", f.number.ID.String()) }, nil)},
	{"listViews", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "views") }, nil)},
	{"getView", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("views", f.grid.ID.String()) }, nil)},
	{"renameTable", authz.ActionSchemaEdit, send(http.MethodPatch,
		func(f *roleFixture) string { return url("tables", f.table.ID.String()) },
		func(*roleFixture) any { return map[string]string{"name": "Tasks"} })},
	{"duplicateTable", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, url("tables", f.table.ID.String(), "duplicate"), map[string]any{"name": f.name("Copy")})
	}},
	{"trashTable", authz.ActionSchemaDelete, func(f *roleFixture, c *client) response {
		t := createTable(f.ada, f.base.ID, f.name("Doomed"))
		return c.send(http.MethodDelete, url("tables", t.ID.String()), nil)
	}},
	{"getTableImpact", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "impact") }, nil)},

	// Fields.
	{"createField", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, url("tables", f.table.ID.String(), "fields"), map[string]string{"name": f.name("Field"), "type": "text"})
	}},
	{"changeTableSchema", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response { // P4
		return c.send(http.MethodPost, url("tables", f.table.ID.String(), "schema-changes"),
			map[string]any{"adds": []any{map[string]string{"name": f.name("Batch"), "type": "text"}}})
	}},
	{"updateField", authz.ActionSchemaEdit, send(http.MethodPatch,
		func(f *roleFixture) string { return url("fields", f.number.ID.String()) },
		func(*roleFixture) any { return map[string]any{"name": "Priority"} })},
	{"reorderFields", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		var ids []uuid.UUID
		for _, field := range getTable(f.ada, f.table.ID).Fields {
			ids = append(ids, field.ID)
		}
		return c.send(http.MethodPut, url("tables", f.table.ID.String(), "fields", "order"), map[string]any{"ids": ids})
	}},
	{"duplicateField", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, url("fields", f.number.ID.String(), "duplicate"), map[string]any{"name": f.name("Copy")})
	}},
	{"trashField", authz.ActionSchemaDelete, func(f *roleFixture, c *client) response {
		field := addField(f.ada, f.table.ID, f.name("Doomed"), "text", nil)
		return c.send(http.MethodDelete, url("fields", field.ID.String()), nil)
	}},
	{"getFieldImpact", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("fields", f.number.ID.String(), "impact") }, nil)},
	{"previewFieldConversion", authz.ActionSchemaEdit, send(http.MethodPost,
		func(f *roleFixture) string { return url("fields", f.main.ID.String(), "conversion", "preview") },
		func(*roleFixture) any { return map[string]any{"type": "longText"} })},
	{"confirmFieldConversion", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		field := addField(f.ada, f.table.ID, f.name("Note"), "text", nil)
		var preview api.FieldConversionPreview
		f.ada.ok(http.MethodPost, url("fields", field.ID.String(), "conversion", "preview"), map[string]any{"type": "longText"}, &preview)
		return c.send(http.MethodPost, url("fields", field.ID.String(), "conversion"),
			map[string]any{"type": "longText", "token": preview.Token})
	}},
	{"addSelectOption", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, url("fields", f.tags.ID.String(), "options"), map[string]any{"name": f.name("Option")})
	}},
	{"mergeSelectOptions", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		field := addField(f.ada, f.table.ID, f.name("Labels"), "multiSelect",
			map[string]any{"options": []map[string]any{{"name": "Bug"}, {"name": "Idea"}}})
		ids := optionIDs(field)
		return c.send(http.MethodPost, url("fields", field.ID.String(), "options", "merge"), map[string]any{
			"sourceOptionIds": []string{ids["Idea"]}, "targetOptionId": ids["Bug"], "expectedOptions": field.Options,
		})
	}},

	// Records.
	{"queryRecords", authz.ActionRead, send(http.MethodPost,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "records", "query") },
		func(*roleFixture) any { return api.RecordsQuery{} })},
	{"queryRecordGroups", authz.ActionRead, send(http.MethodPost,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "records", "groups") },
		func(f *roleFixture) any { return api.RecordGroupsQuery{GroupFields: []uuid.UUID{f.number.ID}} })},
	{"queryRecordSummaries", authz.ActionRead, send(http.MethodPost,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "records", "summaries") },
		func(f *roleFixture) any {
			return api.RecordSummariesQuery{Columns: []api.ColumnSummary{{FieldID: f.number.ID, Operator: "sum"}}}
		})},
	{"aggregateRecords", authz.ActionRead, send(http.MethodPost,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "records", "aggregate") },
		func(f *roleFixture) any {
			return records.AggregateQuery{GroupBy: []records.AggregateGroupBy{{FieldID: f.number.ID}}}
		})},
	{"getRecord", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string {
			return url("tables", f.table.ID.String(), "records", f.record.ID.String())
		}, nil)},
	{"listRecordHistory", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string {
			return url("tables", f.table.ID.String(), "records", f.record.ID.String(), "history")
		}, nil)},
	{"createRecords", authz.ActionRecordWrite, send(http.MethodPost,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "records") },
		func(*roleFixture) any {
			return api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{}}}}
		})},
	{"updateRecords", authz.ActionRecordWrite, send(http.MethodPatch,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "records") },
		func(f *roleFixture) any {
			return api.RecordsUpdate{Records: []api.RecordPatch{{ID: f.record.ID, Values: map[string]any{f.number.ID.String(): 3}}}}
		})},
	{"deleteRecords", authz.ActionRecordDelete, func(f *roleFixture, c *client) response {
		r := addRecords(f.ada, f.table, f.name("Doomed"))[0]
		return c.send(http.MethodPost, url("tables", f.table.ID.String(), "records", "delete"), map[string]any{"ids": []uuid.UUID{r.ID}})
	}},

	// Attachments.
	{"uploadAttachment", authz.ActionRecordWrite, func(f *roleFixture, c *client) response {
		return uploadAttachment(c, f.filesPath(), "upload.txt", []byte("uploaded"))
	}},
	{"deleteAttachment", authz.ActionRecordWrite, func(f *roleFixture, c *client) response {
		file := f.attach(f.ada)
		return c.send(http.MethodDelete, f.filesPath()+"/"+file.ID.String(), nil)
	}},
	{"attachmentDownloadTicket", authz.ActionRead, send(http.MethodPost,
		func(f *roleFixture) string { return f.filesPath() + "/ticket" },
		func(*roleFixture) any { return map[string]any{} })},
	{"readAttachment", authz.ActionRead, func(f *roleFixture, c *client) response {
		file := f.attach(f.ada)
		var ticket struct{ URL string }
		r := c.send(http.MethodPost, f.filesPath()+"/ticket", map[string]any{"attachmentId": file.ID})
		if r.status != http.StatusOK {
			return r
		}
		r.into(&ticket)
		return c.send(http.MethodGet, ticket.URL, nil)
	}},
	{"attachmentArchive", authz.ActionRead, func(f *roleFixture, c *client) response {
		var ticket struct{ URL string }
		r := c.send(http.MethodPost, f.filesPath()+"/ticket", map[string]any{})
		if r.status != http.StatusOK {
			return r
		}
		r.into(&ticket)
		return c.send(http.MethodGet, ticket.URL, nil)
	}},

	// Comments. A comment is changed by its author, so the cases that change
	// one let the member write it first; a member who may not comment is
	// refused there already.
	{"listRecordComments", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return f.commentsPath() }, nil)},
	{"createRecordComment", authz.ActionComment, send(http.MethodPost,
		func(f *roleFixture) string { return f.commentsPath() },
		func(*roleFixture) any { return api.CommentInput{Body: "<p>Looks good</p>"} })},
	{"listMentionableMembers", authz.ActionComment, send(http.MethodGet,
		func(f *roleFixture) string { return f.commentsPath() + "/mentionable?q=a" }, nil)},
	{"updateRecordComment", authz.ActionComment, func(f *roleFixture, c *client) response {
		id, r := f.comment(c)
		if id == uuid.Nil {
			return r
		}
		return c.send(http.MethodPatch, url("comments", id.String()), api.CommentInput{Body: "<p>Changed</p>"})
	}},
	{"deleteRecordComment", authz.ActionComment, func(f *roleFixture, c *client) response {
		id, r := f.comment(c)
		if id == uuid.Nil {
			return r
		}
		return c.send(http.MethodDelete, url("comments", id.String()), nil)
	}},
	{"uploadCommentAttachment", authz.ActionComment, func(f *roleFixture, c *client) response {
		id, r := f.comment(c)
		if id == uuid.Nil {
			return r
		}
		return uploadAttachment(c, url("comments", id.String(), "attachments"), "notes.txt", []byte("notes"))
	}},
	{"deleteCommentAttachment", authz.ActionComment, func(f *roleFixture, c *client) response {
		id, r := f.comment(c)
		if id == uuid.Nil {
			return r
		}
		r = uploadAttachment(c, url("comments", id.String(), "attachments"), "notes.txt", []byte("notes"))
		if r.status != http.StatusCreated {
			return r
		}
		var file api.Attachment
		r.into(&file)
		return c.send(http.MethodDelete, url("comments", id.String(), "attachments", file.ID.String()), nil)
	}},
	{"commentAttachmentTicket", authz.ActionRead, func(f *roleFixture, c *client) response {
		id, file := f.commentFile()
		return c.send(http.MethodPost, url("comments", id.String(), "attachments", file.ID.String(), "ticket"), nil)
	}},
	{"readCommentAttachment", authz.ActionRead, func(f *roleFixture, c *client) response {
		id, file := f.commentFile()
		r := c.send(http.MethodPost, url("comments", id.String(), "attachments", file.ID.String(), "ticket"), nil)
		if r.status != http.StatusOK {
			return r
		}
		var ticket api.CommentAttachmentTicket
		r.into(&ticket)
		return c.send(http.MethodGet, ticket.URL, nil)
	}},

	// Views.
	{"createView", authz.ActionViewEdit, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, url("tables", f.table.ID.String(), "views"), map[string]any{"name": f.name("View")})
	}},
	{"updateView", authz.ActionViewEdit, send(http.MethodPatch,
		func(f *roleFixture) string { return url("views", f.grid.ID.String()) },
		func(*roleFixture) any { return map[string]any{"name": "Board"} })},
	{"duplicateView", authz.ActionViewEdit, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, url("views", f.grid.ID.String(), "duplicate"), map[string]any{"name": f.name("Copy")})
	}},
	{"reorderViews", authz.ActionViewEdit, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPut, url("tables", f.table.ID.String(), "views", "order"), map[string]any{"ids": f.sharedViews()})
	}},
	{"trashView", authz.ActionViewEdit, func(f *roleFixture, c *client) response {
		v := createView(f.ada, f.table.ID, f.name("Doomed"))
		return c.send(http.MethodDelete, url("views", v.ID.String()), nil)
	}},

	// Share links and published forms.
	{"publishViewLink", authz.ActionShareManage, send(http.MethodPost,
		func(f *roleFixture) string { return url("views", f.grid.ID.String(), "link") },
		func(*roleFixture) any { return map[string]any{} })},
	{"revokeViewLink", authz.ActionShareManage, func(f *roleFixture, c *client) response {
		f.ada.ok(http.MethodPost, url("views", f.grid.ID.String(), "link"), map[string]any{}, nil)
		return c.send(http.MethodDelete, url("views", f.grid.ID.String(), "link"), nil)
	}},
	{"publishForm", authz.ActionShareManage, send(http.MethodPost,
		func(f *roleFixture) string { return url("views", f.form.ID.String(), "form-link") },
		func(*roleFixture) any { return map[string]any{} })},
	{"revokeForm", authz.ActionShareManage, func(f *roleFixture, c *client) response {
		f.ada.ok(http.MethodPost, url("views", f.form.ID.String(), "form-link"), map[string]any{}, nil)
		return c.send(http.MethodDelete, url("views", f.form.ID.String(), "form-link"), nil)
	}},

	// Import and export.
	{"previewImport", authz.ActionImport, func(f *roleFixture, c *client) response {
		return sendMultipart(c, url("tables", f.table.ID.String(), "import", "preview"), nil, "file", "rows.csv", []byte("Name\nImported\n"))
	}},
	{"importRecords", authz.ActionImport, func(f *roleFixture, c *client) response {
		plan, _ := json.Marshal(api.ImportPlan{Mode: "append", HasHeader: true,
			Columns: []api.ImportColumnMap{{Index: 0, Action: "map", FieldID: &f.main.ID}}})
		return sendMultipart(c, url("tables", f.table.ID.String(), "import"),
			map[string]string{"plan": string(plan)}, "file", "rows.csv", []byte("Name\nImported\n"))
	}},
	{"exportRecords", authz.ActionExport, send(http.MethodPost,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "export") },
		func(*roleFixture) any { return api.ExportRequest{Format: "csv"} })},

	// Trash.
	{"listTrash", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "trash") }, nil)},
	{"restoreFromTrash", authz.ActionTrashRestore, func(f *roleFixture, c *client) response {
		return restore(c, f.trashed())
	}},
	{"restoreTrashedRecords", authz.ActionTrashRestore, func(f *roleFixture, c *client) response {
		r := addRecords(f.ada, f.table, f.name("Doomed"))[0]
		var deleted struct {
			TrashIDs []uuid.UUID `json:"trashIds"`
		}
		f.ada.ok(http.MethodPost, url("tables", f.table.ID.String(), "records", "delete"), map[string]any{"ids": []uuid.UUID{r.ID}}, &deleted)
		return c.send(http.MethodPost, url("tables", f.table.ID.String(), "trash", "restore-records"), map[string]any{"trashIds": deleted.TrashIDs})
	}},
	{"purgeFromTrash", authz.ActionTrashPurge, func(f *roleFixture, c *client) response {
		return purge(c, f.trashed())
	}},

	// Automations.
	{"listAutomations", authz.ActionAutomationManage, send(http.MethodGet,
		func(f *roleFixture) string { return url("bases", f.base.ID.String(), "automations") }, nil)},
	{"createAutomation", authz.ActionAutomationManage, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, url("bases", f.base.ID.String(), "automations"), f.automationInput())
	}},
	{"getAutomation", authz.ActionAutomationManage, func(f *roleFixture, c *client) response {
		return c.send(http.MethodGet, url("automations", f.automation().String()), nil)
	}},
	{"updateAutomation", authz.ActionAutomationManage, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPatch, url("automations", f.automation().String()), map[string]any{"name": f.name("Renamed")})
	}},
	{"deleteAutomation", authz.ActionAutomationManage, func(f *roleFixture, c *client) response {
		return c.send(http.MethodDelete, url("automations", f.automation().String()), nil)
	}},
	{"testAutomation", authz.ActionAutomationManage, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, url("automations", f.automation().String(), "test"), map[string]any{})
	}},
	{"rotateAutomationWebhook", authz.ActionAutomationManage, func(f *roleFixture, c *client) response {
		in := f.automationInput()
		in.Trigger = api.AutomationTrigger{Type: "webhook.received"}
		in.Actions[0].RecordID = &api.AutomationValue{Value: f.record.ID.String()}
		var a api.Automation
		f.ada.ok(http.MethodPost, url("bases", f.base.ID.String(), "automations"), in, &a)
		return c.send(http.MethodPost, url("automations", a.ID.String(), "webhook", "rotate"), nil)
	}},
	{"listAutomationRuns", authz.ActionAutomationManage, func(f *roleFixture, c *client) response {
		return c.send(http.MethodGet, url("automations", f.automation().String(), "runs"), nil)
	}},
	// Audit log.
	{"listAuditEvents", authz.ActionAuditRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "audit") + "?limit=5" }, nil)},
	{"exportAuditEvents", authz.ActionAuditRead, send(http.MethodGet,
		func(f *roleFixture) string {
			return url("workspaces", f.ws.ID.String(), "audit", "export") + "?action=member."
		}, nil)},
	// M5-S13: the check of the hash chain.
	{"verifyAuditLog", authz.ActionAuditRead, send(http.MethodPost,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "audit", "verify") }, nil)},
}

// automationInput is a turned-off automation of the fixture table.
func (f *roleFixture) automationInput() api.AutomationInput {
	return api.AutomationInput{
		Name:    f.name("Automation"),
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.table.ID},
		Actions: []api.AutomationAction{{
			Type: "record.update", TableID: &f.table.ID,
			RecordID: &api.AutomationValue{Ref: "trigger.record.id"},
			Values:   map[string]api.AutomationValue{f.number.ID.String(): {Value: 1}},
		}},
	}
}

// automation creates an automation as the first owner and returns its id.
func (f *roleFixture) automation() uuid.UUID {
	var a api.Automation
	f.ada.ok(http.MethodPost, url("bases", f.base.ID.String(), "automations"), f.automationInput(), &a)
	return a.ID
}

// userID is the id of the account with the email.
func userID(s *server, email string) uuid.UUID {
	s.t.Helper()
	var id uuid.UUID
	if err := s.pool.QueryRow(context.Background(), `SELECT id FROM deskdb.users WHERE email = $1`, email).Scan(&id); err != nil {
		s.t.Fatalf("find %s: %v", email, err)
	}
	return id
}

func TestEveryRoleIsAllowedExactlyWhatTheMatrixSays(t *testing.T) {
	f := newRoleFixture(t)
	stranger := f.s.stranger("stranger@example.org", "Stranger")

	for _, rc := range roleCases {
		for _, role := range authz.Roles {
			r := rc.do(f, f.members[role])
			if authz.Can(role, rc.action) {
				if r.status < 200 || r.status > 299 {
					t.Errorf("%s as %s (allowed by %s): status %d: %s", rc.op, role, rc.action, r.status, r.body)
				}
				continue
			}
			if r.status != http.StatusForbidden || !strings.Contains(string(r.body), "role") {
				t.Errorf("%s as %s (refused by %s): status %d, want 403: %s", rc.op, role, rc.action, r.status, r.body)
			}
		}
		if r := rc.do(f, stranger); r.status != http.StatusNotFound {
			t.Errorf("%s as a stranger: status %d, want 404: %s", rc.op, r.status, r.body)
		}
	}
}

// notInTheMatrix are the signed-in endpoints that act in no workspace, or
// that another test covers role by role.
var notInTheMatrix = map[string]string{
	"getSession": "describes the caller only",
	// #84 snapshots: owners and admins only, tested in TestSnapshotsAreForOwnersAndAdminsOnly
	"listSnapshots": "TestSnapshotsAreForOwnersAndAdminsOnly", "takeSnapshot": "TestSnapshotsAreForOwnersAndAdminsOnly",
	"restoreSnapshot": "TestSnapshotsAreForOwnersAndAdminsOnly", "forkSnapshot": "TestSnapshotsAreForOwnersAndAdminsOnly",
	"deleteSnapshot": "TestSnapshotsAreForOwnersAndAdminsOnly", "listSnapshotRuns": "TestSnapshotsAreForOwnersAndAdminsOnly",
	"getSnapshotRun": "TestSnapshotsAreForOwnersAndAdminsOnly", "getSnapshotSettings": "TestSnapshotsAreForOwnersAndAdminsOnly",
	"putSnapshotSettings":  "TestSnapshotsAreForOwnersAndAdminsOnly",
	"signOut":              "ends the caller's own session",
	"setLocale":            "sets the caller's own e-mail language; tested in TestLanguageIsStoredPerUserAndUsedForMail", // #90
	"listWorkspaces":       "lists the caller's own memberships",
	"createWorkspace":      "acts in no existing workspace",
	"createRealtimeTicket": "acts in no workspace; subscribing is tested in TestEveryRoleMayFollowChanges and TestTokenFeedKeepsToItsOwnersPermissions",
	"leaveWorkspace":       "tested in TestMembersAreManagedByOwnersAndAdmins",
	"listApiTokens":        "lists the caller's own tokens",
	"createApiToken":       "scopes are checked in TestTokenScopesNeedMembership",
	"revokeApiToken":       "revokes the caller's own token; tested in TestRevokedTokenStopsWorking",
	"listIdentities":       "lists the caller's own sign-in methods",
	"linkIdentity":         "links a provider to the caller's own account; tested in sso_test.go",
	"unlinkIdentity":       "unlinks from the caller's own account; tested in TestUnlinkingKeepsOneWayToSignIn",
	"acceptInvitation":     "the token, not a role, decides; tested in invitations_test.go",
	// #79: both need a conversion that runs in the background; the roles are
	// checked in TestBackgroundConversionFollowsRoles.
	"getFieldConversion":    "needs a running background conversion; tested in TestBackgroundConversionFollowsRoles",
	"cancelFieldConversion": "needs a running background conversion; tested in TestBackgroundConversionFollowsRoles",

	// Two-factor authentication acts on the caller's own account; tested in
	// two_factor_test.go.
	"getTwoFactor":             "describes the caller's own second factors",
	"startTotp":                "sets up the caller's own authenticator app",
	"confirmTotp":              "sets up the caller's own authenticator app",
	"disableTotp":              "removes the caller's own authenticator app",
	"replaceRecoveryCodes":     "replaces the caller's own recovery codes",
	"startPasskeyRegistration": "adds a passkey to the caller's own account",
	"createPasskey":            "adds a passkey to the caller's own account",
	"renamePasskey":            "renames the caller's own passkey",
	"deletePasskey":            "removes the caller's own passkey",
	"startReauthentication":    "confirms the caller's own identity",
	"reauthenticate":           "confirms the caller's own identity",
	// The inbox is the caller's own and spans workspaces: each entry is
	// checked for access instead (notifications_test.go).
	"listNotifications":             "the caller's own inbox; entries are checked in TestNotificationsGoOnlyToWhoMaySeeThem",
	"countUnreadNotifications":      "the caller's own inbox",
	"markNotification":              "the caller's own entry; another's is not found (TestNotificationsReachTheInboxLive)",
	"markAllNotificationsRead":      "the caller's own inbox",
	"getNotificationPreferences":    "the caller's own preferences",
	"updateNotificationPreferences": "the caller's own preferences",
}

// TestEveryEndpointIsInTheRoleMatrix keeps the matrix complete: an endpoint
// that needs a session and is not listed fails it.
func TestEveryEndpointIsInTheRoleMatrix(t *testing.T) {
	data, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Security    []any  `json:"security"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	covered := map[string]bool{}
	for _, rc := range roleCases {
		if covered[rc.op] {
			t.Errorf("%s is in the matrix twice", rc.op)
		}
		covered[rc.op] = true
	}
	var missing []string
	for path, ops := range doc.Paths {
		for _, op := range ops {
			// Instance administration is checked for every kind of caller in
			// TestAdminOperationsAreInvisibleToEveryoneButInstanceAdmins.
			if len(op.Security) == 0 || strings.HasPrefix(path, "/api/v1/admin/") || covered[op.OperationID] {
				delete(covered, op.OperationID)
				continue
			}
			if _, ok := notInTheMatrix[op.OperationID]; !ok {
				missing = append(missing, op.OperationID)
			}
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Errorf("these endpoints need a case in roleCases: %v", missing)
	}
	for op := range covered {
		t.Errorf("roleCases lists %s, which the API does not have", op)
	}
}
