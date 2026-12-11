package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Stats is a snapshot of active realtime connections and subscriptions.
type Stats struct {
	ActiveConnections       int
	PendingConnections      int
	SubscriptionsByResource map[string]int
}

// Stats returns the current number of open connections and subscriptions.
func (s *Service) Stats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	subs := make(map[string]int, 3)
	for key, set := range s.byResource {
		subs[key.kind] += len(set)
	}
	return Stats{
		ActiveConnections:       len(s.conns),
		PendingConnections:      s.pending,
		SubscriptionsByResource: subs,
	}
}

// reserve makes room for a connection about to be opened. It fails when the
// server is stopping or already holds as many connections as it may.
func (s *Service) reserve() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil || s.ctx.Err() != nil {
		return errShuttingDown
	}
	if len(s.conns)+s.pending >= s.cfg.Limits.Connections {
		return errFull
	}
	s.pending++
	return nil
}

// release gives back the room a refused or finished connection took.
func (s *Service) release() {
	s.mu.Lock()
	s.pending--
	s.mu.Unlock()
}

// join makes the hub know an authenticated connection.
func (s *Service) join(c *conn) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil || s.ctx.Err() != nil {
		return errShuttingDown
	}
	owner := ownerOf(c.actor)
	if s.perOwner[owner] >= maxPerOwner(c.actor) {
		if c.grant != nil {
			return errTokenLimit
		}
		return errSessionLimit
	}
	s.conns[c] = struct{}{}
	s.perOwner[owner]++
	if c.grant != nil {
		s.tokenConns++
	}
	s.connsWG.Add(1)
	return nil
}

// leave takes a connection out of the hub and tells the tables it was viewing
// that it has gone. It runs however the connection ends.
func (s *Service) leave(c *conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.conns[c]; !ok {
		return
	}
	delete(s.conns, c)
	owner := ownerOf(c.actor)
	if s.perOwner[owner]--; s.perOwner[owner] <= 0 {
		delete(s.perOwner, owner)
	}
	if c.grant != nil {
		s.tokenConns--
	}

	viewing := make([]uuid.UUID, 0, len(c.subs))
	for key := range c.subs {
		s.removeSubLocked(c, key)
		if key.kind == api.ResourceTable && c.grant == nil {
			viewing = append(viewing, key.id)
		}
	}
	for _, tableID := range viewing {
		s.presenceLocked(tableID)
	}
	s.connsWG.Done()
}

