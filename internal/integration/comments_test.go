package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

// Comments on records (docs/COMMENTS.md).

func (f *roleFixture) commentsPath() string {
	return url("tables", f.table.ID.String(), "records", f.record.ID.String(), "comments")
}

// comment writes a comment on the fixture record as c. It returns the
// comment's id, or uuid.Nil and the refusal.
func (f *roleFixture) comment(c *client) (uuid.UUID, response) {
	r := c.send(http.MethodPost, f.commentsPath(), api.CommentInput{Body: "<p>Mine</p>"})
	if r.status != http.StatusCreated {
		return uuid.Nil, r
	}
	var out api.Comment
	r.into(&out)
	return out.ID, r
}

// commentFile is a comment of the first owner with a file.
func (f *roleFixture) commentFile() (uuid.UUID, api.Attachment) {
	id, r := f.comment(f.ada)
	r.wantStatus(http.StatusCreated)
	var file api.Attachment
	r = uploadAttachment(f.ada, url("comments", id.String(), "attachments"), "notes.txt", []byte("some notes"))
	r.wantStatus(http.StatusCreated)
	r.into(&file)
	return id, file
}

// discussion is a record with members of every role around it.
type discussion struct {
	s                *server
	ada              *client
	ws               api.WorkspaceInfo
	base             api.Base
	table            api.Table
	record           api.Record
	admin, editor    *client
	commenter, viewr *client
	adaID, editorID  uuid.UUID
	commenterID      uuid.UUID
	viewerID         uuid.UUID
}

func newDiscussion(t *testing.T) *discussion {
	s := start(t)
	ada, ws := s.admin()
	d := &discussion{s: s, ada: ada, ws: ws}
	d.base = createBase(ada, ws.ID, "Projects")
	d.table = createTable(ada, d.base.ID, "Tasks")
	d.record = addRecords(ada, d.table, "Launch")[0]
	d.admin = s.member(ws.ID, "al@example.org", "Al", authz.RoleAdmin)
	d.editor = s.member(ws.ID, "grace@example.org", "Grace", authz.RoleEditor)
	d.commenter = s.member(ws.ID, "cora@example.org", "Cora", authz.RoleCommenter)
	d.viewr = s.member(ws.ID, "vic@example.org", "Vic", authz.RoleViewer)
	d.adaID = userID(s, adminEmail)
	d.editorID = userID(s, "grace@example.org")
	d.commenterID = userID(s, "cora@example.org")
	d.viewerID = userID(s, "vic@example.org")
	return d
}

func (d *discussion) path() string {
	return url("tables", d.table.ID.String(), "records", d.record.ID.String(), "comments")
}

func (d *discussion) post(c *client, body string) api.Comment {
	c.t.Helper()
	var out api.Comment
	r := c.send(http.MethodPost, d.path(), api.CommentInput{Body: body})
	r.wantStatus(http.StatusCreated)
	r.into(&out)
	return out
}

func (d *discussion) list(c *client) api.CommentsPage {
	c.t.Helper()
	var page api.CommentsPage
	c.ok(http.MethodGet, d.path(), nil, &page)
	return page
}

func mention(id uuid.UUID, label string) string {
	return fmt.Sprintf(`<span data-type="mention" data-id="%s">@%s</span>`, id, label)
}

