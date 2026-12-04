package api

import "github.com/google/uuid"

// RoleTableAccess is what each restricted role may do with a table: "edit"
// leaves the table as the role allows, "hide" hides it with everything in it.
type RoleTableAccess struct {
	Editor    string `json:"editor" enum:"edit,hide"`
	Commenter string `json:"commenter" enum:"edit,hide"`
	Viewer    string `json:"viewer" enum:"edit,hide"`
}

// RoleFieldAccess is what each restricted role may do with a field: "edit"
// leaves it as the role allows, "read_only" shows it but refuses changes to
// its values, "hide" hides it with everything computed from it.
type RoleFieldAccess struct {
	Editor    string `json:"editor" enum:"edit,read_only,hide"`
	Commenter string `json:"commenter" enum:"edit,read_only,hide"`
	Viewer    string `json:"viewer" enum:"edit,read_only,hide"`
}

// FieldPermissions are the rules of one field.
type FieldPermissions struct {
	FieldID   uuid.UUID       `json:"fieldId"`
	Name      string          `json:"name"`
	Type      string          `json:"type"`
	IsPrimary bool            `json:"isPrimary"`
	Access    RoleFieldAccess `json:"access"`
}

// TablePermissions are the rules of one table and its fields.
type TablePermissions struct {
	TableID uuid.UUID          `json:"tableId"`
	Name    string             `json:"name"`
	Access  RoleTableAccess    `json:"access"`
	Fields  []FieldPermissions `json:"fields"`
}

// BaseMemberRole is a member of the base's workspace with the role they have
// in the base.
type BaseMemberRole struct {
	UserID        uuid.UUID `json:"userId"`
	Name          string    `json:"name"`
	Email         string    `json:"email"`
	WorkspaceRole string    `json:"workspaceRole" enum:"owner,admin,editor,commenter,viewer"`
	// BaseRole is the role the member has in this base in place of the
	// workspace role, or empty when the workspace role applies.
	BaseRole string `json:"baseRole,omitempty" enum:"editor,commenter,viewer"`
}

// BasePermissions is everything granular permissions set in one base.
type BasePermissions struct {
	BaseID  uuid.UUID          `json:"baseId"`
	Members []BaseMemberRole   `json:"members"`
	Tables  []TablePermissions `json:"tables"`
}

// FieldAccessRule sets the rules of one field.
type FieldAccessRule struct {
	FieldID uuid.UUID       `json:"fieldId"`
	Access  RoleFieldAccess `json:"access"`
}

// TableAccessRequest replaces the rules of a table and of its fields. A field
// left out has no rule afterwards.
type TableAccessRequest struct {
	Access RoleTableAccess   `json:"access"`
	Fields []FieldAccessRule `json:"fields" maxItems:"300"`
}

// BaseRoleRequest sets a member's role in a base. The role "workspace"
// removes the base role, so the workspace role applies again.
type BaseRoleRequest struct {
	Role string `json:"role" enum:"editor,commenter,viewer,workspace" doc:"The member's role in the base, or workspace for the workspace role."`
}
