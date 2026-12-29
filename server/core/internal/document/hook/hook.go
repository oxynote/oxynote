// Package hook defines document freshness hooks and their processing contract.
package hook

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
)

// ErrInvalidType is returned when a hook carries a type the processors do
// not implement.
var ErrInvalidType = errutil.New(http.StatusBadRequest, "document_hook.invalid_type", "invalid hook type")

// ErrInvalidSettings is returned when a hook's settings do not decode.
var ErrInvalidSettings = errutil.New(http.StatusBadRequest, "document_hook.invalid_settings", "invalid hook settings")

// ErrUpstreamUnavailable is returned when the service a hook checks could
// not be reached during a hook write.
var ErrUpstreamUnavailable = errutil.New(http.StatusFailedDependency, "document_hook.upstream_unavailable", "the service the hook checks is unavailable")

// ErrHookMismatch is returned when a hook is addressed under a document it
// does not belong to.
var ErrHookMismatch = errutil.New(http.StatusNotFound, "document.hook_mismatch", "hook does not belong to the document")

// ErrBlockNotFound is returned when a hook is to be anchored to a block the
// branch's content does not hold.
var ErrBlockNotFound = errutil.New(http.StatusNotFound, "document.hook_block_not_found", "block not found in the branch")

// Type represents the type of a freshness hook.
type Type string

// Validate checks whether the hook type is one of the known variants.
func (t Type) Validate() error {
	switch t {
	case TypeScheduledReminder, TypeGithubTracking, TypeURLWatcher, TypeContainerImageWatcher:
		return nil
	default:
		return ErrInvalidType
	}
}

// HumanizedString returns a human-readable string for the hook type.
func (t Type) HumanizedString() string {
	switch t {
	case TypeScheduledReminder:
		return "Scheduled Reminder"
	case TypeGithubTracking:
		return "GitHub Tracking"
	case TypeURLWatcher:
		return "Website Changes"
	case TypeContainerImageWatcher:
		return "Container Image Updates"
	default:
		return "Unknown"
	}
}

const (
	// TypeScheduledReminder represents a hook that is triggered based on
	// a scheduled time.
	TypeScheduledReminder Type = "scheduled-reminder"

	// TypeGithubTracking represents a hook that is triggered based on
	// GitHub activity.
	TypeGithubTracking Type = "github-tracking"

	// TypeURLWatcher represents a hook that watches a URL for changes.
	TypeURLWatcher Type = "url-watcher"

	// TypeContainerImageWatcher represents a hook that watches container images for updates.
	TypeContainerImageWatcher Type = "container-image-watcher"
)

// All available Transition constants.
const (
	TransitionNone           Transition = "none"
	TransitionTriggered      Transition = "triggered"
	TransitionNeedsAttention Transition = "needs-attention"
)

// Transition is what became of a hook since an earlier state.
type Transition string

// Hook represents a freshness hook that is associated with a
// document or block.
type Hook struct {
	// ID is the unique identifier for the hook.
	ID xid.ID `json:"id" db:"id"`

	// CrossBranchID identifies the hook across the branches of its
	// document. A new hook takes its own ID, and a copy on another branch
	// keeps the one of the hook it was copied from.
	CrossBranchID xid.ID `json:"crossBranchId" db:"cross_branch_id"`

	// Type is the type of the hook.
	Type Type `json:"type" db:"type"`

	// DocumentID is the ID of the document that this hook is associated with.
	// Null when the document has been deleted; the manager will clean up
	// such hooks.
	DocumentID null.Value[xid.ID] `json:"documentId" db:"fk_document_id"`

	// OrganizationID is the ID of the organization that owns the hook.
	// Null when the organization has been deleted; the manager will clean up
	// such hooks, tearing down the external resource they hold first.
	OrganizationID null.String `json:"organizationId" db:"fk_organization_id"`

	// BranchID is the ID of the document branch this hook is associated with.
	// Null when the branch has been deleted; the manager will clean up such
	// hooks, tearing down the external resource they hold first.
	BranchID null.Value[xid.ID] `json:"branchId" db:"fk_branch_id"`

	// BlockID is the ID of the block that this hook is associated with.
	// If null, hook is associated with the document.
	BlockID null.String `json:"blockId" db:"block_id"`

	// Settings contains the settings for the hook in JSON format.
	Settings processor.Settings `json:"settings" db:"settings"`

	// State contains the state of the hook in JSON format. Null until the
	// hook is set up.
	State null.Value[processor.State] `json:"state" db:"state"`

	// Status tells whether the hook could check its target on its last run.
	// The triggered flag and state are left as they were while it is not
	// active.
	Status processor.Status `json:"status" db:"status"`

	// Triggered indicates that what the hook watches changed or came due
	// since its last reset.
	Triggered bool `json:"triggered" db:"triggered"`

	// CreatedAt is the time when the hook was created.
	CreatedAt time.Time `json:"createdAt" db:"created_at"`

	// UpdatedAt is when someone last changed the hook's settings or reset
	// it. Null until then.
	UpdatedAt null.Time `json:"updatedAt" db:"updated_at"`

	// SoftDeletedAt is the time when the hook was soft deleted (not found in the document).
	// Once some time passes after soft deletion, the hook can be permanently deleted.
	SoftDeletedAt null.Time `json:"softDeletedAt" db:"soft_deleted_at"`

	prepared bool
	runner   runner
}

