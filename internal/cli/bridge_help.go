package cli

// The help text of `deskdb mcp` is the text of docs/CLI.md (see help.go).
func init() {
	helpTexts["mcp"] = `deskdb mcp

Runs as a local MCP server for a client that starts a program and talks to it
over standard input and output (Claude Desktop's local configuration, older
editors). Each line of standard input is one JSON-RPC message; the bridge
posts it to <DESKDB_URL>/mcp with your token and writes the answer as one
line to standard output. Nothing else goes to standard output; diagnostics go
to standard error. It ends when standard input closes.

The address and token come from DESKDB_URL and DESKDB_TOKEN (or
DESKDB_TOKEN_FILE), or from the profile of "deskdb login". A failure (server
not reachable, MCP switched off, token refused, certificate not trusted) is
answered as a JSON-RPC error with a text that says what to check. The MCP
endpoint must be switched on by an admin, and the token's capabilities decide
what the tools may do.
`
	summaries["mcp"] = "Run as a local MCP server over standard input and output"
	commandOrder = append(commandOrder, "mcp")
	Commands = append(Commands, "mcp")
}
