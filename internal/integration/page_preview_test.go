package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
)

// The data of a document that is not saved, which the page editor shows while
// somebody works on it (M8-P12).

func preview(c *client, pageID uuid.UUID, doc pages.Document) response {
	c.t.Helper()
	return c.send(http.MethodPost, pagePath(pageID)+"/data", map[string]any{"document": doc})
}

func TestAPreviewReadsAnUnsavedDocument(t *testing.T) {
	h := newHRBase(t)
	page := createPageWith(h.ada, h.base.ID, nil, readBlock("old", 0, readProps{TableID: h.people.ID}))
	doc := pages.Document{Version: 1, Blocks: []pages.Block{
		readBlock("new", 0, readProps{TableID: h.people.ID, FieldIDs: []uuid.UUID{h.name.ID}}),
		pageBlock("wrong", "list", 0, map[string]any{"tableId": h.people.ID, "fieldIds": []uuid.UUID{}}),
		readBlock("elsewhere", 2, readProps{TableID: uuid.New()}),
	}}
	r := preview(h.ada, page.ID, doc)
	r.wantStatus(http.StatusOK)
	got := pageAnswer{body: r.body}
	r.into(&got)
	if b := got.good(t, "new"); len(b.Listed.Records) != 1 {
		t.Errorf("the new block: %s", got.Blocks["new"])
	}
	// Overlapping is a problem of the layout only; what is wrong with the
	// properties is said instead of read.
	if b := got.block(t, "wrong"); b.OK || b.Code != pages.DataInvalid || !strings.Contains(b.Message, "fieldIds") {
		t.Errorf("the wrong block: %s", got.Blocks["wrong"])
	}
	if b := got.block(t, "elsewhere"); b.OK || b.Code != pages.DataInvalid {
		t.Errorf("a table of nowhere: %s", got.Blocks["elsewhere"])
	}
	if _, ok := got.Blocks["old"]; ok {
		t.Errorf("the saved block was answered: %s", got.body)
	}

	// Nothing was saved.
	var after pages.Page
	h.ada.ok(http.MethodGet, pagePath(page.ID), nil, &after)
	if after.Version != page.Version || len(after.Document.Blocks) != 1 || after.Document.Blocks[0].ID != "old" {
		t.Errorf("the page changed: %+v", after)
	}

	many := pages.Document{Version: 1}
	for i := range pages.MaxBlocks + 1 {
		many.Blocks = append(many.Blocks, readBlock("", i, readProps{TableID: h.people.ID}))
	}
	preview(h.ada, page.ID, many).wantStatus(http.StatusUnprocessableEntity)
}

// Somebody who may not change the page cannot choose what is read, not even
// among the things they see.
func TestOnlyEditorsPreview(t *testing.T) {
	h := newHRBase(t)
	page := createPageWith(h.ada, h.base.ID, nil, readBlock("b1", 0, readProps{TableID: h.people.ID}))
	doc := pages.Document{Version: 1, Blocks: []pages.Block{readBlock("b1", 0, readProps{TableID: h.people.ID})}}
	for role, c := range h.restricted() {
		r := preview(c, page.ID, doc)
		r.wantStatus(http.StatusForbidden)
		h.noSecret(t, "the refusal for "+string(role), r.body)
	}
	preview(h.roles[authz.RoleAdmin], page.ID, doc).wantStatus(http.StatusOK)
}
