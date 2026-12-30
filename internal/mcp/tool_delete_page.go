package mcp

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/history"
)

type deletePageInput struct {
	Base string `json:"base,omitempty" desc:"Name or id of the base. May be left out when the page is given by id or the token reaches only one base."`
	Page string `json:"page" desc:"Name or id of the page."`
}

func deletePageTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_delete_page",
		Title: "Delete a page",
		Description: "Moves one page of a base to the trash. The tables, views and records that it shows are not touched. Do it only when the " +
			"person asked for it; to take blocks away use deskdb_update_page. Nothing is destroyed: deskdb_undo with the change id of the answer puts the page back.",
		Group:  GroupSchema,
		Hints:  Hints{Destructive: true},
		Denied: pagesDeniedMessage,
	}, deletePage)
}

type deletePageAnswer struct {
	Base     string `json:"base"`
	Deleted  string `json:"deleted"`
	PageID   string `json:"pageId"`
	ChangeID string `json:"changeId"`
	Undo     string `json:"undo"`
}

func deletePage(ctx context.Context, env *Env, in deletePageInput) (Result, error) {
	if err := checkWritable(ctx); err != nil {
		return Result{}, err
	}
	p, base, err := env.findPage(ctx, in.Base, in.Page)
	if err != nil {
		return Result{}, err
	}
	ctx, change := history.NewChange(ctx, history.KindDelete, uuid.Nil)
	if err := env.Pages.Delete(ctx, env.Actor, p.ID); err != nil {
		return Result{}, err
	}
	return Object(deletePageAnswer{Base: base.Name, Deleted: p.Name, PageID: p.ID.String(),
		ChangeID: change.ID.String(), Undo: undoLine(change.ID)}), nil
}
