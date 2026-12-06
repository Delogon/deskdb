package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
)

// listConnections lists the person's connected apps that still work.
func (s *Server) listConnections(ctx context.Context, actor auth.Actor) ([]Connection, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT n.id, n.redirect_uri, n.created_at, n.expires_at, t.grants, t.last_used_at,
		       c.id, c.registration, c.client_id, c.name, c.uri
		FROM deskdb.oauth_connections n
		JOIN deskdb.oauth_clients c ON c.id = n.client_id
		JOIN deskdb.api_tokens t ON t.id = n.token_id
		WHERE n.user_id = $1 AND n.ended_at IS NULL AND n.expires_at > now() AND t.revoked_at IS NULL
		ORDER BY n.created_at DESC, n.id DESC`, actor.UserID)
	if err != nil {
		return nil, fmt.Errorf("oauth: list connections: %w", err)
	}
	defer rows.Close()
	out := []Connection{}
	for rows.Next() {
		var (
			conn       Connection
			c          client
			redirect   string
			grantsJSON []byte
		)
		if err := rows.Scan(&conn.ID, &redirect, &conn.CreatedAt, &conn.ExpiresAt, &grantsJSON, &conn.LastUsedAt,
			&c.ID, &c.Registration, &c.ClientID, &c.Name, &c.URI); err != nil {
			return nil, fmt.Errorf("oauth: list connections: %w", err)
		}
		if err := json.Unmarshal(grantsJSON, &conn.Grants); err != nil {
			return nil, fmt.Errorf("oauth: read grants: %w", err)
		}
		conn.Client = contractClient(c, redirect)
		out = append(out, conn)
	}
	return out, rows.Err()
}

// endOwnConnection is Disconnect: the person ends one of their connected
// apps. Another person's connection is not found.
func (s *Server) endOwnConnection(ctx context.Context, actor auth.Actor, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var owner uuid.UUID
		err := tx.QueryRow(ctx, `SELECT user_id FROM deskdb.oauth_connections WHERE id = $1 AND ended_at IS NULL FOR UPDATE`, id).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && owner != actor.UserID) {
			return kernel.NotFound("connection")
		}
		if err != nil {
			return fmt.Errorf("oauth: read connection: %w", err)
		}
		_, err = s.endConnection(ctx, tx, id, "disconnected", &actor.UserID)
		return err
	})
}

// listClients lists every stored client for the admin panel.
func (s *Server) listClients(ctx context.Context, _ auth.Actor) ([]AdminClient, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.registration, c.client_id, c.name, c.uri, c.redirect_uris, c.created_at,
		       greatest(c.last_used_at, (SELECT max(t.last_used_at) FROM deskdb.oauth_connections n
		                                 JOIN deskdb.api_tokens t ON t.id = n.token_id WHERE n.client_id = c.id)),
		       c.blocked_at IS NOT NULL,
		       (SELECT count(*) FROM deskdb.oauth_connections n WHERE n.client_id = c.id AND n.ended_at IS NULL AND n.expires_at > now())
		FROM deskdb.oauth_clients c
		ORDER BY c.created_at DESC, c.id DESC`)
	if err != nil {
		return nil, fmt.Errorf("oauth: list clients: %w", err)
	}
	defer rows.Close()
	out := []AdminClient{}
	for rows.Next() {
		var (
			c  client
			ac AdminClient
		)
		if err := rows.Scan(&c.ID, &c.Registration, &c.ClientID, &c.Name, &c.URI, &c.RedirectURIs, &ac.CreatedAt,
			&ac.LastUsedAt, &ac.Blocked, &ac.Connections); err != nil {
			return nil, fmt.Errorf("oauth: list clients: %w", err)
		}
		first := ""
		if len(c.RedirectURIs) > 0 {
			first = c.RedirectURIs[0]
		}
		ac.Client = contractClient(c, first)
		out = append(out, ac)
	}
	return out, rows.Err()
}

// removeClient is "Remove and block": every connection of the client ends,
// its pending requests and codes go, and no new request is accepted.
func (s *Server) removeClient(ctx context.Context, actor auth.Actor, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var name, registration string
		err := tx.QueryRow(ctx, `
			UPDATE deskdb.oauth_clients SET blocked_at = coalesce(blocked_at, now()) WHERE id = $1
			RETURNING name, registration`, id).Scan(&name, &registration)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("client")
		}
		if err != nil {
			return fmt.Errorf("oauth: block client: %w", err)
		}
		ended, err := s.endConnectionsWhere(ctx, tx, `client_id = $1`, "client_blocked", &actor.UserID, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.oauth_requests WHERE client_id = $1`, id); err != nil {
			return fmt.Errorf("oauth: drop requests: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.oauth_codes SET used_at = coalesce(used_at, now()) WHERE client_id = $1`, id); err != nil {
			return fmt.Errorf("oauth: spend codes: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.OAuthClientBlock, ObjectType: "oauth_client", ObjectID: id.String(),
			Details: map[string]any{"name": name, "registration": registration, "connectionsEnded": ended},
		})
	})
}

