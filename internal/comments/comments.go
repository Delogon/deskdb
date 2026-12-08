// Package comments keeps the discussion of a record: rich-text comments with
// @mentions of members and files from the attachment storage.
//
// Who may do what:
//
//   - reading comments takes workspace.read on the record's table, so a table
//     hidden by granular permissions hides its comments too;
//   - writing one takes comments.write (commenters and up);
//   - only the author edits a comment, and the author or an admin of the base
//     deletes it.
//
// A mention notifies the member (notifications.KindMention) when the member
// may see the record; a mention of anyone else is kept as plain text. A new
// comment tells those who took part in the discussion before
// (notifications.KindComment). Every change is announced on the record's
// table (outbox.EventCommentsChanged), audited, and a new comment shows in
// the record's history. Comments stay with a record in the trash and come
// back with it; purging the record or its table drops them.
//
// docs/COMMENTS.md describes the behaviour and the API.
package comments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/attachments"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	kpage "github.com/Delogon/deskdb/internal/kernel/page"
	"github.com/Delogon/deskdb/internal/notifications"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// Bounds of what one request may ask for or add.
const (
	defaultPage       = 50
	maxPage           = 200
	maxFiles          = 10
	maxFollowers      = 200
	maxMentionResults = 20
)

// Service keeps comments.
type Service struct {
	pool          *pgxpool.Pool
	authz         *authz.Service
	tables        *tables.Service
	records       *records.Service
	files         *attachments.Service
	notifications *notifications.Service
	log           *slog.Logger
}

// Options are what the Service needs.
type Options struct {
	Pool          *pgxpool.Pool
	Authz         *authz.Service
	Tables        *tables.Service
	Records       *records.Service
	Files         *attachments.Service
	Notifications *notifications.Service
	Log           *slog.Logger
}

// New builds the service and hooks it into record purges.
func New(o Options) *Service {
	s := &Service{
		pool: o.Pool, authz: o.Authz, tables: o.Tables, records: o.Records,
		files: o.Files, notifications: o.Notifications, log: o.Log,
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.records != nil {
		s.records.OnPurge(purgeRecord)
	}
	return s
}

// place is the record a comment belongs to, as the caller may see it.
type place struct {
	table tables.Table
	// label is the record's primary value, which everyone who may see the
	// table may read.
	label string
}

// title is what a notification calls the record.
func (p place) title() string {
	if p.label != "" {
		return p.label
	}
	return p.table.Name
}

// titleFor is what a notification calls the record for one recipient: its
// label, unless the label is personal data the recipient may not see, and
// then the table's name (M6-A19). fields names the primary field when the
// title is the label, so that the inbox checks it again each time it is read
// (review AS3).
func (s *Service) titleFor(ctx context.Context, tx pgx.Tx, p place, recipient uuid.UUID) (title string, fields []uuid.UUID, err error) {
	if p.label == "" {
		return p.title(), nil, nil
	}
	// The recipient is judged as a person, not with the grant of the token
	// the commenter may be using.
	v, err := s.tables.Visibility(authz.WithGrant(ctx, nil), tx, recipient, p.table.ID)
	if err != nil {
		return "", nil, err
	}
	if !v.LabelVisible() {
		return p.table.Name, nil, nil
	}
	for _, f := range p.table.Unrestricted().Fields {
		if f.IsPrimary {
			fields = []uuid.UUID{f.ID}
		}
	}
	return p.title(), fields, nil
}

// openRecord loads the record's table for the actor, checking the action,
// and makes sure the record exists. A record in the trash does not.
func (s *Service) openRecord(ctx context.Context, tx pgx.Tx, actor auth.Actor, tableID, recordID uuid.UUID, action authz.Action) (place, error) {
	t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, action)
	if err != nil {
		return place{}, err
	}
	label, found, err := s.records.Label(ctx, tx, t, recordID)
	if err != nil {
		return place{}, err
	}
	if !found {
		return place{}, kernel.NotFound("record")
	}
	return place{table: t, label: label}, nil
}

