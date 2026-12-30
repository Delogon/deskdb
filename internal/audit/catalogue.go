package audit

import "slices"

// Action names an audited event. Every action is one of the constants below,
// and docs/AUDIT.md describes each one; TestTheCatalogueIsDocumented keeps
// the two in step.
type Action string

// Scope says where an event is shown.
type Scope string

const (
	// ScopeWorkspace events concern one workspace. Its owners and admins see
	// them in the workspace audit log.
	ScopeWorkspace Scope = "workspace"
	// ScopeInstance events concern the instance or one account, such as a
	// sign-in. They are kept for the admin panel (M4) and are not shown in
	// any workspace.
	ScopeInstance Scope = "instance"
)

// Definition describes one catalogued action.
type Definition struct {
	Action Action
	Scope  Scope
	// Reserved actions belong to features that are not built yet. They are
	// catalogued so those features use these names; nothing records them
	// today.
	Reserved bool
}

// Instance events: accounts, sign-in and server keys.
const (
	AuthSetup          Action = "auth.setup"
	AuthSignIn         Action = "auth.sign_in"
	AuthSignInFailed   Action = "auth.sign_in_failed"
	AuthSignUp         Action = "auth.sign_up"
	AuthSignOut        Action = "auth.sign_out"
	AuthIdentityLink   Action = "auth.identity_link"
	AuthIdentityUnlink Action = "auth.identity_unlink"
	APITokenCreate     Action = "api_token.create"
	APITokenRevoke     Action = "api_token.revoke"
	SecretKeyAdd       Action = "secrets.key_add"

	// Two-factor authentication (docs/TWO_FACTOR.md). A wrong second factor
	// is an AuthSignInFailed with reason "mfa_invalid".
	AuthFactorAdd            Action = "auth.factor_add"
	AuthFactorRemove         Action = "auth.factor_remove"
	AuthRecoveryCodesReplace Action = "auth.recovery_codes_replace"
	AuthReauthenticate       Action = "auth.reauthenticate"
)

// Workspace events.
const (
	WorkspaceCreate Action = "workspace.create"
	WorkspaceRename Action = "workspace.rename"
	// The workspace's sign-in requirements changed, such as requiring two
	// factors.
	WorkspaceSecurityUpdate Action = "workspace.security_update"

	// M5-S10: the language the workspace's text is sorted in changed.
	WorkspaceSortLocaleUpdate Action = "workspace.sort_locale_update"
	WorkspaceTimeZoneUpdate   Action = "workspace.time_zone_update"

	MemberRoleChange Action = "member.role_change"
	MemberRemove     Action = "member.remove"
	MemberLeave      Action = "member.leave"

	// Invitations (#46, docs/INVITATIONS.md).
	InvitationCreate  Action = "invitation.create"
	InvitationRequest Action = "invitation.request"
	InvitationResend  Action = "invitation.resend"
	InvitationRevoke  Action = "invitation.revoke"
	InvitationAccept  Action = "invitation.accept"

	BaseCreate Action = "base.create"
	BaseImport Action = "base.import"
	BaseUpdate Action = "base.update"
	BaseTrash  Action = "base.trash"
	BaseExport Action = "base.export"

	// #84 snapshots
	SnapshotTake    Action = "snapshot.take"
	SnapshotRestore Action = "snapshot.restore"
	SnapshotFork    Action = "snapshot.fork"
	SnapshotDelete  Action = "snapshot.delete"
	// M4 review D6: a daily snapshot that failed.
	SnapshotDailyFailed Action = "snapshot.daily_failed"

	TableCreate    Action = "table.create"
	TableRename    Action = "table.rename"
	TableReorder   Action = "table.reorder"
	TableDuplicate Action = "table.duplicate"
	TableTrash     Action = "table.trash"

	FieldCreate       Action = "field.create"
	FieldUpdate       Action = "field.update"
	FieldConvert      Action = "field.convert"
	FieldAddOption    Action = "field.add_option"
	FieldMergeOptions Action = "field.merge_options"
	FieldDuplicate    Action = "field.duplicate"
	FieldReorder      Action = "field.reorder"
	FieldTrash        Action = "field.trash"
	// #79 safe schema changes: a conversion that runs in the background.
	// Its finish is field.convert.
	FieldConvertStart  Action = "field.convert_start"
	FieldConvertCancel Action = "field.convert_cancel"
	FieldConvertFail   Action = "field.convert_fail"

	ViewCreate    Action = "view.create"
	ViewUpdate    Action = "view.update"
	ViewDuplicate Action = "view.duplicate"
	ViewReorder   Action = "view.reorder"
	ViewTrash     Action = "view.trash"

	ShareLinkPublish Action = "share_link.publish"
	ShareLinkRevoke  Action = "share_link.revoke"
	FormPublish      Action = "form.publish"
	FormRevoke       Action = "form.revoke"

	RecordsCreate      Action = "records.create"
	RecordsUpdate      Action = "records.update"
	RecordsDelete      Action = "records.delete"
	RecordsAttachments Action = "records.attachments"
	RecordsImport      Action = "records.import"
	RecordsExport      Action = "records.export"

	// Comments on records (#55). The text stays out of the log.
	CommentCreate Action = "comment.create"
	CommentUpdate Action = "comment.update"
	CommentDelete Action = "comment.delete"

	TrashRestore Action = "trash.restore"
	TrashPurge   Action = "trash.purge"

	AuditExport Action = "audit.export"

	// Webhooks (#49). WebhookDisable is the server turning a failing
	// webhook off, without an actor.
	WebhookCreate       Action = "webhook.create"
	WebhookUpdate       Action = "webhook.update"
	WebhookDelete       Action = "webhook.delete"
	WebhookSecretRotate Action = "webhook.secret_rotate"
	WebhookRedeliver    Action = "webhook.redeliver"
	WebhookDisable      Action = "webhook.disable"

	// Granular permissions (#47, docs/PERMISSIONS.md).
	PermissionBaseRole Action = "permission.base_role"
	PermissionTable    Action = "permission.table"
)