// endConnectionsWhere ends every live connection that matches the condition
// on deskdb.oauth_connections.
func (s *Server) endConnectionsWhere(ctx context.Context, tx pgx.Tx, cond, reason string, actorID *uuid.UUID, args ...any) (int, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM deskdb.oauth_connections WHERE ended_at IS NULL AND (`+cond+`) FOR UPDATE`, args...)
	if err != nil {
		return 0, fmt.Errorf("oauth: find connections: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, fmt.Errorf("oauth: find connections: %w", err)
	}
	n := 0
	for _, id := range ids {
		ok, err := s.endConnection(ctx, tx, id, reason, actorID)
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// SweepKind is the job that keeps the OAuth tables tidy.
const SweepKind = "oauth.sweep"

// RegisterJobs schedules the sweep every five minutes.
func (s *Server) RegisterJobs(q *jobs.Queue) error {
	kind := jobs.Register(q, SweepKind, jobs.KindOptions{MaxAttempts: 3},
		func(ctx context.Context, _ jobs.Job[struct{}]) error { return s.Sweep(ctx) })
	return kind.Every(SweepKind, "@every 5m", struct{}{})
}

// Sweep ends what should no longer work and drops what is no longer needed:
//   - every connection, when OAuth was switched off;
//   - connections whose token was revoked (the person was disabled, left the
//     workspace, or revoked it on the token screen) or that expired;
//   - expired requests, codes older than a day, ended connections and their
//     tokens after 30 days, clients that never connected after an hour and
//     clients unused for a day.
func (s *Server) Sweep(ctx context.Context) error {
	off, err := s.switchedOff(ctx)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if off {
			if _, err := s.endConnectionsWhere(ctx, tx, `true`, "oauth_off", nil); err != nil {
				return err
			}
		}
		if _, err := s.endConnectionsWhere(ctx, tx, `token_id IN (
				SELECT t.id FROM deskdb.api_tokens t JOIN deskdb.users u ON u.id = t.user_id
				WHERE t.kind = 'oauth' AND (t.revoked_at IS NOT NULL OR u.disabled_at IS NOT NULL))`, "token_revoked", nil); err != nil {
			return err
		}
		if _, err := s.endConnectionsWhere(ctx, tx, `expires_at <= now()`, "expired", nil); err != nil {
			return err
		}
		for _, q := range []string{
			`DELETE FROM deskdb.oauth_requests WHERE expires_at <= now()`,
			`DELETE FROM deskdb.oauth_codes WHERE created_at < now() - interval '1 day'`,
			// The token row goes with the connection (ON DELETE CASCADE).
			`DELETE FROM deskdb.api_tokens WHERE kind = 'oauth' AND id IN (
				SELECT token_id FROM deskdb.oauth_connections WHERE ended_at < now() - interval '30 days')`,
		} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return fmt.Errorf("oauth: sweep: %w", err)
			}
		}
		// A client that never got a connection (last_used_at is set when a
		// code is exchanged and, hourly, on refresh) goes after an hour, one
		// that did after a day without use. A pending request or a code not
		// yet exchanged keeps it: the person may be reconnecting the app.
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.oauth_clients c
			 WHERE c.blocked_at IS NULL
			   AND CASE WHEN c.last_used_at IS NULL THEN c.created_at < now() - make_interval(secs => $2)
			            ELSE c.last_used_at < now() - make_interval(secs => $1) END
			   AND NOT EXISTS (SELECT 1 FROM deskdb.oauth_connections n WHERE n.client_id = c.id AND n.ended_at IS NULL)
			   AND NOT EXISTS (SELECT 1 FROM deskdb.oauth_requests r WHERE r.client_id = c.id)
			   AND NOT EXISTS (SELECT 1 FROM deskdb.oauth_codes k
			                   WHERE k.client_id = c.id AND k.used_at IS NULL AND k.expires_at > now())`,
			unusedClientTT.Seconds(), unconnectedClientTTL.Seconds()); err != nil {
			return fmt.Errorf("oauth: sweep clients: %w", err)
		}
		return nil
	})
}
