package records

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/trash"
)

// Label reads a record's name as the app shows it: its primary value as
// text. found is false when the record does not exist, for example because
// it is in the trash. The primary field is never hidden from anyone who may
// see the table, so the label may be shown to every such member.
func (s *Service) Label(ctx context.Context, q db.Querier, t tables.Table, recordID uuid.UUID) (label string, found bool, err error) {
	records, err := s.load(ctx, q, t, []uuid.UUID{recordID})
	if err != nil {
		return "", false, err
	}
	if len(records) == 0 {
		return "", false, nil
	}
	for _, f := range t.Fields {
		if !f.IsPrimary {
			continue
		}
		switch v := records[0].Values[f.ID.String()].(type) {
		case nil:
		case string:
			label = v
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				return "", false, fmt.Errorf("records: label: %w", err)
			}
			label = string(raw)
		}
	}
	return strings.TrimSpace(label), true, nil
}

// Labels reads the labels of many records of one table in one query, as
// Label does for one: the primary value as text, keyed by record id, with
// only the records that exist. A record whose table shows the caller no
// primary field (it is personal data they may not see) has an empty label, so
// the caller names it by something else. t should be the table as the caller
// may see it. Use it for lists of at most a few thousand ids.
func (s *Service) Labels(ctx context.Context, q db.Querier, t tables.Table, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := make(map[uuid.UUID]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	only := t
	only.Fields = nil
	var primary tables.Field
	for _, f := range t.Fields {
		if f.IsPrimary {
			only.Fields = []tables.Field{f}
			primary = f
		}
	}
	records, err := s.load(ctx, q, only, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range records {
		label := ""
		switch v := r.Values[primary.ID.String()].(type) {
		case nil:
		case string:
			label = v
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				return nil, fmt.Errorf("records: labels: %w", err)
			}
			label = string(raw)
		}
		out[r.ID] = strings.TrimSpace(label)
	}
	return out, nil
}

// PurgeHook runs in the transaction that purges a record's trash entry, so
// what belongs to the record, such as its comments, goes with it.
type PurgeHook func(ctx context.Context, tx pgx.Tx, tableID, recordID uuid.UUID) error

// OnPurge adds a hook that runs when a record is purged from the trash.
// Call it while the app is built.
func (s *Service) OnPurge(hook PurgeHook) { s.purged = append(s.purged, hook) }

// purge drops what a purged record leaves behind: its history and whatever
// the OnPurge hooks drop.
func (s *Service) purge(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	if err := purgeRecordHistory(ctx, tx, snap); err != nil {
		return err
	}
	if snap.ParentID == nil {
		return nil
	}
	for _, hook := range s.purged {
		if err := hook(ctx, tx, *snap.ParentID, snap.ObjectID); err != nil {
			return err
		}
	}
	return nil
}

// Commented adds an entry to the record's history saying that the actor
// commented on it, so the history shows the discussion where it happened.
// The entry has no changes and runs no write hook: a comment changes no
// value, so automations and webhooks do not hear of it.
func (s *Service) Commented(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, recordID uuid.UUID) error {
	var actorID *uuid.UUID
	if actor.UserID != uuid.Nil {
		actorID = &actor.UserID
	}
	if err := history.For(s.pool).Write(ctx, tx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO deskdb.record_history (workspace_id, table_id, record_id, action, source, actor_id)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			t.WorkspaceID, t.ID, recordID, historyComment, string(history.SourceFrom(ctx)), actorID)
		return err
	}); err != nil {
		return fmt.Errorf("records: history: comment: %w", err)
	}
	return nil
}