// Instance administration (#77, docs/ADMIN.md). The admin.* events are
// recorded by the admin panel; AuthPasswordReset is a person choosing a new
// password with a link an admin sent.
const (
	AdminSettingUpdate        Action = "admin.setting_update"
	AdminUserGrantAdmin       Action = "admin.user_grant_admin"
	AdminUserRevokeAdmin      Action = "admin.user_revoke_admin"
	AdminUserDisable          Action = "admin.user_disable"
	AdminUserEnable           Action = "admin.user_enable"
	AdminUserResetFactors     Action = "admin.user_reset_factors"
	AdminUserPasswordReset    Action = "admin.user_password_reset"
	AdminWorkspaceQuotaUpdate Action = "admin.workspace_quota_update"
	AuthPasswordReset         Action = "auth.password_reset"
)

// Operations (#86, docs/OPERATIONS.md): runtime changes an admin makes to the
// running server, apart from settings.
const (
	AdminLogLevelChange Action = "admin.log_level_change"
	AdminJobRetry       Action = "admin.job_retry"
	// M5-S10: an admin started the rebuild of the indexes whose collation
	// version changed.
	AdminCollationReindex Action = "admin.collation_reindex"
	AdminJobDiscard       Action = "admin.job_discard"
	AdminEmailPasswordSet Action = "admin.email_password_update"
	AdminEmailTestSent    Action = "admin.email_test"
)

// Backups (#83, docs/BACKUP.md): the admin panel's backup section. Changes to
// the plain settings are recorded as AdminSettingUpdate.
const (
	AdminBackupSecretUpdate Action = "admin.backup_secret_update"
	AdminBackupRun          Action = "admin.backup_run"
	AdminBackupDownload     Action = "admin.backup_download"

	// M5-S07 further backup targets. Never with credentials.
	AdminBackupTargetCreate Action = "admin.backup_target_create"
	AdminBackupTargetUpdate Action = "admin.backup_target_update"
	AdminBackupTargetDelete Action = "admin.backup_target_delete"
	AdminBackupTargetTest   Action = "admin.backup_target_test"

	// M5-S03 recovery kit. Never with key material.
	RecoveryKitShow    Action = "recovery.kit_show"
	RecoveryKitConfirm Action = "recovery.kit_confirm"
	RecoveryKeyRotate  Action = "recovery.key_rotate"
)

