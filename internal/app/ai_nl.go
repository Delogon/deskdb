package app

// M6-A10: filters and formulas from a sentence (internal/ai/nl,
// docs/AI.md). Makes no outbound request on its own: every call goes through
// the AI layer, which refuses while nothing is configured.

import "github.com/Delogon/deskdb/internal/ai/nl"

func (a *App) wireAINL() {
	nl.DefineSettings(a.Settings)
	a.AINL = nl.New(nl.Options{AI: a.AI, Tables: a.Tables, Records: a.Records, Settings: a.Settings})
}
