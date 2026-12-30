package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/tables"
)

// Helpers of the page tools (M8-P10). They know no kind of block: names come
// from the tags of the props (internal/pages/names.go).

// pagesDeniedMessage is what a token without the schema capability hears when
// it calls a tool that changes pages.
const pagesDeniedMessage = "This token may not change pages. Its owner can allow changing the structure of a base in DeskDB under API tokens."

// maxPageAnswer bounds the props in an answer. A result is sent twice, as
// data and as text, and has to stay within the response limit.
const maxPageAnswer = 72 << 10

// pageDirectory has the names of a base's tables, fields, views and pages, as
// the token's owner sees them.
func (e *Env) pageDirectory(ctx context.Context, baseID uuid.UUID) (*pages.Directory, error) {
	ov, err := e.Overview.Get(ctx, e.Actor, baseID)
	if err != nil {
		return nil, err
	}
	loaded := map[uuid.UUID]*tables.Table{}
	d := &pages.Directory{Table: func(id uuid.UUID) (tables.Table, bool) {
		t, ok := loaded[id]
		if !ok {
			if got, err := e.Tables.Get(ctx, e.Actor, id, authz.ActionRead); err == nil && got.BaseID == baseID {
				t = &got
			}
			loaded[id] = t
		}
		if t == nil {
			return tables.Table{}, false
		}
		return *t, true
	}}
	for _, t := range ov.Tables {
		d.Tables = append(d.Tables, pages.Named{ID: t.ID, Name: t.Name})
		for _, v := range t.Views {
			if !v.Personal { // a page takes shared views only
				d.Views = append(d.Views, pages.NamedView{Named: pages.Named{ID: v.ID, Name: v.Name}, TableID: t.ID})
			}
		}
	}
	list, err := e.Pages.List(ctx, e.Actor, baseID, false)
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		d.Pages = append(d.Pages, pages.Named{ID: p.ID, Name: p.Name})
	}
	return d, nil
}

// pageHead is a page without its document.
type pageHead struct {
	ID      string   `json:"id,omitempty"`
	Name    string   `json:"name"`
	Icon    string   `json:"icon,omitempty"`
	Access  string   `json:"access"`
	Roles   []string `json:"roles,omitempty"`
	Version int      `json:"version,omitempty"`
	CanEdit bool     `json:"canEdit"`
}

func pageHeadOf(p pages.Page) pageHead {
	return pageHead{ID: p.ID.String(), Name: p.Name, Icon: p.Icon, Access: p.Access, Roles: p.Roles, Version: p.Version, CanEdit: p.CanEdit}
}

// pageDocument is a document as agents read it: names stand next to ids.
type pageDocument struct {
	Version   int                   `json:"version"`
	Variables []pages.DraftVariable `json:"variables,omitempty"`
	Blocks    []pageBlock           `json:"blocks"`
}

type pageBlock struct {
	ID    string          `json:"id"`
	Type  string          `json:"type"`
	X     int             `json:"x"`
	Y     int             `json:"y"`
	W     int             `json:"w"`
	H     int             `json:"h"`
	Props json.RawMessage `json:"props,omitempty"`
	// PropsOmitted says that the props were left out of the answer. No tool
	// takes it, so such an answer cannot be written back by mistake.
	PropsOmitted bool `json:"propsOmitted,omitempty"`
}

// documentView writes a document with names. Only the blocks of which want is
// true have props, as far as the size of the answer allows; nil wants all.
// omitted says that props are missing that were wanted.
func documentView(d *pages.Directory, doc pages.Document, want func(id string) bool) (out pageDocument, omitted bool) {
	out = pageDocument{Version: doc.Version, Variables: d.NameVariables(doc.Variables), Blocks: make([]pageBlock, len(doc.Blocks))}
	left := maxPageAnswer
	for i, b := range doc.Blocks {
		o := pageBlock{ID: b.ID, Type: b.Type, X: b.X, Y: b.Y, W: b.W, H: b.H}
		if want == nil || want(b.ID) {
			props := d.NameBlock(b).Props
			if size := len(props) + escapedExtra(props)/2; size <= left {
				left -= size
				o.Props = props
			} else {
				omitted = true
			}
		}
		o.PropsOmitted = o.Props == nil
		out.Blocks[i] = o
	}
	return out, omitted
}

