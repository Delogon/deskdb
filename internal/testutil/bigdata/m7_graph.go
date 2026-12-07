package bigdata

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
)

// graphOps are the walks of the traversal endpoint (M7-D05) on the graph
// shape: the tree of units (a one-to-many link) and the network (a
// many-to-many link) over the same table.
func (h *Harness) graphOps() []op {
	g := h.m.Plan.Graph
	if g == nil {
		return nil
	}
	walk := func(name, detail string, body map[string]any) op {
		return op{name: name, detail: detail, run: func(ctx context.Context) (int64, error) {
			b := maps.Clone(body)
			b["tableId"] = g.TableID
			a, err := h.call(ctx, http.MethodPost, "/api/v1/bases/"+h.m.BaseID+"/traverse", b)
			if err != nil {
				return a.bytes, err
			}
			var out struct {
				Nodes     []json.RawMessage `json:"nodes"`
				Truncated bool              `json:"truncated"`
				Found     *bool             `json:"found"`
			}
			if err := json.Unmarshal(a.body, &out); err != nil {
				return a.bytes, err
			}
			if len(out.Nodes) == 0 && (out.Found == nil || *out.Found) {
				return a.bytes, fmt.Errorf("the walk found nothing")
			}
			return a.bytes, nil
		}}
	}
	return []op{
		walk("traverse/neighbours", "the network around one node, two links deep (at most 200 nodes)", map[string]any{
			"mode": "neighbours", "start": []string{g.Mid}, "linkFieldIds": []string{g.Connection}, "direction": "both", "maxDepth": 2, "limit": 200}),
		walk("traverse/neighbours deep", "the network around one node, four links deep (at most 2,000 nodes)", map[string]any{
			"mode": "neighbours", "start": []string{g.Mid}, "linkFieldIds": []string{g.Connection}, "direction": "both", "maxDepth": 4, "limit": 2000}),
		walk("traverse/subtree", "everything below the root of the tree, four levels (at most 2,000 nodes)", map[string]any{
			"mode": "subtree", "start": []string{g.Root}, "linkFieldIds": []string{g.Children}, "direction": "out", "maxDepth": 4, "limit": 2000}),
		walk("traverse/ancestors", "the chain above a leaf of the tree", map[string]any{
			"mode": "ancestors", "start": []string{g.Leaf}, "linkFieldIds": []string{g.Children}, "direction": "in", "maxDepth": 6}),
		walk("traverse/path", "a shortest connection between two nodes of the network", map[string]any{
			"mode": "path", "start": []string{g.Mid}, "to": g.Far, "linkFieldIds": []string{g.Connection}, "direction": "both", "maxDepth": 6}),
	}
}
