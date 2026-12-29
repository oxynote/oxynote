// Package manager creates, moves and deletes documents and announces it.
package manager

import (
	"context"
	"log/slog"
	"path"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	"github.com/oxynote/oxynote/server/core/internal/search"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// Options holds all document manager options.
type Options struct {
	// AppURL specifies the web app's base URL, which page links start with.
	AppURL string

	// PublicURL specifies core's public URL, which file links start with.
	PublicURL string
}

// Manager creates, duplicates, imports, moves and deletes documents.
type Manager struct {
	log             *slog.Logger
	db              DB
	hooks           HookManager
	searchQueue     SearchQueue
	storer          Storer
	checker         ContentChecker
	opts            Options
	treeCallback    func(organizationID string)
	tagTreeCallback func(organizationID string)
	accessCallback  func(ctx context.Context, organizationID string, documentID xid.ID)
}

// NewManager creates a new Manager.
func NewManager(
	log *slog.Logger,
	db DB,
	hooks HookManager,
	searchQueue SearchQueue,
	storer Storer,
	checker ContentChecker,
	opts Options,
) *Manager {
	return &Manager{
		log:             log.With("component", "documents-manager"),
		db:              db,
		hooks:           hooks,
		searchQueue:     searchQueue,
		storer:          storer,
		checker:         checker,
		opts:            opts,
		treeCallback:    func(string) {},
		tagTreeCallback: func(string) {},
		accessCallback:  func(context.Context, string, xid.ID) {},
	}
}

// BindTreeChange sets the function called after the organization's document
// tree changed. Call it once, before any write.
func (m *Manager) BindTreeChange(fn func(organizationID string)) {
	m.treeCallback = fn
}

// BindTagTreeChange sets the function called after a write that can change
// which documents the organization's tags list. Call it once, before any
// write.
func (m *Manager) BindTagTreeChange(fn func(organizationID string)) {
	m.tagTreeCallback = fn
}

// BindAccessChange sets the function called after a move that can change the
// access rules a document follows. Call it once, before any write.
func (m *Manager) BindAccessChange(fn func(ctx context.Context, organizationID string, documentID xid.ID)) {
	m.accessCallback = fn
}

// CreateDocument stores a new document first among its siblings.
func (m *Manager) CreateDocument(ctx context.Context, actor document.Actor, doc document.Document) error {
	tx, err := sqlutil.BeginTx[Tx](ctx, m.db)
	if err != nil {
		return err
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	if err = access.AllowsDocumentCreating(ctx, tx, actor.UserID.String, doc.OrganizationID, doc.ParentID); err != nil {
		return err
	}

	if err = InsertDocument(ctx, tx, m.searchQueue, actor, doc); err != nil {
		return err
	}

	if err = tx.MoveDocumentToTop(ctx, doc.ID, doc.ParentID, doc.OrganizationID); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return err
	}

	m.treeCallback(doc.OrganizationID)

	return nil
}

// DuplicateDocument stores a copy of a document's default branch, with its
// rules, tags, hooks and files, first among its siblings.
func (m *Manager) DuplicateDocument(ctx context.Context, actor document.Actor, id xid.ID, organizationID string) (document.Document, error) {
	source, err := m.db.FetchDocument(ctx, id, organizationID, document.DefaultBranch)
	if err != nil {
		return document.Document{}, err
	}

	doc, files, newBlockIDs := source.Duplicate(actor.UserID.String)

	tx, err := sqlutil.BeginTx[Tx](ctx, m.db)
	if err != nil {
		return document.Document{}, err
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	if err = access.AllowsDocumentCreating(ctx, tx, actor.UserID.String, organizationID, doc.ParentID); err != nil {
		return document.Document{}, err
	}

	if err = m.insertDuplicate(ctx, tx, actor, *source, doc, newBlockIDs); err != nil {
		return document.Document{}, err
	}

	if err = tx.MoveDocumentToTop(ctx, doc.ID, doc.ParentID, organizationID); err != nil {
		return document.Document{}, err
	}

	if err = tx.Commit(); err != nil {
		return document.Document{}, err
	}

	// the copy is stored, so it gets its hooks and files even when the
	// caller has left.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), _storeTimeout)
	defer cancel()

	m.hooks.SetUpBranch(ctx, doc.BranchID, organizationID)
	m.copyFiles(ctx, files, source.ID, doc)

	m.treeCallback(organizationID)
	m.tagTreeCallback(organizationID)

	return doc, nil
}

// insertDuplicate writes doc as a copy of source, with the source's hooks,
// tags and rules. The hooks follow newBlockIDs to the copied blocks.
func (m *Manager) insertDuplicate(
	ctx context.Context,
	tx Tx,
	actor document.Actor,
	source document.Document,
	doc document.Document,
	newBlockIDs map[string]string,
) error {
	if err := tx.InsertDuplicatedDocument(ctx, actor, doc, source.ID); err != nil {
		return err
	}

	// the hooks go in before the history entry, so it lists them.
	err := tx.CopyDocumentHooks(ctx, source.BranchID, doc.BranchID, doc.ID, doc.OrganizationID, newBlockIDs)
	if err != nil {
		return err
	}

	if err = recordDocument(ctx, tx, m.searchQueue, actor, doc); err != nil {
		return err
	}

	if err = tx.CopyBranchTags(ctx, doc.OrganizationID, source.BranchID, doc.BranchID); err != nil {
		return err
	}

	return tx.CopyDocumentRules(ctx, source.ID, doc.ID, doc.OrganizationID)
}

// copyFiles gives a duplicate its own copies of the source document's
// files. files maps each file's id to the id of its copy.
//
// Each copy writes its row before the object. So a crash can only leave a
// row without an object, which the file manager reclaims. A failure leaves
// a broken image in the duplicate.
func (m *Manager) copyFiles(ctx context.Context, files map[string]string, sourceID xid.ID, doc document.Document) {
	for oldID, newID := range files {
		f, err := m.db.FetchDocumentFile(ctx, oldID, doc.OrganizationID)
		if err != nil {
			// the source's own link to the file is already broken.
			m.log.Warn(
				"cannot fetch document file for duplication",
				slog.String("error", err.Error()),
				slog.String("file_id", oldID),
			)

			continue
		}

		// the content can name a file of another document, which may be
		// hidden from the caller. So only the source's own files are
		// copied, as a download of the source would serve.
		if f.DocumentID != null.ValueFrom(sourceID) {
			m.log.Warn(
				"cannot duplicate a file of another document",
				slog.String("file_id", oldID),
			)

			continue
		}

		key := file.Key(doc.OrganizationID, doc.ID, newID)

		err = m.db.InsertDocumentFile(ctx, file.NewFile(
			newID,
			f.Location,
			key,
			doc.ID,
			doc.OrganizationID,
			f.Name,
			f.Size,
			f.ContentType,
		))
		if err != nil {
			logutil.Critical(m.log, err).Error(
				"cannot insert duplicated document file",
				slog.String("file_id", newID),
			)

			continue
		}

		fromFolder, fromKey := path.Split(f.StorageKey)
		toFolder, toKey := path.Split(key)

		err = m.storer.Copy(ctx, fromFolder, fromKey, toFolder, toKey)
		if err != nil {
			logutil.Critical(m.log, err).Error(
				"cannot copy duplicated document file",
				slog.String("file_id", newID),
			)
		}
	}
}

// MoveDocument puts a document under a parent. The sort index counts only the
// siblings the actor is shown. Without one, the document goes last under a new
// parent and keeps its place under the same one.
func (m *Manager) MoveDocument(
	ctx context.Context,
	actor document.Actor,
	doc document.Document,
	parentID null.Value[xid.ID],
	sortIndex null.Value[int],
) error {
	tx, err := sqlutil.BeginTx[Tx](ctx, m.db)
	if err != nil {
		return err
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	err = access.AllowsDocumentMoving(ctx, tx, actor.UserID.String, doc.OrganizationID, doc.ID, doc.ParentID, parentID)
	if err != nil {
		return err
	}

	// a reorder calls this too, so that it is refused when the document has
	// moved since it was read.
	err = tx.UpdateDocumentParentID(ctx, actor, doc.ID, doc.ParentID, parentID, doc.OrganizationID)
	if err != nil {
		return err
	}

	if sortIndex.Valid {
		if err = sortDocument(ctx, tx, actor.UserID.String, doc, parentID, sortIndex.V); err != nil {
			return err
		}
	}

	if err = tx.Commit(); err != nil {
		return err
	}

	m.treeCallback(doc.OrganizationID)

	if doc.ParentID == parentID {
		return nil
	}

	// a document that inherits takes its new parent's rules. They also
	// decide who is shown it under its tags.
	m.accessCallback(ctx, doc.OrganizationID, doc.ID)
	m.tagTreeCallback(doc.OrganizationID)

	return nil
}

// sortDocument puts a document at a position among the children of a parent
// that the user is shown.
func sortDocument(ctx context.Context, tx Tx, userID string, doc document.Document, parentID null.Value[xid.ID], sortIndex int) error {
	siblings, err := tx.FetchDocumentTreeByDocumentParentID(ctx, parentID, doc.OrganizationID)
	if err != nil {
		return err
	}

	// the roles are read after the move, because the document may now
	// inherit other rules.
	roles, err := access.FetchDocumentRoles(ctx, tx, userID, doc.OrganizationID)
	if err != nil {
		return err
	}

	siblings, err = siblings.SwapShown(doc.ID, sortIndex, roles)
	if err != nil {
		return err
	}

	return tx.UpdateDocumentTree(ctx, siblings, doc.OrganizationID)
}

// DeleteDocument removes a document with everything below it. The hook
// manager later tears down what their hooks hold.
func (m *Manager) DeleteDocument(ctx context.Context, actor document.Actor, id xid.ID, organizationID string) error {
	tx, err := sqlutil.BeginTx[Tx](ctx, m.db)
	if err != nil {
		return err
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	if err = access.AllowsDocumentDeleting(ctx, tx, actor.UserID.String, organizationID, id); err != nil {
		return err
	}

	ids, err := tx.DeleteDocument(ctx, id, organizationID)
	if err != nil {
		return err
	}

	for _, id := range ids {
		if err = m.searchQueue.Enqueue(ctx, tx, search.DocumentScope(organizationID, id)); err != nil {
			return err
		}
	}

	if err = tx.Commit(); err != nil {
		return err
	}

	m.treeCallback(organizationID)
	m.tagTreeCallback(organizationID)

	return nil
}

// InsertDocument writes a new document last among its siblings, in the
// caller's transaction. A top-level document gets its creator's rules, and
// a nested one inherits.
func InsertDocument(ctx context.Context, tx InsertTx, queue SearchQueue, actor document.Actor, doc document.Document) error {
	if err := tx.InsertDocument(ctx, actor, doc); err != nil {
		return err
	}

	if err := recordDocument(ctx, tx, queue, actor, doc); err != nil {
		return err
	}

	if doc.ParentID.Valid {
		return nil
	}

	return tx.CreateDocumentRules(ctx, access.CreatorRules(doc.ID, actor.UserID.String), doc.OrganizationID)
}

// recordDocument writes a new document's first history entry and its search
// job.
func recordDocument(ctx context.Context, tx InsertTx, queue SearchQueue, actor document.Actor, doc document.Document) error {
	_, err := tx.RecordDocumentBranchHistoryEntry(ctx, doc.BranchID, doc.OrganizationID, actor.UserID, true)
	if err != nil {
		return err
	}

	return queue.Enqueue(ctx, tx, search.BranchScope(doc.OrganizationID, doc.ID, doc.BranchID))
}

// HookManager sets up the hooks a duplicate copied.
//
//go:generate ../../../scripts/codegen/mock -t internal HookManager hook_manager
type HookManager interface {
	// SetUpBranch should set up the branch's hooks that are not set up
	// yet, leaving any it cannot to a later pass.
	SetUpBranch(ctx context.Context, branchID xid.ID, organizationID string)
}

// SearchQueue queues search jobs.
//
//go:generate ../../../scripts/codegen/mock -t internal SearchQueue search_queue
type SearchQueue interface {
	// Enqueue should queue the job on the transaction, to run once it
	// commits.
	Enqueue(ctx context.Context, tx sqlutil.Tx, j search.Job) error
}

// Storer stores the files of duplicated and imported documents.
//
//go:generate ../../../scripts/codegen/mock -t internal Storer storer
type Storer interface {
	// Copy should copy an object within the storage.
	Copy(ctx context.Context, srcFolder, srcID, dstFolder, dstID string) error

	// Upload should store the object's bytes under the given content
	// type.
	Upload(ctx context.Context, folder, id string, data []byte, contentType string) error
}

// DB defines the database operations required by the Manager.
//
//go:generate ../../../scripts/codegen/mock -t internal DB db
type DB interface {
	sqlutil.DB

	// FetchDocument should fetch a document joined against the given
	// branch.
	FetchDocument(ctx context.Context, id xid.ID, organizationID, branchName string) (*document.Document, error)

	// FetchDocumentFile should fetch the document file for the given id.
	FetchDocumentFile(ctx context.Context, id, organizationID string) (*file.File, error)

	// InsertDocumentFile should insert the document file.
	InsertDocumentFile(ctx context.Context, f file.File) error

	// FetchOrganizationSlug should fetch the slug of the organization,
	// which links to its documents carry.
	FetchOrganizationSlug(ctx context.Context, organizationID string) (string, error)
}

// Tx is the transaction documents are written in.
//
//go:generate ../../../scripts/codegen/mock -t internal Tx tx
type Tx interface {
	access.Tx
	InsertTx
	TagTx
	TreeTx

	// InsertDuplicatedDocument should insert a document copied from the
	// source one and record it.
	InsertDuplicatedDocument(ctx context.Context, actor document.Actor, doc document.Document, sourceID xid.ID) error

	// CopyDocumentHooks should copy a branch's hooks to another branch,
	// moving block hooks to the new block newBlockIDs names.
	CopyDocumentHooks(
		ctx context.Context,
		fromBranchID, toBranchID, documentID xid.ID,
		organizationID string,
		newBlockIDs map[string]string,
	) error

	// CopyDocumentRules should give a new document the rules fromID owns,
	// as they are.
	CopyDocumentRules(ctx context.Context, fromID, documentID xid.ID, organizationID string) error

	// MoveDocumentToTop should put a document first among the children of
	// its parent.
	MoveDocumentToTop(ctx context.Context, id xid.ID, parentID null.Value[xid.ID], organizationID string) error
}

// InsertTx is the part of a caller's transaction InsertDocument runs in.
type InsertTx interface {
	sqlutil.Tx

	// InsertDocument should insert the document and record it.
	InsertDocument(ctx context.Context, actor document.Actor, doc document.Document) error

	// RecordDocumentBranchHistoryEntry should record the branch as it
	// stands, with its hooks, and return the id of the entry that holds
	// it.
	RecordDocumentBranchHistoryEntry(
		ctx context.Context,
		branchID xid.ID,
		organizationID string,
		by null.String,
		boundary bool,
	) (xid.ID, error)

	// CreateDocumentRules should give a new document its access rules.
	CreateDocumentRules(ctx context.Context, rules access.Rules, organizationID string) error
}

// TreeTx is the part of the transaction that moves and deletes documents.
type TreeTx interface {
	// UpdateDocumentParentID should move a document from one parent to
	// another, and refuse when it is no longer under the first.
	UpdateDocumentParentID(ctx context.Context, actor document.Actor, id xid.ID, fromID, toID null.Value[xid.ID], organizationID string) error

	// FetchDocumentTreeByDocumentParentID should fetch the children of a
	// parent, each with its subtree.
	FetchDocumentTreeByDocumentParentID(ctx context.Context, parentID null.Value[xid.ID], organizationID string) (document.Summaries, error)

	// UpdateDocumentTree should give sibling documents the order they are
	// listed in.
	UpdateDocumentTree(ctx context.Context, ss document.Summaries, organizationID string) error

	// DeleteDocument should remove a document and every document below it,
	// and return their ids.
	DeleteDocument(ctx context.Context, id xid.ID, organizationID string) ([]xid.ID, error)
}

// TagTx is the part of the transaction that tags new documents.
type TagTx interface {
	// CopyBranchTags should make the target branch carry every tag the
	// source branch carries, on top of its own.
	CopyBranchTags(ctx context.Context, organizationID string, fromBranchID, toBranchID xid.ID) error

	// FetchTagTree should fetch the organization's tags in their display
	// order.
	FetchTagTree(ctx context.Context, organizationID, userID string) (tag.Summaries, error)

	// InsertTag should store a new tag at the end of its organization's
	// tags.
	InsertTag(ctx context.Context, t tag.Tag) error

	// AssignBranchTag should make a document's branch carry a tag and record
	// the change. Assigning a tag the branch already carries should change
	// nothing.
	AssignBranchTag(ctx context.Context, actor document.Actor, doc document.Document, tagID xid.ID) error
}
