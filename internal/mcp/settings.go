package mcp

import (
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// Keys of the instance settings of the limits (contracts section 8).
const (
	KeyRequestsPerMinute  = "mcp.requests_per_minute"
	KeyMaxResponseBytes   = "mcp.max_response_bytes"
	KeyAlertRefusalsPerHr = "mcp.alert_refusals_per_hour"
)

// profileDefaults are the limits by profile. The request limit is half of the
// API limit of one token (kernel.Limits.TokenRequestsPerMinute): an agent
// calls faster than a person clicks, and one agent must not starve a small
// server. The response cap is the size of a whole tool result as sent.
var profileDefaults = map[kernel.Profile]struct{ requests, response int64 }{
	kernel.ProfilePi:       {requests: 60, response: 128 << 10},
	kernel.ProfileMini:     {requests: 150, response: 256 << 10},
	kernel.ProfileStandard: {requests: 300, response: 512 << 10},
}

// DefaultAlertRefusalsPerHour is how many refused calls of one token in an
// hour raise the alert.
const DefaultAlertRefusalsPerHour = 30

// DefineSettings declares the instance settings of the MCP endpoint. The
// limits start at the values of the profile.
func DefineSettings(s *settings.Store, profile kernel.Profile) {
	d, ok := profileDefaults[profile]
	if !ok {
		d = profileDefaults[kernel.ProfileStandard]
	}
	s.Define(settings.Def{
		Key: KeyEnabled, Kind: settings.KindBool, Default: false,
		Description: "Let AI assistants and agents connect to this instance at /mcp with an API token. " +
			"Each token still sees only what its owner and its scopes allow. While off, /mcp does not exist (404).",
	})
	s.Define(settings.Def{
		Key: KeyRequestsPerMinute, Kind: settings.KindInt, Default: d.requests, Min: 1, Max: 100000,
		Description: "How many tool calls one API token may make per minute through /mcp. Lower than the limit of the API. " +
			"A call over the limit is answered as a tool error that says when to try again.",
	})
	s.Define(settings.Def{
		Key: KeyMaxResponseBytes, Kind: settings.KindInt, Default: d.response, Min: 8 << 10, Max: 16 << 20,
		Description: "The largest answer of one tool call, in bytes, as sent (structured data and its text copy together). " +
			"A longer list of rows is cut after the last row that fits and marked as truncated.",
	})
	s.Define(settings.Def{
		Key: KeyAlertRefusalsPerHr, Kind: settings.KindInt, Default: int64(DefaultAlertRefusalsPerHour), Min: 1, Max: 100000,
		Description: "Raise an alert to the administrators when one API token is refused this many times within an hour " +
			"(over its request limit, or calling tools it may not use). That is a sign of a confused or hostile agent.",
	})
}