func TestCommentersCommentAndOnlyAuthorsChangeTheirComments(t *testing.T) {
	d := newDiscussion(t)

	// A viewer reads the discussion but may not join it.
	d.viewr.send(http.MethodPost, d.path(), api.CommentInput{Body: "<p>Hi</p>"}).wantStatus(http.StatusForbidden)
	c := d.post(d.commenter, "<p>First <strong>draft</strong> is ready</p>")
	if c.Author == nil || c.Author.Name != "Cora" || !c.CanEdit || !c.CanDelete || c.EditedAt != nil {
		t.Fatalf("the new comment is %+v", c)
	}
	page := d.list(d.viewr)
	if len(page.Comments) != 1 || page.Comments[0].CanEdit || page.Comments[0].CanDelete ||
		page.Comments[0].Body != "<p>First <strong>draft</strong> is ready</p>" {
		t.Fatalf("the viewer sees %+v", page.Comments)
	}
	if got := d.list(d.admin).Comments[0]; got.CanEdit || !got.CanDelete {
		t.Fatalf("an admin may delete but not edit someone's comment: %+v", got)
	}

	// Nobody else edits it, and only the author or an admin deletes it.
	one := url("comments", c.ID.String())
	for _, other := range []*client{d.editor, d.admin, d.ada} {
		other.send(http.MethodPatch, one, api.CommentInput{Body: "<p>Mine now</p>"}).wantStatus(http.StatusForbidden)
	}
	d.editor.send(http.MethodDelete, one, nil).wantStatus(http.StatusForbidden)
	d.viewr.send(http.MethodDelete, one, nil).wantStatus(http.StatusForbidden)
	stranger := d.s.stranger("eve@example.org", "Eve")
	stranger.send(http.MethodGet, d.path(), nil).wantStatus(http.StatusNotFound)
	stranger.send(http.MethodDelete, one, nil).wantStatus(http.StatusNotFound)

	var edited api.Comment
	d.commenter.ok(http.MethodPatch, one, api.CommentInput{Body: "<p>Final draft</p>"}, &edited)
	if edited.Body != "<p>Final draft</p>" || edited.EditedAt == nil {
		t.Fatalf("the edited comment is %+v", edited)
	}

	// An admin removes it, and the log says it was not the author.
	d.admin.send(http.MethodDelete, one, nil).wantStatus(http.StatusNoContent)
	if n := len(d.list(d.ada).Comments); n != 0 {
		t.Fatalf("%d comments left", n)
	}
	if n := d.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'comment.delete'
		AND object_id = $1 AND details->>'byAuthor' = 'false'`, c.ID.String()); n != 1 {
		t.Fatalf("%d delete events by an admin", n)
	}
	if n := d.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action LIKE 'comment.%' AND details::text LIKE '%draft%'`); n != 0 {
		t.Fatal("the audit log holds a comment's text")
	}

	// Pages continue with older comments.
	for i := range 3 {
		d.post(d.editor, fmt.Sprintf("<p>Note %d</p>", i))
	}
	var first, rest api.CommentsPage
	d.ada.ok(http.MethodGet, d.path()+"?limit=2", nil, &first)
	if len(first.Comments) != 2 || first.NextCursor == "" || first.Comments[0].Body != "<p>Note 2</p>" {
		t.Fatalf("the first page is %+v", first)
	}
	d.ada.ok(http.MethodGet, d.path()+"?limit=2&cursor="+first.NextCursor, nil, &rest)
	if len(rest.Comments) != 1 || rest.NextCursor != "" || rest.Comments[0].Body != "<p>Note 0</p>" {
		t.Fatalf("the second page is %+v", rest)
	}

	// The record's history shows that someone commented.
	var history api.RecordHistoryPage
	d.ada.ok(http.MethodGet, url("tables", d.table.ID.String(), "records", d.record.ID.String(), "history"), nil, &history)
	if len(history.Entries) == 0 || history.Entries[0].Action != "comment" || history.Entries[0].Actor == nil ||
		history.Entries[0].Actor.Name != "Grace" {
		t.Fatalf("the history is %+v", history.Entries)
	}
}

func TestCommentsAreSanitised(t *testing.T) {
	d := newDiscussion(t)
	c := d.post(d.ada, `<p onclick="steal()">Hi <img src=x onerror="steal()"><a href="javascript:steal()">bad</a> `+
		`<a href="https://example.org/a?b=1" style="color:red">good</a><script>steal()</script>`+
		`<iframe src="https://evil.example"></iframe><em>ok</em></p><h1>Title</h1><style>p{}</style>`)
	for _, banned := range []string{"onclick", "onerror", "<img", "javascript:", "<script", "steal()", "<iframe", "style", "<h1"} {
		if strings.Contains(c.Body, banned) {
			t.Errorf("the body keeps %q: %s", banned, c.Body)
		}
	}
	for _, kept := range []string{`<a href="https://example.org/a?b=1" rel="noopener noreferrer nofollow" target="_blank">good</a>`, "<em>ok</em>", "Title"} {
		if !strings.Contains(c.Body, kept) {
			t.Errorf("the body lost %q: %s", kept, c.Body)
		}
	}
	// Nothing left to say is refused.
	for _, body := range []string{"<script>alert(1)</script>", "<p>   </p>", "<img src=x>"} {
		d.ada.send(http.MethodPost, d.path(), api.CommentInput{Body: body}).wantStatus(http.StatusUnprocessableEntity)
	}
	d.ada.send(http.MethodPost, d.path(), api.CommentInput{Body: strings.Repeat("a", 20001)}).
		wantStatus(http.StatusUnprocessableEntity)
}