// Alerts (M5-S05, docs/OPERATIONS.md): an admin acknowledged an alert or
// changed where alerts are sent.
const (
	AdminAlertAcknowledge    Action = "admin.alert_acknowledge"
	AdminAlertChannelsUpdate Action = "admin.alert_channels_update"
)

// Disk-full guard (M5-S08).
const (
	AdminBallastRelease Action = "admin.ballast_release"
)

// Table health (M7-D01): a person applied the action of a finding, dismissed a finding kind of a table, or asked a heavy job to stop.
const (
	TableHealthApplied   Action = "table.health.applied"
	TableHealthDismissed Action = "table.health.dismissed"
	TableHealthJobCancel Action = "table.health.job_cancel"
	// AdminHeavyJobCancel: an instance administrator asked a heavy job to stop.
	AdminHeavyJobCancel Action = "admin.heavy_job_cancel"
)

const (
	IndexManagedCreated Action = "index.managed.created"
	IndexManagedDropped Action = "index.managed.dropped"
	IndexAutoUpdated    Action = "index.auto.updated"
)

// The record history's retention dropped whole monthly partitions (instance
// event: the history of every workspace lives in them).
const (
	HistoryPartitionsDropped Action = "history.partitions.dropped"
)

const (
	ExtensionCreated Action = "extension.created"
	ExtensionUpdated Action = "extension.updated"
)

// A time series table was created (with its storage settings).
const (
	TableStorageCreated Action = "table.storage.created"
)

// Large-table mode: a table's own history retention, and an edit or delete over a filter that runs as a job.
const (
	TableHistoryKeepSet Action = "table.history_keep.set"
	RecordsBulkStarted  Action = "records.bulk.started"
	RecordsBulkFinished Action = "records.bulk.finished"
)

// Search by meaning: a field's vectors were switched on (or a model change
// started), switched off or dropped, and a backfill finished.
const (
	EmbeddingEnabled          Action = "embedding.enabled"
	EmbeddingDisabled         Action = "embedding.disabled"
	EmbeddingBackfillFinished Action = "embedding.backfill.finished"
)

// Retention of a time series table and its summary tables.
const (
	TableRetentionSet     Action = "table.retention.set"
	TableRetentionDropped Action = "table.retention.dropped"
	TableSummaryCreated   Action = "table.summary.created"
	TableSummaryDeleted   Action = "table.summary.deleted"
)

// Table conversion: started by a person, finished by the job (the swap), or
// cancelled (by a person, or by the job when a step failed).
const (
	TableConversionStarted   Action = "table.conversion.started"
	TableConverted           Action = "table.converted"
	TableConversionCancelled Action = "table.conversion.cancelled"
)

const (
	// ChangeUndo: a change set was reversed (M6-A02).
	ChangeUndo Action = "changes.undo"
)

// AI provider layer (docs/AI.md). The API key is never in an event.
const (
	// AdminAIKeyUpdate: the admin replaced or removed the provider's API key.
	AdminAIKeyUpdate Action = "admin.ai_key_update"
	// WorkspaceAIUpdate: an owner turned AI on or off for the workspace.
	WorkspaceAIUpdate Action = "workspace.ai_update"
	// WorkspaceAIBudgetUpdate: an owner changed the workspace's own AI budget.
	WorkspaceAIBudgetUpdate Action = "workspace.ai_budget_update"
)

// OAuth server (docs/OAUTH.md). No event holds a token, a code or a request id.
const (
	// OAuthClientRegister: a client registered itself, or its metadata
	// document was accepted for the first time.
	OAuthClientRegister Action = "oauth.client_register"
	// OAuthClientBlock: an admin removed and blocked a client.
	OAuthClientBlock Action = "oauth.client_block"
	// OAuthConnectionApprove: a person approved an app on the consent screen.
	OAuthConnectionApprove Action = "oauth.connection_approve"
	// OAuthConnectionDeny: a person denied an app on the consent screen.
	OAuthConnectionDeny Action = "oauth.connection_deny"
	// OAuthConnectionRefresh: a connection refreshed its tokens for the
	// first time (later refreshes are not recorded).
	OAuthConnectionRefresh Action = "oauth.connection_refresh"
	// OAuthConnectionRevoke: a connection ended, by its person, the app, an
	// admin, or because OAuth was switched off or a replay was detected.
	OAuthConnectionRevoke Action = "oauth.connection_revoke"
	// OAuthReplayDetected: an authorization code or a refresh token was
	// presented a second time.
	OAuthReplayDetected Action = "oauth.replay_detected"
)

