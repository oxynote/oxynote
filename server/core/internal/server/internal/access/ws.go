package access

import (
	"context"

	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/wetsocks/wsserver"
	"github.com/rs/xid"
)

// BindMaintainersChange binds a maintainers change event to the given
// topic. It fires when a document's own rules change. The documents that
// inherit them are not announced.
func (h *Handler) BindMaintainersChange(tpc wsserver.Topic) {
	h.maintainers.changeCallback = func(organizationID string, documentID xid.ID) {
		ctx, cancel := context.WithTimeout(context.Background(), httpserver.WSPublishTimeout)
		defer cancel()

		tpc.PublishMany(ctx, struct{}{}, auth.FilterOrganizationDocument(organizationID, documentID))
	}
}
