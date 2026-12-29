package db

import (
	"context"

	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
)

// recordDocumentCommentRevision stores the revision of a comment's text.
func (a *agent) recordDocumentCommentRevision(ctx context.Context, tx *sqlx.Tx, rev comment.Revision) error {
	q, args := a.builder.Insert("document_comment_revisions").
		SetMap(map[string]any{
			"id":                     rev.ID,
			"fk_organization_id":     rev.OrganizationID,
			"fk_document_comment_id": rev.CommentID,
			"content":                rev.Content,
			"fk_user_id":             rev.UserID,
			"created_at":             rev.CreatedAt,
		}).MustSql()

	_, err := tx.ExecContext(ctx, q, args...)

	return err
}
