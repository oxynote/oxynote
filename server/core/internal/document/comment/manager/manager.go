// Package manager keeps track of the comments that lost their place in a
// document.
package manager

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/job"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
)

const (
	// _checkDelay is how long a check waits after the change that queued it.
	_checkDelay = 5 * time.Minute

	// _minCommentAge is how old a comment must be to be checked. The editor
	// saves a comment first and its mark a few seconds later, so a newer
	// comment may look detached. The check its creation queues runs later.
	_minCommentAge = time.Minute

	// _pollInterval is how often the queue is checked for due checks. The
	// queue runs one check each time.
	_pollInterval = 100 * time.Millisecond
)

// Manager finds the open comments that have no place left in their
// document, and the ones that got it back.
type Manager struct {
	log            *slog.Logger
	db             DB
	queue          Queue
	changeCallback func(comment.Comment)
}

// NewManager creates a new Manager and registers its job queue with the
// job manager.
func NewManager(log *slog.Logger, db DB, jobMan JobManager) (*Manager, error) {
	m := &Manager{
		log:            log.With("component", "comments-manager"),
		db:             db,
		changeCallback: func(comment.Comment) {},
	}

	// one check at a time, so two checks of a document never race and leave
	// the older result in the database.
	q := job.NewQueue(job.QueueCheckComments, m.check, job.QueueOptions{
		Concurrency:  1,
		PollInterval: _pollInterval,
		Delay:        _checkDelay,
	})
	if err := jobMan.Register(q); err != nil {
		return nil, fmt.Errorf("registering the comments queue: %w", err)
	}

	m.queue = q

	return m, nil
}

// BindChange sets the function called with every comment that was detached
// or attached again. Call it once, before the job manager launches.
func (m *Manager) BindChange(fn func(comment.Comment)) {
	m.changeCallback = fn
}

// ScheduleCheck queues a check of the document's comments on the
// transaction that changes the document.
func (m *Manager) ScheduleCheck(ctx context.Context, tx sqlutil.Tx, documentID xid.ID) error {
	return m.queue.Enqueue(ctx, tx, documentID)
}

// check stores which open comments of the document are detached. It is safe
// to repeat, since it reads the current rows.
func (m *Manager) check(ctx context.Context, documentID xid.ID) error {
	comments, err := m.db.FetchOpenDocumentCommentsUnsafe(ctx, documentID)
	if err != nil {
		return fmt.Errorf("fetching open comments of document %s: %w", documentID, err)
	}

	if len(comments) == 0 {
		return nil
	}

	base, contents, err := m.fetchContents(ctx, documentID, comments)
	if err != nil {
		return err
	}

	for _, c := range comments {
		if timeutil.Now().Sub(c.CreatedAt) < _minCommentAge {
			continue
		}

		content, ok := contents[c.BranchID]
		if !ok {
			continue
		}

		attached, err := c.Attached(content, base)
		if err != nil {
			// a malformed comment fails every time. Returning the error
			// would retry the job forever and block the other comments.
			m.log.Warn(
				"cannot check a comment",
				slog.String("error", err.Error()),
				slog.String("comment_id", c.ID.String()),
			)

			continue
		}

		if err = m.store(ctx, c, attached); err != nil {
			return err
		}
	}

	return nil
}

// fetchContents returns the content of the document's default branch, and
// the content of every branch the comments are on. A branch that was deleted
// meanwhile is left out.
func (m *Manager) fetchContents(
	ctx context.Context,
	documentID xid.ID,
	comments []comment.Comment,
) (document.RootBlock, map[xid.ID]document.RootBlock, error) {
	commented := make(map[xid.ID]bool)
	for _, c := range comments {
		commented[c.BranchID] = true
	}

	branches, err := m.db.FetchDocumentBranchesUnsafe(ctx, documentID)
	if err != nil {
		return document.RootBlock{}, nil, fmt.Errorf("fetching branches of document %s: %w", documentID, err)
	}

	var base document.RootBlock

	contents := make(map[xid.ID]document.RootBlock)

	for _, b := range branches {
		if !b.Default && !commented[b.BranchID] {
			continue
		}

		doc, err := m.db.FetchDocumentBranchUnsafe(ctx, documentID, b.BranchID)
		if err != nil {
			if errutil.IsNotFound(err) {
				continue
			}

			return document.RootBlock{}, nil, fmt.Errorf("fetching branch %s: %w", b.BranchID, err)
		}

		contents[b.BranchID] = doc.Content

		if b.Default {
			base = doc.Content
		}
	}

	return base, contents, nil
}

// store records whether the comment is attached and announces a change.
func (m *Manager) store(ctx context.Context, c comment.Comment, attached bool) error {
	if attached != c.DetachedAt.Valid {
		return nil
	}

	c.DetachedAt = null.NewTime(timeutil.Now(), !attached)

	changed, err := m.db.UpdateDocumentCommentDetachedAt(ctx, c)
	if err != nil {
		return fmt.Errorf("updating comment %s: %w", c.ID, err)
	}

	if changed {
		m.changeCallback(c)
	}

	return nil
}

// JobManager defines the job manager operations required by the Manager.
//
//go:generate ../../../../scripts/codegen/mock -t internal JobManager job_manager
type JobManager interface {
	// Register should add the queue to the job manager.
	Register(q job.Registrable) error
}

// Queue defines the job queue operations required by the Manager.
//
//go:generate ../../../../scripts/codegen/mock -t internal Queue queue
type Queue interface {
	// Enqueue should queue a check on the transaction.
	Enqueue(ctx context.Context, tx sqlutil.Tx, documentID xid.ID) error
}

// DB defines the database operations required by the Manager.
//
//go:generate ../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	// FetchOpenDocumentCommentsUnsafe should fetch the live, unresolved
	// comments of the document, across organizations.
	FetchOpenDocumentCommentsUnsafe(ctx context.Context, documentID xid.ID) ([]comment.Comment, error)

	// FetchDocumentBranchesUnsafe should fetch the document's branches,
	// across organizations.
	FetchDocumentBranchesUnsafe(ctx context.Context, docID xid.ID) ([]document.BranchSummary, error)

	// FetchDocumentBranchUnsafe should fetch the document joined against
	// one of its branches, across organizations.
	FetchDocumentBranchUnsafe(ctx context.Context, docID, branchID xid.ID) (*document.Document, error)

	// UpdateDocumentCommentDetachedAt should store when the comment was
	// found detached and report whether that changed it.
	UpdateDocumentCommentDetachedAt(ctx context.Context, c comment.Comment) (bool, error)
}
