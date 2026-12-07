package app

// wireAgents builds what AI agents and AI features use: the MCP endpoint, the
// AI layer, filters and formulas from a sentence, the OAuth server and
// read-only SQL. The order matters: OAuth and SQL connect to the MCP endpoint,
// and the personal-data hooks reach into the AI layer. It needs the data
// shapes (the MCP tools use them).
func (a *App) wireAgents(opts Options, module moduleLogger) error {
	a.wireMCP(opts.Version)
	a.wireAI(opts)
	a.wireAINL()
	if err := a.wireOAuth(opts, module("oauth")); err != nil {
		return err
	}
	a.wireSQL()
	a.wirePersonal()
	return nil
}
