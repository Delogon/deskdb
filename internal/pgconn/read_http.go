package pgconn

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/sqlaccess"
)

// The endpoints of read connections. Making one and changing its password
// need a session that was confirmed lately, so no API token and no agent can
// do either. A token with the capability manage may list, describe and
// revoke; /mcp never has that capability, and no tool of it reaches here.

type readBaseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type readCreateInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   api.PgConnectionCreate
}

type readInput struct {
	ID uuid.UUID `path:"id"`
}

type readListOutput struct{ Body api.PgConnections }

type readSecretOutput struct{ Body api.PgConnectionSecret }

type readLayoutOutput struct{ Body api.PgConnectionLayout }

// Register mounts the endpoints.
func (r *Reads) Register(srv *httpx.Server) {
	const p = httpx.APIPrefix
	tag := []string{"PostgreSQL connections"}

	list := httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/pg-connections", "listPgConnections",
		"List the read connections to the base: the caller's own, or every member's for a workspace owner")
	list.Tags = tag
	httpx.Register(srv, list, auth.Protected(r.list))

	create := httpx.ProtectedOperation(http.MethodPost, p+"/bases/{baseId}/pg-connections", "createPgConnection",
		"Create a PostgreSQL login that reads the base as the caller may see it. The password is shown only in this answer. Needs a recent sign-in")
	create.DefaultStatus = http.StatusCreated
	create.Tags = tag
	httpx.Register(srv, create, auth.Protected(r.create))

	rotate := httpx.ProtectedOperation(http.MethodPost, p+"/pg-connections/{id}/rotate", "rotatePgConnection",
		"Set a new password for one's own read connection and end its sessions. The password is shown only in this answer. Needs a recent sign-in")
	rotate.Tags = tag
	httpx.Register(srv, rotate, auth.Protected(r.rotateOwn))

	remove := httpx.ProtectedOperation(http.MethodDelete, p+"/pg-connections/{id}", "revokePgConnection",
		"Revoke a read connection: one's own, or any for a workspace owner")
	remove.DefaultStatus = http.StatusNoContent
	remove.Tags = tag
	httpx.Register(srv, remove, auth.Protected(r.remove))

	describe := httpx.ProtectedOperation(http.MethodGet, p+"/pg-connections/{id}/describe", "describePgConnection",
		"Describe the views of a read connection: their names, columns, and what is left out and why")
	describe.Tags = tag
	httpx.Register(srv, describe, auth.Protected(r.describe))

	r.registerCA(srv)
}

// gapReasons are the codes of why a field has no column.
var gapReasons = map[string]string{
	sqlaccess.ReasonComputed: "computed", sqlaccess.ReasonPersonal: "personal",
	sqlaccess.ReasonType: "type", sqlaccess.ReasonLink: "link",
}

