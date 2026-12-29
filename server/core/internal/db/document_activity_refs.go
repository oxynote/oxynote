package db

import (
	"context"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/document/history"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/rs/xid"
)

// loadDocumentActivityContentDiffs replaces the saved data of content edits
// with the versions around them that are still kept.
func (a *agent) loadDocumentActivityContentDiffs(ctx context.Context, entries []activity.Entry, organizationID string) error {
	var ids []string

	for _, e := range entries {
		if d, ok := e.Data.(*activity.ContentEdited); ok {
			ids = append(ids, d.FirstVersionID.String(), d.LastVersionID.String())
		}
	}

	if len(ids) == 0 {
		return nil
	}

	prevs, err := a.fetchDocumentBranchHistoryPredecessors(ctx, ids, organizationID)
	if err != nil {
		return err
	}

	for i, e := range entries {
		d, ok := e.Data.(*activity.ContentEdited)
		if !ok {
			continue
		}

		before := prevs[d.FirstVersionID.String()]
		_, kept := prevs[d.LastVersionID.String()]

		diff := &activity.ContentDiff{}

		if before.Valid && kept {
			diff.Snapshots = null.ValueFrom(history.Range{
				Before: before.String,
				After:  d.LastVersionID.String(),
			})
		}

		entries[i].Data = diff
	}

	return nil
}

// loadDocumentActivityRefs sets what the entries of a page point at, as it is
// now.
func (a *agent) loadDocumentActivityRefs(
	ctx context.Context,
	refs activity.Refs,
	documentID xid.ID,
	organizationID string,
) error {
	if err := a.loadActivityDocuments(ctx, refs.Documents, organizationID); err != nil {
		return err
	}

	if err := a.loadActivityBranches(ctx, refs.Branches, documentID, organizationID); err != nil {
		return err
	}

	if err := a.loadActivityTags(ctx, refs.Tags, organizationID); err != nil {
		return err
	}

	if err := a.loadActivityTeams(ctx, refs.Teams, organizationID); err != nil {
		return err
	}

	return a.loadActivityComments(ctx, refs.Comments, refs.Threads, organizationID)
}

// loadActivityDocuments sets the name each document has on its default
// branch. A deleted document is set to null.
func (a *agent) loadActivityDocuments(ctx context.Context, refs []*null.Value[activity.DocumentRef], organizationID string) error {
	if len(refs) == 0 {
		return nil
	}

	ids := make([]xid.ID, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.V.ID)
	}

	q, args := a.builder.Select("fk_document_id", "document_name").
		From("document_branches").
		Where(sq.Eq{
			"fk_document_id":     ids,
			"fk_organization_id": organizationID,
			`"default"`:          true,
		}).
		MustSql()

	names, err := a.fetchStringMap(ctx, q, args)
	if err != nil {
		return err
	}

	for _, ref := range refs {
		name, ok := names[ref.V.ID.String()]
		if !ok {
			*ref = null.Value[activity.DocumentRef]{}
			continue
		}

		ref.V.Name = name.String
	}

	return nil
}

// loadActivityBranches sets the name of each branch of the document. A
// deleted branch gets the name its last entry holds.
func (a *agent) loadActivityBranches(
	ctx context.Context,
	refs []*activity.BranchRef,
	documentID xid.ID,
	organizationID string,
) error {
	if len(refs) == 0 {
		return nil
	}

	ids := make([]xid.ID, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.ID)
	}

	deleted, deletedArgs := sq.Select("fk_branch_id", "data ->> 'name'").
		From("document_activity_entries").
		Where(sq.Eq{
			"fk_document_id":     documentID,
			"fk_organization_id": organizationID,
			"fk_branch_id":       ids,
			"category":           activity.CategoryBranch,
			"type":               activity.TypeBranchDeleted,
		}).
		MustSql()

	q, args := a.builder.Select("id", "branch_name").
		From("document_branches").
		Where(sq.Eq{
			"id":                 ids,
			"fk_organization_id": organizationID,
		}).
		Suffix("UNION ALL "+deleted, deletedArgs...).
		MustSql()

	names, err := a.fetchStringMap(ctx, q, args)
	if err != nil {
		return err
	}

	for _, ref := range refs {
		ref.Name = names[ref.ID.String()].String
	}

	return nil
}