// pageProblems joins the names that could not be resolved with what the pages
// service found. Where a block or a variable has such a name, the service saw
// it without a proper id, so only what it says of the block's place counts.
func pageProblems(names, found []pages.Problem) []pages.Problem {
	out := slices.Clone(names)
	for _, p := range found {
		covered := slices.ContainsFunc(names, func(n pages.Problem) bool {
			if n.Code == pages.CodeOperation {
				return false
			}
			if n.BlockID != "" {
				return n.BlockID == p.BlockID && p.Code != pages.CodeGrid && p.Code != pages.CodeOverlap && p.Code != pages.CodeBlockID
			}
			variable, _, _ := strings.Cut(n.Path, ".")
			return p.BlockID == "" && strings.HasPrefix(p.Path, variable+".")
		})
		if !covered {
			out = append(out, p)
		}
	}
	return out
}

// pagesRefused is the answer to a write whose page has problems.
func pagesRefused(list []pages.Problem) error {
	probs := &problems{}
	for _, p := range list {
		probs.add("%s", p.Message)
	}
	return probs.asError("The page is not valid.")
}

// findPage finds a page by id, or by its name in a base.
func (e *Env) findPage(ctx context.Context, baseRef, ref string) (pages.Page, api.Base, error) {
	if strings.TrimSpace(ref) == "" {
		return pages.Page{}, api.Base{}, UserError("Say which page: argument 'page' is empty. deskdb_get_page without 'page' lists the pages of a base.")
	}
	if id, ok := parseID(ref); ok {
		p, err := e.Pages.Get(ctx, e.Actor, id)
		if err != nil {
			return pages.Page{}, api.Base{}, err
		}
		b, err := e.Bases.Get(ctx, e.Actor, p.BaseID)
		return p, b, err
	}
	b, _, err := e.findBase(ctx, baseRef)
	if err != nil {
		return pages.Page{}, api.Base{}, err
	}
	list, err := e.Pages.List(ctx, e.Actor, b.ID, false)
	if err != nil {
		return pages.Page{}, api.Base{}, err
	}
	var exact, folded []pages.Summary
	names := make([]string, len(list))
	for i, p := range list {
		names[i] = p.Name
		if p.Name == strings.TrimSpace(ref) {
			exact = append(exact, p)
		} else if strings.EqualFold(p.Name, strings.TrimSpace(ref)) {
			folded = append(folded, p)
		}
	}
	found := exact
	if len(found) == 0 {
		found = folded
	}
	switch len(found) {
	case 0:
		if len(names) == 0 {
			return pages.Page{}, b, UserErrorf("The base '%s' has no pages.", b.Name)
		}
		return pages.Page{}, b, UserErrorf("Unknown page '%s' in base '%s'. Pages of this base: %s.", ref, b.Name, strings.Join(names, ", "))
	case 1:
		p, err := e.Pages.Get(ctx, e.Actor, found[0].ID)
		return p, b, err
	}
	ids := make([]string, len(found))
	for i, p := range found {
		ids[i] = p.ID.String()
	}
	return pages.Page{}, b, UserErrorf("Several pages are called '%s'. Pass the id of one: %s.", ref, strings.Join(ids, ", "))
}

// pageAnswer is the answer of a write, or of its dry run.
type pageAnswer struct {
	DryRun   bool         `json:"dryRun,omitempty"`
	Base     string       `json:"base"`
	Page     pageHead     `json:"page"`
	Document pageDocument `json:"document"`
	// CreatedTables are the tables a template made, or with a dry run would
	// make. Undo does not take them back.
	CreatedTables []string `json:"createdTables,omitempty"`
	// Problems are there in a dry run only: a write with problems is refused.
	Problems []pages.Problem `json:"problems,omitempty"`
	ChangeID string          `json:"changeId,omitempty"`
	Undo     string          `json:"undo,omitempty"`
	Warning  string          `json:"warning,omitempty"`
	Note     string          `json:"note,omitempty"`
}

// result finishes the answer of a write from the change it made.
func (a pageAnswer) result(change *history.Change, omitted bool) Result {
	switch {
	case a.DryRun && len(a.Problems) > maxProblems:
		a.Note = fmt.Sprintf("Nothing was written. These are the first %d of %d problems.", maxProblems, len(a.Problems))
		a.Problems = a.Problems[:maxProblems]
	case a.DryRun && len(a.Problems) > 0:
		a.Note = "Nothing was written. Fix the problems first."
	case a.DryRun:
		a.Note = dryRunNote
	case change.Written():
		a.ChangeID, a.Undo = change.ID.String(), undoLine(change.ID)
	default:
		a.Note = "Nothing changed: the page was like this already."
	}
	a.Warning = change.Warning()
	r := Object(a)
	if omitted {
		r = r.Truncated(propsOmittedHint)
	}
	return r
}

const propsOmittedHint = "The page is large, so the blocks marked propsOmitted came without their props. deskdb_get_page with 'blocks' returns those you name."
