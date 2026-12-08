package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/tables"
)

// This file serves connections made with an API token (docs/API.md,
// "Realtime"). Such a connection follows tables only, and what it receives is
// built for it rather than passed on: each records.changed event carries the
// current values of the records, limited to the fields the token's owner may
// see and the subscription asked for, and a sequence number. One goroutine
// serves every feed, in the order the relay delivers events, so a change of
// permissions is applied before any event that follows it.

// feedQueueSize is how many batches of events may wait for the feeds. A
// server that lets more pile up has fallen behind, and its token connections
// are closed rather than left to miss a change.
const feedQueueSize = 256

// RecordLoader reads records as they are now, without any member's
// permissions. records.Service is one.
type RecordLoader interface {
	LoadForSystem(ctx context.Context, tableID uuid.UUID, ids []uuid.UUID) (tables.Table, []api.Record, error)
}

// SetRecords gives the feeds a way to read record values. Without it, a feed
// sends record ids only. Call it before Start.
func (s *Service) SetRecords(r RecordLoader) { s.records = r }

// ownerOf names what a connection's limit counts against: its session, or
// its API token.
func ownerOf(a auth.Actor) uuid.UUID {
	if a.ViaToken() {
		return a.TokenID
	}
	return a.SessionID
}

// maxPerOwner is how many connections the session or token may hold.
func maxPerOwner(a auth.Actor) int {
	if a.ViaToken() {
		return maxPerToken
	}
	return maxPerSession
}

// feed is what one table subscription of a token's connection delivers.
type feed struct {
	// selected are the fields the client asked for; nil asks for every
	// field the owner may see, including fields added later.
	selected map[uuid.UUID]bool
	// fields are the fields delivered: those selected that the owner may
	// see, in the table's order. send holds the same as strings.
	fields []uuid.UUID
	send   map[string]bool
	// seq is the number of the last event sent.
	seq int64
}

// setFields changes what the feed delivers and reports whether it changed.
func (f *feed) setFields(fields []uuid.UUID) bool {
	if f.send != nil && slices.Equal(f.fields, fields) {
		return false
	}
	f.fields = fields
	f.send = make(map[string]bool, len(fields))
	for _, id := range fields {
		f.send[id.String()] = true
	}
	return true
}

// names lists the delivered fields for a "subscribed" message. The list is
// never nil, so that an empty one is sent as such.
func (f *feed) names() []string {
	out := make([]string, len(f.fields))
	for i, id := range f.fields {
		out[i] = id.String()
	}
	return out
}

// deliverable returns the fields of a table the feed delivers: those visible
// and, when the client chose, selected.
func deliverable(fields []tables.Field, visible func(uuid.UUID) bool, selected map[uuid.UUID]bool) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(fields))
	for _, f := range fields {
		if visible(f.ID) && (selected == nil || selected[f.ID]) {
			out = append(out, f.ID)
		}
	}
	return out
}