// NewHook creates a new freshness hook with the given input and document ID.
// It fails unless the hook can check its target right away.
func NewHook(
	ctx context.Context,
	ci CreateInput,
	documentID xid.ID,
	branchID xid.ID,
	organizationID string,
	inp *Input,
) (*Hook, error) {
	id := xid.New()

	h := Hook{
		ID:             id,
		CrossBranchID:  id,
		Type:           ci.Type,
		DocumentID:     null.ValueFrom(documentID),
		OrganizationID: null.StringFrom(organizationID),
		BranchID:       null.ValueFrom(branchID),
		BlockID:        ci.BlockID,
		Settings:       ci.Settings,
		CreatedAt:      timeutil.Now(),
	}

	if err := h.setUp(ctx, inp); err != nil {
		return nil, err
	}

	return &h, nil
}

// NewCopy returns a copy of the hook for another branch, anchored to the
// given block. The copy is initializing, with no state, since the source's
// state may name the source's own watcher. It keeps the triggered flag, so
// its first run does not announce a change the source already had. A copy
// within the document keeps the cross-branch ID.
func (h *Hook) NewCopy(documentID, branchID xid.ID, blockID null.String) Hook {
	id := xid.New()

	cp := Hook{
		ID:             id,
		CrossBranchID:  id,
		Type:           h.Type,
		DocumentID:     null.ValueFrom(documentID),
		OrganizationID: h.OrganizationID,
		BranchID:       null.ValueFrom(branchID),
		BlockID:        blockID,
		Settings:       h.Settings,
		Status:         processor.StatusInitializing,
		Triggered:      h.Triggered,
		CreatedAt:      timeutil.Now(),
	}

	if h.DocumentID.Valid && h.DocumentID.V == documentID {
		cp.CrossBranchID = h.CrossBranchID
	}

	return cp
}

// ApplyUpdate applies the new settings and resets the hook. It fails
// unless the hook can check its target with them.
func (h *Hook) ApplyUpdate(ctx context.Context, ui UpdateInput, inp *Input) error {
	h.Settings = ui.Settings
	h.UpdatedAt = null.TimeFrom(timeutil.Now())

	// the runner is built from the settings; drop the memoized one so the
	// reset below sees the updated settings.
	h.prepared = false
	h.runner = nil

	return h.setUp(ctx, inp)
}

// Process processes the hook and updates its triggered flag and state. A
// hook that was never set up is reset instead.
func (h *Hook) Process(ctx context.Context, inp *Input) error {
	if !h.State.Valid {
		return h.Reset(ctx, inp)
	}

	if err := h.ensurePrepared(); err != nil {
		return err
	}

	res, err := h.runner.Process(ctx, newStateInput(inp, h.State.V))
	if err != nil {
		return err
	}

	h.apply(res)

	return nil
}

// Reset resets the state of the hook to its initial state.
func (h *Hook) Reset(ctx context.Context, inp *Input) error {
	if err := h.ensurePrepared(); err != nil {
		return err
	}

	res, err := h.runner.Reset(ctx, newStateInput(inp, h.State.V))
	if err != nil {
		return err
	}

	h.apply(res)

	return nil
}

// Delete cleans up any external resources associated with the hook. A hook
// that was never set up holds none.
func (h *Hook) Delete(ctx context.Context, inp *Input) error {
	if !h.State.Valid {
		return nil
	}

	if err := h.ensurePrepared(); err != nil {
		return err
	}

	if err := h.runner.Delete(ctx, newStateInput(inp, h.State.V)); err != nil {
		return err
	}

	return nil
}

// Summary returns what the hook's last run found, in a shape its type
// defines. It is nil for a type that records nothing.
func (h *Hook) Summary() (any, error) {
	if err := h.ensurePrepared(); err != nil {
		return nil, err
	}

	return h.runner.Summary(h.State.V)
}

// ChangedFrom reports whether the hook differs from prev in what editors
// show of it.
func (h *Hook) ChangedFrom(prev Hook) bool {
	return h.Status != prev.Status ||
		h.Triggered != prev.Triggered ||
		h.State.Valid != prev.State.Valid ||
		h.SoftDeletedAt.Valid != prev.SoftDeletedAt.Valid
}

// TransitionFrom returns whether the hook triggered since prev, or can no
// longer check its target.
func (h *Hook) TransitionFrom(prev Hook) Transition {
	switch {
	case prev.Status == processor.StatusActive && h.Status != processor.StatusActive:
		return TransitionNeedsAttention
	case h.Status == processor.StatusActive && !prev.Triggered && h.Triggered:
		return TransitionTriggered
	default:
		return TransitionNone
	}
}

