package api

import (
	"time"

	"github.com/google/uuid"
)

// Comment is one comment on a record (docs/COMMENTS.md).
type Comment struct {
	ID       uuid.UUID `json:"id"`
	TableID  uuid.UUID `json:"tableId"`
	RecordID uuid.UUID `json:"recordId"`
	// Author is absent once the author's account is deleted.
	Author *CommentAuthor `json:"author,omitempty"`
	// Body is the comment as sanitised HTML: paragraphs, line breaks, bold,
	// italic, underline, strike, code, code blocks, quotes, lists, links and
	// mentions (<span data-type="mention" data-id="user id">@Name</span>).
	// Clients sanitise it again before showing it.
	Body string `json:"body"`
	// Mentions are the members the body mentions.
	Mentions    []uuid.UUID  `json:"mentions"`
	Attachments []Attachment `json:"attachments"`
	CreatedAt   time.Time    `json:"createdAt"`
	// EditedAt is set once the comment was changed after it was written.
	EditedAt *time.Time `json:"editedAt,omitempty"`
	// CanEdit and CanDelete say what the caller may do with the comment: its
	// author may edit and delete it, an admin of the base may delete it.
	CanEdit   bool `json:"canEdit"`
	CanDelete bool `json:"canDelete"`
}

// CommentAuthor names who wrote a comment.
type CommentAuthor struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// CommentsPage is a page of a record's comments, newest first.
type CommentsPage struct {
	Comments []Comment `json:"comments"`
	// NextCursor continues with older comments. It is absent on the last page.
	NextCursor string `json:"nextCursor,omitempty"`
}

// CommentInput is the text of a new or changed comment.
type CommentInput struct {
	Body string `json:"body" minLength:"1" maxLength:"20000" doc:"The comment as HTML. The server keeps only the elements listed for Comment.body, and keeps a mention only of a member who may see the record; any other mention becomes plain text."`
}

// MentionableMember is a member who may be mentioned in a record's comments:
// one who may see the record.
type MentionableMember struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// CommentAttachmentTicket is a short-lived URL that downloads a comment's
// file.
type CommentAttachmentTicket struct {
	URL string `json:"url"`
}