// row is a comment as stored.
type row struct {
	id, tableID, recordID uuid.UUID
	authorID              *uuid.UUID
	authorName            *string
	body, text            string
	mentions              []uuid.UUID
	files                 []api.Attachment
	createdAt             time.Time
	editedAt              *time.Time
}

const selectRow = `
	SELECT c.id, c.table_id, c.record_id, c.author_id, u.name, c.body, c.plain_text, c.mentions,
	       c.attachments, c.created_at, c.edited_at
	FROM deskdb.record_comments c LEFT JOIN deskdb.users u ON u.id = c.author_id`

func scanRow(r pgx.Row) (row, error) {
	var c row
	var files []byte
	if err := r.Scan(&c.id, &c.tableID, &c.recordID, &c.authorID, &c.authorName, &c.body, &c.text,
		&c.mentions, &files, &c.createdAt, &c.editedAt); err != nil {
		return row{}, err
	}
	if err := json.Unmarshal(files, &c.files); err != nil {
		return row{}, fmt.Errorf("comments: decode attachments: %w", err)
	}
	return c, nil
}

// openComment loads a comment and its record for the actor, checking the
// action on the record's table. lock holds the comment until the
// transaction ends. A comment the actor may not see is not found, whatever
// the reason.
func (s *Service) openComment(ctx context.Context, tx pgx.Tx, actor auth.Actor, commentID uuid.UUID, action authz.Action, lock bool) (row, place, error) {
	query := selectRow + ` WHERE c.id = $1`
	if lock {
		query += ` FOR UPDATE OF c`
	}
	c, err := scanRow(tx.QueryRow(ctx, query, commentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return row{}, place{}, kernel.NotFound("comment")
	}
	if err != nil {
		return row{}, place{}, fmt.Errorf("comments: read: %w", err)
	}
	p, err := s.openRecord(ctx, tx, actor, c.tableID, c.recordID, action)
	if kernel.AsNotFound(err) {
		return row{}, place{}, kernel.NotFound("comment")
	}
	if err != nil {
		return row{}, place{}, err
	}
	return c, p, nil
}

// may says what the actor may do with comments on one table.
type may struct {
	userID  uuid.UUID
	comment bool // write and change their own
	admin   bool // delete anyone's
}

func (s *Service) mayIn(ctx context.Context, actor auth.Actor, t tables.Table) (may, error) {
	m, err := s.authz.MembershipIn(ctx, actor.UserID, t.WorkspaceID, t.BaseID)
	if err != nil {
		return may{}, err
	}
	out := may{userID: actor.UserID}
	if m.Allow(ctx, authz.ActionComment) == nil {
		out.comment = true
		out.admin = m.Role.AtLeast(authz.RoleAdmin)
	}
	return out, nil
}

func (m may) edit(c row) bool { return m.comment && c.authorID != nil && *c.authorID == m.userID }

func (m may) remove(c row) bool { return m.edit(c) || m.admin }

func (c row) toAPI(m may) api.Comment {
	out := api.Comment{
		ID: c.id, TableID: c.tableID, RecordID: c.recordID, Body: c.body,
		Mentions: c.mentions, Attachments: c.files, CreatedAt: c.createdAt.UTC(),
		CanEdit: m.edit(c), CanDelete: m.remove(c),
	}
	if out.Mentions == nil {
		out.Mentions = []uuid.UUID{}
	}
	if out.Attachments == nil {
		out.Attachments = []api.Attachment{}
	}
	if c.editedAt != nil {
		at := c.editedAt.UTC()
		out.EditedAt = &at
	}
	if c.authorID != nil && c.authorName != nil {
		out.Author = &api.CommentAuthor{ID: *c.authorID, Name: *c.authorName}
	}
	return out
}

// List returns a page of a record's comments, newest first, continuing
// after the comment the cursor names.
func (s *Service) List(ctx context.Context, actor auth.Actor, tableID, recordID uuid.UUID, limit int, cursor string) (api.CommentsPage, error) {
	page := api.CommentsPage{Comments: []api.Comment{}}
	if limit < 0 || limit > maxPage {
		return page, kernel.Invalid(fmt.Sprintf("Ask for between 1 and %d comments at once.", maxPage))
	}
	limit = kpage.Limit(limit, defaultPage, maxPage)
	var before *uuid.UUID
	if cursor != "" {
		id, err := kpage.Decode[uuid.UUID](cursor)
		if err != nil {
			return page, err
		}
		before = &id
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := s.openRecord(ctx, tx, actor, tableID, recordID, authz.ActionRead)
		if err != nil {
			return err
		}
		m, err := s.mayIn(ctx, actor, p.table)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, selectRow+`
			WHERE c.table_id = $1 AND c.record_id = $2 AND ($3::uuid IS NULL OR c.id < $3)
			ORDER BY c.id DESC LIMIT $4`, p.table.ID, recordID, before, limit+1)
		if err != nil {
			return fmt.Errorf("comments: list: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanRow(rows)
			if err != nil {
				return fmt.Errorf("comments: list: %w", err)
			}
			if len(page.Comments) == limit {
				page.NextCursor = kpage.Encode(page.Comments[limit-1].ID)
				break
			}
			page.Comments = append(page.Comments, c.toAPI(m))
		}
		return rows.Err()
	})
	return page, err
}

