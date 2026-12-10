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

// BindMaintainersChange binds a maintainers change event to the given
// topic.
func (h *Handler) BindMaintainersChange(tpc wsserver.Topic) {
	h.maintainers.changeCallback = func(ctx context.Context, organizationID string, documentID xid.ID) {
		tpc.PublishMany(ctx, struct{}{}, auth.FilterDocumentViewer(ctx, h.log, h.access, organizationID, documentID))
	}
}

// NotifyMaintainersChange tells the clients of each document, and of
// every document that inherits its rules, that its maintainers changed.
// It runs after the change has committed, so a failure is only logged,
// and a client that leaves does not stop it.
func (h *Handler) NotifyMaintainersChange(ctx context.Context, organizationID string, documentIDs ...xid.ID) {
	if h.maintainers.changeCallback == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), httpserver.WSPublishTimeout)
	defer cancel()

	var ids []xid.ID

	for _, id := range documentIDs {
		inheriting, err := h.db.FetchInheritingDocumentIDs(ctx, id, organizationID)
		if err != nil {
			h.log.Error(
				"cannot fetch the documents whose maintainers changed",
				slog.String("document_id", id.String()),
				slog.String("error", err.Error()),
			)

			continue
		}

		ids = append(ids, inheriting...)
	}

	slices.SortFunc(ids, xid.ID.Compare)

	for _, id := range slices.Compact(ids) {
		h.maintainers.changeCallback(ctx, organizationID, id)
	}
}
