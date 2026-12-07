package app

import "github.com/Delogon/deskdb/internal/mcp"

// wireMCP declares the endpoint's settings and builds the endpoint (M6-A03).
// The endpoint builds nothing more until it is switched on and called.
func (a *App) wireMCP(version string) {
	mcp.DefineSettings(a.Settings, a.cfg.Profile)
	limits := mcp.NewLimits(mcp.LimitsOptions{Settings: a.Settings, Alerts: a.Alerts})
	a.MCP = mcp.New(mcp.Options{
		Auth:     a.Auth,
		Settings: a.Settings,
		Log:      a.log,
		Version:  version,
		Services: mcp.Services{
			Workspaces: a.Workspaces, Bases: a.Bases, Tables: a.Tables, Views: a.Views,
			Overview: a.Overview, Records: a.Records, Search: a.Search,
			Traverse:  a.Traverse,    // M7-D05
			Health:    a.TableHealth, // M7-D18
			Summaries: a.Summaries,
		},
		AllowedOrigins:   a.cfg.AllowedOrigins, // M6-A08
		MaxResponseBytes: limits.MaxResponseBytes,
	})
	a.MCP.UseOuter(limits.Middleware)  // M6-A08
	a.Auth.SetTokenUsage(limits.Usage) // M6-A08
	// MCP is not under /api, so the disk guard's read-only mode reaches the
	// write tools only through this gate (M6-A07).
	a.MCP.Use(mcp.WriteGate(a.DiskGuard))
}