// Create adds a comment to a record and tells whom it concerns.
func (s *Service) Create(ctx context.Context, actor auth.Actor, tableID, recordID uuid.UUID, input api.CommentInput) (api.Comment, error) {
	var out api.Comment
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := s.openRecord(ctx, tx, actor, tableID, recordID, authz.ActionComment)
		if err != nil {
			return err
		}
		body, err := sanitize(input.Body, s.mentionable(ctx, tx, p.table))
		if err != nil {
			return err
		}
		c, err := scanRow(tx.QueryRow(ctx, `
			WITH c AS (
				INSERT INTO deskdb.record_comments
					(workspace_id, table_id, record_id, author_id, body, plain_text, mentions)
				VALUES ($1, $2, $3, $4, $5, $6, $7)
				RETURNING *)`+strings.Replace(selectRow, "deskdb.record_comments c", "c", 1),
			p.table.WorkspaceID, p.table.ID, recordID, actor.UserID, body.html, body.text, nonNil(body.mentions)))
		if err != nil {
			return fmt.Errorf("comments: create: %w", err)
		}
		if err := s.records.Commented(ctx, tx, actor, p.table, recordID); err != nil {
			return err
		}
		if err := s.record(ctx, tx, actor, p.table, c, audit.CommentCreate, map[string]any{"mentions": len(c.mentions)}); err != nil {
			return err
		}
		if err := s.tell(ctx, tx, actor, p, c, c.mentions, true); err != nil {
			return err
		}
		m, err := s.mayIn(ctx, actor, p.table)
		if err != nil {
			return err
		}
		out = c.toAPI(m)
		return announce(ctx, tx, p.table, c, "create")
	})
	return out, err
}

