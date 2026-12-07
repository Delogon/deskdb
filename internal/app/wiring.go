package app

import (
	"github.com/Delogon/deskdb/internal/httpx"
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

	// #77 admin
	a.Admin.Register(s)

	// #84 snapshots
	a.Snapshots.Register(s)
	// #86 operations
	a.Ops.Register(s)
	// #83 backups
	a.BackupAdmin.Register(s)
	// M5-S13 tamper-evident audit log
	a.AuditChainAdmin.Register(s)
	// M5-S12 point-in-time recovery
	a.PITRAdmin.Register(s)

	a.TableHealth.Register(s)
	a.TableHealth.RegisterAdmin(s)

	a.Advisor.Register(s)

	a.Traverse.Register(s)

	a.registerPgExt(s)

	a.LargeTable.Register(s)

	a.registerEmbeddings(s)

	a.Ingest.Register(s)

	a.registerRetention(s)

	a.registerConvert(s)

	a.MCP.Register(s)

	a.AI.Register(s)

	a.Admin.RegisterAgentTokens(s)

	a.AINL.Register(s)

	a.routesOAuth(s)

	a.SQL.Register(s)

}
