package tables

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
)

// Marking fields and tables as personal data, and the "Personal data" page of
// a base (docs/PERMISSIONS.md, "Personal data"). The rule for who may change
// a mark: anyone who may change the schema may mark a field or table as
// personal, because that only takes access away; taking a mark off, or
// marking a computed field "not personal data", reveals something and needs an
// owner or admin.

// membersWithout counts the members of the workspace who are held to the
// permission and do not have it in the base: editors, commenters and viewers
// without "May see personal data". They are who stops seeing a field when it
// is marked.
func membersWithout(ctx context.Context, q db.Querier, workspaceID, baseID uuid.UUID) (int, error) {
	var n int
	err := q.QueryRow(ctx, `
		SELECT count(*)
		FROM deskdb.memberships m
		JOIN deskdb.users u ON u.id = m.user_id AND u.disabled_at IS NULL
		LEFT JOIN deskdb.base_roles br
		  ON br.base_id = $2 AND br.workspace_id = m.workspace_id AND br.user_id = m.user_id
		WHERE m.workspace_id = $1 AND m.role IN ('editor', 'commenter', 'viewer')
		  AND NOT COALESCE(br.personal_data, m.personal_data)`, workspaceID, baseID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("tables: count members without the permission: %w", err)
	}
	return n, nil
}

// requireManagesPersonal checks that the actor may take a mark off or make an
// exception: an owner or admin, as the token's capabilities allow.
func requireManagesPersonal(ctx context.Context, q db.Querier, actor auth.Actor, t Table) error {
	m, err := authz.New(q).RequireIn(ctx, actor.UserID, t.WorkspaceID, t.BaseID, authz.ActionMembersManage)
	if err != nil {
		return err
	}
	if !authz.SeesPersonal(ctx, m) {
		return authz.Forbidden()
	}
	return nil
}

// applyFieldPersonal changes the personal-data marks of a field as the
// changes ask, inside the transaction that holds the schema lock, and records
// the audit events. The table was authorized for schema.edit by the caller.
func (s *Service) applyFieldPersonal(ctx context.Context, tx pgx.Tx, actor auth.Actor, t Table, field *Field, changes FieldChanges) error {
	flag, exception := changes.PersonalData, changes.NotPersonal
	if flag == nil && exception == nil && changes.PersonalHandling == nil {
		return nil
	}
	wantFlag, wantException := field.PersonalData, field.NotPersonal
	if flag != nil {
		wantFlag = *flag
	}
	if exception != nil {
		wantException = *exception
	}
	if wantFlag && wantException {
		return kernel.Invalid("A field is either marked as personal data or as not personal data, not both.")
	}
	if wantException {
		_, computed, err := s.dependenciesOf(*field)
		if err != nil {
			return err
		}
		if !computed {
			return kernel.Invalid("Only a field that is computed from other fields, or a link, can be marked as not personal data.")
		}
	}
	if flag != nil && !*flag && field.PersonalData || exception != nil && *exception != field.NotPersonal {
		if err := requireManagesPersonal(ctx, tx, actor, t); err != nil {
			return err
		}
	}
	base := map[string]any{"name": field.Name, "baseId": t.BaseID, "tableId": t.ID}
	record := func(action audit.Action, details map[string]any) error {
		for k, v := range base {
			details[k] = v
		}
		return audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: action,
			ObjectType: "field", ObjectID: field.ID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx), Details: details,
		})
	}
	if wantFlag != field.PersonalData {
		if wantFlag {
			n, err := membersWithout(ctx, tx, t.WorkspaceID, t.BaseID)
			if err != nil {
				return err
			}
			if err := record(audit.PersonalFlagSet, map[string]any{"hiddenFrom": n}); err != nil {
				return err
			}
		} else if err := record(audit.PersonalFlagRemove, map[string]any{}); err != nil {
			return err
		}
	}
	if wantException != field.NotPersonal {
		action := audit.PersonalNotPersonalOff
		if wantException {
			action = audit.PersonalNotPersonalSet
		}
		if err := record(action, map[string]any{}); err != nil {
			return err
		}
	}
	field.PersonalData, field.NotPersonal = wantFlag, wantException
	if field.PersonalHandling == "" || !wantFlag {
		// Taking the mark off takes the reduced form with it.
		field.PersonalHandling = HandlingHidden
	}
	if changes.PersonalHandling != nil {
		if err := s.applyHandling(ctx, tx, actor, t, field, *changes.PersonalHandling, record); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.fields SET personal_data = $2, not_personal = $3, personal_handling = $4 WHERE id = $1`,
		field.ID, field.PersonalData, field.NotPersonal, field.PersonalHandling); err != nil {
		return fmt.Errorf("tables: mark field: %w", err)
	}
	return nil
}

// SetTablePersonal marks a table as personal data as a whole, or takes the
// mark off. Marking needs schema.edit; taking it off needs an owner or admin.
func (s *Service) SetTablePersonal(ctx context.Context, actor auth.Actor, tableID uuid.UUID, personal bool) (api.Table, error) {
	var out Table
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableID)
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		out = t
		if t.PersonalData == personal {
			return nil
		}
		if !personal {
			if err := requireManagesPersonal(ctx, tx, actor, t); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.tables SET personal_data = $2 WHERE id = $1`, tableID, personal); err != nil {
			return fmt.Errorf("tables: mark table: %w", err)
		}
		details := map[string]any{"name": t.Name, "baseId": t.BaseID}
		action := audit.PersonalFlagRemove
		if personal {
			action = audit.PersonalFlagSet
			if details["hiddenFrom"], err = membersWithout(ctx, tx, t.WorkspaceID, t.BaseID); err != nil {
				return err
			}
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: action,
			ObjectType: "table", ObjectID: tableID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx), Details: details,
		}); err != nil {
			return err
		}
		out.PersonalData = personal
		if err := outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: t.WorkspaceID, Topic: outbox.TopicTable, Key: t.ID, Name: outbox.EventSchemaChanged,
		}); err != nil {
			return err
		}
		return outbox.InvalidateTableData(ctx, tx, t.WorkspaceID, t.BaseID, t.ID)
	})
	if err != nil {
		return api.Table{}, err
	}
	return s.fullAPI(ctx, out, actor.UserID)
}