// Update changes the text of a comment. Only its author may. Members it now
// mentions for the first time are notified.
func (s *Service) Update(ctx context.Context, actor auth.Actor, commentID uuid.UUID, input api.CommentInput) (api.Comment, error) {
	var out api.Comment
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, p, err := s.openComment(ctx, tx, actor, commentID, authz.ActionComment, true)
		if err != nil {
			return err
		}
		m, err := s.mayIn(ctx, actor, p.table)
		if err != nil {
			return err
		}
		if !m.edit(c) {
			return kernel.Forbidden("Only its author can change a comment.")
		}
		body, err := sanitize(input.Body, s.mentionable(ctx, tx, p.table))
		if err != nil {
			return err
		}
		var added []uuid.UUID
		for _, id := range body.mentions {
			if !slices.Contains(c.mentions, id) {
				added = append(added, id)
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.record_comments SET body = $2, plain_text = $3, mentions = $4, edited_at = now()
			WHERE id = $1`, c.id, body.html, body.text, nonNil(body.mentions)); err != nil {
			return fmt.Errorf("comments: update: %w", err)
		}
		if c, err = scanRow(tx.QueryRow(ctx, selectRow+` WHERE c.id = $1`, c.id)); err != nil {
			return fmt.Errorf("comments: update: %w", err)
		}
		if err := s.record(ctx, tx, actor, p.table, c, audit.CommentUpdate, map[string]any{"change": "body"}); err != nil {
			return err
		}
		if err := s.tell(ctx, tx, actor, p, c, added, false); err != nil {
			return err
		}
		out = c.toAPI(m)
		return announce(ctx, tx, p.table, c, "update")
	})
	return out, err
}

// Delete removes a comment and its files. Its author may, and so may an
// admin of the base.
func (s *Service) Delete(ctx context.Context, actor auth.Actor, commentID uuid.UUID) error {
	var removed row
	var workspace uuid.UUID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, p, err := s.openComment(ctx, tx, actor, commentID, authz.ActionComment, true)
		if err != nil {
			return err
		}
		m, err := s.mayIn(ctx, actor, p.table)
		if err != nil {
			return err
		}
		if !m.remove(c) {
			return kernel.Forbidden("Only its author or an admin can delete a comment.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.record_comments WHERE id = $1`, c.id); err != nil {
			return fmt.Errorf("comments: delete: %w", err)
		}
		if err := s.record(ctx, tx, actor, p.table, c, audit.CommentDelete, map[string]any{"byAuthor": m.edit(c)}); err != nil {
			return err
		}
		removed, workspace = c, p.table.WorkspaceID
		return announce(ctx, tx, p.table, c, "delete")
	})
	if err != nil {
		return err
	}
	// The files go once nothing refers to them any more.
	s.files.DiscardFiles(ctx, workspace, removed.files)
	return nil
}

// Mentionable lists the members who may be mentioned on a record, those who
// may see it, whose name or e-mail address contains the query.
func (s *Service) Mentionable(ctx context.Context, actor auth.Actor, tableID, recordID uuid.UUID, query string) ([]api.MentionableMember, error) {
	out := []api.MentionableMember{}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := s.openRecord(ctx, tx, actor, tableID, recordID, authz.ActionComment)
		if err != nil {
			return err
		}
		pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.TrimSpace(query)) + "%"
		rows, err := tx.Query(ctx, `
			SELECT u.id, u.name FROM deskdb.memberships m JOIN deskdb.users u ON u.id = m.user_id
			WHERE m.workspace_id = $1 AND (u.name ILIKE $2 OR u.email ILIKE $2)
			ORDER BY lower(u.name), u.id LIMIT 200`, p.table.WorkspaceID, pattern)
		if err != nil {
			return fmt.Errorf("comments: members: %w", err)
		}
		candidates, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (api.MentionableMember, error) {
			var m api.MentionableMember
			return m, r.Scan(&m.ID, &m.Name)
		})
		if err != nil {
			return fmt.Errorf("comments: members: %w", err)
		}
		for _, m := range candidates {
			if len(out) == maxMentionResults {
				break
			}
			v, err := s.tables.Visibility(ctx, tx, m.ID, p.table.ID)
			if err != nil {
				return err
			}
			if v.Table {
				out = append(out, m)
			}
		}
		return nil
	})
	return out, err
}

// mentionable resolves mentions on a table: a member may be mentioned when
// they may see the table. The name is the member's current one.
func (s *Service) mentionable(ctx context.Context, tx pgx.Tx, t tables.Table) mentionNames {
	return func(ids []uuid.UUID) (map[uuid.UUID]string, error) {
		rows, err := tx.Query(ctx, `
			SELECT u.id, u.name FROM deskdb.memberships m JOIN deskdb.users u ON u.id = m.user_id
			WHERE m.workspace_id = $1 AND u.id = ANY($2)`, t.WorkspaceID, ids)
		if err != nil {
			return nil, fmt.Errorf("comments: mentions: %w", err)
		}
		members, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (api.MentionableMember, error) {
			var m api.MentionableMember
			return m, r.Scan(&m.ID, &m.Name)
		})
		if err != nil {
			return nil, fmt.Errorf("comments: mentions: %w", err)
		}
		out := make(map[uuid.UUID]string, len(members))
		for _, m := range members {
			v, err := s.tables.Visibility(ctx, tx, m.ID, t.ID)
			if err != nil {
				return nil, err
			}
			if v.Table {
				out[m.ID] = m.Name
			}
		}
		return out, nil
	}
}

