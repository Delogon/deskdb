package mcp

import "github.com/Delogon/deskdb/internal/settings"

// DefineSettings declares the instance settings of the MCP endpoint.
func DefineSettings(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeyEnabled, Kind: settings.KindBool, Default: false,
		Description: "Let AI assistants and agents connect to this instance at /mcp with an API token. " +
			"Each token still sees only what its owner and its scopes allow. While off, /mcp does not exist (404).",
	})
}