// PersonalImpact says how many members stop seeing personal data when a field
// or table is marked: those held to the permission who do not have it in the
// base. It names nobody; the page of owners and admins does.
func (s *Service) PersonalImpact(ctx context.Context, actor auth.Actor, baseID, fieldID uuid.UUID) (api.PersonalImpact, error) {
	workspaceID := mustWorkspace(ctx, s.pool, baseID)
	if workspaceID == uuid.Nil {
		return api.PersonalImpact{}, kernel.NotFound("base")
	}
	if _, err := authz.New(s.pool).RequireIn(ctx, actor.UserID, workspaceID, baseID, authz.ActionSchemaEdit); err != nil {
		return api.PersonalImpact{}, err
	}
	n, err := membersWithout(ctx, s.pool, workspaceID, baseID)
	if err != nil || fieldID == uuid.Nil {
		return api.PersonalImpact{MembersWithout: n}, err
	}
	distinct, err := s.distinctValues(ctx, baseID, fieldID)
	return api.PersonalImpact{MembersWithout: n, DistinctValues: distinct, DistinctLimit: DistinctLimit}, err
}

// PersonalPage is the "Personal data" page of a base for an owner or admin:
// what is personal and why, what looks like it, who may see it, and which
// tokens may hand it to an agent.
func (s *Service) PersonalPage(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (api.PersonalDataPage, error) {
	page := api.PersonalDataPage{
		BaseID: baseID, Fields: []api.PersonalDataField{}, Suggestions: []api.PersonalDataField{},
		Tables: []api.PersonalDataTable{}, Members: []api.PersonalDataMember{}, Tokens: []api.PersonalDataToken{},
	}
	workspaceID := mustWorkspace(ctx, s.pool, baseID)
	if workspaceID == uuid.Nil {
		return page, kernel.NotFound("base")
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The page names what is marked and never a value, so owners and
		// admins read it with any token that may manage members.
		if _, err := authz.New(tx).RequireIn(ctx, actor.UserID, workspaceID, baseID, authz.ActionMembersManage); err != nil {
			return err
		}
		g, err := s.loadGraph(ctx, tx, baseID)
		if err != nil {
			return err
		}
		personal := effectivePersonal(g, g.personalTables)
		for _, id := range g.fields {
			f := g.nodes[id].field
			item := api.PersonalDataField{
				FieldID: f.ID, TableID: f.TableID, TableName: g.nodes[id].tableName, Name: f.Name, Type: string(f.Type),
				NotPersonal: f.NotPersonal,
			}
			switch {
			case f.PersonalData:
				item.Source = "field"
			case personal[id] && g.personalTables[f.TableID]:
				item.Source = "table"
			case personal[id]:
				item.Source = "computed"
			}
			if personal[id] {
				page.Fields = append(page.Fields, item)
				continue
			}
			if f.NotPersonal {
				page.Fields = append(page.Fields, item)
				continue
			}
			if reason := PersonalSuggestion(f.Name, f.Type); reason != "" && !g.personalTables[f.TableID] {
				item.Source = reason
				page.Suggestions = append(page.Suggestions, item)
			}
		}
		for tableID, name := range g.tables {
			page.Tables = append(page.Tables, api.PersonalDataTable{TableID: tableID, Name: name, PersonalData: g.personalTables[tableID]})
		}
		sortTables(page.Tables)
		if page.Members, err = personalMembers(ctx, tx, workspaceID, baseID); err != nil {
			return err
		}
		page.Tokens, err = personalTokens(ctx, tx, workspaceID, baseID)
		return err
	})
	return page, err
}

func sortTables(items []api.PersonalDataTable) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].Name < items[j-1].Name; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