func TestMentionsNotifyOnlyMembersWhoMaySeeTheRecord(t *testing.T) {
	d := newDiscussion(t)
	// Viewers may not see the table.
	d.ada.ok(http.MethodPut, url("tables", d.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "hide"}, Fields: []api.FieldAccessRule{},
	}, nil)
	outsider := d.s.stranger("eve@example.org", "Eve")
	outsiderID := userID(d.s, "eve@example.org")

	// Only those who may see the record can be picked.
	var picks []api.MentionableMember
	d.commenter.ok(http.MethodGet, d.path()+"/mentionable", nil, &picks)
	names := []string{}
	for _, m := range picks {
		names = append(names, m.Name)
	}
	if strings.Join(names, ",") != "Ada,Al,Cora,Grace" {
		t.Fatalf("the mentionable members are %v", names)
	}
	d.commenter.ok(http.MethodGet, d.path()+"/mentionable?q=gra", nil, &picks)
	if len(picks) != 1 || picks[0].ID != d.editorID {
		t.Fatalf("searching for gra finds %+v", picks)
	}
	d.viewr.send(http.MethodGet, d.path()+"/mentionable", nil).wantStatus(http.StatusNotFound)

	// Grace is mentioned under a made-up name; Vic and Eve may not see the
	// record, so their mentions become plain text and nobody tells them.
	c := d.post(d.commenter, "<p>"+mention(d.editorID, "Boss")+" and "+mention(d.viewerID, "Vic")+
		" and "+mention(outsiderID, "Eve")+", please check</p>")
	if len(c.Mentions) != 1 || c.Mentions[0] != d.editorID {
		t.Fatalf("the mentions are %v", c.Mentions)
	}
	wantSpan := `<span data-type="mention" data-id="` + d.editorID.String() + `">@Grace</span>`
	if !strings.Contains(c.Body, wantSpan) || strings.Count(c.Body, "data-type") != 1 || !strings.Contains(c.Body, "@Vic") {
		t.Fatalf("the body is %s", c.Body)
	}
	page := inbox(d.editor, "")
	if len(page.Items) != 1 {
		t.Fatalf("Grace's inbox is %+v", page.Items)
	}
	n := page.Items[0]
	wantLink := "/bases/" + d.base.ID.String() + "/tables/" + d.table.ID.String() +
		"?record=" + d.record.ID.String() + "&comment=" + c.ID.String()
	if n.Kind != "mention" || n.Title != "Launch" || n.Link != wantLink || !strings.Contains(n.Excerpt, "@Grace and @Vic") ||
		n.Actor == nil || n.Actor.Name != "Cora" {
		t.Fatalf("Grace was told %+v", n)
	}
	if got := inbox(d.viewr, ""); len(got.Items) != 0 {
		t.Fatalf("Vic, who may not see the table, was told %+v", got.Items)
	}
	if got := inbox(outsider, ""); len(got.Items) != 0 {
		t.Fatalf("Eve, who is no member, was told %+v", got.Items)
	}
	// Vic cannot read the discussion either.
	d.viewr.send(http.MethodGet, d.path(), nil).wantStatus(http.StatusNotFound)
	d.viewr.send(http.MethodPost, d.path(), api.CommentInput{Body: "<p>Hi</p>"}).wantStatus(http.StatusNotFound)

	// A reply tells whoever took part before: Cora wrote, Grace was
	// mentioned. Ada mentions Al in it, who hears of it as a mention.
	reply := d.post(d.ada, "<p>Done, "+mention(d.adaID, "Ada")+" "+mention(d.admin.session().User.ID, "Al")+"</p>")
	kinds := func(c *client) []string {
		var out []string
		for _, n := range inbox(c, "").Items {
			out = append(out, n.Kind)
		}
		return out
	}
	if got := kinds(d.commenter); len(got) != 1 || got[0] != "comment" {
		t.Fatalf("Cora was told %v", got)
	}
	if got := kinds(d.editor); len(got) != 2 || got[0] != "comment" {
		t.Fatalf("Grace was told %v", got)
	}
	if got := kinds(d.admin); len(got) != 1 || got[0] != "mention" {
		t.Fatalf("Al was told %v", got)
	}
	if got := kinds(d.ada); len(got) != 0 {
		t.Fatalf("Ada was told about her own comment: %v", got)
	}

	// Editing tells only those mentioned for the first time.
	d.ada.ok(http.MethodPatch, url("comments", reply.ID.String()), api.CommentInput{
		Body: "<p>Done, " + mention(d.admin.session().User.ID, "Al") + " " + mention(d.commenterID, "Cora") + "</p>",
	}, nil)
	if got := kinds(d.admin); len(got) != 1 {
		t.Fatalf("Al was told again: %v", got)
	}
	if got := kinds(d.commenter); len(got) != 2 || got[0] != "mention" {
		t.Fatalf("Cora was told %v", got)
	}

	// Once the comment is gone, what was said about it is no longer shown.
	d.commenter.send(http.MethodDelete, url("comments", c.ID.String()), nil).wantStatus(http.StatusNoContent)
	for _, item := range inbox(d.editor, "").Items {
		if item.Link == wantLink && (item.Available || item.Excerpt != "") {
			t.Fatalf("a mention in a deleted comment shows %+v", item)
		}
	}
}

