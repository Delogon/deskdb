// Package permissions manages granular permissions: a member's role in one
// base, and what each role below admin may do with a table or a field
// (docs/PERMISSIONS.md, "Granular permissions").
//
// authz reads the rules and tables applies them; this package only lets an
// owner or admin read and change them. Every change writes an audit event and
// a permissions.changed event, which tells open web app sessions to load the
// base again and makes the realtime hub check its subscriptions at once.
package permissions

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
)

// Service reads and changes granular permissions.
type Service struct {
	pool *pgxpool.Pool
}

// New creates the service.
func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Register mounts the endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/permissions", "getBasePermissions",
			"List the base roles of the members and the table and field rules of a base"),
		auth.Protected(s.get))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPut, p+"/bases/{baseId}/members/{userId}/role", "setBaseRole",
			"Give a member another role in one base, or the workspace role again"),
		auth.Protected(s.setBaseRole))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPut, p+"/tables/{tableId}/permissions", "setTablePermissions",
			"Replace all rules of a table and its fields with the ones sent; the primary field cannot be hidden"),
		auth.Protected(s.setTable))
	s.registerPersonal(srv) // M6-A19
}

type baseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type permissionsOutput struct {
	Body api.BasePermissions
}

func (s *Service) get(ctx context.Context, input *baseInput, actor auth.Actor) (*permissionsOutput, error) {
	var out api.BasePermissions
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		workspaceID, err := s.authorizeBase(ctx, tx, actor, input.BaseID)
		if err != nil {
			return err
		}
		out, err = read(ctx, tx, workspaceID, input.BaseID)
		return err
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &permissionsOutput{Body: out}, nil
}

type baseRoleInput struct {
	BaseID uuid.UUID `path:"baseId"`
	UserID uuid.UUID `path:"userId"`
	Body   api.BaseRoleRequest
}

func (s *Service) setBaseRole(ctx context.Context, input *baseRoleInput, actor auth.Actor) (*permissionsOutput, error) {
	out, err := s.SetBaseRole(ctx, actor, input.BaseID, input.UserID, input.Body.Role)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &permissionsOutput{Body: out}, nil
}

type tableInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    api.TableAccessRequest
}