// subscribeFeed subscribes a token's connection to a table. The table must be
// in a workspace of the token's scopes and visible to the owner's role, and
// every field asked for must be one the owner may see. Subscribing again to
// the same table changes its field selection.
func (s *Service) subscribeFeed(c *conn, req api.RealtimeRequest) {
	if req.Resource != api.ResourceTable {
		c.reply(failure(kernel.Invalid("A connection made with an API token can subscribe to tables only."), req))
		return
	}
	id, err := uuid.Parse(req.ID)
	if err != nil {
		c.reply(failure(kernel.Invalid("The id is not a valid identifier."), req))
		return
	}

	ctx, cancel := context.WithTimeout(authz.WithGrant(context.Background(), c.grant), 5*time.Second)
	defer cancel()
	// The token is held to how the session that made it was signed in, as
	// its requests are, for workspaces that require two-factor authentication.
	ctx = auth.Assured(ctx, c.actor)
	// Get applies the token's scope and the owner's role, and narrows the
	// table to the fields the owner may see.
	t, err := s.tables.Get(ctx, c.actor, id, authz.ActionRead)
	if err != nil {
		var invalid *kernel.InvalidError
		var forbidden *kernel.ForbiddenError
		if !kernel.AsNotFound(err) && !errors.As(err, &invalid) && !errors.As(err, &forbidden) {
			s.log.Error("realtime: could not check a subscription", "err", err, "resource", req.Resource)
		}
		c.reply(failure(err, req))
		return
	}

	var selected map[uuid.UUID]bool
	if len(req.Fields) > 0 {
		visible := make(map[uuid.UUID]bool, len(t.Fields))
		for _, f := range t.Fields {
			visible[f.ID] = true
		}
		selected = make(map[uuid.UUID]bool, len(req.Fields))
		for _, raw := range req.Fields {
			fieldID, err := uuid.Parse(raw)
			// A hidden field is answered like one that does not exist.
			if err != nil || !visible[fieldID] {
				c.reply(failure(kernel.Invalid(fmt.Sprintf(
					"The field %q is not in this table, or you cannot see it.", raw)), req))
				return
			}
			selected[fieldID] = true
		}
	}
	fields := deliverable(t.Fields, func(uuid.UUID) bool { return true }, selected)

	key := resourceKey{api.ResourceTable, id}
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
		c.subs[key] = t.WorkspaceID
		if s.byResource[key] == nil {
			s.byResource[key] = map[*conn]struct{}{}
		}
		s.byResource[key][c] = struct{}{}
	}
	f := c.feeds[id]
	if f == nil {
		f = &feed{}
		c.feeds[id] = f
	}
	f.selected = selected
	f.setFields(fields)
	c.reply(api.RealtimeMessage{Type: api.MsgSubscribed, Resource: key.kind, ID: key.id.String(), Fields: f.names()})
}

// queueForFeedsLocked hands the feeds the events they need: changes of the
// tables they follow, and anything that may change what their owners see.
// The caller holds the read lock. It never blocks; when the feeds have fallen
// that far behind, their connections are closed and their clients start over.
func (s *Service) queueForFeedsLocked(events []outbox.Stored) {
	if s.tokenConns == 0 {
		return
	}
	var out []outbox.Stored
	for _, ev := range events {
		switch {
		case ev.Name == outbox.EventPermissionsChanged, ev.Name == outbox.EventWorkspaceChanged:
			out = append(out, ev)
		case ev.Name == outbox.EventSchemaChanged:
			// A change in one table can hide a lookup or formula in another,
			// so every schema change reaches the feeds of its workspace.
			out = append(out, ev)
		case ev.Topic == outbox.TopicTable, ev.Topic == outbox.TopicRecords:
			if s.hasFeedLocked(ev.Key) {
				out = append(out, ev)
			}
		}
	}
	if len(out) == 0 {
		return
	}
	select {
	case s.feedQueue <- out:
	default:
		s.log.Warn("realtime: the API feeds fell behind; closing their connections")
		for c := range s.conns {
			if c.grant != nil {
				c.shutdown(websocket.StatusTryAgainLater, "The server fell behind. Reconnect, then fetch fresh data.")
			}
		}
	}
}

// hasFeedLocked reports whether a token's connection follows the table.
func (s *Service) hasFeedLocked(tableID uuid.UUID) bool {
	for c := range s.byResource[resourceKey{api.ResourceTable, tableID}] {
		if c.grant != nil {
			return true
		}
	}
	return false
}

// serveFeeds runs the feeds until the service stops.
func (s *Service) serveFeeds(ctx context.Context, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case batch := <-s.feedQueue:
			for _, ev := range batch {
				s.feedEvent(ctx, ev)
			}
		case <-s.feedRecheck:
			s.refreshFeeds(ctx, func(uuid.UUID, uuid.UUID) bool { return true })
		}
	}
}

// feedEvent serves one event to the feeds.
func (s *Service) feedEvent(ctx context.Context, ev outbox.Stored) {
	switch {
	case ev.Name == outbox.EventPermissionsChanged, ev.Name == outbox.EventWorkspaceChanged:
		// Rules, base roles or members changed: whoever follows a table of
		// the workspace may see less, or more, than before.
		s.refreshFeeds(ctx, func(workspaceID, _ uuid.UUID) bool { return workspaceID == ev.WorkspaceID })
	case ev.Name == outbox.EventRecordsChanged, ev.Name == outbox.EventRecordsIngested: // M7-D07: one message per batch
		s.sendRecords(ctx, ev)
	case ev.Topic == outbox.TopicTable:
		if ev.Name == outbox.EventSchemaChanged {
			// A field was added, removed or changed: what each feed
			// delivers may have changed with it, in this table or, through
			// lookups, formulas and rollups, in any other of the workspace.
			s.refreshFeeds(ctx, func(workspaceID, tableID uuid.UUID) bool {
				return tableID == ev.Key || workspaceID == ev.WorkspaceID
			})
		}
		s.sendToFeeds(ev.Key, ev.Name, func(*feed) any { return nil })
	}
}

