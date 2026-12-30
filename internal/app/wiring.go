package app

import (
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/pgext"
)

// routes registers every module's endpoints.
func (a *App) routes(s *httpx.Server) {
	// Registering captures handlers without running them, so it also works
	// without a database, when only the API description is built.
	a.Auth.Register(s)
	a.Workspaces.Register(s)
	a.Invites.Register(s)
	a.Bases.Register(s)
	a.Tables.Register(s)
	a.Views.Register(s)
	a.Records.Register(s)
	a.Search.Register(s)
	a.Attachments.Register(s)
	a.Transfer.Register(s)
	a.Overview.Register(s)
	a.Permissions.Register(s)
	a.Trash.Register(s)
	a.Realtime.Register(s)
	a.Webhooks.Register(s)
	a.Automations.Register(s)
	a.AuditLog.Register(s)
	a.Notifications.Register(s)
	a.Comments.Register(s)

	// Administration and operations.
	a.Admin.Register(s)
	a.Snapshots.Register(s)
	a.Ops.Register(s)
	a.BackupAdmin.Register(s)
	a.AuditChainAdmin.Register(s)
	a.PITRAdmin.Register(s)

	a.TableHealth.Register(s)
	a.TableHealth.RegisterAdmin(s)

	a.Advisor.Register(s)

	a.Traverse.Register(s)

	(&pgext.Admin{Svc: a.PgExt}).Register(s)

	a.LargeTable.Register(s)

	a.Embeddings.Register(s)

	a.Ingest.Register(s)

	a.Retention.Register(s)
	a.Summaries.Register(s)

	a.Convert.Register(s)

	a.MCP.Register(s)

	a.AI.Register(s)

	a.Admin.RegisterAgentTokens(s)

	a.AINL.Register(s)

	a.routesOAuth(s)

	a.SQL.Register(s)

	// PC03
	a.PgReads.Register(s)

	// PC04
	a.AppDatabases.Register(s)

	// M8-P01

	a.Pages.Register(s)
	a.PageTemplates.Register(s) // M8-P13

	// M8-P02
	a.PageData.Register(s)

	// M8-P04
	a.Automations.RegisterPress(s)

	// M8-P11

	// M8-P19
	a.AutomationSuggestions.Register(s)

	// M8-P20
}