func (s *Service) setTable(ctx context.Context, input *tableInput, actor auth.Actor) (*permissionsOutput, error) {
	out, err := s.SetTable(ctx, actor, input.TableID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &permissionsOutput{Body: out}, nil
}

// authorizeBase checks that the actor may manage the permissions of a live
// base, and locks the base's rules against a concurrent change. It returns
// the base's workspace.
func (s *Service) authorizeBase(ctx context.Context, tx pgx.Tx, actor auth.Actor, baseID uuid.UUID) (uuid.UUID, error) {
	var workspaceID uuid.UUID
	err := tx.QueryRow(ctx,
		`SELECT workspace_id FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).Scan(&workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, kernel.NotFound("base")
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("permissions: read base: %w", err)
	}
	if err := authz.New(tx).CheckIn(ctx, actor.UserID, workspaceID, baseID, authz.ActionMembersManage); err != nil {
		return uuid.Nil, err
	}
	return workspaceID, nil
}

// lock serialises changes to the rules of a base.
func lock(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"permissions:"+baseID.String()); err != nil {
		return fmt.Errorf("permissions: lock: %w", err)
	}
	return nil
}

// SetBaseRole gives a member a role in one base. role is "editor",
// "commenter" or "viewer", or "workspace" to remove the base role. Owners
// and admins have their workspace role in every base.
func (s *Service) SetBaseRole(ctx context.Context, actor auth.Actor, baseID, userID uuid.UUID, role string) (api.BasePermissions, error) {
	var out api.BasePermissions
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		workspaceID, err := s.authorizeBase(ctx, tx, actor, baseID)
		if err != nil {
			return err
		}
		if err := lock(ctx, tx, baseID); err != nil {
			return err
		}
		var current authz.Role
		err = tx.QueryRow(ctx, `SELECT role FROM deskdb.memberships WHERE workspace_id = $1 AND user_id = $2`,
			workspaceID, userID).Scan(&current)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("member")
		}
		if err != nil {
			return fmt.Errorf("permissions: read member: %w", err)
		}
		if role == "workspace" {
			// A row that also holds the personal data setting stays, without
			// its role.
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.base_roles SET role = NULL WHERE base_id = $1 AND user_id = $2 AND personal_data IS NOT NULL`,
				baseID, userID); err != nil {
				return fmt.Errorf("permissions: remove base role: %w", err)
			}
			if _, err := tx.Exec(ctx, `DELETE FROM deskdb.base_roles WHERE base_id = $1 AND user_id = $2 AND role IS NOT NULL`,
				baseID, userID); err != nil {
				return fmt.Errorf("permissions: remove base role: %w", err)
			}
		} else {
			r := authz.Role(role)
			if !r.Restricted() {
				return kernel.Invalid("A base role is editor, commenter or viewer, or workspace for the workspace role.")
			}
			if !current.Restricted() {
				return kernel.Invalid("Owners and admins have their workspace role in every base.")
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO deskdb.base_roles (base_id, workspace_id, user_id, role) VALUES ($1, $2, $3, $4)
				ON CONFLICT (base_id, user_id) DO UPDATE SET role = EXCLUDED.role`,
				baseID, workspaceID, userID, role); err != nil {
				return fmt.Errorf("permissions: set base role: %w", err)
			}
		}
		if err := changed(ctx, tx, actor, workspaceID, baseID, audit.PermissionBaseRole, "user", userID,
			map[string]any{"role": role}); err != nil {
			return err
		}
		out, err = read(ctx, tx, workspaceID, baseID)
		return err
	})
	return out, err
}

// SetTable replaces the rules of a table and of its fields. The primary field
// cannot be hidden, because other tables show it for the records they link
// to; hide the table instead.
func (s *Service) SetTable(ctx context.Context, actor auth.Actor, tableID uuid.UUID, req api.TableAccessRequest) (api.BasePermissions, error) {
	var out api.BasePermissions
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var baseID uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT t.base_id FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
			WHERE t.id = $1 AND t.deleted_at IS NULL AND b.deleted_at IS NULL`, tableID).Scan(&baseID)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("table")
		}
		if err != nil {
			return fmt.Errorf("permissions: read table: %w", err)
		}
		workspaceID, err := s.authorizeBase(ctx, tx, actor, baseID)
		if err != nil {
			return err
		}
		if err := lock(ctx, tx, baseID); err != nil {
			return err
		}
		tableRules, err := tableRows(req.Access)
		if err != nil {
			return err
		}
		fields, err := liveFields(ctx, tx, tableID)
		if err != nil {
			return err
		}
		type fieldRule struct {
			field  uuid.UUID
			role   authz.Role
			access authz.FieldAccess
		}
		var fieldRules []fieldRule
		seen := map[uuid.UUID]bool{}
		for _, rule := range req.Fields {
			f, ok := fields[rule.FieldID]
			if !ok {
				return kernel.Invalid("A rule names a field that the table does not have.")
			}
			if seen[rule.FieldID] {
				return kernel.Invalid("A field has two sets of rules.")
			}
			seen[rule.FieldID] = true
			for role, value := range map[authz.Role]string{
				authz.RoleEditor: rule.Access.Editor, authz.RoleCommenter: rule.Access.Commenter, authz.RoleViewer: rule.Access.Viewer,
			} {
				access := authz.FieldAccess(value)
				if value == "" {
					access = authz.FieldEdit
				}
				if !access.Valid() {
					return kernel.Invalid("A field's access is edit, read_only or hide.")
				}
				if access == authz.FieldHide && f.primary {
					return kernel.Invalid(fmt.Sprintf("The primary field \"%s\" cannot be hidden, because linked records show it. Hide the table instead.", f.name))
				}
				if access != authz.FieldEdit {
					fieldRules = append(fieldRules, fieldRule{rule.FieldID, role, access})
				}
			}
		}

		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.table_access WHERE table_id = $1`, tableID); err != nil {
			return fmt.Errorf("permissions: clear table rules: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM deskdb.field_access WHERE field_id IN (SELECT id FROM deskdb.fields WHERE table_id = $1)`,
			tableID); err != nil {
			return fmt.Errorf("permissions: clear field rules: %w", err)
		}
		for role, access := range tableRules {
			if _, err := tx.Exec(ctx, `INSERT INTO deskdb.table_access (table_id, role, access) VALUES ($1, $2, $3)`,
				tableID, string(role), string(access)); err != nil {
				return fmt.Errorf("permissions: set table rule: %w", err)
			}
		}
		for _, r := range fieldRules {
			if _, err := tx.Exec(ctx, `INSERT INTO deskdb.field_access (field_id, role, access) VALUES ($1, $2, $3)`,
				r.field, string(r.role), string(r.access)); err != nil {
				return fmt.Errorf("permissions: set field rule: %w", err)
			}
		}
		details := map[string]any{"table": req.Access, "fields": len(fieldRules)}
		if err := changed(ctx, tx, actor, workspaceID, baseID, audit.PermissionTable, "table", tableID, details); err != nil {
			return err
		}
		out, err = read(ctx, tx, workspaceID, baseID)
		return err
	})
	return out, err
}

