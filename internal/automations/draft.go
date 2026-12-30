package automations

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
)

// CreateDraft creates an automation that is turned off and owned by actor,
// for them to review in the builder: what accepting a suggestion does
// (docs/AUTOMATIONS.md, "Suggested automations"). Turning it on is a step of
// its own, whatever in says.
func (s *Service) CreateDraft(ctx context.Context, actor auth.Actor, baseID uuid.UUID, in api.AutomationInput) (api.Automation, error) {
	in.Enabled, in.IncludePersonalData = false, false
	return s.Create(ctx, actor, baseID, in)
}
