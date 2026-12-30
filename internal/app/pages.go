package app

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/pages"
	_ "github.com/Delogon/deskdb/internal/pages/blocks" // defines the kinds of block
	"github.com/Delogon/deskdb/internal/pages/templates"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// wirePages builds the pages of a base (M8). They are built on tables and
// records, which reach them through hooks: templates carry pages, and the
// undo of a change set reverses a change to a page.
func (a *App) wirePages(pool *pgxpool.Pool) {
	a.Pages = pages.New(pool, a.Tables, a.Records)
	a.Pages.RegisterTrash(a.Trash)
	a.Tables.SetPages(a.Pages)
	a.Records.SetPageUndo(a.Pages.Undo)
	a.PageTemplates = templates.New(pool, a.Tables, a.Pages)
	a.Bases.SetStarterPages(a.PageTemplates)
	tablehealth.Register(templates.NewSuggestions(pool, a.Tables))
}