// tableRows turns the table access of a request into the rules to store.
func tableRows(in api.RoleTableAccess) (map[authz.Role]authz.TableAccess, error) {
	out := map[authz.Role]authz.TableAccess{}
	for role, value := range map[authz.Role]string{
		authz.RoleEditor: in.Editor, authz.RoleCommenter: in.Commenter, authz.RoleViewer: in.Viewer,
	} {
		access := authz.TableAccess(value)
		if value == "" {
			access = authz.TableEdit
		}
		if !access.Valid() {
			return nil, kernel.Invalid("A table's access is edit or hide.")
		}
		if access != authz.TableEdit {
			out[role] = access
		}
	}
	return out, nil
}

type liveField struct {
	name    string
	primary bool
}

// liveFields lists the live fields of a table.
func liveFields(ctx context.Context, q db.Querier, tableID uuid.UUID) (map[uuid.UUID]liveField, error) {
	rows, err := q.Query(ctx,
		`SELECT id, name, is_primary FROM deskdb.fields WHERE table_id = $1 AND deleted_at IS NULL`, tableID)
	if err != nil {
		return nil, fmt.Errorf("permissions: read fields: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]liveField{}
	for rows.Next() {
		var id uuid.UUID
		var f liveField
		if err := rows.Scan(&id, &f.name, &f.primary); err != nil {
			return nil, fmt.Errorf("permissions: read fields: %w", err)
		}
		out[id] = f
	}
	return out, rows.Err()
}

// changed records a change: an audit event, and the event that makes open
// connections apply it.
func changed(ctx context.Context, tx pgx.Tx, actor auth.Actor, workspaceID, baseID uuid.UUID, action audit.Action, objectType string, objectID uuid.UUID, details map[string]any) error {
	details["baseId"] = baseID
	if err := audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: action,
		ObjectType: objectType, ObjectID: objectID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx), Details: details,
	}); err != nil {
		return err
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: workspaceID, Topic: outbox.TopicBase, Key: baseID, Name: outbox.EventPermissionsChanged,
	})
}