func (r *Reads) list(ctx context.Context, in *readBaseInput, actor auth.Actor) (*readListOutput, error) {
	m, err := r.member(ctx, actor, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	out := api.PgConnections{SeesAll: m.Can(authz.ActionPgConnManage), Connections: []api.PgConnection{}}
	out.MayIncludePersonalData = out.SeesAll
	av := r.logins.Available(ctx)
	out.Available, out.UnavailableReason = av.OK, av.Reason
	if out.PublicHost, err = r.logins.settings.String(ctx, KeyPublicHost); err != nil {
		return nil, httpx.Err(err)
	}
	list, err := queryConnections(ctx, r.pool, `c.base_id = $1 AND ($2 OR c.user_id = $3) ORDER BY c.created_at, c.id`,
		in.BaseID, out.SeesAll, actor.UserID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	for _, c := range list {
		out.Connections = append(out.Connections, c.PgConnection)
	}
	return &readListOutput{Body: out}, nil
}

// member is the caller's membership for the base, or the refusal.
func (r *Reads) member(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (authz.Membership, error) {
	var ws uuid.UUID
	rows, err := r.pool.Query(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID)
	if err == nil {
		ws, err = pgx.CollectExactlyOneRow(rows, pgx.RowTo[uuid.UUID])
	}
	if err != nil {
		if err == pgx.ErrNoRows {
			return authz.Membership{}, kernel.NotFound("base")
		}
		return authz.Membership{}, err
	}
	return authz.New(r.pool).RequireIn(ctx, actor.UserID, ws, baseID, authz.ActionPgConnect)
}

// find is a connection the caller may act on: their own, or any for an owner.
// Any other does not exist for them.
func (r *Reads) find(ctx context.Context, actor auth.Actor, id uuid.UUID, ownOnly bool) (connection, error) {
	c, err := oneConnection(ctx, r.pool, `c.id = $1`, id)
	if err != nil {
		return connection{}, err
	}
	m, err := authz.New(r.pool).RequireIn(ctx, actor.UserID, c.WorkspaceID, c.BaseID, authz.ActionPgConnect)
	if kernel.AsNotFound(err) {
		return connection{}, kernel.NotFound("connection")
	}
	if err != nil {
		return connection{}, err
	}
	if c.UserID != actor.UserID && !m.Can(authz.ActionPgConnManage) {
		return connection{}, kernel.NotFound("connection")
	}
	if c.UserID != actor.UserID && ownOnly {
		return connection{}, kernel.Forbidden("Only the member a connection belongs to can set its password. You can revoke it.")
	}
	return c, nil
}

func (r *Reads) create(ctx context.Context, in *readCreateInput, actor auth.Actor) (*readSecretOutput, error) {
	m, err := r.member(ctx, actor, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	if in.Body.PersonalData && !m.Can(authz.ActionPgConnManage) {
		return nil, httpx.Err(kernel.Forbidden("Only a workspace owner can include personal data in a read connection."))
	}
	return r.withSecret(ctx, actor, audit.PgConnectionCreate, func(tx pgx.Tx) (connection, string, error) {
		return r.insert(ctx, tx, newConnection{
			BaseID: in.BaseID, WorkspaceID: m.WorkspaceID, UserID: actor.UserID, Name: in.Body.Name,
			PersonalData: in.Body.PersonalData, TwoFactor: actor.TwoFactor, ExpiresAt: in.Body.ExpiresAt,
		})
	})
}

func (r *Reads) rotateOwn(ctx context.Context, in *readInput, actor auth.Actor) (*readSecretOutput, error) {
	c, err := r.find(ctx, actor, in.ID, true)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	return r.withSecret(ctx, actor, audit.PgConnectionRotate, func(tx pgx.Tx) (connection, string, error) {
		return r.rotate(ctx, tx, c, actor.TwoFactor)
	})
}

// withSecret runs fn and its audit event in one transaction and answers with
// the password.
func (r *Reads) withSecret(ctx context.Context, actor auth.Actor, action audit.Action, fn func(tx pgx.Tx) (connection, string, error)) (*readSecretOutput, error) {
	var out api.PgConnectionSecret
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		c, password, err := fn(tx)
		if err != nil {
			return err
		}
		out.Connection, out.Password = c.PgConnection, password
		if out.URL, err = r.logins.ConnectionURL(ctx, Login{Kind: KindRead, Role: c.Role}, password); err != nil {
			return err
		}
		return record(ctx, tx, actor, action, c)
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &readSecretOutput{Body: out}, nil
}

func (r *Reads) remove(ctx context.Context, in *readInput, actor auth.Actor) (*struct{}, error) {
	c, err := r.find(ctx, actor, in.ID, false)
	if err != nil {
		return nil, httpx.Err(err)
	}
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := r.revoke(ctx, tx, c); err != nil {
			return err
		}
		return record(ctx, tx, actor, audit.PgConnectionRevoke, c)
	})
	return nil, httpx.Err(err)
}

func record(ctx context.Context, tx pgx.Tx, actor auth.Actor, action audit.Action, c connection) error {
	details := map[string]any{"name": c.Name, "baseId": c.BaseID.String(), "userId": c.UserID.String(), "personalData": c.PersonalData}
	if c.ExpiresAt != nil {
		details["expiresAt"] = c.ExpiresAt.UTC()
	}
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &c.WorkspaceID, ActorID: &actor.UserID, Action: action,
		ObjectType: "pg_connection", ObjectID: c.ID.String(), Details: details,
	})
}

// describe answers what the views show now, or will in a moment: the layout
// is read afresh, with the rights of the connection's member.
func (r *Reads) describe(ctx context.Context, in *readInput, actor auth.Actor) (*readLayoutOutput, error) {
	c, err := r.find(ctx, actor, in.ID, false)
	if err != nil {
		return nil, httpx.Err(err)
	}
	out := api.PgConnectionLayout{Schema: c.Schema, Views: []api.PgConnectionView{}, LeftOut: []api.PgConnectionGap{}}
	// The caller's token says nothing about what the connection shows.
	l, reason, err := r.layout(authz.WithGrant(ctx, nil), r.pool, c)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if reason != "" {
		return &readLayoutOutput{Body: out}, nil
	}
	for _, v := range l.Views {
		view := api.PgConnectionView{Table: v.Table, View: v.Name, Columns: []api.PgConnectionColumn{}}
		for _, col := range v.Columns {
			view.Columns = append(view.Columns, api.PgConnectionColumn{Field: col.Field, Column: col.Column, Type: col.Type})
		}
		out.Views = append(out.Views, view)
	}
	for _, g := range l.LeftOut {
		out.LeftOut = append(out.LeftOut, api.PgConnectionGap{Table: g.Table, Field: g.Field, Reason: gapReasons[g.Reason]})
	}
	out.PersonalLeftOut = l.PersonalLeftOut
	return &readLayoutOutput{Body: out}, nil
}
