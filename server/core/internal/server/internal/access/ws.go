package access

import (
	"context"
	"log/slog"
	"slices"

	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/wetsocks/wsserver"
	"github.com/rs/xid"
)

// BindDocumentAccessChange binds a document access change event to the
// given topic.
func (h *Handler) BindDocumentAccessChange(tpc wsserver.Topic) {
	h.documentAccess.changeCallback = func(ctx context.Context, organizationID string, documentID xid.ID) {
		tpc.PublishMany(ctx, struct{}{}, auth.FilterDocumentViewer(ctx, h.log, h.access, organizationID, documentID))
	}
}

// NotifyDocumentAccessChange tells the clients of each document, and of
// every document that inherits its rules, that its access changed. It
// runs after the change has committed, so a failure is only logged, and
// a client that leaves does not stop it.
func (h *Handler) NotifyDocumentAccessChange(ctx context.Context, organizationID string, documentIDs ...xid.ID) {
	if h.documentAccess.changeCallback == nil {
		return
	}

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

	for _, id := range slices.Compact(ids) {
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