// read returns the permissions of a base: every active member with their
// base role, and every live table and field with its rules.
func read(ctx context.Context, q db.Querier, workspaceID, baseID uuid.UUID) (api.BasePermissions, error) {
	out := api.BasePermissions{BaseID: baseID, Members: []api.BaseMemberRole{}, Tables: []api.TablePermissions{}}
	rows, err := q.Query(ctx, `
		SELECT u.id, u.name, u.email, m.role, COALESCE(br.role, ''), m.personal_data, br.personal_data
		FROM deskdb.memberships m
		JOIN deskdb.users u ON u.id = m.user_id
		LEFT JOIN deskdb.base_roles br
		  ON br.base_id = $2 AND br.workspace_id = m.workspace_id AND br.user_id = m.user_id
		WHERE m.workspace_id = $1 AND u.disabled_at IS NULL
		ORDER BY lower(u.name), u.id`, workspaceID, baseID)
	if err != nil {
		return out, fmt.Errorf("permissions: read members: %w", err)
	}
	for rows.Next() {
		var m api.BaseMemberRole
		if err := rows.Scan(&m.UserID, &m.Name, &m.Email, &m.WorkspaceRole, &m.BaseRole, &m.PersonalData, &m.BasePersonalData); err != nil {
			rows.Close()
			return out, fmt.Errorf("permissions: read members: %w", err)
		}
		switch {
		case !authz.Role(m.WorkspaceRole).Restricted():
			m.PersonalData = true
		case m.BasePersonalData != nil:
			m.PersonalData = *m.BasePersonalData
		}
		out.Members = append(out.Members, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("permissions: read members: %w", err)
	}

	rows, err = q.Query(ctx, `
		SELECT t.id, t.name,
		       COALESCE((SELECT access FROM deskdb.table_access WHERE table_id = t.id AND role = 'editor'), 'edit'),
		       COALESCE((SELECT access FROM deskdb.table_access WHERE table_id = t.id AND role = 'commenter'), 'edit'),
		       COALESCE((SELECT access FROM deskdb.table_access WHERE table_id = t.id AND role = 'viewer'), 'edit')
		FROM deskdb.tables t
		WHERE t.base_id = $1 AND t.deleted_at IS NULL
		ORDER BY t.ordinal, t.created_at, t.id`, baseID)
	if err != nil {
		return out, fmt.Errorf("permissions: read tables: %w", err)
	}
	index := map[uuid.UUID]int{}
	for rows.Next() {
		t := api.TablePermissions{Fields: []api.FieldPermissions{}}
		if err := rows.Scan(&t.TableID, &t.Name, &t.Access.Editor, &t.Access.Commenter, &t.Access.Viewer); err != nil {
			rows.Close()
			return out, fmt.Errorf("permissions: read tables: %w", err)
		}
		index[t.TableID] = len(out.Tables)
		out.Tables = append(out.Tables, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("permissions: read tables: %w", err)
	}

	rows, err = q.Query(ctx, `
		SELECT f.table_id, f.id, f.name, f.type, f.is_primary,
		       COALESCE((SELECT access FROM deskdb.field_access WHERE field_id = f.id AND role = 'editor'), 'edit'),
		       COALESCE((SELECT access FROM deskdb.field_access WHERE field_id = f.id AND role = 'commenter'), 'edit'),
		       COALESCE((SELECT access FROM deskdb.field_access WHERE field_id = f.id AND role = 'viewer'), 'edit')
		FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id
		WHERE t.base_id = $1 AND t.deleted_at IS NULL AND f.deleted_at IS NULL
		ORDER BY f.ordinal, f.id`, baseID)
	if err != nil {
		return out, fmt.Errorf("permissions: read fields: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tableID uuid.UUID
		var f api.FieldPermissions
		if err := rows.Scan(&tableID, &f.FieldID, &f.Name, &f.Type, &f.IsPrimary,
			&f.Access.Editor, &f.Access.Commenter, &f.Access.Viewer); err != nil {
			return out, fmt.Errorf("permissions: read fields: %w", err)
		}
		if i, ok := index[tableID]; ok {
			out.Tables[i].Fields = append(out.Tables[i].Fields, f)
		}
	}
	return out, rows.Err()
}
