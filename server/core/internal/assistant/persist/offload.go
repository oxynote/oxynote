package persist

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

// _offloadKeyPrefix namespaces offloaded results in the store.
const _offloadKeyPrefix = "assistant:offload:"

// Offload keeps oversized tool results outside the conversation and
// hands them back on request, for as long as the conversation lives. The
// reduction middleware writes through it, and read_tool_output in the
// tools package reads one back.
type Offload struct {
	// store holds the offloaded payloads, expiring with the
	// conversation.
	store BlobStore

	// sessionKey is the conversation the payloads belong to.
	sessionKey string
}

// NewOffload creates a fresh instance of Offload.
func NewOffload(store BlobStore, sessionKey string) *Offload {
	return &Offload{
		store:      store,
		sessionKey: sessionKey,
	}
}

// Write stores an offloaded tool result.
func (o *Offload) Write(ctx context.Context, req *filesystem.WriteRequest) error {
	if req == nil {
		// NOCOV: the middleware never writes a nil request.
		return errors.New("offload write request is required")
	}

	if err := o.store.Set(ctx, o.offloadKey(req.FilePath), []byte(req.Content)); err != nil {
		return fmt.Errorf("offloading tool result: %w", err)
	}

	return nil
}

// Read returns a previously offloaded result. A result that has
// expired is reported as an instruction the model can act on rather
// than an opaque failure.
func (o *Offload) Read(ctx context.Context, path string) (string, error) {
	data, err := o.store.Get(ctx, o.offloadKey(path))

	switch {
	case err == nil:
		return string(data), nil
	case errors.Is(err, errutil.ErrNotFound):
		return "", fmt.Errorf("no stored output at %q; it has expired, so re-run the tool", path)
	default:
		return "", fmt.Errorf("reading offloaded tool result: %w", err)
	}
}

// offloadKey builds the key holding one offloaded result. The model
// chooses the path, so the session key keeps it to its own conversation.
func (o *Offload) offloadKey(path string) string {
	path = strings.ReplaceAll(path, `\`, "/")

	return _offloadKeyPrefix + o.sessionKey + ":" + strings.TrimPrefix(path, "/")
}
