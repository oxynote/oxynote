package document

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/wetsocks/wsserver"
	"github.com/rs/xid"
)

// BindTreeChange binds a tree change event to the given topic.
func (h *Handler) BindTreeChange(tpc wsserver.Topic) {
	h.tree.changeCallback = func(organizationID string) {
		ctx, cancel := context.WithTimeout(context.Background(), httpserver.WSPublishTimeout)
		defer cancel()

		// the payload is empty, because each member is shown a different
		// tree and refetches their own.
		tpc.PublishMany(ctx, struct{}{}, auth.FilterOrganization(organizationID))
	}
}

// NotifyTreeChange publishes a tree-change event to all WebSocket
// subscribers in the org. Safe to call before BindTreeChange has been
// invoked — no subscribers means it's a no-op.
func (h *Handler) NotifyTreeChange(organizationID string) {
	if h.tree.changeCallback == nil {
		return
	}

	h.tree.changeCallback(organizationID)
}

// BranchMetadata represents the metadata of a document branch published over WebSocket.
type BranchMetadata struct {
	// BranchID is the unique identifier of the branch.
	BranchID xid.ID `json:"branchId"`

	// DocumentName is the display name of the document on this branch.
	DocumentName string `json:"documentName"`

	// Protected indicates whether the branch is protected.
	Protected bool `json:"protected"`

	// CreatedAt is the timestamp when the branch was created.
	CreatedAt time.Time `json:"createdAt"`

	// CreatedBy is the identifier of the user who created the branch.
	CreatedBy null.String `json:"createdBy"`

	// UpdatedAt is the timestamp when the branch was last updated.
	UpdatedAt time.Time `json:"updatedAt"`

	// LastUpdatedBy is the identifier of the user who last updated the branch.
	LastUpdatedBy null.String `json:"lastUpdatedBy"`
}

// BindReviewersChange binds a reviewers change event to the given topic.
func (h *Handler) BindReviewersChange(tpc wsserver.Topic) {
	h.reviewers.changeCallback = h.publishDocumentChange(tpc)
}

// BindBranchesChange binds a change of a document's branch list to the given
// topic.
func (h *Handler) BindBranchesChange(tpc wsserver.Topic) {
	h.branches.changeCallback = h.publishDocumentChange(tpc)
}

// notifyBranchesChange tells the watchers of a document that its branch list
// changed.
func (h *Handler) notifyBranchesChange(organizationID string, documentID xid.ID) {
	if h.branches.changeCallback == nil {
		return
	}

	h.branches.changeCallback(organizationID, documentID)
}

// publishDocumentChange builds the callback that announces a bare change of
// a document to its watchers.
func (h *Handler) publishDocumentChange(tpc wsserver.Topic) func(organizationID string, documentID xid.ID) {
	return func(organizationID string, documentID xid.ID) {
		ctx, cancel := context.WithTimeout(context.Background(), httpserver.WSPublishTimeout)
		defer cancel()

		tpc.PublishMany(ctx, struct{}{}, auth.FilterDocumentViewer(ctx, h.log, h.db, organizationID, documentID))
	}
}

// BindMetadataChange binds a metadata change event to the given topic.
func (h *Handler) BindMetadataChange(tpc wsserver.Topic) {
	// We sync initial state on subscription.
	tpc.OnSub(func(ctx context.Context) {
		session, err := auth.ExtractSessionFromContext(ctx)
		if err != nil {
			return
		}

		documentID, err := xid.FromString(wsserver.TopicParamFromContext(ctx, "documentId"))
		if err != nil {
			return
		}

		role, err := access.FetchDocumentRole(ctx, h.db, session.UserID, session.ActiveOrganizationID, documentID)
		if err != nil {
			// a member who has left the organization, or a document that
			// is gone, is not an error.
			if !errors.Is(err, org.ErrForbidden) && !errutil.IsNotFound(err) {
				h.log.Error("cannot fetch document role", slog.String("error", err.Error()))
			}

			return
		}

		// a hidden document's branch names stay unknown to the subscriber.
		if role.Allows(access.RoleViewer) != nil {
			return
		}

		branches, err := h.db.FetchDocumentBranches(ctx, documentID, session.ActiveOrganizationID)
		if err != nil {
			h.log.With("error", err).
				Error("fetching document branches for metadata WS subscription")

			return
		}

		for _, branch := range branches {
			doc, err := h.db.FetchDocumentByBranchID(ctx, branch.BranchID, session.ActiveOrganizationID)
			if err != nil {
				h.log.With("error", err).
					Error("fetching document branch for metadata WS subscription")

				continue
			}

			tpc.PublishOne(ctx, branchMetadataFrom(*doc))
		}
	})

	h.metadata.changeCallback = func(organizationID string, doc documentCore.Document) {
		pubCtx, pubCancel := context.WithTimeout(context.Background(), httpserver.WSPublishTimeout)
		defer pubCancel()

		tpc.PublishMany(
			pubCtx,
			branchMetadataFrom(doc),
			auth.FilterDocumentViewer(pubCtx, h.log, h.db, organizationID, doc.ID),
		)
	}
}

// branchMetadataFrom builds a BranchMetadata from a document.
func branchMetadataFrom(doc documentCore.Document) BranchMetadata {
	return BranchMetadata{
		BranchID:      doc.BranchID,
		DocumentName:  doc.DocumentName,
		Protected:     doc.Protected,
		CreatedAt:     doc.CreatedAt,
		CreatedBy:     doc.CreatedBy,
		UpdatedAt:     doc.UpdatedAt,
		LastUpdatedBy: doc.LastUpdatedBy,
	}
}