// loadActivityTags sets the name and color of each tag. A deleted tag keeps
// the saved ones.
func (a *agent) loadActivityTags(ctx context.Context, refs []*activity.TagRef, organizationID string) error {
	if len(refs) == 0 {
		return nil
	}

	ids := make([]xid.ID, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.ID)
	}

	q, args := a.selectTag(a.builder.Select(), organizationID).
		Where(sq.Eq{"tags.id": ids}).
		MustSql()

	var tags []tag.Tag

	if err := sqlx.SelectContext(ctx, a.sql, &tags, q, args...); err != nil {
		return err
	}

	byID := make(map[xid.ID]tag.Tag, len(tags))
	for _, t := range tags {
		byID[t.ID] = t
	}

	for _, ref := range refs {
		if t, ok := byID[ref.ID]; ok {
			ref.Name = t.TagName
			ref.Color = t.Color
		}
	}

	return nil
}

// loadActivityTeams sets the name of each team. A deleted team keeps the
// saved one.
func (a *agent) loadActivityTeams(ctx context.Context, refs []*activity.SubjectRef, organizationID string) error {
	if len(refs) == 0 {
		return nil
	}

	ids := make([]string, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.ID)
	}

	q, args := a.builder.Select("id", "name").
		From("access_groups").
		Where(sq.Eq{
			"id":                 ids,
			"fk_organization_id": organizationID,
		}).
		MustSql()

	names, err := a.fetchStringMap(ctx, q, args)
	if err != nil {
		return err
	}

	for _, ref := range refs {
		if name, ok := names[ref.ID]; ok {
			ref.Name = name
		}
	}

	return nil
}

// loadActivityComments sets the author and the anchor of each comment, and
// the thread of each new one.
func (a *agent) loadActivityComments(
	ctx context.Context,
	refs []*activity.CommentRef,
	threads []*activity.CommentCreated,
	organizationID string,
) error {
	if len(refs) == 0 {
		return nil
	}

	ids := make([]xid.ID, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.ID)
	}

	comments, err := a.fetchDocumentCommentsByIDs(ctx, ids, organizationID)
	if err != nil {
		return err
	}

	for _, ref := range refs {
		ref.AuthorID = comments[ref.ID].UserID
		ref.Anchor = comments[ref.ID].Anchor
	}

	for _, th := range threads {
		if c, ok := comments[th.Comment.ID]; ok {
			th.Thread = &c
		}
	}

	return nil
}

// fetchDocumentCommentsByIDs retrieves the comments with the given ids and
// all their replies, deleted ones included.
func (a *agent) fetchDocumentCommentsByIDs(ctx context.Context, ids []xid.ID, organizationID string) (map[xid.ID]comment.Comment, error) {
	q, args := a.selectDocumentComment(a.builder.Select()).
		Where(sq.Eq{
			"document_comments.id":                 ids,
			"document_comments.fk_organization_id": organizationID,
		}).
		MustSql()

	var comments []comment.Comment

	if err := sqlx.SelectContext(ctx, a.sql, &comments, q, args...); err != nil {
		return nil, err
	}

	q, args = a.selectDocumentCommentReply(a.builder.Select()).
		Where(sq.Eq{
			"document_comment_replies.fk_document_comment_id": ids,
			"document_comment_replies.fk_organization_id":     organizationID,
		}).
		OrderBy("document_comment_replies.created_at", "document_comment_replies.id").
		MustSql()

	var replies []comment.Reply

	if err := sqlx.SelectContext(ctx, a.sql, &replies, q, args...); err != nil {
		return nil, err
	}

	byID := make(map[xid.ID]comment.Comment, len(comments))

	for _, c := range comments {
		c.Replies = []comment.Reply{}
		byID[c.ID] = c
	}

	for _, r := range replies {
		c := byID[r.CommentID]
		c.Replies = append(c.Replies, r)
		byID[r.CommentID] = c
	}

	return byID, nil
}
