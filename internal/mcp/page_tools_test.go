package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/pages"
	_ "github.com/Delogon/deskdb/internal/pages/blocks"
	"github.com/Delogon/deskdb/internal/toolschema"
)

func blocksOf(t *testing.T, types ...string) (blocksAnswer, int) {
	t.Helper()
	r, err := listBlocks(context.Background(), nil, listBlocksInput{Types: types})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(r.data)
	if err != nil {
		t.Fatal(err)
	}
	return r.data.(blocksAnswer), len(raw)
}

// Agents pay for every byte of these on each session, so they stay short.
func TestPageToolsStaySmall(t *testing.T) {
	size := 0
	for _, tool := range []Tool{listBlocksTool(), getPageTool(), createPageTool(), updatePageTool(), deletePageTool()} {
		raw, err := json.Marshal([]any{tool.Name, tool.Description, toolschema.Of(tool.Input)})
		if err != nil {
			t.Fatal(err)
		}
		size += len(raw)
	}
	if size > 11<<10 {
		t.Errorf("the page tools take %d bytes of the tool list", size)
	}
	list, size := blocksOf(t)
	if limit := 2500 + 200*len(list.Blocks); size > limit {
		t.Errorf("the list of blocks has %d bytes for %d kinds, at most %d", size, len(list.Blocks), limit)
	}
}

func TestBlocksAreDescribedFromTheRegistry(t *testing.T) {
	var all []string
	list, _ := blocksOf(t)
	for i, typ := range pages.Types() {
		all = append(all, typ.Name)
		if b := list.Blocks[i]; b.Type != typ.Name || b.Summary != typ.Summary || b.Props != nil {
			t.Errorf("%+v", b)
		}
	}
	if len(list.Rules) == 0 {
		t.Error("the list has no rules")
	}
	full, _ := blocksOf(t, all...)
	raw, _ := json.Marshal(full)
	for _, bad := range []string{"additionalProperties", "00000000"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("%q is in the answer", bad)
		}
	}
	view, _ := blocksOf(t, "view", "view")
	filter, _ := view.Blocks[0].Props["properties"].(map[string]any)["filter"].(map[string]any)
	if len(view.Blocks) != 1 || filter["$ref"] != "#/$defs/Filter" || view.Defs["Filter"] == nil {
		t.Errorf("view: %+v", view)
	}
	// The registry keeps its own schema.
	if typ, _ := pages.TypeOf("view"); typ.Schema["$defs"] == nil || typ.Schema["additionalProperties"] != false {
		t.Error("the schema of the registry was changed")
	}
	if _, err := listBlocks(context.Background(), nil, listBlocksInput{Types: []string{"carousel"}}); err == nil || !strings.Contains(err.Error(), "heading") {
		t.Errorf("an unknown kind: %v", err)
	}
}

func TestALargePageKeepsItsOutline(t *testing.T) {
	names := &pages.Directory{}
	doc := pages.Document{Version: 1}
	for _, id := range []string{"b1", "b2", "b3"} {
		doc.Blocks = append(doc.Blocks, pages.Block{ID: id, Type: "text", W: 12, H: 1,
			Props: json.RawMessage(`{"markdown":"` + strings.Repeat("x", maxPageAnswer/2-100) + `"}`)})
	}
	out, omitted := documentView(names, doc, nil)
	if !omitted || out.Blocks[1].Props == nil || !out.Blocks[2].PropsOmitted || out.Blocks[2].ID != "b3" {
		t.Fatalf("omitted %v, %d blocks", omitted, len(out.Blocks))
	}
	if _, omitted := documentView(names, doc, func(id string) bool { return id == "b3" }); omitted {
		t.Error("one block fits")
	}
	// Such an answer cannot be written back by mistake.
	raw, _ := json.Marshal(map[string]any{"page": "x", "document": out})
	if _, err := updatePageTool().Call(context.Background(), &Env{}, raw); err == nil || !strings.Contains(err.Error(), "propsOmitted") {
		t.Errorf("an outline was taken for a document: %v", err)
	}
}
