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

	// _minLostAge is how old an edit must be to detach a comment, so a quick
	// undo leaves no trace. A page edited all the time is checked every few
	// seconds. It is below _checkDelay, so the check the edit queued itself
	// never finds it too new.
	_minLostAge = 4 * time.Minute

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

// check stores which open comments of the document are detached, and what
// the others are on. It is safe to repeat, since it reads the current rows.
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
			// a comment can be saved while its branch is being deleted.
			if _, err = m.db.DeleteDocumentCommentsByBranchID(ctx, c.BranchID, c.OrganizationID); err != nil {
				return fmt.Errorf("deleting comments of deleted branch %s: %w", c.BranchID, err)
			}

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

		if err = m.storeAnchor(ctx, c, content); err != nil {
			return err
		}

		if err = m.storeAttached(ctx, c, attached); err != nil {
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

// storeAnchor stores what the comment is on when that changed. A comment
// with no place in the content keeps its last anchor.
func (m *Manager) storeAnchor(ctx context.Context, c comment.Comment, content document.RootBlock) error {
	anchor, ok := comment.FindAnchor(content, c.ID)
	if !ok || c.Anchor == null.ValueFrom(anchor) {
		return nil
	}

	c.Anchor = null.ValueFrom(anchor)

	if err := m.db.UpdateDocumentCommentAnchor(ctx, c); err != nil {
		return fmt.Errorf("updating the anchor of comment %s: %w", c.ID, err)
	}

	return nil
}

// storeAttached stores whether the comment is attached and announces a
// change.
func (m *Manager) storeAttached(ctx context.Context, c comment.Comment, attached bool) error {
	if attached != c.DetachedAt.Valid {
		return nil
	}

	c.DetachedAt = null.NewTime(timeutil.Now(), !attached)

	tx, err := sqlutil.BeginTx[Tx](ctx, m.db)
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", err)
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	changed, err := tx.UpdateDocumentCommentDetachedAt(ctx, c)
	if err != nil {
		return fmt.Errorf("updating comment %s: %w", c.ID, err)
	}

	if !changed {
		return nil
	}

	if !attached {
		var ok bool

		if ok, err = recordDetached(ctx, tx, c); err != nil {
			return err
		}

		if !ok {
			return nil
		}
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("committing comment %s: %w", c.ID, err)
	}

	m.changeCallback(c)

	return nil
}

// recordDetached records the edit that detached the comment, or returns
// false when the edit is too new. The comment is read again, because the
// edit may be newer than the check's first read. Without a known edit there
// is no one to name, so nothing is recorded.
func recordDetached(ctx context.Context, tx Tx, c comment.Comment) (bool, error) {
	stored, err := tx.FetchDocumentComment(ctx, c.ID, c.DocumentID, c.OrganizationID)
	if err != nil {
		return false, fmt.Errorf("fetching comment %s: %w", c.ID, err)
	}

	if !stored.LostEdit.Valid {
		return true, nil
	}

	if timeutil.Now().Sub(stored.LostEdit.V.At) < _minLostAge {
		return false, nil
	}

	if err = tx.RecordDocumentCommentDetached(ctx, *stored, stored.LostEdit.V); err != nil {
		return false, fmt.Errorf("recording detached comment %s: %w", c.ID, err)
	}

	return true, nil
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
	sqlutil.DB

	// FetchOpenDocumentCommentsUnsafe should fetch the live, unresolved
	// comments of the document, across organizations.
	FetchOpenDocumentCommentsUnsafe(ctx context.Context, documentID xid.ID) ([]comment.Comment, error)

	// FetchDocumentBranchesUnsafe should fetch the document's branches,
	// across organizations.
	FetchDocumentBranchesUnsafe(ctx context.Context, docID xid.ID) ([]document.BranchSummary, error)

	// FetchDocumentBranchUnsafe should fetch the document joined against
	// one of its branches, across organizations.
	FetchDocumentBranchUnsafe(ctx context.Context, docID, branchID xid.ID) (*document.Document, error)

	// UpdateDocumentCommentAnchor should store what an open comment is on.
	UpdateDocumentCommentAnchor(ctx context.Context, c comment.Comment) error

	// DeleteDocumentCommentsByBranchID should delete the comments of the
	// branch and return how many threads that cleared.
	DeleteDocumentCommentsByBranchID(ctx context.Context, branchID xid.ID, organizationID string) (int, error)
}

// Tx is the transaction a comment is detached or attached again in.
//
//go:generate ../../../../scripts/codegen/mock -t internal Tx tx
type Tx interface {
	sqlutil.Tx

	// UpdateDocumentCommentDetachedAt should store when the comment was
	// found detached and report whether that changed it.
	UpdateDocumentCommentDetachedAt(ctx context.Context, c comment.Comment) (bool, error)

	// FetchDocumentComment should fetch a comment with its replies.
	FetchDocumentComment(ctx context.Context, id, documentID xid.ID, organizationID string) (*comment.Comment, error)

	// RecordDocumentCommentDetached should record the edit that detached
	// the comment.
	RecordDocumentCommentDetached(ctx context.Context, c comment.Comment, le comment.LostEdit) error
}
