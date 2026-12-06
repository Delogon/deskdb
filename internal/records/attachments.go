package records

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// AttachmentCell reads the attachment metadata belonging to one visible record.
// The actor's role must allow the action: reading, or writing for a caller
// about to change the cell.
func (s *Service) AttachmentCell(ctx context.Context, actor auth.Actor, tableID, recordID, fieldID uuid.UUID, action authz.Action) (uuid.UUID, []api.Attachment, error) {
	var workspaceID uuid.UUID
	var files []api.Attachment
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, field, err := s.attachmentField(ctx, tx, actor, tableID, fieldID, action)
		if err != nil {
			return err
		}
		workspaceID = t.WorkspaceID
		files, err = readAttachments(ctx, tx, t, field, recordID, false)
		return err
	})
	return workspaceID, files, err
}

func (s *Service) AddAttachment(ctx context.Context, actor auth.Actor, tableID, recordID, fieldID uuid.UUID, file api.Attachment) error {
	_, err := s.editAttachments(ctx, actor, tableID, recordID, fieldID, func(before []api.Attachment) ([]api.Attachment, error) {
		return append(before, file), nil
	})
	return err
}

func (s *Service) RemoveAttachment(ctx context.Context, actor auth.Actor, tableID, recordID, fieldID, fileID uuid.UUID) (uuid.UUID, api.Attachment, error) {
	var removed api.Attachment
	workspaceID, err := s.editAttachments(ctx, actor, tableID, recordID, fieldID, func(before []api.Attachment) ([]api.Attachment, error) {
		for i, file := range before {
			if file.ID == fileID {
				removed = file
				return append(before[:i], before[i+1:]...), nil
			}
		}
		return nil, kernel.NotFound("attachment")
	})
	return workspaceID, removed, err
}

func (s *Service) editAttachments(ctx context.Context, actor auth.Actor, tableID, recordID, fieldID uuid.UUID,
	edit func([]api.Attachment) ([]api.Attachment, error),
) (uuid.UUID, error) {
	var workspaceID uuid.UUID
	ctx, _ = history.EnsureChange(ctx, history.KindUpdate, tableID)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, field, err := s.attachmentField(ctx, tx, actor, tableID, fieldID, authz.ActionRecordWrite)
		if err != nil {
			return err
		}
		workspaceID = t.WorkspaceID
		before, err := readAttachments(ctx, tx, t, field, recordID, true)
		if err != nil {
			return err
		}
		h, err := s.beginHistory(ctx, tx, t, []uuid.UUID{recordID}, []tables.Field{field})
		if err != nil {
			return err
		}
		after, err := edit(before)
		if err != nil {
			return err
		}
		var value json.RawMessage
		if len(after) > 0 {
			value, err = json.Marshal(after)
			if err != nil {
				return err
			}
		}
		statement := sqlbuilder.New().SQL("UPDATE ").QualIdent(t.SchemaName, t.PhysicalName).
			SQL(" SET ").Ident(field.PhysicalName).SQL(" = $1::jsonb, ").Ident(colUpdatedBy).
			SQL(" = $2 WHERE ").Ident(colID).SQL(" = $3").Text()
		if _, err := tx.Exec(ctx, statement, pgx.QueryExecModeDescribeExec, value, actor.UserID, recordID); err != nil {
			return fmt.Errorf("records: update attachments: %w", err)
		}
		if err := h.commit(ctx, tx, actor, history.SourceFrom(ctx), []uuid.UUID{recordID}, historyUpdate); err != nil {
			return err
		}
		return s.announce(ctx, tx, actor, t, audit.RecordsAttachments, "upsert", []uuid.UUID{recordID})
	})
	return workspaceID, err
}

func (s *Service) attachmentField(ctx context.Context, tx pgx.Tx, actor auth.Actor, tableID, fieldID uuid.UUID, action authz.Action) (tables.Table, tables.Field, error) {
	t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, action)
	if err != nil {
		return tables.Table{}, tables.Field{}, err
	}
	field, ok := t.Field(fieldID)
	if !ok || field.Type != fieldtypes.Attachment {
		return tables.Table{}, tables.Field{}, kernel.NotFound("attachment field")
	}
	if action == authz.ActionRecordWrite && !t.Access.FieldWritable(field.ID) {
		return tables.Table{}, tables.Field{}, authz.FieldReadOnlyForbidden(field.Name)
	}
	return t, field, nil
}

func readAttachments(ctx context.Context, tx pgx.Tx, t tables.Table, field tables.Field, recordID uuid.UUID, lock bool) ([]api.Attachment, error) {
	query := sqlbuilder.New().SQL("SELECT ").Ident(field.PhysicalName).SQL(" FROM ").
		QualIdent(t.SchemaName, t.PhysicalName).SQL(" WHERE ").Ident(colID).SQL(" = $1")
	if lock {
		query.SQL(" FOR UPDATE")
	}
	var raw []byte
	err := tx.QueryRow(ctx, query.Text(), pgx.QueryExecModeDescribeExec, recordID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kernel.NotFound("record")
	}
	if err != nil {
		return nil, fmt.Errorf("records: attachment metadata: %w", err)
	}
	var files []api.Attachment
	if raw != nil {
		if err := json.Unmarshal(raw, &files); err != nil {
			return nil, fmt.Errorf("records: decode attachment metadata: %w", err)
		}
	}
	return files, nil
}
