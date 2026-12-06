package app

// M7-D05: walks over the links of a base (internal/traverse).

import "github.com/Delogon/deskdb/internal/traverse"

// traverseService is the type of App.Traverse; the alias keeps the import out of app.go.
type traverseService = traverse.Service

func (a *App) wireTraverse(opts Options) {
	traverse.DefineSettings(a.Settings)
	a.Traverse = traverse.New(opts.Pool, a.Bases, a.Tables, a.Records, a.Settings)
}
