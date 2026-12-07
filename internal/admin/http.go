package admin

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// Register mounts the admin endpoints. Every route is an Operation (hidden
// from non-admins) with a Guard handler.
func (s *Service) Register(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/settings", "listAdminSettings",
			"List the instance settings with their values and whether the environment locks them"),
		adminroute.Guard(s.listSettings))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPatch, adminroute.Path+"/settings", "updateAdminSettings",
			"Change instance settings. All or none are stored; a setting the environment sets is refused."),
		adminroute.Guard(s.updateSettings))

	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/users", "listAdminUsers",
			"List accounts with their workspaces and last sign-in, with search and paging"),
		adminroute.Guard(s.listUsers))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPatch, adminroute.Path+"/users/{userId}", "updateAdminUser",
			"Grant or revoke admin, disable or re-enable an account. The last admin cannot lose admin or be disabled."),
		adminroute.Guard(s.updateUser))
	reset := adminroute.Operation(http.MethodPost, adminroute.Path+"/users/{userId}/reset-factors", "resetAdminUserFactors",
		"Remove every second factor of an account")
	reset.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, reset, adminroute.Guard(s.resetFactors))
	pw := adminroute.Operation(http.MethodPost, adminroute.Path+"/users/{userId}/password-reset", "sendAdminUserPasswordReset",
		"E-mail a user a link to choose a new password, through the mail queue")
	pw.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, pw, adminroute.Guard(s.sendReset))

	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/workspaces", "listAdminWorkspaces",
			"List workspaces with owner, member count, bases, records and attachment bytes"),
		adminroute.Guard(s.listWorkspaces))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPut, adminroute.Path+"/workspaces/{workspaceId}/quota", "setAdminWorkspaceQuota",
			"Set a workspace's own limits for bases and attachment storage"),
		adminroute.Guard(s.setQuota))

	s.registerSecurityTxt(srv) // M5-S11
}

// ------------------------------------------------------------------ settings

// InstanceSetting is one instance setting.
type InstanceSetting struct {
	Key         string   `json:"key"`
	Kind        string   `json:"kind" enum:"string,int,bool,enum,strings"`
	Value       any      `json:"value" doc:"The effective value."`
	Default     any      `json:"default"`
	Locked      bool     `json:"locked" doc:"True when the environment sets the setting; it cannot be changed here."`
	Env         string   `json:"env,omitempty" doc:"The environment variable that sets or would set it."`
	Choices     []string `json:"choices,omitempty"`
	Description string   `json:"description"`
}

type settingsOutput struct {
	Body struct {
		Items []InstanceSetting `json:"items"`
	}
}