// subscribe adds a subscription, after checking that the user may see the
// resource. Every subscription is checked, so a client can only ever follow
// what it is a member of.
func (s *Service) subscribe(c *conn, req api.RealtimeRequest) {
	if c.grant != nil {
		s.subscribeFeed(c, req)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The connection is held to how its session was signed in, as a request
	// would be, for workspaces that require two-factor authentication.
	ctx = auth.Assured(ctx, c.actor)

	key, workspaceID, err := s.locate(ctx, c.actor, req)
	if err != nil {
		if !kernel.IsRefusal(err) {
			s.log.Error("realtime: could not check a subscription", "err", err, "resource", req.Resource)
		}
		c.reply(failure(err, req))
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, has := c.subs[key]; !has {
		if len(c.subs) >= maxSubscriptions {
			c.reply(api.RealtimeMessage{
				Type: api.MsgError, Code: api.CodeLimit,
				Message: errSubLimit.Error() + ".", Resource: req.Resource, ID: req.ID,
			})
			return
		}
		c.subs[key] = workspaceID
		if s.byResource[key] == nil {
			s.byResource[key] = map[*conn]struct{}{}
		}
		s.byResource[key][c] = struct{}{}
	}
	c.reply(api.RealtimeMessage{Type: api.MsgSubscribed, Resource: key.kind, ID: key.id.String()})
	if key.kind == api.ResourceTable {
		s.presenceLocked(key.id)
	}
}

// unsubscribe takes a subscription away. Backing out of something the
// connection does not follow is not an error.
func (s *Service) unsubscribe(c *conn, req api.RealtimeRequest) {
	id, err := uuid.Parse(req.ID)
	if err != nil {
		c.reply(failure(kernel.Invalid("The id is not a valid identifier."), req))
		return
	}
	key := resourceKey{req.Resource, id}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeSubLocked(c, key)
	c.reply(api.RealtimeMessage{Type: api.MsgUnsubscribed, Resource: req.Resource, ID: req.ID})
	if key.kind == api.ResourceTable && c.grant == nil {
		s.presenceLocked(key.id)
	}
}

// removeSubLocked takes one subscription away. The caller holds the write lock.
func (s *Service) removeSubLocked(c *conn, key resourceKey) {
	if _, has := c.subs[key]; !has {
		return
	}
	delete(c.subs, key)
	if key.kind == api.ResourceTable {
		delete(c.feeds, key.id)
	}
	set := s.byResource[key]
	delete(set, c)
	if len(set) == 0 {
		delete(s.byResource, key)
	}
}

// locate names the resource a request is about and the workspace it belongs
// to. It fails when the resource does not exist or the user is not a member
// of its workspace; the two look the same, as everywhere in the API.
func (s *Service) locate(ctx context.Context, actor auth.Actor, req api.RealtimeRequest) (resourceKey, uuid.UUID, error) {
	id, err := uuid.Parse(req.ID)
	if err != nil {
		return resourceKey{}, uuid.Nil, kernel.Invalid("The id is not a valid identifier.")
	}
	switch req.Resource {
	case api.ResourceTable:
		t, err := s.tables.Get(ctx, actor, id, authz.ActionRead)
		return resourceKey{api.ResourceTable, id}, t.WorkspaceID, err
	case api.ResourceBase:
		b, err := s.bases.Get(ctx, actor, id)
		return resourceKey{api.ResourceBase, id}, b.WorkspaceID, err
	case api.ResourceWorkspace:
		return resourceKey{api.ResourceWorkspace, id}, id, s.authz.Check(ctx, actor.UserID, id, authz.ActionRead)
	case api.ResourceUser:
		// A user follows only their own inbox. It belongs to no workspace,
		// so no membership check ever closes it.
		if id != actor.UserID {
			return resourceKey{}, uuid.Nil, kernel.NotFound("user")
		}
		return resourceKey{api.ResourceUser, id}, uuid.Nil, nil
	}
	return resourceKey{}, uuid.Nil, kernel.Invalid("The resource must be a table, a base, a workspace or a user.")
}

// failure turns a refused request into the message the client gets.
func failure(err error, req api.RealtimeRequest) api.RealtimeMessage {
	msg := api.RealtimeMessage{Type: api.MsgError, Resource: req.Resource, ID: req.ID}
	reason, refusal := kernel.Refusal(err)
	switch {
	case kernel.AsNotFound(err):
		msg.Code = api.CodeNotFound
		msg.Message = fmt.Sprintf("The %s does not exist, or you cannot see it.", req.Resource)
	case kernel.AsForbidden(err):
		msg.Code, msg.Message = api.CodeForbidden, reason
	case refusal:
		msg.Code, msg.Message = api.CodeInvalid, reason
	default:
		// The cause is in the log; the client only learns that it failed.
		msg.Code, msg.Message = api.CodeInternal, "The request could not be carried out. Try again."
	}
	return msg
}

// presenceLocked tells everyone viewing a table who else is. The caller holds
// the write lock.
func (s *Service) presenceLocked(tableID uuid.UUID) {
	subs := s.byResource[resourceKey{api.ResourceTable, tableID}]
	if len(subs) == 0 {
		return
	}

	users := make([]api.RealtimeUser, 0, len(subs))
	seen := make(map[uuid.UUID]bool, len(subs))
	for c := range subs {
		// Two tabs of one person are one person. A script that follows
		// the table is nobody viewing it.
		if seen[c.actor.UserID] || c.grant != nil {
			continue
		}
		seen[c.actor.UserID] = true
		users = append(users, api.RealtimeUser{ID: c.actor.UserID.String(), Name: c.actor.Name})
	}
	// A fixed order makes consecutive messages easy to compare.
	slices.SortFunc(users, func(a, b api.RealtimeUser) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})

	data, err := json.Marshal(api.RealtimeMessage{
		Type: api.MsgPresence, Resource: api.ResourceTable, ID: tableID.String(), Users: users,
	})
	if err != nil {
		s.log.Error("realtime: could not encode presence", "err", err)
		return
	}
	for c := range subs {
		if c.grant == nil {
			c.trySend(data)
		}
	}
}

// revalidate closes the connections whose session has ended, and those that
// follow a workspace the user is no longer a member of. Access is checked when
// a client subscribes; this is what keeps that answer true afterwards.
func (s *Service) revalidate(ctx context.Context) {
	// What is asked about is what the answers may be applied to. A connection
	// or subscription that appears while the queries run was not asked about
	// and is left alone until the next round; it was checked when it arrived.
	s.mu.RLock()
	asked := make(map[*conn]struct{}, len(s.conns))
	sessions := make([]uuid.UUID, 0, len(s.conns))
	tokens := make([]uuid.UUID, 0, s.tokenConns)
	pairs := make([]authz.Membership, 0, len(s.conns))
	queried := make(map[authz.Membership]bool, len(s.conns))
	followed := make(map[tables.Follower]bool, len(s.conns))
	for c := range s.conns {
		asked[c] = struct{}{}
		if c.grant != nil {
			tokens = append(tokens, c.actor.TokenID)
		} else {
			sessions = append(sessions, c.actor.SessionID)
		}
		for key, workspaceID := range c.subs {
			if workspaceID == uuid.Nil {
				continue // the user's own inbox
			}
			if key.kind == api.ResourceTable && c.grant == nil {
				followed[tables.Follower{UserID: c.actor.UserID, TableID: key.id}] = true
			}
			pair := authz.Membership{WorkspaceID: workspaceID, UserID: c.actor.UserID}
			if !queried[pair] {
				queried[pair] = true
				pairs = append(pairs, pair)
			}
		}
	}
	s.mu.RUnlock()

	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// When a check cannot be made, the connections stay. A database that is
	// briefly unavailable must not disconnect everyone.
	live, err := auth.LiveSessions(checkCtx, s.pool, sessions)
	if err != nil {
		s.log.Warn("realtime: could not revalidate sessions", "err", err)
		live = nil
	}
	liveTokens, err := auth.LiveTokens(checkCtx, s.pool, tokens)
	if err != nil {
		s.log.Warn("realtime: could not revalidate API tokens", "err", err)
		liveTokens = nil
	}
	decisions, err := s.authz.Recheck(checkCtx, pairs)
	if err != nil {
		s.log.Warn("realtime: could not revalidate memberships", "err", err)
		decisions = nil
	}
	var visible map[tables.Follower]tables.Visibility
	if len(followed) > 0 {
		asked := make([]tables.Follower, 0, len(followed))
		for f := range followed {
			asked = append(asked, f)
		}
		visible, err = s.tables.VisibilityMany(checkCtx, s.pool, asked)
		if err != nil {
			s.log.Warn("realtime: could not revalidate table access", "err", err)
			visible = nil
		}
	}
	if len(tokens) > 0 {
		// What a token's feeds may see is checked by the feeds themselves,
		// in order with the events they send.
		select {
		case s.feedRecheck <- struct{}{}:
		default:
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range asked {
		if _, stillOpen := s.conns[c]; !stillOpen {
			continue
		}
		switch {
		case c.grant != nil && liveTokens != nil:
			if _, ok := liveTokens[c.actor.TokenID]; !ok {
				c.shutdown(websocket.StatusPolicyViolation, "The API token was revoked or has expired.")
			}
		case c.grant == nil && live != nil:
			if _, ok := live[c.actor.SessionID]; !ok {
				c.shutdown(websocket.StatusPolicyViolation, "The session has ended.")
			}
		}
		if decisions != nil {
			s.closeIfRevoked(c, queried, decisions)
		}
		// A table that granular permissions hide from the user now
		// (docs/PERMISSIONS.md) ends the connection that follows it.
		if visible != nil && c.grant == nil {
			for key := range c.subs {
				f := tables.Follower{UserID: c.actor.UserID, TableID: key.id}
				if key.kind == api.ResourceTable && followed[f] && !visible[f].Table {
					c.shutdown(websocket.StatusPolicyViolation, "Access was revoked.")
					break
				}
			}
		}
	}
}

// closeIfRevoked disconnects a connection that follows a workspace its user is
// no longer a member of. The client reconnects, and the subscription that is
// no longer allowed is then refused like any other. A workspace that now
// requires two-factor authentication ends the connections of sessions that
// were not signed in with it. A token's feeds are ended by the feed check
// instead, which tells the client why (feed.go); closing the connection here as
// well would race it. Only the memberships that were queried are judged: a
// subscription made while the queries ran has no answer yet (and was checked
// when it arrived), so it waits for the next round.
func (s *Service) closeIfRevoked(c *conn, queried map[authz.Membership]bool, decisions map[authz.Membership]authz.Decision) {
	for _, workspaceID := range c.subs {
		if workspaceID == uuid.Nil {
			continue
		}
		pair := authz.Membership{WorkspaceID: workspaceID, UserID: c.actor.UserID}
		if !queried[pair] {
			continue
		}
		d := decisions[pair]
		if !d.Member {
			c.shutdown(websocket.StatusPolicyViolation, "Access was revoked.")
			return
		}
		if c.grant == nil && d.TwoFactorMissing(c.actor.TwoFactor) {
			c.shutdown(websocket.StatusPolicyViolation, "This workspace requires two-factor authentication.")
			return
		}
	}
}