const (
	// SQLStatement: an agent ran a statement through deskdb_run_sql
	// (docs/SQL.md). Details hold the text, cut at 2,000 characters.
	SQLStatement Action = "sql.statement"
	// BaseSQLAccessUpdate: an owner switched SQL access of a base on or off.
	BaseSQLAccessUpdate Action = "base.sql_access_update"
)

const (
	// Personal data (M6-A19, docs/PERMISSIONS.md "Personal data"). No entry
	// carries a field value; details name fields, tables and counts only.
	PersonalFlagSet        Action = "personal.flag_set"
	PersonalFlagRemove     Action = "personal.flag_remove"
	PersonalNotPersonalSet Action = "personal.not_personal_set"
	PersonalNotPersonalOff Action = "personal.not_personal_clear"
	PersonalPermissionGive Action = "personal.permission_give"
	PersonalPermissionTake Action = "personal.permission_take"
	PersonalExport         Action = "personal.export"
	PersonalPayloadSet     Action = "personal.payload_set"
)

const (
	// PersonalHandlingSet: what members without the permission get of a
	// personal field changed (hidden, masked, pseudonym).
	PersonalHandlingSet Action = "personal.handling_set"
)

const (
	// WorkspaceAIPersonalUpdate: an owner allowed or stopped personal data
	// going to the AI provider, or the switch went off because the provider
	// changed.
	WorkspaceAIPersonalUpdate Action = "workspace.ai_personal_update"
)

// PC01

// What the maintenance process does to PostgreSQL logins by itself. What a
// person asks for is recorded by the feature they use.
const (
	// PgLoginDisable: the check switched a login off.
	PgLoginDisable Action = "pg_login.disable"
	// PgLoginRecreate: the role was missing, as after a restore, and was made
	// again, disabled and without a password.
	PgLoginRecreate Action = "pg_login.recreate"
)

// PC03

const (
	// PgConnectionCreate, PgConnectionRotate and PgConnectionRevoke: a member
	// made a read connection to a base, set a new password, or it was revoked.
	PgConnectionCreate Action = "pg_connection.create"
	PgConnectionRotate Action = "pg_connection.rotate"
	PgConnectionRevoke Action = "pg_connection.revoke"
	// PgConnectionDisable: DeskDB switched one off, because the member lost
	// access or its time was over.
	PgConnectionDisable Action = "pg_connection.disable"
)

// PC04

// What an admin does to app databases.
const (
	AppDatabaseCreate      Action = "app_database.create"
	AppDatabaseRotate      Action = "app_database.rotate"
	AppDatabaseUpdate      Action = "app_database.update"
	AppDatabaseLimitChange Action = "app_database.limit_change"
	AppDatabaseDisable     Action = "app_database.disable"
	AppDatabaseRestore     Action = "app_database.restore"
	// AppDatabaseDrop has no actor when the seven days are over.
	AppDatabaseDrop Action = "app_database.drop"
	// AppDatabaseRestoreBackup: its content was replaced from an archive (PC05).
	AppDatabaseRestoreBackup Action = "app_database.restore_backup"
	AppDatabaseStartEmpty    Action = "app_database.start_empty"
)

// M8-P01

// Pages of a base. Details name the page and what changed, never the text of
// its blocks.
const (
	PageCreate       Action = "page.create"
	PageUpdate       Action = "page.update"
	PageDelete       Action = "page.delete"
	PageRestore      Action = "page.restore"
	PageAccessUpdate Action = "page.access_update"
)

// M8-P04
const PageButtonPress Action = "page.button_press"

// M8-P11