// follower is a user whose token follows a table.
// It carries how the token was made, because the answer depends on it in
// workspaces that require two-factor authentication.
type follower struct {
	user, table uuid.UUID
	twoFactor   bool
	// token is the API token that follows, whose grant must still reach the
	// table's base (M6-A01).
	token uuid.UUID
}

// refreshFeeds checks again what the owners of the matching feeds may see. A
// feed whose table is now hidden from its owner, or gone, ends with an
// "unsubscribed" message coded revoked; one whose fields changed says so with
// a new "subscribed" message. A feed that cannot be checked stays as it was.
func (s *Service) refreshFeeds(ctx context.Context, match func(workspaceID, tableID uuid.UUID) bool) {
	s.mu.RLock()
	wanted := map[follower]bool{}
	var tokenIDs []uuid.UUID
	tableIDs := map[uuid.UUID]bool{}
	for c := range s.conns {
		if c.grant == nil {
			continue
		}
		for key, workspaceID := range c.subs {
			if key.kind == api.ResourceTable && match(workspaceID, key.id) {
				wanted[follower{c.actor.UserID, key.id, c.actor.TwoFactor, c.actor.TokenID}] = true
				tokenIDs = append(tokenIDs, c.actor.TokenID)
				tableIDs[key.id] = true
			}
		}
	}
	s.mu.RUnlock()
	if len(wanted) == 0 {
		return
	}

	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	loaded := make(map[uuid.UUID]*tables.Table, len(tableIDs))
	for id := range tableIDs {
		t, err := s.tables.Load(checkCtx, id)
		switch {
		case kernel.AsNotFound(err):
			loaded[id] = nil // in the trash, or gone
		case err != nil:
			s.log.Warn("realtime: could not recheck a followed table", "err", err)
		default:
			loaded[id] = &t
		}
	}
	// A token made without two-factor authentication loses a workspace that
	// has come to require it, as its requests do.
	questions := make([]authz.Membership, 0, len(wanted))
	for f := range wanted {
		if t := loaded[f.table]; t != nil {
			questions = append(questions, authz.Membership{UserID: f.user, WorkspaceID: t.WorkspaceID})
		}
	}
	decisions, reqErr := s.authz.Recheck(checkCtx, questions)
	if reqErr != nil {
		s.log.Warn("realtime: could not recheck two-factor requirements", "err", reqErr)
	}
	// The tokens' grants as they are now: a token that was narrowed to other
	// bases loses the tables outside them.
	liveTokens, liveErr := auth.LiveTokens(checkCtx, s.pool, tokenIDs)
	if liveErr != nil {
		s.log.Warn("realtime: could not recheck API token grants", "err", liveErr)
	}
	visible := make(map[follower]tables.Visibility, len(wanted))
	for f := range wanted {
		t, ok := loaded[f.table]
		if !ok {
			continue
		}
		if t == nil {
			visible[f] = tables.Visibility{}
			continue
		}
		if reqErr != nil {
			continue // cannot be checked; the feed stays as it was
		}
		if decisions[authz.Membership{UserID: f.user, WorkspaceID: t.WorkspaceID}].TwoFactorMissing(f.twoFactor) {
			visible[f] = tables.Visibility{}
			continue
		}
		if liveErr == nil {
			// A token that ended is closed by revalidate, not here.
			if live, ok := liveTokens[f.token]; ok && !live.Grant.Entries[t.WorkspaceID].Covers(t.BaseID) {
				visible[f] = tables.Visibility{}
				continue
			}
		}
		visibleCtx := authz.WithAuthentication(checkCtx, f.twoFactor)
		// A token connection sees personal data only with its capability,
		// so its grant counts in the check (M6-A19). Without its grant now
		// (the check failed, or the token just ended) the feed stays as it
		// was: checked as a session, it could widen to personal fields.
		if f.token != uuid.Nil {
			live, ok := liveTokens[f.token]
			if liveErr != nil || !ok {
				continue
			}
			visibleCtx = authz.WithGrant(visibleCtx, live.Grant)
		}
		v, err := s.tables.Visibility(visibleCtx, s.pool, f.user, f.table)
		if err != nil {
			s.log.Warn("realtime: could not recheck table access", "err", err)
			continue
		}
		visible[f] = v
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		if c.grant == nil {
			continue
		}
		for key := range c.subs {
			if key.kind != api.ResourceTable {
				continue
			}
			v, ok := visible[follower{c.actor.UserID, key.id, c.actor.TwoFactor, c.actor.TokenID}]
			f := c.feeds[key.id]
			if !ok || f == nil {
				continue
			}
			if !v.Table {
				s.removeSubLocked(c, key)
				c.reply(api.RealtimeMessage{
					Type: api.MsgUnsubscribed, Resource: key.kind, ID: key.id.String(),
					Code: api.CodeRevoked, Message: "You can no longer see this table.",
				})
				continue
			}
			if f.setFields(deliverable(loaded[key.id].Fields, v.Field, f.selected)) {
				c.reply(api.RealtimeMessage{Type: api.MsgSubscribed, Resource: key.kind, ID: key.id.String(), Fields: f.names()})
			}
		}
	}
}