// tell notifies the members a comment newly mentions, and, for a new
// comment, those who took part in the record's discussion before: its
// earlier authors and the members they mentioned. Notify leaves out the
// author and anyone who may not see the record.
func (s *Service) tell(ctx context.Context, tx pgx.Tx, actor auth.Actor, p place, c row, mentioned []uuid.UUID, isNew bool) error {
	target := notifications.Target{
		WorkspaceID: p.table.WorkspaceID, TableID: p.table.ID, RecordID: c.recordID, CommentID: c.id,
	}
	for _, id := range mentioned {
		title, titleFields, err := s.titleFor(ctx, tx, p, id)
		if err != nil {
			return err
		}
		if _, err := s.notifications.Notify(ctx, tx, notifications.Notification{
			Recipient: id, Kind: notifications.KindMention, Actor: actor.UserID,
			Target: target, Title: title, Excerpt: c.text, TitleFields: titleFields,
		}); err != nil {
			return err
		}
	}
	if !isNew {
		return nil
	}
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT who FROM (
			SELECT author_id AS who FROM deskdb.record_comments
			WHERE table_id = $1 AND record_id = $2 AND id <> $3 AND author_id IS NOT NULL
			UNION
			SELECT unnest(mentions) FROM deskdb.record_comments
			WHERE table_id = $1 AND record_id = $2 AND id <> $3
		) f
		WHERE who <> ALL($4) AND who <> $5
		LIMIT $6`, p.table.ID, c.recordID, c.id, nonNil(mentioned), actor.UserID, maxFollowers)
	if err != nil {
		return fmt.Errorf("comments: followers: %w", err)
	}
	followers, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return fmt.Errorf("comments: followers: %w", err)
	}
	for _, id := range followers {
		title, titleFields, err := s.titleFor(ctx, tx, p, id)
		if err != nil {
			return err
		}
		if _, err := s.notifications.Notify(ctx, tx, notifications.Notification{
			Recipient: id, Kind: notifications.KindComment, Actor: actor.UserID,
			Target: target, Title: title, Excerpt: c.text, TitleFields: titleFields,
		}); err != nil {
			return err
		}
	}
	return nil
}

// record writes the audit event of a change to a comment.
func (s *Service) record(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, c row, action audit.Action, details map[string]any) error {
	details["tableId"] = t.ID.String()
	details["recordId"] = c.recordID.String()
	var actorID *uuid.UUID
	if actor.UserID != uuid.Nil {
		actorID = &actor.UserID
	}
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &t.WorkspaceID, ActorID: actorID, Action: action,
		ObjectType: "comment", ObjectID: c.id.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx), Details: details,
	})
}

// announce tells the table's followers that a record's comments changed.
// The event names ids only; clients fetch the comments again, as the member
// they are.
func announce(ctx context.Context, tx pgx.Tx, t tables.Table, c row, change string) error {
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: t.WorkspaceID, Topic: outbox.TopicRecords, Key: t.ID, Name: outbox.EventCommentsChanged,
		Payload: map[string]any{"tableId": t.ID, "recordId": c.recordID, "commentId": c.id, "change": change},
	})
}

// purgeRecord drops the comments of a record purged from the trash. Their
// files stay in the storage, as the files of the record's own fields do.
func purgeRecord(ctx context.Context, tx pgx.Tx, tableID, recordID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.record_comments WHERE table_id = $1 AND record_id = $2`, tableID, recordID); err != nil {
		return fmt.Errorf("comments: purge: %w", err)
	}
	return nil
}

func nonNil(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}
