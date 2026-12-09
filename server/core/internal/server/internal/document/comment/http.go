// Package comment provides HTTP handlers for document comments.
package comment

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	commentCore "github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/notification"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// ErrInvalidResolvedFilter is returned when the resolved query parameter
// is neither "true" nor "false".
var ErrInvalidResolvedFilter = errutil.New(http.StatusBadRequest, "comment.invalid_resolved_filter", "resolved must be true or false")

// Handler holds dependencies required for document comment operations.
type Handler struct {
	log      *slog.Logger
	db       DB
	notifPub notification.Publisher

	comments struct {
		changeCallback func(organizationID string, documentID xid.ID, msg ChangeMessage)
	}
}

// NewHandler creates a new handler instance with the provided logger and database.
func NewHandler(
	log *slog.Logger,
	db DB,
	notifPub notification.Publisher,
) *Handler {
	return &Handler{
		log:      log,
		db:       db,
		notifPub: notifPub,
	}
}

// CreateDocumentComment handles the creation of a new comment on a document.
func (h *Handler) CreateDocumentComment(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var ci commentCore.Input

	if err = httpserver.DecodeJSON(r, &ci); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	branchDoc, err := h.db.FetchDocumentByBranchID(r.Context(), ci.BranchID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// a comment addressed under one document but anchored to another's
	// branch is reachable from the wrong document and cites the wrong one
	// in its notifications.
	if branchDoc.ID != documentID {
		httpserver.RespondError(h.log, w, document.ErrBranchMismatch)
		return
	}

	c, err := commentCore.NewComment(
		ci,
		branchDoc.ID,
		branchDoc.BranchID,
		session.UserID,
		session.ActiveOrganizationID,
	)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	rev, err := tx.InsertDocumentComment(r.Context(), c)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	entry := activity.NewCommentEntry(activity.UserActor(session.UserID), activity.TypeCommentCreated, c, rev)

	if err = tx.InsertDocumentActivityEntries(r.Context(), entry); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if h.comments.changeCallback != nil {
		h.comments.changeCallback(session.ActiveOrganizationID, documentID, ChangeMessage{
			Type:      ChangeTypeCreated,
			CommentID: c.ID,
		})
	}

	// the comment is already committed and announced; a failure from here
	// on can only cost notifications, and answering with an error would
	// have the client post the comment a second time.
	maintainers, err := h.db.FetchDocumentMaintainers(r.Context(), documentID, session.ActiveOrganizationID)
	if err != nil {
		logutil.Critical(h.log, err).Error(
			"cannot fetch maintainers for a new comment notification",
			slog.String("document_id", documentID.String()),
		)

		maintainers = nil
	}

	userIDs := commentCore.Recipients(maintainers, session.UserID)

	if len(userIDs) > 0 {
		h.notifPub.PublishNotifications(
			session.ActiveOrganizationID,
			notification.NewDocumentNewCommentNotification(
				session.UserID,
				documentID,
				c.ID,
				c.AnchorBlockID,
				c.BranchID,
				c.Content.Excerpt(),
			),
			userIDs...,
		)
	}

	httpserver.Respond(
		h.log,
		w,
		c,
		http.StatusCreated,
	)
}

// CreateDocumentCommentReply handles the creation of a new reply to a comment.
func (h *Handler) CreateDocumentCommentReply(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	commentID, err := httpserver.ExtractNamedID(r, "commentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	c, err := h.db.FetchDocumentComment(
		r.Context(),
		commentID,
		documentID,
		session.ActiveOrganizationID,
	)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var ri commentCore.ReplyInput

	if err = httpserver.DecodeJSON(r, &ri); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	reply, err := commentCore.NewReply(
		ri,
		commentID,
		session.UserID,
		session.ActiveOrganizationID,
	)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	rev, err := tx.InsertDocumentCommentReply(r.Context(), reply)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	entry := activity.NewReplyEntry(activity.UserActor(session.UserID), activity.TypeCommentReplied, *c, rev)

	if err = tx.InsertDocumentActivityEntries(r.Context(), entry); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if h.comments.changeCallback != nil {
		h.comments.changeCallback(session.ActiveOrganizationID, documentID, ChangeMessage{
			Type:      ChangeTypeUpdated,
			CommentID: commentID,
		})
	}

	h.notifyViewers(
		r.Context(),
		session.ActiveOrganizationID,
		documentID,
		notification.NewDocumentNewCommentReplyNotification(
			session.UserID,
			documentID,
			c.ID,
			reply.ID,
			c.AnchorBlockID,
			c.BranchID,
			reply.Content.Excerpt(),
		),
		commentCore.Recipients(c.Participants(), session.UserID),
	)

	httpserver.Respond(
		h.log,
		w,
		reply,
		http.StatusCreated,
	)
}

// FetchDocumentComment handles the retrieval of a single comment with its replies.
func (h *Handler) FetchDocumentComment(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	commentID, err := httpserver.ExtractNamedID(r, "commentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	c, err := h.db.FetchDocumentComment(r.Context(), commentID, documentID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(
		h.log,
		w,
		c,
		http.StatusOK,
	)
}

// FetchDocumentComments handles the retrieval of the comments of a document
// branch. Requires a "branchId" query parameter to identify which branch's
// comments to return; the optional "resolved" parameter selects resolved
// comments instead of the open ones returned by default.
func (h *Handler) FetchDocumentComments(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	branchID, err := httpserver.ExtractQueryID(r, "branchId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var resolved bool

	switch r.URL.Query().Get("resolved") {
	case "", "false":
	case "true":
		resolved = true
	default:
		httpserver.RespondError(h.log, w, ErrInvalidResolvedFilter)
		return
	}

	branchDoc, err := h.db.FetchDocumentByBranchID(r.Context(), branchID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if branchDoc.ID != documentID {
		httpserver.RespondError(h.log, w, document.ErrBranchMismatch)
		return
	}

	comments, err := h.db.FetchDocumentCommentsByBranchID(r.Context(), branchID, session.ActiveOrganizationID, resolved)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(
		h.log,
		w,
		comments,
		http.StatusOK,
	)
}

// UpdateDocumentComment handles the update of a comment's content.
func (h *Handler) UpdateDocumentComment(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	commentID, err := httpserver.ExtractNamedID(r, "commentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	c, err := h.db.FetchDocumentComment(r.Context(), commentID, documentID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if !c.UserID.Valid || c.UserID.String != session.UserID {
		httpserver.RespondError(h.log, w, httpserver.ErrNotPermitted)
		return
	}

	var ui commentCore.Input

	if err = httpserver.DecodeJSON(r, &ui); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	nc, err := c.ApplyUpdate(ui)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	rev, err := tx.UpdateDocumentComment(r.Context(), nc)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	entry := activity.NewCommentEntry(activity.UserActor(session.UserID), activity.TypeCommentEdited, nc, rev)

	if err = tx.InsertDocumentActivityEntries(r.Context(), entry); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if h.comments.changeCallback != nil {
		h.comments.changeCallback(session.ActiveOrganizationID, documentID, ChangeMessage{
			Type:      ChangeTypeUpdated,
			CommentID: commentID,
		})
	}

	httpserver.Respond(
		h.log,
		w,
		nc,
		http.StatusOK,
	)
}

// UpdateDocumentCommentReply handles the update of a reply's content.
func (h *Handler) UpdateDocumentCommentReply(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	commentID, err := httpserver.ExtractNamedID(r, "commentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	replyID, err := httpserver.ExtractNamedID(r, "replyId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the reply is scoped to its comment only, and the change event is
	// published under the path document id; the document-scoped comment
	// fetch rejects a comment anchored to another document with a
	// not-found.
	c, err := h.db.FetchDocumentComment(r.Context(), commentID, documentID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	reply, err := h.db.FetchDocumentCommentReply(
		r.Context(),
		replyID,
		commentID,
		session.ActiveOrganizationID,
	)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if !reply.UserID.Valid || reply.UserID.String != session.UserID {
		httpserver.RespondError(h.log, w, httpserver.ErrNotPermitted)
		return
	}

	var ui commentCore.ReplyInput

	if err = httpserver.DecodeJSON(r, &ui); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	nr, err := reply.ApplyUpdate(ui)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	rev, err := tx.UpdateDocumentCommentReply(r.Context(), nr)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	entry := activity.NewReplyEntry(activity.UserActor(session.UserID), activity.TypeCommentReplyEdited, *c, rev)

	if err = tx.InsertDocumentActivityEntries(r.Context(), entry); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if h.comments.changeCallback != nil {
		h.comments.changeCallback(session.ActiveOrganizationID, documentID, ChangeMessage{
			Type:      ChangeTypeUpdated,
			CommentID: commentID,
		})
	}

	httpserver.Respond(
		h.log,
		w,
		nr,
		http.StatusOK,
	)
}

// UpdateDocumentCommentStatus handles marking a comment as resolved or
// unresolved.
func (h *Handler) UpdateDocumentCommentStatus(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	commentID, err := httpserver.ExtractNamedID(r, "commentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	c, err := h.db.FetchDocumentComment(r.Context(), commentID, documentID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var si commentCore.StatusInput

	if err = httpserver.DecodeJSON(r, &si); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = si.Validate(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if c.Resolved == si.Resolved.Bool {
		httpserver.Respond(
			h.log,
			w,
			c,
			http.StatusOK,
		)

		return
	}

	var nc commentCore.Comment

	if si.Resolved.Bool {
		nc = c.Resolve(session.UserID)
	} else {
		nc = c.Unresolve()
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	changed, err := tx.UpdateDocumentCommentStatus(r.Context(), nc)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// a concurrent request already set the status, so this one records and
	// announces nothing, and answers with the status that request stored.
	if !changed {
		stored, ferr := tx.FetchDocumentComment(r.Context(), commentID, documentID, session.ActiveOrganizationID)
		if ferr != nil {
			httpserver.RespondError(h.log, w, ferr)
			return
		}

		httpserver.Respond(
			h.log,
			w,
			stored,
			http.StatusOK,
		)

		return
	}

	rev, err := tx.FetchNewestDocumentCommentRevision(r.Context(), nc.ID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tp := activity.TypeCommentReopened
	if nc.Resolved {
		tp = activity.TypeCommentResolved
	}

	entry := activity.NewCommentEntry(activity.UserActor(session.UserID), tp, nc, rev)

	if err = tx.InsertDocumentActivityEntries(r.Context(), entry); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if h.comments.changeCallback != nil {
		h.comments.changeCallback(session.ActiveOrganizationID, documentID, ChangeMessage{
			Type:      ChangeTypeUpdated,
			CommentID: commentID,
		})
	}

	if nc.Resolved {
		h.notifyViewers(
			r.Context(),
			session.ActiveOrganizationID,
			documentID,
			notification.NewDocumentCommentResolvedNotification(
				session.UserID,
				documentID,
				nc.ID,
				nc.AnchorBlockID,
				nc.BranchID,
				nc.Excerpt(),
			),
			commentCore.Recipients(nc.Participants(), session.UserID),
		)
	}

	httpserver.Respond(
		h.log,
		w,
		nc,
		http.StatusOK,
	)
}

// DeleteDocumentComment handles the deletion of a comment. The comment is
// soft-deleted and loses its text. A thread with live replies stays
// listed, with the deleted comment on top.
func (h *Handler) DeleteDocumentComment(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	commentID, err := httpserver.ExtractNamedID(r, "commentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	c, err := tx.FetchDocumentComment(r.Context(), commentID, documentID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if !c.UserID.Valid || c.UserID.String != session.UserID {
		httpserver.RespondError(h.log, w, httpserver.ErrNotPermitted)
		return
	}

	// a deleted comment is still found while a live reply keeps its
	// thread open.
	if c.DeletedAt.Valid {
		httpserver.RespondError(h.log, w, commentCore.ErrDeleted)
		return
	}

	if err = tx.DeleteDocumentComment(r.Context(), commentID, documentID, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	rev, err := tx.FetchNewestDocumentCommentRevision(r.Context(), commentID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	entry := activity.NewCommentEntry(activity.UserActor(session.UserID), activity.TypeCommentDeleted, *c, rev)

	if err = tx.InsertDocumentActivityEntries(r.Context(), entry); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	cct := ChangeTypeDeleted
	if len(c.Replies) > 0 {
		cct = ChangeTypeUpdated
	}

	if h.comments.changeCallback != nil {
		h.comments.changeCallback(session.ActiveOrganizationID, documentID, ChangeMessage{
			Type:      cct,
			CommentID: commentID,
		})
	}

	httpserver.Respond(
		h.log,
		w,
		nil,
		http.StatusNoContent,
	)
}

// DeleteDocumentCommentReply handles the deletion of a reply.
func (h *Handler) DeleteDocumentCommentReply(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	commentID, err := httpserver.ExtractNamedID(r, "commentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	replyID, err := httpserver.ExtractNamedID(r, "replyId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the reply is scoped to its comment only, and the change event is
	// published under the path document id; the document-scoped comment
	// fetch rejects a comment anchored to another document with a
	// not-found.
	c, err := h.db.FetchDocumentComment(r.Context(), commentID, documentID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	reply, err := h.db.FetchDocumentCommentReply(r.Context(), replyID, commentID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if !reply.UserID.Valid || reply.UserID.String != session.UserID {
		httpserver.RespondError(h.log, w, httpserver.ErrNotPermitted)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	if err = tx.DeleteDocumentCommentReply(r.Context(), replyID, commentID, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	rev, err := tx.FetchNewestDocumentCommentReplyRevision(r.Context(), replyID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	entry := activity.NewReplyEntry(activity.UserActor(session.UserID), activity.TypeCommentReplyDeleted, *c, rev)

	if err = tx.InsertDocumentActivityEntries(r.Context(), entry); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// a deleted comment stays listed only while it has a live reply, so
	// deleting its last one closes the thread.
	cct := ChangeTypeUpdated
	if c.DeletedAt.Valid && len(c.Replies) == 1 {
		cct = ChangeTypeDeleted
	}

	if h.comments.changeCallback != nil {
		h.comments.changeCallback(session.ActiveOrganizationID, documentID, ChangeMessage{
			Type:      cct,
			CommentID: commentID,
		})
	}

	httpserver.Respond(
		h.log,
		w,
		reply,
		http.StatusOK,
	)
}

// notifyViewers sends the notification to the users who can still see the
// document. A participant may have lost access since they commented. The
// comment is already stored, so a failed lookup only skips the
// notification.
func (h *Handler) notifyViewers(
	ctx context.Context,
	organizationID string,
	documentID xid.ID,
	n notification.Core,
	userIDs []string,
) {
	rules, err := h.db.FetchDocumentRules(ctx, documentID, organizationID)
	if err != nil {
		logutil.Critical(h.log, err).Error("cannot fetch the rules of a commented document")
		return
	}

	viewers := make([]string, 0, len(userIDs))

	for _, userID := range userIDs {
		var caller access.Caller

		caller, err = auth.FetchCaller(ctx, h.db, userID, organizationID)
		if err != nil {
			// a participant who left the organization sees nothing.
			if errors.Is(err, org.ErrForbidden) {
				continue
			}

			logutil.Critical(h.log, err).Error("cannot fetch a comment participant")

			return
		}

		if rules.AllowsView(caller) == nil {
			viewers = append(viewers, userID)
		}
	}

	h.notifPub.PublishNotifications(organizationID, n, viewers...)
}

// DB is an interface that combines sqlutil.DB and DBAgent.
//
//go:generate ../../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	sqlutil.DB
	DBAgent
	auth.CallerDB

	// FetchDocumentRules should retrieve the access rules a document
	// follows.
	FetchDocumentRules(ctx context.Context, documentID xid.ID, organizationID string) (access.Rules, error)
}

// Tx is an interface that combines sqlutil.Tx and DBAgent.
//
//go:generate ../../../../../scripts/codegen/mock -t internal Tx tx
type Tx interface {
	sqlutil.Tx
	DBAgent
}

// DBAgent is an interface that handles communication with the document comments database.
type DBAgent interface {
	CommentsDBAgent

	// FetchDocumentMaintainers should fetch the document maintainers.
	FetchDocumentMaintainers(ctx context.Context, documentID xid.ID, organizationID string) ([]string, error)

	// InsertDocumentActivityEntries should insert the activity entries.
	InsertDocumentActivityEntries(ctx context.Context, entries ...activity.Entry) error
}

// CommentsDBAgent is an interface that handles communication with the document comments database.
type CommentsDBAgent interface {
	RepliesDBAgent

	// FetchDocumentByBranchID should fetch the document joined against the branch identified by branchID.
	FetchDocumentByBranchID(ctx context.Context, branchID xid.ID, organizationID string) (*document.Document, error)

	// InsertDocumentComment should insert a new comment and return the
	// revision of its text.
	InsertDocumentComment(ctx context.Context, c commentCore.Comment) (commentCore.Revision, error)

	// FetchDocumentComment should fetch a comment by its ID along with all its replies.
	FetchDocumentComment(ctx context.Context, id, documentID xid.ID, organizationID string) (*commentCore.Comment, error)

	// FetchDocumentCommentsByBranchID should fetch the comments of a branch in
	// the given resolved state with their replies.
	FetchDocumentCommentsByBranchID(ctx context.Context, branchID xid.ID, organizationID string, resolved bool) ([]commentCore.Comment, error)

	// UpdateDocumentComment should update an existing comment and return
	// the revision of its text.
	UpdateDocumentComment(ctx context.Context, c commentCore.Comment) (commentCore.Revision, error)

	// FetchNewestDocumentCommentRevision should fetch the newest revision
	// of the comment's text.
	FetchNewestDocumentCommentRevision(ctx context.Context, commentID xid.ID, organizationID string) (commentCore.Revision, error)

	// UpdateDocumentCommentStatus should update whether a comment is
	// resolved and report whether the status changed.
	UpdateDocumentCommentStatus(ctx context.Context, c commentCore.Comment) (bool, error)

	// DeleteDocumentComment should soft-delete a comment.
	DeleteDocumentComment(ctx context.Context, id, documentID xid.ID, organizationID string) error

	// DeleteDocumentCommentsByBranchID should soft-delete all comments for
	// a branch.
	DeleteDocumentCommentsByBranchID(ctx context.Context, branchID xid.ID, organizationID string) error
}

// RepliesDBAgent is an interface that handles communication with the
// document comment replies database.
type RepliesDBAgent interface {
	// InsertDocumentCommentReply should insert a new reply to a comment
	// and return the revision of its text.
	InsertDocumentCommentReply(ctx context.Context, r commentCore.Reply) (commentCore.ReplyRevision, error)

	// FetchDocumentCommentReply should fetch a reply by its ID.
	FetchDocumentCommentReply(ctx context.Context, id, commentID xid.ID, organizationID string) (*commentCore.Reply, error)

	// UpdateDocumentCommentReply should update an existing reply and
	// return the revision of its text.
	UpdateDocumentCommentReply(ctx context.Context, r commentCore.Reply) (commentCore.ReplyRevision, error)

	// FetchNewestDocumentCommentReplyRevision should fetch the newest
	// revision of the reply's text.
	FetchNewestDocumentCommentReplyRevision(ctx context.Context, replyID xid.ID, organizationID string) (commentCore.ReplyRevision, error)

	// DeleteDocumentCommentReply should soft-delete a reply.
	DeleteDocumentCommentReply(ctx context.Context, id, commentID xid.ID, organizationID string) error
}
