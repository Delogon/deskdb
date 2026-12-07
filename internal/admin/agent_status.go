package admin

// M6-A09: the one fact the "Connect an AI agent" dialog needs from the
// instance: whether the endpoint is on. Everyone who is signed in may ask,
// because the dialog tells a person who cannot switch it on to ask an admin.

import (
	"context"
	"net/http"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// AgentStatus says whether AI agents may connect to this instance.
type AgentStatus struct {
	Enabled bool `json:"enabled" doc:"True when the MCP endpoint at /mcp is switched on."`
	// Locked is true when the environment sets the switch, so an admin cannot change it in the app.
	Locked bool `json:"locked" doc:"True when the environment sets the switch."`
}

type agentStatusOutput struct{ Body AgentStatus }

func (s *Service) registerAgentStatus(srv *httpx.Server) {
	httpx.Register(srv,
		httpx.SessionOperation(http.MethodGet, httpx.APIPrefix+"/agents/status", "getAgentStatus",
			"Say whether AI agents may connect to this instance"),
		auth.SessionOnly(s.agentStatus))
}

func (s *Service) agentStatus(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*agentStatusOutput, error) {
	v, err := s.settings.Get(ctx, agentKeyEnabled)
	if err != nil {
		return nil, httpx.Err(err)
	}
	on, _ := v.Value.(bool)
	return &agentStatusOutput{Body: AgentStatus{Enabled: on, Locked: v.Locked}}, nil
}

// agentKeyEnabled is the instance setting that opens /mcp (internal/mcp
// declares it as KeyEnabled).
const agentKeyEnabled = "mcp.enabled"
