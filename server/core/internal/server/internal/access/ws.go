package access

import (
	"context"
	"log/slog"
	"slices"

	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/oxynote/wetsocks/wsserver"
	"github.com/rs/xid"
)

// BindDocumentAccessChange binds a document access change event to the
// given topic.
func (h *Handler) BindDocumentAccessChange(tpc wsserver.Topic) {
	h.documentAccess.changeCallback = func(ctx context.Context, organizationID string, documentID xid.ID) {
		tpc.PublishMany(ctx, struct{}{}, auth.FilterDocumentViewer(ctx, h.log, h.db, organizationID, documentID))
	}
}

// AnnounceDocumentAccessChange drops the connections to a document and to
// every document that inherits its rules, so each one learns its new role,
// and tells their clients. It runs after the change has committed, so a
// failure is only logged, and a client that leaves does not stop it.
func (h *Handler) AnnounceDocumentAccessChange(ctx context.Context, organizationID string, documentID xid.ID) {
	ctx = context.WithoutCancel(ctx)

	ids, err := h.db.FetchInheritingDocumentIDs(ctx, documentID, organizationID)
	if err != nil {
		logutil.Critical(h.log, err).Error("cannot fetch the documents whose access changed")
		return
	}

	if err = h.realtime.ResetConnections(ctx, ids, nil); err != nil {
		logutil.Critical(h.log, err).Error("cannot reset document connections")
	}

	h.publishDocumentAccessChange(ctx, organizationID, ids)
}

// NotifyDocumentAccessChange tells the clients of each document, and of
// every document that inherits its rules, that its access changed. It
// runs after the change has committed, so a failure is only logged, and
// a client that leaves does not stop it.
func (h *Handler) NotifyDocumentAccessChange(ctx context.Context, organizationID string, documentIDs ...xid.ID) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), httpserver.WSPublishTimeout)
	defer cancel()

	var ids []xid.ID

	for _, id := range documentIDs {
		inheriting, err := h.db.FetchInheritingDocumentIDs(ctx, id, organizationID)
		if err != nil {
			h.log.Error(
				"cannot fetch the documents whose access changed",
				slog.String("document_id", id.String()),
				slog.String("error", err.Error()),
			)

			continue
		}

		ids = append(ids, inheriting...)
	}

	slices.SortFunc(ids, xid.ID.Compare)
	h.publishDocumentAccessChange(ctx, organizationID, slices.Compact(ids))
}

// publishDocumentAccessChange tells the clients of each document that its
// access changed.
func (h *Handler) publishDocumentAccessChange(ctx context.Context, organizationID string, documentIDs []xid.ID) {
	if h.documentAccess.changeCallback == nil {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, httpserver.WSPublishTimeout)
	defer cancel()

	for _, id := range documentIDs {
		h.documentAccess.changeCallback(ctx, organizationID, id)
	}
}

// BindOrgAccessChange binds an organization access change event to the
// given topic.
func (h *Handler) BindOrgAccessChange(tpc wsserver.Topic) {
	h.orgAccess.changeCallback = func(organizationID string) {
		ctx, cancel := context.WithTimeout(context.Background(), httpserver.WSPublishTimeout)
		defer cancel()

		// the payload is empty, because each member holds different roles
		// and refetches their own.
		tpc.PublishMany(ctx, struct{}{}, auth.FilterOrganization(organizationID))
	}
}

// notifyOrgAccessChange tells every client in the organization that its
// access to any document may have changed.
func (h *Handler) notifyOrgAccessChange(organizationID string) {
	if h.orgAccess.changeCallback == nil {
		return
	}

	h.orgAccess.changeCallback(organizationID)
}