func TestCommentsOnHiddenTablesStayHidden(t *testing.T) {
	d := newDiscussion(t)
	c := d.post(d.ada, "<p>Before the rule, "+mention(d.commenterID, "Cora")+"</p>")
	d.ada.ok(http.MethodPut, url("tables", d.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "hide", Viewer: "edit"}, Fields: []api.FieldAccessRule{},
	}, nil)
	one := url("comments", c.ID.String())
	d.commenter.send(http.MethodGet, d.path(), nil).wantStatus(http.StatusNotFound)
	d.commenter.send(http.MethodPost, d.path(), api.CommentInput{Body: "<p>Hi</p>"}).wantStatus(http.StatusNotFound)
	d.commenter.send(http.MethodPatch, one, api.CommentInput{Body: "<p>Hi</p>"}).wantStatus(http.StatusNotFound)
	d.commenter.send(http.MethodDelete, one, nil).wantStatus(http.StatusNotFound)
	if page := inbox(d.commenter, ""); len(page.Items) != 1 || page.Items[0].Available || page.Items[0].Excerpt != "" {
		t.Fatalf("Cora's inbox shows %+v", page.Items)
	}
	// A new mention of her is dropped, and a reply tells her nothing.
	c2 := d.post(d.ada, "<p>After, "+mention(d.commenterID, "Cora")+"</p>")
	if len(c2.Mentions) != 0 {
		t.Fatalf("Cora was mentioned on a table hidden from her: %+v", c2)
	}
	if page := inbox(d.commenter, ""); len(page.Items) != 1 {
		t.Fatalf("Cora was told about a hidden table: %+v", page.Items)
	}
}

func TestCommentsFollowTheRecordIntoTheTrashAndBack(t *testing.T) {
	d := newDiscussion(t)
	c := d.post(d.ada, "<p>Hello "+mention(d.editorID, "Grace")+"</p>")
	deleteRecords(d.ada, d.table.ID, d.record.ID)
	d.ada.send(http.MethodGet, d.path(), nil).wantStatus(http.StatusNotFound)
	d.ada.send(http.MethodPost, d.path(), api.CommentInput{Body: "<p>Hi</p>"}).wantStatus(http.StatusNotFound)
	d.ada.send(http.MethodPatch, url("comments", c.ID.String()), api.CommentInput{Body: "<p>Hi</p>"}).
		wantStatus(http.StatusNotFound)
	if page := inbox(d.editor, ""); len(page.Items) != 1 || page.Items[0].Available {
		t.Fatalf("a mention on a trashed record shows %+v", page.Items)
	}

	restore(d.ada, trashItem(d.ada, d.ws.ID, "record", d.record.ID)).wantStatus(http.StatusOK)
	if page := d.list(d.ada); len(page.Comments) != 1 || page.Comments[0].ID != c.ID {
		t.Fatalf("after the restore: %+v", page)
	}
	if page := inbox(d.editor, ""); !page.Items[0].Available {
		t.Fatal("the mention did not come back with the record")
	}

	deleteRecords(d.ada, d.table.ID, d.record.ID)
	purge(d.ada, trashItem(d.ada, d.ws.ID, "record", d.record.ID)).wantStatus(http.StatusNoContent)
	if n := d.s.count(`SELECT count(*) FROM deskdb.record_comments WHERE record_id = $1`, d.record.ID); n != 0 {
		t.Fatalf("%d comments outlived their record", n)
	}

	// Purging the table drops the comments of its records too.
	other := addRecords(d.ada, d.table, "Other")[0]
	d.ada.ok(http.MethodPost, url("tables", d.table.ID.String(), "records", other.ID.String(), "comments"),
		api.CommentInput{Body: "<p>Bye</p>"}, nil)
	d.ada.send(http.MethodDelete, url("tables", d.table.ID.String()), nil).wantStatus(http.StatusNoContent)
	purge(d.ada, trashItem(d.ada, d.ws.ID, "table", d.table.ID)).wantStatus(http.StatusNoContent)
	if n := d.s.count(`SELECT count(*) FROM deskdb.record_comments WHERE table_id = $1`, d.table.ID); n != 0 {
		t.Fatalf("%d comments outlived their table", n)
	}
}

