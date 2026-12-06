package app

import "github.com/Delogon/deskdb/internal/mcp"

// wireMCP declares the endpoint's setting and builds the endpoint (M6-A03).
// The endpoint builds nothing more until it is switched on and called.
func (a *App) wireMCP(version string) {
	mcp.DefineSettings(a.Settings)
	a.MCP = mcp.New(mcp.Options{
		Auth:     a.Auth,
		Settings: a.Settings,
		Log:      a.log,
		Version:  version,
		Services: mcp.Services{
			Workspaces: a.Workspaces, Bases: a.Bases, Tables: a.Tables, Views: a.Views,
			Overview: a.Overview, Records: a.Records, Search: a.Search,
		},
	})
}