// apply stores a run's result. A run that could not check its target
// leaves the triggered flag and state as they were.
func (h *Hook) apply(res processor.Result) {
	h.Status = res.Status

	if res.Status != processor.StatusActive {
		return
	}

	h.Triggered = res.Triggered
	h.State = null.ValueFrom(res.State)
}

// setUp checks the type and settings, then resets the hook. It fails
// unless the hook can check its target.
func (h *Hook) setUp(ctx context.Context, inp *Input) error {
	if err := h.Type.Validate(); err != nil {
		return err
	}

	if err := h.ensurePrepared(); err != nil {
		return ErrInvalidSettings
	}

	if err := h.runner.Validate(); err != nil {
		return err
	}

	if err := h.Reset(ctx, inp); err != nil {
		return err
	}

	if h.Status == processor.StatusActive {
		return nil
	}

	return newStatusError(h.Status)
}

// ensurePrepared prepares the hook for processing.
func (h *Hook) ensurePrepared() error {
	if h.prepared {
		return nil
	}

	switch h.Type {
	case TypeScheduledReminder:
		var sr processor.ScheduledReminder

		if err := json.Unmarshal(h.Settings, &sr); err != nil {
			return err
		}

		h.runner = &sr
		h.prepared = true

		return nil
	case TypeGithubTracking:
		var gt processor.GithubTracking

		if err := json.Unmarshal(h.Settings, &gt); err != nil {
			return err
		}

		h.runner = &gt
		h.prepared = true

		return nil
	case TypeURLWatcher:
		var uw processor.URLWatcher

		if err := json.Unmarshal(h.Settings, &uw); err != nil {
			return err
		}

		h.runner = &uw
		h.prepared = true

		return nil
	case TypeContainerImageWatcher:
		var ciw processor.ContainerImageWatcher

		if err := json.Unmarshal(h.Settings, &ciw); err != nil {
			return err
		}

		h.runner = &ciw
		h.prepared = true

		return nil
	default:
		return errors.New("invalid processor type")
	}
}

// CreateInput represents the data required to create a new freshness hook.
type CreateInput struct {
	// Type is the type of the hook.
	Type Type `json:"type"`

	// BranchID is the ID of the document branch this hook is to be created on.
	BranchID xid.ID `json:"branchId"`

	// BlockID is the ID of the block that this hook is associated with.
	// If null, hook is associated with the document.
	BlockID null.String `json:"blockId"`

	// Settings contains the settings for the hook in JSON format.
	Settings processor.Settings `json:"settings"`
}

// UpdateInput represents the data required to update an existing freshness hook.
type UpdateInput struct {
	// Settings contains the settings for the hook in JSON format.
	Settings processor.Settings `json:"settings"`
}

// newStatusError returns the error a hook is refused with when its check
// failed with the given status.
func newStatusError(status processor.Status) error {
	switch status {
	case processor.StatusUnconfigured:
		return errutil.New(http.StatusUnprocessableEntity, "document_hook.unconfigured", "the integration the hook needs is not configured")
	case processor.StatusMissingInstallation:
		return errutil.New(http.StatusUnprocessableEntity, "document_hook.missing_installation", "the organization has no github app installation")
	case processor.StatusMissingRepository:
		return errutil.New(http.StatusUnprocessableEntity, "document_hook.missing_repository", "the github repository was not found")
	case processor.StatusMissingBranch:
		return errutil.New(http.StatusUnprocessableEntity, "document_hook.missing_branch", "the github branch was not found")
	case processor.StatusTreeTruncated:
		return errutil.New(http.StatusUnprocessableEntity, "document_hook.tree_truncated", "the github repository is too large to compare")
	case processor.StatusUnreachableURL:
		return errutil.New(http.StatusUnprocessableEntity, "document_hook.unreachable_url", "the url cannot be reached")
	case processor.StatusUnauthorized:
		return errutil.New(http.StatusUnprocessableEntity, "document_hook.unauthorized", "the container registry refused access")
	case processor.StatusImageNotFound:
		return errutil.New(http.StatusUnprocessableEntity, "document_hook.image_not_found", "the container image was not found")
	default:
		return errutil.New(http.StatusUnprocessableEntity, "document_hook.cannot_check", "the hook cannot check its target")
	}
}

// runner is an interface that defines the methods for applying a freshness hook.
type runner interface {
	// Validate checks the settings without reaching any service.
	Validate() error

	// Process should check the hook's target and say whether it triggered.
	Process(ctx context.Context, inp processor.Input) (processor.Result, error)

	// Reset resets the state of the hook to its initial state.
	Reset(ctx context.Context, inp processor.Input) (processor.Result, error)

	// Delete cleans up any external resources associated with the hook.
	Delete(ctx context.Context, inp processor.Input) error

	// Summary should return what the given state records of the last run,
	// in a shape the hook type defines, or nil for a type that records
	// nothing.
	Summary(state processor.State) (any, error)
}