func TestCommentsAreLive(t *testing.T) {
	d := newDiscussion(t)
	live := openLive(t, d.s, ticket(t, d.viewr).Ticket)
	live.expect(api.MsgReady)
	live.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: d.table.ID.String()})
	live.expect(api.MsgSubscribed)

	c := d.post(d.commenter, "<p>Live</p>")
	for _, step := range []struct {
		change string
		do     func()
	}{
		{"create", func() {}},
		{"update", func() {
			d.commenter.ok(http.MethodPatch, url("comments", c.ID.String()), api.CommentInput{Body: "<p>Changed</p>"}, nil)
		}},
		{"delete", func() {
			d.commenter.send(http.MethodDelete, url("comments", c.ID.String()), nil).wantStatus(http.StatusNoContent)
		}},
	} {
		step.do()
		for {
			m := live.expect(api.MsgEvent)
			if m.Name != "comments.changed" {
				continue
			}
			var payload map[string]any
			if err := json.Unmarshal(m.Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if m.ID != d.table.ID.String() || payload["recordId"] != d.record.ID.String() ||
				payload["commentId"] != c.ID.String() || payload["change"] != step.change {
				t.Fatalf("the %s event is %+v", step.change, m)
			}
			if strings.Contains(string(m.Payload), "Live") {
				t.Fatalf("the event carries the text: %+v", m)
			}
			break
		}
	}
}

func TestCommentFilesUseTheAttachmentStorage(t *testing.T) {
	d := newDiscussion(t)
	c := d.post(d.commenter, "<p>See the file</p>")
	files := url("comments", c.ID.String(), "attachments")

	// Only the author adds files.
	uploadAttachment(d.editor, files, "x.txt", []byte("x")).wantStatus(http.StatusForbidden)
	uploadAttachment(d.viewr, files, "x.txt", []byte("x")).wantStatus(http.StatusForbidden)
	r := uploadAttachment(d.commenter, files, "notes.txt", []byte("meeting notes"))
	r.wantStatus(http.StatusCreated)
	var file api.Attachment
	r.into(&file)
	if file.Name != "notes.txt" || file.Size != int64(len("meeting notes")) {
		t.Fatalf("the file is %+v", file)
	}
	// The storage's rules apply: an empty file is refused.
	uploadAttachment(d.commenter, files, "empty.txt", nil).wantStatus(http.StatusUnprocessableEntity)
	if page := d.list(d.viewr); len(page.Comments[0].Attachments) != 1 || page.Comments[0].Attachments[0].ID != file.ID {
		t.Fatalf("the comment's files are %+v", page.Comments[0].Attachments)
	}

	// Anyone who may read the record downloads it, with a ticket.
	one := files + "/" + file.ID.String()
	d.viewr.send(http.MethodGet, one, nil).wantStatus(http.StatusNotFound)
	var tk api.CommentAttachmentTicket
	d.viewr.ok(http.MethodPost, one+"/ticket", nil, &tk)
	got := d.viewr.send(http.MethodGet, tk.URL, nil)
	got.wantStatus(http.StatusOK)
	if string(got.body) != "meeting notes" {
		t.Fatalf("the download is %q", got.body)
	}
	// Another member's ticket does not work for her.
	d.editor.send(http.MethodGet, tk.URL, nil).wantStatus(http.StatusNotFound)

	// Only the author removes it.
	d.admin.send(http.MethodDelete, one, nil).wantStatus(http.StatusForbidden)
	d.commenter.send(http.MethodDelete, one, nil).wantStatus(http.StatusNoContent)
	d.viewr.send(http.MethodPost, one+"/ticket", nil).wantStatus(http.StatusNotFound)
}