func (s *Service) settingsList(ctx context.Context) (*settingsOutput, error) {
	all, err := s.settings.All(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	out := &settingsOutput{}
	out.Body.Items = make([]InstanceSetting, 0, len(all))
	for _, v := range all {
		if v.Def.Owner != "" {
			continue // listed and changed by its own section
		}
		out.Body.Items = append(out.Body.Items, describeSetting(v))
	}
	return out, nil
}

func describeSetting(v settings.Value) InstanceSetting {
	return InstanceSetting{
		Key: v.Key, Kind: string(v.Def.Kind), Value: v.Value, Default: v.Default, Locked: v.Locked,
		Env: v.Env, Choices: v.Def.Choices, Description: v.Def.Description,
	}
}

func (s *Service) listSettings(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*settingsOutput, error) {
	return s.settingsList(ctx)
}

type updateSettingsInput struct {
	Body struct {
		Values map[string]any `json:"values" doc:"New values by setting key."`
	}
}

func (s *Service) updateSettings(ctx context.Context, in *updateSettingsInput, actor auth.Actor) (*settingsOutput, error) {
	// A setting with an owner is changed through its section, which checks
	// it together with the fields it depends on.
	for _, key := range slices.Sorted(maps.Keys(in.Body.Values)) {
		if owner := s.settings.Owner(key); owner != "" {
			return nil, httpx.Err(&kernel.InvalidError{
				Reason: key + " is changed in the " + owner + " section, not here.", Field: key,
			})
		}
	}
	// The sign-in rules decide who gets in: changing them needs a recent
	// sign-in (M5-S11).
	for key := range in.Body.Values {
		if strings.HasPrefix(key, "security.") {
			if err := auth.RequireRecent(actor); err != nil {
				return nil, httpx.Err(err)
			}
			break
		}
	}
	if err := s.settings.Update(ctx, actor.UserID, in.Body.Values); err != nil {
		return nil, httpx.Err(err)
	}
	return s.settingsList(ctx)
}

// --------------------------------------------------------------------- users

type listUsersInput struct {
	Search string `query:"search,omitempty" maxLength:"200" doc:"Part of a name or email address."`
	Limit  int    `query:"limit,omitempty" minimum:"1" maximum:"200" default:"50"`
	Offset int    `query:"offset,omitempty" minimum:"0" default:"0"`
}

type userPageOutput struct{ Body UserList }

func (s *Service) listUsers(ctx context.Context, in *listUsersInput, _ auth.Actor) (*userPageOutput, error) {
	page, err := s.ListUsers(ctx, in.Search, in.Limit, in.Offset)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &userPageOutput{Body: page}, nil
}

type userInput struct {
	UserID uuid.UUID `path:"userId"`
}

type updateUserInput struct {
	UserID uuid.UUID `path:"userId"`
	Body   struct {
		IsAdmin  *bool `json:"isAdmin,omitempty" doc:"Grant or revoke admin."`
		Disabled *bool `json:"disabled,omitempty" doc:"Disable or re-enable the account. Disabling ends its sessions and revokes its API tokens."`
	}
}

type userOutput struct{ Body UserEntry }

func (s *Service) updateUser(ctx context.Context, in *updateUserInput, actor auth.Actor) (*userOutput, error) {
	// Making or unmaking an admin changes who holds the keys to everything:
	// a recent sign-in first (M5-S11).
	if in.Body.IsAdmin != nil {
		if err := auth.RequireRecent(actor); err != nil {
			return nil, httpx.Err(err)
		}
	}
	err := s.UpdateUser(ctx, actor.UserID, in.UserID, UserChange{IsAdmin: in.Body.IsAdmin, Disabled: in.Body.Disabled})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return s.userAnswer(ctx, in.UserID)
}

// userAnswer reads one user back.
func (s *Service) userAnswer(ctx context.Context, id uuid.UUID) (*userOutput, error) {
	page, err := s.userByID(ctx, id)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &userOutput{Body: page}, nil
}

func (s *Service) resetFactors(ctx context.Context, in *userInput, actor auth.Actor) (*httpx.NoContent, error) {
	// Removing someone's second factors is how an account is taken over: a
	// recent sign-in first (M5-S11).
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	if err := s.ResetFactors(ctx, actor.UserID, in.UserID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

type sendResetInput struct {
	UserID uuid.UUID `path:"userId"`
	Body   struct {
		Lang string `json:"lang,omitempty" maxLength:"10" doc:"The language of the e-mail, such as en or de."`
	}
}

func (s *Service) sendReset(ctx context.Context, in *sendResetInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.SendPasswordReset(ctx, actor.UserID, in.UserID, in.Body.Lang); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

// ---------------------------------------------------------------- workspaces

type listWorkspacesInput struct {
	Search string `query:"search,omitempty" maxLength:"200" doc:"Part of a workspace name."`
	Limit  int    `query:"limit,omitempty" minimum:"1" maximum:"100" default:"25"`
	Offset int    `query:"offset,omitempty" minimum:"0" default:"0"`
}

type workspacePageOutput struct{ Body WorkspaceList }

func (s *Service) listWorkspaces(ctx context.Context, in *listWorkspacesInput, _ auth.Actor) (*workspacePageOutput, error) {
	page, err := s.ListWorkspaces(ctx, in.Search, in.Limit, in.Offset)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &workspacePageOutput{Body: page}, nil
}

type setQuotaInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Body        QuotaOverride
}

type workspaceOutput struct{ Body WorkspaceEntry }

func (s *Service) setQuota(ctx context.Context, in *setQuotaInput, actor auth.Actor) (*workspaceOutput, error) {
	w, err := s.SetWorkspaceQuota(ctx, actor.UserID, in.WorkspaceID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &workspaceOutput{Body: w}, nil
}
