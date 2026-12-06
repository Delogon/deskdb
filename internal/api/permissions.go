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
	// PersonalData is whether the member may see personal data in this base,
	// as the workspace and the base together say. BasePersonalData is what
	// the base itself says, and absent when the workspace setting applies.
	PersonalData     bool  `json:"personalData,omitempty"`
	BasePersonalData *bool `json:"basePersonalData,omitempty"`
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

// PersonalDataRequest gives a member the permission to see personal data in a
// workspace, or takes it away.
type PersonalDataRequest struct {
	PersonalData bool `json:"personalData" doc:"Whether the member may see personal data."`
}

// BasePersonalDataRequest says whether a member may see personal data in one
// base. Null lets the workspace setting apply again.
type BasePersonalDataRequest struct {
	PersonalData *bool `json:"personalData" required:"true" nullable:"true" doc:"Whether the member may see personal data in this base, or null for the workspace setting."`
}

// PersonalImpact says how many members stop seeing personal data when a
// field or table is marked: the members held to the permission "May see
// personal data" who do not have it in the base.
type PersonalImpact struct {
	MembersWithout int `json:"membersWithout"`
	// DistinctValues is, when the request names a field, how many distinct
	// values it holds, counted up to DistinctLimit. A pseudonym shows the
	// distribution of a field with few distinct values.
	DistinctValues int `json:"distinctValues,omitempty"`
	DistinctLimit  int `json:"distinctLimit,omitempty"`
}

// PersonalDataField is a field on the personal data page of a base.
type PersonalDataField struct {
	FieldID   uuid.UUID `json:"fieldId"`
	TableID   uuid.UUID `json:"tableId"`
	TableName string    `json:"tableName"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	// Source says why the field is listed: "field" (marked itself), "table"
	// (its table is marked), "computed" (it reads personal data), or for a
	// suggestion "type" or "name" (it looks like personal data).
	Source string `json:"source" enum:"field,table,computed,type,name,"`
	// NotPersonal is set on a computed field that reads personal data and was
	// marked as not personal data on purpose.
	NotPersonal bool `json:"notPersonal"`
}

// PersonalDataTable is a table with its mark, on the personal data page.
type PersonalDataTable struct {
	TableID      uuid.UUID `json:"tableId"`
	Name         string    `json:"name"`
	PersonalData bool      `json:"personalData"`
}

// PersonalDataMember is a member with the permission to see personal data in
// the base and where it comes from.
type PersonalDataMember struct {
	UserID       uuid.UUID `json:"userId"`
	Name         string    `json:"name"`
	Email        string    `json:"email"`
	Role         string    `json:"role" enum:"owner,admin,editor,commenter,viewer"`
	PersonalData bool      `json:"personalData"`
	// Source is "role" (an owner or admin always may), "base" (this base
	// says so) or "workspace".
	Source string `json:"source" enum:"role,base,workspace"`
}

// PersonalDataToken is a working token that has the capability personal for
// the base. Its owner needs the permission as well for it to see anything.
type PersonalDataToken struct {
	TokenID  uuid.UUID `json:"tokenId"`
	Name     string    `json:"name"`
	Kind     string    `json:"kind"`
	UserID   uuid.UUID `json:"userId"`
	UserName string    `json:"userName"`
}

// PersonalDataPage is the personal data page of a base.
type PersonalDataPage struct {
	BaseID      uuid.UUID            `json:"baseId"`
	Fields      []PersonalDataField  `json:"fields"`
	Suggestions []PersonalDataField  `json:"suggestions"`
	Tables      []PersonalDataTable  `json:"tables"`
	Members     []PersonalDataMember `json:"members"`
	Tokens      []PersonalDataToken  `json:"tokens"`
}