// sendRecords sends a records.changed event to the feeds of its table, with
// the records' current values. They are read once, shortly after the change,
// so a later change may already show; its own event follows.
func (s *Service) sendRecords(ctx context.Context, ev outbox.Stored) {
	var p outbox.RecordsChanged
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		s.log.Warn("realtime: a records.changed event could not be read", "err", err)
	}
	change := p.Change
	if p.Kind == "delete" {
		change = outbox.ChangeDelete
	}
	if change == "" {
		change = outbox.ChangeUpdate
	}
	ids := make([]string, len(p.IDs))
	for i, id := range p.IDs {
		ids[i] = id.String()
	}

	var records []api.Record
	if change != outbox.ChangeDelete && len(p.IDs) > 0 && s.records != nil {
		readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, loaded, err := s.records.LoadForSystem(readCtx, ev.Key, p.IDs)
		cancel()
		switch {
		case kernel.AsNotFound(err):
			// The table is gone; the next check ends its feeds.
		case err != nil:
			s.log.Warn("realtime: could not read changed records", "err", err)
		default:
			records = loaded
		}
	}

	s.sendToFeeds(ev.Key, ev.Name, func(f *feed) any {
		out := api.RealtimeRecordsChanged{TableID: ev.Key.String(), Change: change, IDs: ids}
		for _, r := range records {
			values := make(map[string]any, len(f.send))
			for fieldID, value := range r.Values {
				if f.send[fieldID] {
					values[fieldID] = value
				}
			}
			out.Records = append(out.Records, api.RealtimeRecord{ID: r.ID.String(), Values: values})
		}
		return out
	})
}

// sendToFeeds sends an event to every feed of the table, numbering it per
// feed. payload builds the content for each feed; nil sends none.
func (s *Service) sendToFeeds(tableID uuid.UUID, name string, payload func(*feed) any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.byResource[resourceKey{api.ResourceTable, tableID}] {
		f := c.feeds[tableID]
		if c.grant == nil || f == nil {
			continue
		}
		msg := api.RealtimeMessage{Type: api.MsgEvent, Name: name, Resource: api.ResourceTable, ID: tableID.String()}
		if p := payload(f); p != nil {
			data, err := json.Marshal(p)
			if err != nil {
				s.log.Error("realtime: could not encode a feed event", "event", name, "err", err)
				continue
			}
			msg.Payload = data
		}
		f.seq++
		msg.Seq = f.seq
		data, err := json.Marshal(msg)
		if err != nil {
			s.log.Error("realtime: could not encode a feed event", "event", name, "err", err)
			continue
		}
		c.trySend(data)
	}
}