// Reserved for M3 features built in parallel. They are catalogued now so each
// feature records under an agreed name; see docs/AUDIT.md.
const (

	// Granular permissions (#47): field rules are saved with their table
	// and recorded as PermissionTable; this name stays free for a change of
	// one field's rules alone.
	PermissionField Action = "permission.field"

	// Automations (#50).
	AutomationCreate  Action = "automation.create"
	AutomationUpdate  Action = "automation.update"
	AutomationDelete  Action = "automation.delete"
	AutomationEnable  Action = "automation.enable"
	AutomationDisable Action = "automation.disable"

	// Automations: test runs and webhook trigger URLs (#54).
	AutomationTest          Action = "automation.test"
	AutomationWebhookRotate Action = "automation.webhook_rotate"
)

var definitions = []Definition{
	{AuthSetup, ScopeInstance, false},
	{AuthSignIn, ScopeInstance, false},
	{AuthSignInFailed, ScopeInstance, false},
	{AuthSignUp, ScopeInstance, false},
	{AuthSignOut, ScopeInstance, false},
	{AuthIdentityLink, ScopeInstance, false},
	{AuthIdentityUnlink, ScopeInstance, false},
	{APITokenCreate, ScopeInstance, false},
	{APITokenRevoke, ScopeInstance, false},
	{SecretKeyAdd, ScopeInstance, false},
	{AuthFactorAdd, ScopeInstance, false},
	{AuthFactorRemove, ScopeInstance, false},
	{AuthRecoveryCodesReplace, ScopeInstance, false},
	{AuthReauthenticate, ScopeInstance, false},

	{WorkspaceCreate, ScopeWorkspace, false},
	{WorkspaceRename, ScopeWorkspace, false},
	{WorkspaceSecurityUpdate, ScopeWorkspace, false},
	{WorkspaceSortLocaleUpdate, ScopeWorkspace, false}, // M5-S10
	{WorkspaceTimeZoneUpdate, ScopeWorkspace, false},
	{MemberRoleChange, ScopeWorkspace, false},
	{MemberRemove, ScopeWorkspace, false},
	{MemberLeave, ScopeWorkspace, false},
	{InvitationCreate, ScopeWorkspace, false},
	{InvitationRequest, ScopeWorkspace, false},
	{InvitationResend, ScopeWorkspace, false},
	{InvitationRevoke, ScopeWorkspace, false},
	{InvitationAccept, ScopeWorkspace, false},
	{BaseCreate, ScopeWorkspace, false},
	{BaseImport, ScopeWorkspace, false},
	{BaseUpdate, ScopeWorkspace, false},
	{BaseTrash, ScopeWorkspace, false},
	{BaseExport, ScopeWorkspace, false},
	// #84 snapshots
	{SnapshotTake, ScopeWorkspace, false},
	{SnapshotRestore, ScopeWorkspace, false},
	{SnapshotFork, ScopeWorkspace, false},
	{SnapshotDelete, ScopeWorkspace, false},
	// M4 review D6
	{SnapshotDailyFailed, ScopeWorkspace, false},
	{TableCreate, ScopeWorkspace, false},
	{TableRename, ScopeWorkspace, false},
	{TableReorder, ScopeWorkspace, false},
	{TableDuplicate, ScopeWorkspace, false},
	{TableTrash, ScopeWorkspace, false},
	{FieldCreate, ScopeWorkspace, false},
	{FieldUpdate, ScopeWorkspace, false},
	{FieldConvert, ScopeWorkspace, false},
	{FieldAddOption, ScopeWorkspace, false},
	{FieldMergeOptions, ScopeWorkspace, false},
	{FieldDuplicate, ScopeWorkspace, false},
	{FieldReorder, ScopeWorkspace, false},
	{FieldTrash, ScopeWorkspace, false},
	// #79 safe schema changes
	{FieldConvertStart, ScopeWorkspace, false},
	{FieldConvertCancel, ScopeWorkspace, false},
	{FieldConvertFail, ScopeWorkspace, false},
	{ViewCreate, ScopeWorkspace, false},
	{ViewUpdate, ScopeWorkspace, false},
	{ViewDuplicate, ScopeWorkspace, false},
	{ViewReorder, ScopeWorkspace, false},
	{ViewTrash, ScopeWorkspace, false},
	{ShareLinkPublish, ScopeWorkspace, false},
	{ShareLinkRevoke, ScopeWorkspace, false},
	{FormPublish, ScopeWorkspace, false},
	{FormRevoke, ScopeWorkspace, false},
	{RecordsCreate, ScopeWorkspace, false},
	{RecordsUpdate, ScopeWorkspace, false},
	{RecordsDelete, ScopeWorkspace, false},
	{RecordsAttachments, ScopeWorkspace, false},
	{RecordsImport, ScopeWorkspace, false},
	{RecordsExport, ScopeWorkspace, false},
	{CommentCreate, ScopeWorkspace, false},
	{CommentUpdate, ScopeWorkspace, false},
	{CommentDelete, ScopeWorkspace, false},
	{TrashRestore, ScopeWorkspace, false},
	{TrashPurge, ScopeWorkspace, false},
	{AuditExport, ScopeWorkspace, false},
	{WebhookCreate, ScopeWorkspace, false},
	{WebhookUpdate, ScopeWorkspace, false},
	{WebhookDelete, ScopeWorkspace, false},
	{WebhookSecretRotate, ScopeWorkspace, false},
	{WebhookRedeliver, ScopeWorkspace, false},
	{WebhookDisable, ScopeWorkspace, false},

	{PermissionBaseRole, ScopeWorkspace, false},
	{PermissionTable, ScopeWorkspace, false},
	{PermissionField, ScopeWorkspace, true},
	{AutomationCreate, ScopeWorkspace, false},
	{AutomationUpdate, ScopeWorkspace, false},
	{AutomationDelete, ScopeWorkspace, false},
	{AutomationEnable, ScopeWorkspace, false},
	{AutomationDisable, ScopeWorkspace, false},
	{AutomationTest, ScopeWorkspace, false},
	{AutomationWebhookRotate, ScopeWorkspace, false},

	// #77 admin
	{AdminSettingUpdate, ScopeInstance, false},
	{AdminUserGrantAdmin, ScopeInstance, false},
	{AdminUserRevokeAdmin, ScopeInstance, false},
	{AdminUserDisable, ScopeInstance, false},
	{AdminUserEnable, ScopeInstance, false},
	{AdminUserResetFactors, ScopeInstance, false},
	{AdminUserPasswordReset, ScopeInstance, false},
	{AdminWorkspaceQuotaUpdate, ScopeWorkspace, false},
	{AuthPasswordReset, ScopeInstance, false},

	// #86 operations
	{AdminLogLevelChange, ScopeInstance, false},
	{AdminJobRetry, ScopeInstance, false},
	{AdminCollationReindex, ScopeInstance, false}, // M5-S10
	{AdminJobDiscard, ScopeInstance, false},
	{AdminEmailPasswordSet, ScopeInstance, false},
	{AdminEmailTestSent, ScopeInstance, false},

	// #83 backups
	{AdminBackupSecretUpdate, ScopeInstance, false},
	{RecoveryKitShow, ScopeInstance, false},
	{RecoveryKitConfirm, ScopeInstance, false},
	{RecoveryKeyRotate, ScopeInstance, false},
	{AdminBackupRun, ScopeInstance, false},
	{AdminBackupDownload, ScopeInstance, false},

	// M5-S05 alerts
	{AdminAlertAcknowledge, ScopeInstance, false},
	{AdminAlertChannelsUpdate, ScopeInstance, false},

	// M5-S07 off-site backup targets
	{AdminBackupTargetCreate, ScopeInstance, false},
	{AdminBackupTargetUpdate, ScopeInstance, false},
	{AdminBackupTargetDelete, ScopeInstance, false},
	{AdminBackupTargetTest, ScopeInstance, false},

	// M5-S08 disk-full guard
	{AdminBallastRelease, ScopeInstance, false},

	{TableHealthApplied, ScopeWorkspace, false},
	{TableHealthDismissed, ScopeWorkspace, false},
	{TableHealthJobCancel, ScopeWorkspace, false},
	{AdminHeavyJobCancel, ScopeInstance, false},

	{IndexManagedCreated, ScopeWorkspace, false},
	{IndexManagedDropped, ScopeWorkspace, false},
	{IndexAutoUpdated, ScopeWorkspace, false},

	{HistoryPartitionsDropped, ScopeInstance, false},

	{ExtensionCreated, ScopeInstance, false},
	{ExtensionUpdated, ScopeInstance, false},

	{TableStorageCreated, ScopeWorkspace, false},

	{TableHistoryKeepSet, ScopeWorkspace, false},
	{RecordsBulkStarted, ScopeWorkspace, false},
	{RecordsBulkFinished, ScopeWorkspace, false},

	{EmbeddingEnabled, ScopeWorkspace, false},
	{EmbeddingDisabled, ScopeWorkspace, false},
	{EmbeddingBackfillFinished, ScopeWorkspace, false},

	{TableRetentionSet, ScopeWorkspace, false},
	{TableRetentionDropped, ScopeWorkspace, false},
	{TableSummaryCreated, ScopeWorkspace, false},
	{TableSummaryDeleted, ScopeWorkspace, false},

	{TableConversionStarted, ScopeWorkspace, false},
	{TableConverted, ScopeWorkspace, false},
	{TableConversionCancelled, ScopeWorkspace, false},

	{ChangeUndo, ScopeWorkspace, false},

	{AdminAIKeyUpdate, ScopeInstance, false},
	{WorkspaceAIUpdate, ScopeWorkspace, false},
	{WorkspaceAIBudgetUpdate, ScopeWorkspace, false},

	{OAuthClientRegister, ScopeInstance, false},
	{OAuthClientBlock, ScopeInstance, false},
	{OAuthConnectionApprove, ScopeInstance, false},
	{OAuthConnectionDeny, ScopeInstance, false},
	{OAuthConnectionRefresh, ScopeInstance, false},
	{OAuthConnectionRevoke, ScopeInstance, false},
	{OAuthReplayDetected, ScopeInstance, false},

	{SQLStatement, ScopeWorkspace, false},
	{BaseSQLAccessUpdate, ScopeWorkspace, false},

	{PersonalFlagSet, ScopeWorkspace, false},
	{PersonalFlagRemove, ScopeWorkspace, false},
	{PersonalNotPersonalSet, ScopeWorkspace, false},
	{PersonalNotPersonalOff, ScopeWorkspace, false},
	{PersonalPermissionGive, ScopeWorkspace, false},
	{PersonalPermissionTake, ScopeWorkspace, false},
	{PersonalExport, ScopeWorkspace, false},
	{PersonalPayloadSet, ScopeWorkspace, false},

	{PersonalHandlingSet, ScopeWorkspace, false},

	{WorkspaceAIPersonalUpdate, ScopeWorkspace, false},

	// PC01

	{PgLoginDisable, ScopeInstance, false},
	{PgLoginRecreate, ScopeInstance, false},

	// PC03

	{PgConnectionCreate, ScopeWorkspace, false},
	{PgConnectionRotate, ScopeWorkspace, false},
	{PgConnectionRevoke, ScopeWorkspace, false},
	{PgConnectionDisable, ScopeWorkspace, false},

	// PC04
	{AppDatabaseCreate, ScopeInstance, false},
	{AppDatabaseRotate, ScopeInstance, false},
	{AppDatabaseUpdate, ScopeInstance, false},
	{AppDatabaseLimitChange, ScopeInstance, false},
	{AppDatabaseDisable, ScopeInstance, false},
	{AppDatabaseRestore, ScopeInstance, false},
	{AppDatabaseDrop, ScopeInstance, false},
	{AppDatabaseRestoreBackup, ScopeInstance, false},
	{AppDatabaseStartEmpty, ScopeInstance, false},

	// M8-P01

	{PageCreate, ScopeWorkspace, false},
	{PageUpdate, ScopeWorkspace, false},
	{PageDelete, ScopeWorkspace, false},
	{PageRestore, ScopeWorkspace, false},
	{PageAccessUpdate, ScopeWorkspace, false},

	// M8-P04
	{PageButtonPress, ScopeWorkspace, false},

	// M8-P11
}

var catalogue = func() map[Action]Definition {
	m := make(map[Action]Definition, len(definitions))
	for _, d := range definitions {
		if _, dup := m[d.Action]; dup {
			panic("audit: " + string(d.Action) + " is catalogued twice")
		}
		m[d.Action] = d
	}
	return m
}()

// Catalogue lists every action, in the order of docs/AUDIT.md.
func Catalogue() []Definition { return slices.Clone(definitions) }

// Lookup returns the definition of an action.
func Lookup(a Action) (Definition, bool) {
	d, ok := catalogue[a]
	return d, ok
}