// personalMembers lists the members of the workspace with whether they may
// see personal data in the base and where that comes from.
func personalMembers(ctx context.Context, q db.Querier, workspaceID, baseID uuid.UUID) ([]api.PersonalDataMember, error) {
	rows, err := q.Query(ctx, `
		SELECT u.id, u.name, u.email, m.role, m.personal_data, br.personal_data
		FROM deskdb.memberships m
		JOIN deskdb.users u ON u.id = m.user_id AND u.disabled_at IS NULL
		LEFT JOIN deskdb.base_roles br
		  ON br.base_id = $2 AND br.workspace_id = m.workspace_id AND br.user_id = m.user_id
		WHERE m.workspace_id = $1
		ORDER BY lower(u.name), u.id`, workspaceID, baseID)
	if err != nil {
		return nil, fmt.Errorf("tables: read members for personal data: %w", err)
	}
	defer rows.Close()
	out := []api.PersonalDataMember{}
	for rows.Next() {
		var item api.PersonalDataMember
		var role authz.Role
		var workspace bool
		var base *bool
		if err := rows.Scan(&item.UserID, &item.Name, &item.Email, &role, &workspace, &base); err != nil {
			return nil, fmt.Errorf("tables: read members for personal data: %w", err)
		}
		item.Role = string(role)
		switch {
		case !role.Restricted():
			item.PersonalData, item.Source = true, "role"
		case base != nil:
			item.PersonalData, item.Source = *base, "base"
		default:
			item.PersonalData, item.Source = workspace, "workspace"
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// personalTokens lists the working tokens that hold the capability personal
// for the base: a grant for its workspace that names the capability and
// either no base list or this base. Having the capability is not seeing
// personal data: the token's owner needs the permission too.
func personalTokens(ctx context.Context, q db.Querier, workspaceID, baseID uuid.UUID) ([]api.PersonalDataToken, error) {
	rows, err := q.Query(ctx, `
		SELECT t.id, t.name, t.kind, u.id, u.name
		FROM deskdb.api_tokens t
		JOIN deskdb.users u ON u.id = t.user_id
		WHERE t.revoked_at IS NULL AND t.expires_at > now()
		  AND EXISTS (
		    SELECT 1 FROM jsonb_array_elements(t.grants) g
		    WHERE g->>'workspaceId' = $1::text
		      AND g->'capabilities' ? 'personal'
		      AND (NOT (g ? 'baseIds') OR g->'baseIds' ? $2::text))
		ORDER BY t.created_at DESC, t.id
		LIMIT 200`, workspaceID, baseID)
	if err != nil {
		return nil, fmt.Errorf("tables: read tokens for personal data: %w", err)
	}
	defer rows.Close()
	out := []api.PersonalDataToken{}
	for rows.Next() {
		var item api.PersonalDataToken
		if err := rows.Scan(&item.TokenID, &item.Name, &item.Kind, &item.UserID, &item.UserName); err != nil {
			return nil, fmt.Errorf("tables: read tokens for personal data: %w", err)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

type personalTableInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    struct {
		PersonalData bool `json:"personalData" doc:"Whether the whole table is personal data: every field of it, also fields added later."`
	}
}

type personalImpactInput struct {
	BaseID  uuid.UUID `path:"baseId"`
	FieldID uuid.UUID `query:"fieldId" required:"false" doc:"A text-like field of the base: the answer also says how many distinct values it holds, up to a limit."`
}

type personalImpactOutput struct {
	Body api.PersonalImpact
}

type personalPageOutput struct {
	Body api.PersonalDataPage
}

// registerPersonal mounts the personal-data endpoints.
func (s *Service) registerPersonal(srv *httpx.Server) {
	p := httpx.APIPrefix
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPut, p+"/tables/{tableId}/personal-data", "setTablePersonalData",
			"Mark a table as personal data as a whole, or take the mark off. Taking it off needs an owner or admin."),
		auth.Protected(func(ctx context.Context, input *personalTableInput, actor auth.Actor) (*tableOutput, error) {
			out, err := s.SetTablePersonal(ctx, actor, input.TableID, input.Body.PersonalData)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &tableOutput{Body: out}, nil
		}))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/personal-data", "getPersonalData",
			"The personal data page of a base: what is personal, what looks like it, who may see it and which tokens may hand it on. Owners and admins."),
		auth.Protected(func(ctx context.Context, input *baseInput, actor auth.Actor) (*personalPageOutput, error) {
			out, err := s.PersonalPage(ctx, actor, input.BaseID)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &personalPageOutput{Body: out}, nil
		}))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/personal-data/impact", "getPersonalDataImpact",
			"How many members stop seeing personal data when a field or table is marked. Who may change the schema."),
		auth.Protected(func(ctx context.Context, input *personalImpactInput, actor auth.Actor) (*personalImpactOutput, error) {
			out, err := s.PersonalImpact(ctx, actor, input.BaseID, input.FieldID)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &personalImpactOutput{Body: out}, nil
		}))
}
