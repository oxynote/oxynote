package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/apps/github"
	"github.com/oxynote/oxynote/server/core/internal/apps/webchange"
	"github.com/oxynote/oxynote/server/core/internal/assistant/edit"
	"github.com/oxynote/oxynote/server/core/internal/assistant/markup"
	"github.com/oxynote/oxynote/server/core/internal/datasource"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/search"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// ErrUnknownTag is what a tag lookup reports for an id that names
// nothing in the session's organisation. Another organisation's id lands
// here too, for the same reason as ErrUnknownDocument.
var ErrUnknownTag = errors.New("no tag with that id in this organisation; call list_tags for the ids that exist")

// ErrUnknownVariable is what a variable lookup reports for an id that
// names nothing in the session's organisation.
var ErrUnknownVariable = errors.New("no variable with that id in this organisation; call list_variables for the ids that exist")

// ErrUnknownVariableGroup is what a variable group lookup reports for an
// id that names nothing in the session's organisation.
var ErrUnknownVariableGroup = errors.New("no variable group with that id in this organisation; call list_variables for the ids that exist")

// _errUnknownHook is what a hook lookup reports for an id the addressed
// document does not hold. A hook of another document, another
// organisation or a deleted document lands here too: the tools cannot
// be used to reach a hook through a document it is not on.
var _errUnknownHook = errors.New("no hook with that id on this document; call list_hooks for the ids it has")

// _errCyclicParent is what a move reports when the new parent is the
// document itself or sits under it.
var _errCyclicParent = errors.New("a document cannot be moved under itself or one of its descendants; pick a parent outside its subtree")

// _errUnknownBlock is what a block read or write reports for a uid the
// document does not hold. The message names the read that lists the
// current uids, since a stale uid is the usual cause.
var _errUnknownBlock = errors.New("no block with that uid in this document; call get_document for the current uids")

// _errUnreadBlock is what a write reports when the caller's base is
// missing or does not hold the block.
var _errUnreadBlock = errors.New("this write changes a block your last get_document of the branch does not hold, or that read has expired; call get_document for the branch, then send the write again built on what it returns")

// _errUnknownParent is what a create or move reports for a parent id
// that names no document in the organisation. It says where the ids the
// model may use come from.
var _errUnknownParent = errors.New("no document with that id to use as parent; call list_documents for the ids that exist")

// ErrUnknownDocument is what a document lookup reports for an id that
// names nothing in the session's organisation. Another organisation's
// id lands here too, which is the point: the tools cannot be used to
// discover that a document exists elsewhere.
var ErrUnknownDocument = errors.New("no document with that id in this organisation; call list_documents for the ids that exist")

// _errBranchProtected is what a content write reports for a branch that
// is protected. Reading it stays allowed; the caller is told which of
// the document's branches would take the write instead.
var _errBranchProtected = errors.New("this branch is protected and takes no edits")

// ErrUnknownBranch is what a branch lookup reports for an id the
// document does not have. The document's branches travel with it, since
// a stale or guessed id is the usual cause.
var ErrUnknownBranch = errors.New("this document has no branch with that id")

// Deps is the wiring a tool set is built from: the services and the
// (organisation, user) pair every call is scoped to. It is built once
// per session, and the adapter builds each call's input from it.
type Deps struct {
	// log is scoped to the session's (org, user) and used to record
	// per-tool outcomes so we can diagnose AI loops without
	// re-running the conversation.
	log *slog.Logger

	// db is the persistence used by read tools and the non-content
	// write tools (create/delete/move).
	db DB

	// access decides what the user may see and do.
	access AccessManager

	// search is the full-text index behind search_documents.
	search Searcher

	// searchQueue queues the search jobs of document writes.
	searchQueue SearchQueue

	// runners hands out the runner a data-source tool reads through.
	runners DataSourceRunners

	// githubMan tells create_hook whether the GitHub App is configured.
	githubMan *github.Manager

	// webchangeClient tells create_hook whether changedetection.io is
	// configured.
	webchangeClient *webchange.Client

	// hookMan runs the hook writes.
	hookMan HookManager

	// variableMan runs the variable reads and writes.
	variableMan VariableManager

	// applier is the edit client for content mutations and the
	// rename/set-icon ops that must propagate to connected editors.
	applier EditApplier

	// realtime drops the editor connections a move changes the role of.
	realtime ConnectionResetter

	// tree notifies tree-change subscribers after the assistant
	// mutates the document tree.
	tree TreeNotifier

	// tags notifies tag-tree subscribers after the assistant changes
	// a tag or what carries it.
	tags TagNotifier

	// documentAccess notifies the clients of a moved document that its
	// access changed.
	documentAccess AccessNotifier

	// offload retrieves results parked outside the conversation.
	offload OffloadReader

	// bases holds each caller's base of a branch.
	bases BaseStore

	// orgID scopes every tool call to one organization.
	orgID string

	// actor is who the session's writes are credited to in the activity
	// log: the assistant or an MCP client, acting for the user.
	actor activity.Actor
}

// NewDeps creates a fresh instance of Deps. Every dependency is
// required; nil values surface as nil-pointer panics on the first tool
// call rather than at startup, but in practice the cmd-level wiring
// passes all of them.
func NewDeps(
	log *slog.Logger,
	db DB,
	accessMan AccessManager,
	searcher Searcher,
	searchQueue SearchQueue,
	runners DataSourceRunners,
	githubMan *github.Manager,
	webchangeClient *webchange.Client,
	hookMan HookManager,
	variableMan VariableManager,
	applier EditApplier,
	realtime ConnectionResetter,
	tree TreeNotifier,
	tags TagNotifier,
	documentAccess AccessNotifier,
	offload OffloadReader,
	bases BaseStore,
	orgID string,
	actor activity.Actor,
) *Deps {
	return &Deps{
		log: log.With(
			"component", "assistant-tools",
			"org_id", orgID,
			"user_id", actor.UserID.String,
		),
		db:              db,
		access:          accessMan,
		search:          searcher,
		searchQueue:     searchQueue,
		runners:         runners,
		githubMan:       githubMan,
		webchangeClient: webchangeClient,
		hookMan:         hookMan,
		variableMan:     variableMan,
		applier:         applier,
		realtime:        realtime,
		tree:            tree,
		tags:            tags,
		documentAccess:  documentAccess,
		offload:         offload,
		bases:           bases,
		orgID:           orgID,
		actor:           actor,
	}
}

// newInput creates a fresh instance of input for one tool call.
func (d *Deps) newInput(ctx context.Context, name Name) *input {
	return &input{Deps: d, name: name, ctx: ctx}
}

// input is one tool call: the session's wiring plus the context of the
// call being served. Exec receives it as an Input, and Title and Summary
// as a DescribeInput, which reaches nothing that writes.
type input struct {
	*Deps

	// name is the tool being called, so a warning names it.
	name Name

	// ctx is the context of this call. It carries the agent session
	// values a tool may consult, so it belongs to the call rather than
	// to the session.
	ctx context.Context //nolint:containedctx // the input is the call, and is rebuilt per call

	// branches holds the branches this call has fetched, by branch id.
	// A call reads its branch in several steps, and they share one
	// fetch.
	branches map[xid.ID]*document.Document

	// roles holds the roles this call has read, by document id. A call
	// checks its document in several steps, and they share one lookup.
	roles map[xid.ID]access.Role
}

// IsMember reports whether the user is still a member of the
// organisation.
func (i *input) IsMember() (bool, error) {
	err := i.access.AllowsRole(i.ctx, i.UserID(), i.orgID, org.RoleMember)
	if err != nil {
		if errors.Is(err, org.ErrForbidden) {
			return false, nil
		}

		return false, fmt.Errorf("checking membership: %w", err)
	}

	return true, nil
}

// Context returns the context of the call being served.
func (i *input) Context() context.Context {
	return i.ctx
}

// OrganizationID returns the organisation the session acts in.
func (i *input) OrganizationID() string {
	return i.orgID
}

// UserID returns the user the session acts for.
func (i *input) UserID() string {
	return i.actor.UserID.String
}

// ReadToolOutput returns the tool result stored at the path.
func (i *input) ReadToolOutput(path string) (string, error) {
	return i.offload.Read(i.ctx, path)
}

// SearchDocumentBlocks returns at most limit blocks of the documents the
// user can view whose text matches the query.
func (i *input) SearchDocumentBlocks(query string, limit int) ([]search.Block, error) {
	visible, hidden, err := i.access.FetchViewableDocuments(i.ctx, i.UserID(), i.orgID)
	if err != nil {
		return nil, fmt.Errorf("fetching viewable documents: %w", err)
	}

	return i.search.SearchDocumentBlocks(i.ctx, i.orgID, query, search.NewDocumentFilter(visible, hidden), limit)
}

// FetchDataSource returns the data source the id names. The lookup is
// scoped to the organisation, so another organisation's id is unknown.
func (i *input) FetchDataSource(dataSourceID xid.ID) (*datasource.DataSource, error) {
	ds, err := i.db.FetchDataSource(i.ctx, dataSourceID, i.orgID)
	if err != nil {
		if errutil.IsNotFound(err) {
			return nil, _errUnknownDataSource
		}

		return nil, fmt.Errorf("fetching data source: %w", err)
	}

	return ds, nil
}

// FetchDataSources returns every data source the organisation owns.
func (i *input) FetchDataSources() ([]datasource.DataSource, error) {
	return i.db.FetchDataSources(i.ctx, i.orgID)
}

// CheckDataSources refuses blocks, nested ones included, that name a
// data source the organisation does not own. It needs the database, so
// markup.Build cannot do it.
func (i *input) CheckDataSources(blocks []document.Block) error {
	for _, b := range blocks {
		if raw := b.Attrs.Get(document.AttrDataSourceID).String(); raw != "" {
			block := "metric block"
			if b.Type == document.BlockNodeLogBlock {
				block = "log block"
			}

			id, err := xid.FromString(raw)
			if err != nil {
				return fmt.Errorf("%s %s %q: %w", block, document.AttrDataSourceID, raw, err)
			}

			if _, err := i.FetchDataSource(id); err != nil {
				return fmt.Errorf("%s %s %q: %w", block, document.AttrDataSourceID, raw, err)
			}
		}

		if err := i.CheckDataSources(b.Content); err != nil {
			return err
		}
	}

	return nil
}

// DataSourceRunner returns the runner that reads the data source the id
// names, looked up through FetchDataSource.
func (i *input) DataSourceRunner(id xid.ID) (datasource.Runner, error) {
	ds, err := i.FetchDataSource(id)
	if err != nil {
		return nil, err
	}

	return i.runners.Runner(*ds), nil
}

// FetchDocument returns the document on its default branch. An id naming
// nothing the user can view is reported as such rather than in the
// driver's own words, which say nothing a caller can act on.
func (i *input) FetchDocument(documentID xid.ID) (*document.Document, error) {
	if err := i.AllowsDocumentRole(documentID, access.RoleViewer); err != nil {
		return nil, err
	}

	doc, err := i.db.FetchDocument(i.ctx, documentID, i.orgID, document.DefaultBranch)
	if err != nil {
		if errutil.IsNotFound(err) {
			return nil, i.unknownDocumentError(documentID)
		}

		return nil, err
	}

	return doc, nil
}

// AllowsDocumentRole checks that the user holds at least the given role on
// the document. A document hidden from them is unknown, like one that
// does not exist.
func (i *input) AllowsDocumentRole(documentID xid.ID, least access.Role) error {
	role, err := i.FetchDocumentRole(documentID)
	if err == nil {
		err = role.Allows(least)
	}

	if err != nil {
		if errutil.IsNotFound(err) {
			return i.unknownDocumentError(documentID)
		}

		if errors.Is(err, access.ErrInsufficientRole) {
			return fmt.Errorf("document %s needs the %s role: %w; ask one of its admins for it", documentID, least, err)
		}

		return err
	}

	return nil
}

// AllowsDocumentCreating checks that the user may add a document under the
// parent, which needs the editor role on it. A parent hidden from them is
// unknown, like one that does not exist.
func (i *input) AllowsDocumentCreating(parentID xid.ID) error {
	err := i.access.AllowsDocumentRole(i.ctx, i.UserID(), i.orgID, parentID, access.RoleEditor)
	if err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("parent %s: %w", parentID, _errUnknownParent)
		}

		if errors.Is(err, access.ErrInsufficientRole) {
			return fmt.Errorf("adding a document under %s needs the editor role on it: %w; ask one of its admins for it", parentID, err)
		}

		return err
	}

	return nil
}

// AllowsDocumentMoving checks that the user may move the document under the
// parent. Under the same parent it needs the editor role on the document. Under
// a new parent it needs the admin role on the document and the editor role on
// the parent, and at the top level only the admin role. A parent hidden from
// them is unknown, like one that does not exist.
func (i *input) AllowsDocumentMoving(doc *document.Document, parentID null.Value[xid.ID]) error {
	err := i.access.AllowsDocumentMoving(i.ctx, i.UserID(), i.orgID, doc.ID, doc.ParentID, parentID)
	switch {
	case err == nil:
		return nil
	case errutil.IsNotFound(err):
		return fmt.Errorf("new parent %s: %w", parentID.V, _errUnknownParent)
	case !errors.Is(err, access.ErrInsufficientRole):
		return err
	case doc.ParentID == parentID:
		return fmt.Errorf("document %s needs the editor role: %w; ask one of its admins for it", doc.ID, err)
	case !parentID.Valid:
		return fmt.Errorf("moving a document to the top level needs the admin role on it: %w; ask one of its admins for it", err)
	default:
		return fmt.Errorf("moving a document needs the admin role on it and the editor role on its new parent: %w; ask their admins for them", err)
	}
}

// AllowsDocumentDeleting checks that the user may delete the document together
// with everything below it.
func (i *input) AllowsDocumentDeleting(documentID xid.ID) error {
	err := i.access.AllowsDocumentDeleting(i.ctx, i.UserID(), i.orgID, documentID)
	if err != nil {
		if errors.Is(err, access.ErrRestrictedSubtree) {
			return fmt.Errorf("%w; ask one of them or an owner to delete it", err)
		}

		return err
	}

	return nil
}

// AllowsResourceManaging checks that the user owns the organisation or manages
// the resource.
func (i *input) AllowsResourceManaging(resource access.Resource) error {
	err := i.access.AllowsResourceManaging(i.ctx, i.UserID(), i.orgID, resource)
	if err != nil {
		if errors.Is(err, access.ErrForbiddenResource) {
			return fmt.Errorf("%s: %w; ask an owner to make you one of their managers", resource, err)
		}

		return err
	}

	return nil
}

// unknownDocumentError returns the error for a document_id that names
// no document. A branch id is an easy slip, since the two look alike. So when
// the id names a branch of a document the user can view, the error names
// that document instead.
func (i *input) unknownDocumentError(id xid.ID) error {
	doc, err := i.db.FetchDocumentByBranchID(i.ctx, id, i.orgID)
	if err != nil {
		if errutil.IsNotFound(err) {
			return ErrUnknownDocument
		}

		return fmt.Errorf("fetching branch: %w", err)
	}

	err = i.access.AllowsDocumentRole(i.ctx, i.UserID(), i.orgID, doc.ID, access.RoleViewer)
	if err != nil {
		if errutil.IsNotFound(err) {
			return ErrUnknownDocument
		}

		return err
	}

	return branchAsDocumentError{
		branch: doc,
	}
}

// FetchBranch returns the document on the branch branchID names. A branch id
// resolves on its own, so one belonging to another document is refused
// as unknown to this one, and an unknown branch is reported with the
// ones the document does have.
func (i *input) FetchBranch(documentID, branchID xid.ID) (*document.Document, error) {
	if doc, ok := i.branches[branchID]; ok && doc.ID == documentID {
		return doc, nil
	}

	if err := i.AllowsDocumentRole(documentID, access.RoleViewer); err != nil {
		return nil, err
	}

	doc, err := i.db.FetchDocumentByBranchID(i.ctx, branchID, i.orgID)
	if err != nil {
		if errutil.IsNotFound(err) {
			return nil, i.unknownBranchError(documentID, branchID)
		}

		return nil, err
	}

	if doc.ID != documentID {
		return nil, i.unknownBranchError(documentID, branchID)
	}

	if i.branches == nil {
		i.branches = map[xid.ID]*document.Document{}
	}

	i.branches[branchID] = doc

	return doc, nil
}

// unknownBranchError returns the error for a branch the document does
// not have. A document without branches is itself unknown, since every
// document has one.
func (i *input) unknownBranchError(documentID, branchID xid.ID) error {
	branches, err := i.FetchDocumentBranches(documentID)
	if err != nil {
		return err
	}

	return fmt.Errorf("branch %s: %w; the branches are %s", branchID, ErrUnknownBranch, branchLabels(branches))
}

// FetchDocumentBranches lists every branch of the document. A document the
// organisation does not have lists no branches, and is reported as
// unknown rather than as branchless.
func (i *input) FetchDocumentBranches(documentID xid.ID) ([]document.BranchSummary, error) {
	branches, err := i.db.FetchDocumentBranches(i.ctx, documentID, i.orgID)
	if err != nil {
		return nil, fmt.Errorf("fetching branches: %w", err)
	}

	if len(branches) == 0 {
		return nil, i.unknownDocumentError(documentID)
	}

	return branches, nil
}

// UpsertBase stores content as the caller's base of the branch, so a
// later write can tell what the caller changed.
func (i *input) UpsertBase(branchID xid.ID, content document.RootBlock) error {
	if err := i.bases.Set(i.ctx, i.baseKey(branchID), content); err != nil {
		return fmt.Errorf("storing the base: %w", err)
	}

	return nil
}

// FetchLiveBranch returns the document on the branch as its editors hold
// it now. The realtime service stores their edits a few seconds late, so
// it is asked to store them first.
func (i *input) FetchLiveBranch(documentID, branchID xid.ID) (*document.Document, error) {
	if err := i.applier.Flush(i.ctx, documentID, branchID); err != nil {
		return nil, fmt.Errorf("flushing the branch: %w", err)
	}

	delete(i.branches, branchID)

	return i.FetchBranch(documentID, branchID)
}

// UpsertBaseBlock stores b in the caller's base of the branch, in place of
// the block with its uid. A base without that block gets b at its end,
// in place of any blocks inside b, and a missing base starts with b alone.
func (i *input) UpsertBaseBlock(branchID xid.ID, b document.Block) error {
	content, err := i.bases.Get(i.ctx, i.baseKey(branchID))
	if err != nil {
		if !errutil.IsNotFound(err) {
			return fmt.Errorf("fetching the base: %w", err)
		}

		content = &document.RootBlock{Type: document.BlockNodeDoc}
	}

	if uid, ok := b.UID(); ok {
		if _, found := content.FindByUID(uid); found {
			return i.UpsertBase(branchID, edit.Replace(uid, b, document.Block{}).Replay(*content))
		}
	}

	// the base may hold blocks inside b from an earlier read, and it
	// must hold one copy of each.
	for _, id := range markup.IDs([]document.Block{b}) {
		*content = edit.Delete(id).Replay(*content)
	}

	content.Content = append(content.Content, b)

	return i.UpsertBase(branchID, *content)
}

// FetchBaseBlock returns stored as the caller's base of the branch holds
// it. It refuses a block the base does not hold.
func (i *input) FetchBaseBlock(branchID xid.ID, stored document.Block) (document.Block, error) {
	content, err := i.bases.Get(i.ctx, i.baseKey(branchID))
	if err != nil {
		if errutil.IsNotFound(err) {
			return document.Block{}, _errUnreadBlock
		}

		return document.Block{}, fmt.Errorf("fetching the base: %w", err)
	}

	uid, ok := stored.UID()
	if !ok {
		return document.Block{}, _errUnreadBlock
	}

	b, ok := content.FindByUID(uid)
	if !ok || b.Type != stored.Type {
		return document.Block{}, _errUnreadBlock
	}

	return b, nil
}

// updateBase replays ops onto the caller's base of the branch, since the
// caller knows what it wrote. Without a base there is nothing to update.
func (i *input) updateBase(branchID xid.ID, ops []edit.Operation) error {
	content, err := i.bases.Get(i.ctx, i.baseKey(branchID))
	if err != nil {
		if errutil.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("fetching the base: %w", err)
	}

	for _, op := range ops {
		*content = op.Replay(*content)
	}

	return i.UpsertBase(branchID, *content)
}

// baseKey returns the store key of the caller's base of the branch. It
// holds the client id, so two MCP clients of one user keep separate
// bases.
func (i *input) baseKey(branchID xid.ID) string {
	return strings.Join([]string{string(i.actor.Kind), i.actor.UserID.String, i.actor.ClientID.String, branchID.String()}, "/")
}

// DescendantCount reports how many documents sit under the named one at
// any depth. A document that is not in the tree has none, which is what
// a caller asking about a missing id should hear.
func (i *input) DescendantCount(id xid.ID) (int, error) {
	tree, err := i.db.FetchDocumentTree(i.ctx, i.orgID)
	if err != nil {
		return 0, fmt.Errorf("fetching document tree: %w", err)
	}

	for _, s := range tree.Descendants() {
		if s.ID == id {
			return len(s.Children.Descendants()), nil
		}
	}

	return 0, nil
}

// FetchDocumentTree returns the documents the user is shown as a nested
// summary tree, each with the user's role. A hidden one that holds a
// shown one is a placeholder with its name only.
func (i *input) FetchDocumentTree() (document.Summaries, error) {
	tree, err := i.db.FetchDocumentTree(i.ctx, i.orgID)
	if err != nil {
		return nil, err
	}

	roles, err := i.access.FetchDocumentRoles(i.ctx, i.UserID(), i.orgID)
	if err != nil {
		return nil, fmt.Errorf("fetching document roles: %w", err)
	}

	return tree.Shown(roles), nil
}

// FetchDocumentRole returns the role the user holds on the document.
func (i *input) FetchDocumentRole(documentID xid.ID) (access.Role, error) {
	if role, ok := i.roles[documentID]; ok {
		return role, nil
	}

	role, err := i.access.FetchDocumentRole(i.ctx, i.UserID(), i.orgID, documentID)
	if err != nil {
		return "", err
	}

	if i.roles == nil {
		i.roles = map[xid.ID]access.Role{}
	}

	i.roles[documentID] = role

	return role, nil
}

// FetchBranchesByDocument returns every branch of the organisation's
// documents, keyed by document, each document's default branch first.
func (i *input) FetchBranchesByDocument() (map[xid.ID][]document.BranchSummary, error) {
	branches, err := i.db.FetchDocumentBranchesByOrganizationID(i.ctx, i.orgID)
	if err != nil {
		return nil, fmt.Errorf("fetching branches: %w", err)
	}

	out := make(map[xid.ID][]document.BranchSummary)

	for _, b := range branches {
		out[b.DocumentID] = append(out[b.DocumentID], b)
	}

	return out, nil
}

// FetchDocumentChildren returns the direct children of parentID the user
// is shown, as FetchDocumentTree shows them. A parent the user is not
// shown is refused rather than listed as childless.
func (i *input) FetchDocumentChildren(parentID null.Value[xid.ID]) (document.Summaries, error) {
	roles, err := i.access.FetchDocumentRoles(i.ctx, i.UserID(), i.orgID)
	if err != nil {
		return nil, fmt.Errorf("fetching document roles: %w", err)
	}

	if _, ok := roles[parentID.V]; !ok {
		return nil, fmt.Errorf("parent %s: %w", parentID.V, ErrUnknownDocument)
	}

	children, err := i.db.FetchDocumentTreeByDocumentParentID(i.ctx, parentID, i.orgID)
	if err != nil {
		return nil, err
	}

	return children.Shown(roles), nil
}

// CreateDocument inserts the document, its first history entry, a copy
// of its parent's rules and its search job in one transaction, after
// checking the parent exists.
func (i *input) CreateDocument(doc document.Document) error {
	if doc.ParentID.Valid {
		if err := i.AllowsDocumentCreating(doc.ParentID.V); err != nil {
			return err
		}
	}

	tx, err := sqlutil.BeginTx[Tx](i.ctx, i.db)
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", err)
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	if err := tx.InsertDocument(i.ctx, doc); err != nil {
		return fmt.Errorf("inserting document: %w", err)
	}

	if _, err := tx.RecordDocumentBranchHistoryEntry(
		i.ctx,
		doc.BranchID,
		i.orgID,
		i.actor.UserID,
		true,
	); err != nil {
		return fmt.Errorf("recording history entry: %w", err)
	}

	if err := tx.InsertDocumentActivityEntries(i.ctx, activity.NewDocumentCreated(i.actor, doc)); err != nil {
		return fmt.Errorf("recording the creation: %w", err)
	}

	// a nested document inherits its parent's rules.
	if !doc.ParentID.Valid {
		if err := tx.ReplaceDocumentRules(i.ctx, i.actor, access.CreatorRules(doc.ID, i.UserID()), i.orgID); err != nil {
			return fmt.Errorf("setting the rules: %w", err)
		}
	}

	// without this the document is invisible to search until someone
	// edits it, since only the persist path queues a job.
	if err := i.searchQueue.Enqueue(i.ctx, tx, search.BranchScope(i.orgID, doc.ID, doc.BranchID)); err != nil {
		return fmt.Errorf("enqueuing search job: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing: %w", err)
	}

	i.notifyTreeChange()

	return nil
}

// DeleteDocument removes the document and its subtree, and queues their
// search removal in the same transaction, since nothing else knows the
// ids after the commit. A delete that matched nothing is an error.
func (i *input) DeleteDocument(id xid.ID) error {
	// the lookup tells a branch id given by mistake apart from an unknown
	// document, which the delete alone cannot.
	if _, err := i.FetchDocument(id); err != nil {
		return err
	}

	if err := i.AllowsDocumentDeleting(id); err != nil {
		return err
	}

	tx, err := sqlutil.BeginTx[Tx](i.ctx, i.db)
	if err != nil {
		return err
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	ids, err := tx.DeleteDocument(i.ctx, id, i.orgID)
	if err != nil {
		return err
	}

	if len(ids) == 0 {
		return ErrUnknownDocument
	}

	for _, id := range ids {
		if err := i.searchQueue.Enqueue(i.ctx, tx, search.DocumentScope(i.orgID, id)); err != nil {
			return fmt.Errorf("enqueuing search job: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing: %w", err)
	}

	i.notifyTreeChange()

	return nil
}

// MoveDocument re-parents the document. It refuses a move the user may
// not make, a missing parent and a parent inside the document's own
// subtree.
func (i *input) MoveDocument(doc *document.Document, parentID null.Value[xid.ID]) error {
	if err := i.AllowsDocumentMoving(doc, parentID); err != nil {
		return err
	}

	if parentID.Valid {
		cycle, err := i.db.CheckDocumentCycle(i.ctx, doc.ID, parentID.V, i.orgID)
		if err != nil {
			return fmt.Errorf("checking parent: %w", err)
		}

		if cycle {
			return _errCyclicParent
		}
	}

	if err := i.db.UpdateDocumentParentID(i.ctx, i.actor, doc.ID, parentID, i.orgID); err != nil {
		return fmt.Errorf("updating parent: %w", err)
	}

	// a tag lists each tagged document with its subtree, filtered by
	// roles the move may change. A document that inherits takes its new
	// parent's rules.
	if doc.ParentID != parentID {
		// the move can change the rules the document and its subtree
		// follow, so a role read before it no longer holds.
		i.roles = nil

		i.notifyTagTreeChange()
		i.resetConnections(doc.ID)

		if i.documentAccess != nil {
			i.documentAccess.NotifyDocumentAccessChange(i.ctx, i.orgID, doc.ID)
		}
	}

	i.notifyTreeChange()

	return nil
}

// resetConnections drops the connections to a moved document and to every
// document that follows its rules, so each one learns its new role. The
// move has landed, so a failure is only logged.
func (i *input) resetConnections(documentID xid.ID) {
	ctx := context.WithoutCancel(i.ctx)

	ids, err := i.db.FetchInheritingDocumentIDs(ctx, documentID, i.orgID)
	if err != nil {
		logutil.Critical(i.log, err).Error("cannot fetch the documents whose connections to reset")
		return
	}

	if err = i.realtime.ResetConnections(ctx, ids, nil); err != nil {
		logutil.Critical(i.log, err).Error("cannot reset document connections")
	}
}

// RenameDocument sets the document's name and icon through the realtime
// service, so an open editor shows them as they land. An empty name or
// icon stays as it is.
func (i *input) RenameDocument(doc *document.Document, name, icon string) error {
	var ops []edit.Operation

	if name != "" {
		ops = append(ops, edit.SetName(name))
	}

	if icon != "" {
		ops = append(ops, edit.SetIcon(icon))
	}

	if len(ops) == 0 {
		return nil
	}

	if err := i.ApplyEdit(doc.ID, doc.BranchID, ops); err != nil {
		return err
	}

	i.notifyTreeChange()

	return nil
}

// Warn records something a tool carried on through.
func (i *input) Warn(msg string, attrs ...slog.Attr) {
	i.log.LogAttrs(i.ctx, slog.LevelWarn, msg,
		append([]slog.Attr{slog.String("tool", string(i.name))}, attrs...)...)
}

// AllowsBranchWriting checks that the document's branch takes writes.
func (i *input) AllowsBranchWriting(doc *document.Document) error {
	if doc.Protected {
		return i.protectedBranchError(doc)
	}

	return nil
}

// protectedBranchError returns the refusal of a write to a protected
// branch, naming the branches that take writes, if any.
func (i *input) protectedBranchError(doc *document.Document) error {
	branches, err := i.FetchDocumentBranches(doc.ID)
	if err != nil {
		return fmt.Errorf("branch %s: %w; %w", doc.BranchName, _errBranchProtected, err)
	}

	open := slices.DeleteFunc(branches, func(b document.BranchSummary) bool { return b.Protected })
	if len(open) == 0 {
		return fmt.Errorf("branch %s: %w; the document has no unprotected branch to write to", doc.BranchName, _errBranchProtected)
	}

	return fmt.Errorf("branch %s: %w; write to one of %s", doc.BranchName, _errBranchProtected, branchLabels(open))
}

// ApplyEdit ships the operations to the branch, scoped to the
// organisation. If Node refuses one, it returns that one and nothing was
// applied.
func (i *input) ApplyEdit(documentID, branchID xid.ID, ops []edit.Operation) error {
	doc, err := i.FetchBranch(documentID, branchID)
	if err != nil {
		return fmt.Errorf("fetching document: %w", err)
	}

	if err = i.AllowsDocumentRole(documentID, access.RoleEditor); err != nil {
		return err
	}

	// Node applies the batch to the live Y.Doc even on a protected
	// branch and only refuses the persist, so the edit would show and
	// then vanish. It is refused here instead.
	if err = i.AllowsBranchWriting(doc); err != nil {
		return err
	}

	res, err := i.applier.Apply(
		i.ctx,
		documentID,
		branchID,
		ops,
		i.actor,
		false,
	)
	if err != nil {
		return fmt.Errorf("applying edit: %w", err)
	}

	// an operation refused is a failed call: the MCP bridge then marks
	// the result isError, and the assistant sees a failure it can
	// correct. A batch applies whole or not at all, so nothing landed.
	if err := res.Err(len(ops)); err != nil {
		return fmt.Errorf("applying edit: %w", err)
	}

	// the edit landed, so failing the call would make the caller send it
	// again.
	if err := i.updateBase(branchID, ops); err != nil {
		i.log.Error(
			"cannot update the base",
			slog.String("error", err.Error()),
		)
	}

	i.log.Debug(
		"edit applied",
		slog.String("document_id", documentID.String()),
		slog.String("branch_id", branchID.String()),
		slog.Int("op_count", len(ops)),
	)

	return nil
}

// notifyTreeChange invokes the tree notifier when one is configured. A
// nil notifier does nothing, so tests that wire none do not trip.
func (i *input) notifyTreeChange() {
	if i.tree == nil {
		return
	}

	i.tree.NotifyTreeChange(i.orgID)
}

// FetchTagTree returns every tag in the organisation in display order, each
// with the documents whose default branch carries it and whether the
// session's user hides it.
func (i *input) FetchTagTree() (tag.Summaries, error) {
	tree, err := i.db.FetchTagTree(i.ctx, i.orgID, i.UserID())
	if err != nil {
		return nil, err
	}

	roles, err := i.access.FetchDocumentRoles(i.ctx, i.UserID(), i.orgID)
	if err != nil {
		return nil, fmt.Errorf("fetching document roles: %w", err)
	}

	return tree.Shown(roles), nil
}

// FetchTag returns the tag the id names, with every document carrying it,
// hidden ones included, so a delete card counts every page it changes. The
// tree is the one read that carries a tag's name, colour and documents
// together, so a lookup walks it rather than asking for a second shape.
func (i *input) FetchTag(tagID xid.ID) (*tag.Summary, error) {
	tree, err := i.db.FetchTagTree(i.ctx, i.orgID, i.UserID())
	if err != nil {
		return nil, fmt.Errorf("fetching tags: %w", err)
	}

	for _, s := range tree {
		if s.ID == tagID {
			return &s, nil
		}
	}

	return nil, fmt.Errorf("tag %s: %w", tagID, ErrUnknownTag)
}

// FetchVariableTree returns the organisation's variable groups in order,
// each with its variables, their options and the user's own values.
func (i *input) FetchVariableTree() (variable.Tree, error) {
	return i.variableMan.FetchTree(i.ctx, i.orgID, i.UserID())
}

// VariableValues returns the value of each of the user's variables. It
// is empty when no text references a variable, so the tree is fetched
// only when one does.
func (i *input) VariableValues(texts ...string) (map[string]string, error) {
	if !variable.HasReference(texts...) {
		return map[string]string{}, nil
	}

	vars, err := i.FetchVariableTree()
	if err != nil {
		return nil, err
	}

	return vars.Values(nil)
}

// SubstituteVariables returns the texts with the user's variables written in
// safely for the query language of ty.
func (i *input) SubstituteVariables(ty datasource.Type, texts ...string) ([]string, error) {
	values, err := i.VariableValues(texts...)
	if err != nil {
		return nil, err
	}

	return variable.Substitute(values, ty.QueryStrings(), texts...)
}

// FetchVariableGroup returns the variable group the id names, with its
// variables.
func (i *input) FetchVariableGroup(groupID xid.ID) (*variable.GroupTree, error) {
	tree, err := i.FetchVariableTree()
	if err != nil {
		return nil, fmt.Errorf("fetching variables: %w", err)
	}

	for _, g := range tree {
		if g.ID == groupID {
			return &g, nil
		}
	}

	return nil, fmt.Errorf("variable group %s: %w", groupID, ErrUnknownVariableGroup)
}

// FetchVariable returns the variable the id names, with its options and
// the user's own value.
func (i *input) FetchVariable(variableID xid.ID) (*variable.Entry, error) {
	tree, err := i.FetchVariableTree()
	if err != nil {
		return nil, fmt.Errorf("fetching variables: %w", err)
	}

	for _, g := range tree {
		for _, v := range g.Variables {
			if v.ID == variableID {
				return &v, nil
			}
		}
	}

	return nil, fmt.Errorf("variable %s: %w", variableID, ErrUnknownVariable)
}

// CreateVariableGroup creates a variable group at the end of the
// organisation's groups.
func (i *input) CreateVariableGroup(inp variable.GroupCreateInput) (*variable.Group, error) {
	if err := i.AllowsResourceManaging(access.ResourceVariables); err != nil {
		return nil, err
	}

	return i.variableMan.CreateGroup(i.ctx, inp, i.orgID, i.UserID())
}

// UpdateVariableGroup renames and/or recolours the variable group the id
// names.
func (i *input) UpdateVariableGroup(groupID xid.ID, inp variable.GroupUpdateInput) error {
	if err := i.AllowsResourceManaging(access.ResourceVariables); err != nil {
		return err
	}

	if err := i.variableMan.UpdateGroup(i.ctx, groupID, inp, i.orgID); err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("variable group %s: %w", groupID, ErrUnknownVariableGroup)
		}

		return err
	}

	return nil
}

// DeleteVariableGroup deletes the empty variable group the id names.
func (i *input) DeleteVariableGroup(groupID xid.ID) error {
	if err := i.AllowsResourceManaging(access.ResourceVariables); err != nil {
		return err
	}

	if err := i.variableMan.DeleteGroup(i.ctx, groupID, i.orgID); err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("variable group %s: %w", groupID, ErrUnknownVariableGroup)
		}

		return err
	}

	return nil
}

// CreateVariable creates a variable at the end of its group.
func (i *input) CreateVariable(inp variable.Input) (*variable.Variable, error) {
	if err := i.AllowsResourceManaging(access.ResourceVariables); err != nil {
		return nil, err
	}

	v, err := i.variableMan.CreateVariable(i.ctx, inp, i.orgID, i.UserID())
	if err != nil {
		if errutil.IsNotFound(err) {
			return nil, fmt.Errorf("variable group %s: %w", inp.GroupID, ErrUnknownVariableGroup)
		}

		return nil, err
	}

	return v, nil
}

// UpdateVariable replaces the definition of the variable the id names. A
// not-found names the group when it is the group that is missing.
func (i *input) UpdateVariable(variableID xid.ID, inp variable.Input) error {
	if err := i.AllowsResourceManaging(access.ResourceVariables); err != nil {
		return err
	}

	err := i.variableMan.UpdateVariable(i.ctx, variableID, inp, i.orgID)
	if err == nil {
		return nil
	}

	if !errutil.IsNotFound(err) {
		return err
	}

	if _, gerr := i.FetchVariableGroup(inp.GroupID); gerr != nil {
		return gerr
	}

	return fmt.Errorf("variable %s: %w", variableID, ErrUnknownVariable)
}

// DeleteVariable deletes the variable the id names, with its options and
// every user's value.
func (i *input) DeleteVariable(variableID xid.ID) error {
	if err := i.AllowsResourceManaging(access.ResourceVariables); err != nil {
		return err
	}

	if err := i.variableMan.DeleteVariable(i.ctx, variableID, i.orgID); err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("variable %s: %w", variableID, ErrUnknownVariable)
		}

		return err
	}

	return nil
}

// SetVariableValue sets the user's own value of the variable the id names.
func (i *input) SetVariableValue(variableID xid.ID, value string) error {
	if err := i.variableMan.SetValue(i.ctx, variableID, value, i.orgID, i.UserID()); err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("variable %s: %w", variableID, ErrUnknownVariable)
		}

		return err
	}

	return nil
}

// SetVariableDefault sets the default of the variable the id names, the
// value everyone without their own sees.
func (i *input) SetVariableDefault(variableID xid.ID, value string) error {
	if err := i.AllowsResourceManaging(access.ResourceVariables); err != nil {
		return err
	}

	if err := i.variableMan.SetDefaultValue(i.ctx, variableID, value, i.orgID); err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("variable %s: %w", variableID, ErrUnknownVariable)
		}

		return err
	}

	return nil
}

// ResetVariableValue removes the user's own value of the variable the id
// names, so they see its default again.
func (i *input) ResetVariableValue(variableID xid.ID) error {
	if err := i.variableMan.ResetValue(i.ctx, variableID, i.orgID, i.UserID()); err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("variable %s: %w", variableID, ErrUnknownVariable)
		}

		return err
	}

	return nil
}

// FetchBranchTags returns the tags the branch branchID names carries, in the
// tags' display order.
func (i *input) FetchBranchTags(documentID, branchID xid.ID) ([]tag.Tag, error) {
	return i.db.FetchBranchTags(i.ctx, i.orgID, documentID, branchID)
}

// CreateTag inserts the tag at the end of the organisation's tags. A
// name the organisation already uses is refused in the repository's own
// words, which name the clash.
func (i *input) CreateTag(t tag.Tag) error {
	if err := i.AllowsResourceManaging(access.ResourceTags); err != nil {
		return err
	}

	if err := i.db.InsertTag(i.ctx, t); err != nil {
		return err
	}

	i.notifyTagTreeChange()

	return nil
}

// UpdateTag renames and/or recolours the tag the id names.
func (i *input) UpdateTag(tagID xid.ID, inp tag.UpdateInput) error {
	if err := i.AllowsResourceManaging(access.ResourceTags); err != nil {
		return err
	}

	t, err := i.db.FetchTag(i.ctx, tagID, i.orgID)
	if err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("tag %s: %w", tagID, ErrUnknownTag)
		}

		return err
	}

	nt, err := t.ApplyUpdate(inp)
	if err != nil {
		return err
	}

	if err = i.db.UpdateTag(i.ctx, nt); err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("tag %s: %w", tagID, ErrUnknownTag)
		}

		return err
	}

	i.notifyTagTreeChange()

	return nil
}

// DeleteTag removes the tag the id names together with every assignment
// of it.
func (i *input) DeleteTag(tagID xid.ID) error {
	if err := i.AllowsResourceManaging(access.ResourceTags); err != nil {
		return err
	}

	if err := i.db.DeleteTag(i.ctx, tagID, i.orgID); err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("tag %s: %w", tagID, ErrUnknownTag)
		}

		return err
	}

	i.notifyTagTreeChange()

	return nil
}

// AssignTag makes the branch branchID names carry the tag. The branch is
// resolved first so an unknown document or branch is reported as such;
// what the repository then fails to find can only be the tag.
func (i *input) AssignTag(documentID, branchID, tagID xid.ID) error {
	doc, err := i.FetchBranch(documentID, branchID)
	if err != nil {
		return err
	}

	if err = i.AllowsDocumentRole(documentID, access.RoleEditor); err != nil {
		return err
	}

	if err = doc.AllowsDocumentChange(); err != nil {
		return i.protectedBranchError(doc)
	}

	tx, err := sqlutil.BeginTx[Tx](i.ctx, i.db)
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", err)
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	changed, err := tx.AssignBranchTag(i.ctx, i.orgID, doc.ID, doc.BranchID, tagID)
	if err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("tag %s: %w", tagID, ErrUnknownTag)
		}

		return err
	}

	if changed {
		if err = tx.RecordDocumentTagChange(i.ctx, i.actor, activity.TypeTagAssigned, *doc, tagID); err != nil {
			return fmt.Errorf("recording the tag change: %w", err)
		}
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("committing: %w", err)
	}

	i.notifyTagTreeChange()
	i.notifyBranchTagsChange(doc.ID, doc.BranchID)

	return nil
}

// UnassignTag stops the branch branchID names carrying the tag. The
// repository treats a tag the branch does not carry as nothing to do, so
// the tag is looked up here for the call to report an id that names
// nothing.
func (i *input) UnassignTag(documentID, branchID, tagID xid.ID) error {
	doc, err := i.FetchBranch(documentID, branchID)
	if err != nil {
		return err
	}

	if err = i.AllowsDocumentRole(documentID, access.RoleEditor); err != nil {
		return err
	}

	if err = doc.AllowsDocumentChange(); err != nil {
		return i.protectedBranchError(doc)
	}

	if _, err = i.FetchTag(tagID); err != nil {
		return err
	}

	tx, err := sqlutil.BeginTx[Tx](i.ctx, i.db)
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", err)
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	changed, err := tx.UnassignBranchTag(i.ctx, i.orgID, doc.ID, doc.BranchID, tagID)
	if err != nil {
		return err
	}

	if changed {
		if err = tx.RecordDocumentTagChange(i.ctx, i.actor, activity.TypeTagUnassigned, *doc, tagID); err != nil {
			return fmt.Errorf("recording the tag change: %w", err)
		}
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("committing: %w", err)
	}

	i.notifyTagTreeChange()
	i.notifyBranchTagsChange(doc.ID, doc.BranchID)

	return nil
}

// MoveTag moves the tag to the given position among the organisation's
// tags, which are then rewritten in the resulting order. The position is
// a 0-based index into the display order, and one outside it is refused.
func (i *input) MoveTag(tagID xid.ID, sortIndex int) error {
	if err := i.AllowsResourceManaging(access.ResourceTags); err != nil {
		return err
	}

	tree, err := i.FetchTagTree()
	if err != nil {
		return fmt.Errorf("fetching tags: %w", err)
	}

	moved, err := tree.Swap(tagID, sortIndex)
	if err != nil {
		if errutil.IsNotFound(err) {
			return fmt.Errorf("tag %s: %w", tagID, ErrUnknownTag)
		}

		return err
	}

	if err := i.db.UpdateTagTree(i.ctx, moved, i.orgID); err != nil {
		return err
	}

	i.notifyTagTreeChange()

	return nil
}

// notifyTagTreeChange invokes the tag notifier when one is configured.
// A nil notifier silently no-ops, like the document tree's.
func (i *input) notifyTagTreeChange() {
	if i.tags == nil {
		return
	}

	i.tags.NotifyTreeChange(i.orgID)
}

// notifyBranchTagsChange invokes the tag notifier for one branch's tags
// when one is configured. A nil notifier silently no-ops.
func (i *input) notifyBranchTagsChange(documentID, branchID xid.ID) {
	if i.tags == nil {
		return
	}

	i.tags.NotifyBranchTagsChange(i.orgID, documentID, branchID)
}

// FetchHooks returns every hook on the branch branchID names, refusing a
// branch the document does not have.
func (i *input) FetchHooks(documentID, branchID xid.ID) ([]hook.Hook, error) {
	doc, err := i.FetchBranch(documentID, branchID)
	if err != nil {
		return nil, err
	}

	hooks, err := i.db.FetchDocumentHooksByBranchID(i.ctx, doc.BranchID, i.orgID)
	if err != nil {
		return nil, fmt.Errorf("fetching hooks: %w", err)
	}

	return hooks, nil
}

// FetchHook returns the hook the id names on the document. The lookup is
// scoped to the organisation, and a hook of another document, or of a
// document that was deleted and left it behind, is refused as unknown to
// the one addressed.
func (i *input) FetchHook(documentID, hookID xid.ID) (*hook.Hook, error) {
	if err := i.AllowsDocumentRole(documentID, access.RoleViewer); err != nil {
		return nil, err
	}

	hk, err := i.db.FetchDocumentHook(i.ctx, hookID, i.orgID)
	if err != nil {
		if errutil.IsNotFound(err) {
			return nil, fmt.Errorf("hook %s on document %s: %w", hookID, documentID, _errUnknownHook)
		}

		return nil, fmt.Errorf("fetching hook: %w", err)
	}

	if !hk.DocumentID.Valid || hk.DocumentID.V != documentID {
		return nil, fmt.Errorf("hook %s on document %s: %w", hookID, documentID, _errUnknownHook)
	}

	return hk, nil
}

// CreateHook creates a hook on the branch branchID names, anchored to the
// block blockUID names when one is given. The branch is checked here, so
// a hook cannot land on a branch of another document. A type whose
// integration the deployment lacks is refused before anything is created.
func (i *input) CreateHook(documentID, branchID xid.ID, blockUID string, tp hook.Type, settings processor.Settings) (*hook.Hook, error) {
	doc, err := i.FetchBranch(documentID, branchID)
	if err != nil {
		return nil, err
	}

	if err = i.AllowsDocumentRole(documentID, access.RoleEditor); err != nil {
		return nil, err
	}

	// the manager refuses this too, but this error names the branches
	// that take the change.
	if err = doc.AllowsDocumentChange(); err != nil {
		return nil, i.protectedBranchError(doc)
	}

	// the manager would refuse this too, but the integration's own error
	// tells the model what is missing.
	switch tp {
	case hook.TypeGithubTracking:
		if !i.githubMan.Configured() {
			return nil, fmt.Errorf("%s: %w", tp, github.ErrNotConfigured)
		}
	case hook.TypeURLWatcher:
		if !i.webchangeClient.Configured() {
			return nil, fmt.Errorf("%s: %w", tp, webchange.ErrNotConfigured)
		}
	case hook.TypeScheduledReminder, hook.TypeContainerImageWatcher:
		// nothing outside the deployment to check.
	}

	hk, err := i.hookMan.CreateHook(i.ctx, hook.CreateInput{
		Type:     tp,
		BranchID: doc.BranchID,
		BlockID:  null.NewString(blockUID, blockUID != ""),
		Settings: settings,
	}, doc.ID, i.orgID, i.actor)
	if err != nil {
		if errors.Is(err, hook.ErrBlockNotFound) {
			return nil, fmt.Errorf("block %s: %w", blockUID, _errUnknownBlock)
		}

		return nil, err
	}

	return hk, nil
}

// UpdateHook replaces the hook's settings and resets its triggered flag and
// state, as a fresh hook with those settings would have them.
func (i *input) UpdateHook(hk *hook.Hook, settings processor.Settings) error {
	if err := i.AllowsDocumentRole(hk.DocumentID.V, access.RoleEditor); err != nil {
		return err
	}

	updated, err := i.hookMan.UpdateHook(i.ctx, hk.ID, hk.DocumentID.V, i.orgID, hook.UpdateInput{Settings: settings}, i.actor)
	if err != nil {
		return err
	}

	*hk = *updated

	return nil
}

// ResetHook restores the hook's triggered flag and state, keeping its
// settings.
func (i *input) ResetHook(hk *hook.Hook) error {
	if err := i.AllowsDocumentRole(hk.DocumentID.V, access.RoleEditor); err != nil {
		return err
	}

	reset, err := i.hookMan.ResetHook(i.ctx, hk.ID, hk.DocumentID.V, i.orgID, i.actor)
	if err != nil {
		return err
	}

	*hk = *reset

	return nil
}

// DeleteHook tears down what the hook holds outside the document and
// removes its row. A hook on a protected branch stays, as the manager
// would keep it, and the error names the branches that take changes.
func (i *input) DeleteHook(hk *hook.Hook) error {
	if err := i.AllowsDocumentRole(hk.DocumentID.V, access.RoleEditor); err != nil {
		return err
	}

	if hk.BranchID.Valid {
		doc, err := i.FetchBranch(hk.DocumentID.V, hk.BranchID.V)
		if err != nil {
			return err
		}

		if err = doc.AllowsDocumentChange(); err != nil {
			return i.protectedBranchError(doc)
		}
	}

	if err := i.hookMan.DeleteHook(i.ctx, hk.ID, hk.DocumentID.V, i.orgID, i.actor); err != nil {
		return err
	}

	return nil
}

// branchLabels lists the branches, each as "name (id)": the name is what
// a person calls it and the id is what a tool call takes.
func branchLabels(branches []document.BranchSummary) string {
	labels := make([]string, 0, len(branches))

	for _, b := range branches {
		labels = append(labels, fmt.Sprintf("%s (%s)", b.BranchName, b.BranchID))
	}

	return strings.Join(labels, ", ")
}

// branchAsDocumentError is the error for a document id that names a
// branch. It unwraps to ErrUnknownDocument, so the id still counts as an
// unknown document. But its message replaces that error's text, because
// the next step is not list_documents.
type branchAsDocumentError struct {
	branch *document.Document
}

// Error names the branch's document and the ids to pass instead.
func (e branchAsDocumentError) Error() string {
	return fmt.Sprintf(
		"id %s is a branch of document %s (%q); pass %s as document_id and %s as branch_id",
		e.branch.BranchID, e.branch.ID, e.branch.DocumentName, e.branch.ID, e.branch.BranchID,
	)
}

// Unwrap returns ErrUnknownDocument.
func (e branchAsDocumentError) Unwrap() error {
	return ErrUnknownDocument
}

// DataSourceRunners hands out the runner for a data source. The
// datasource package's Manager satisfies it.
//
//go:generate ../../../scripts/codegen/mock -t internal DataSourceRunners data_source_runners
type DataSourceRunners interface {
	// Runner should return the runner that operates the given data
	// source.
	Runner(ds datasource.DataSource) datasource.Runner
}

// DB is the persistence surface the tools require, composed from the
// surfaces below. The db package's agent satisfies it.
//
//go:generate ../../../scripts/codegen/mock -t both DB db
type DB interface {
	sqlutil.DB
	MemberDB
	DocumentDB
	DataSourceDB
	TagDB
	HookDB
}

// MemberDB is the membership a chat checks before each message.
type MemberDB interface {
	// CheckOrganizationMember should report whether a user is a member
	// of an organization.
	CheckOrganizationMember(ctx context.Context, organizationID, userID string) (bool, error)
}

// DocumentDB is the document tree, its branches and their content as
// the tools read and change them.
type DocumentDB interface {
	// FetchDocumentTree should return all documents for the org as a
	// nested summary tree (sort_index order). Used by
	// list_documents.
	FetchDocumentTree(ctx context.Context, organizationID string) (document.Summaries, error)

	// FetchDocumentTreeByDocumentParentID should return the children of
	// parentID within the org (nil parentID = top-level). Used by
	// list_documents.
	FetchDocumentTreeByDocumentParentID(ctx context.Context, parentID null.Value[xid.ID], organizationID string) (document.Summaries, error)

	// FetchDocument should return the document on the named branch.
	// Used by the document-level tools, which act on the default
	// branch.
	FetchDocument(ctx context.Context, id xid.ID, organizationID, branchName string) (*document.Document, error)

	// FetchDocumentBranches should list the document's branches. Used
	// by get_document, and to tell an unknown branch from an unknown
	// document.
	FetchDocumentBranches(ctx context.Context, docID xid.ID, organizationID string) ([]document.BranchSummary, error)

	// FetchDocumentBranchesByOrganizationID should list every branch of
	// the organisation's documents, each document's default branch first.
	// Used by list_documents and search_documents.
	FetchDocumentBranchesByOrganizationID(ctx context.Context, organizationID string) ([]document.BranchSummary, error)

	// FetchDocumentByBranchID should return the document the branch id
	// names, on that branch. Used for every branch-targeted call.
	FetchDocumentByBranchID(ctx context.Context, branchID xid.ID, organizationID string) (*document.Document, error)

	// UpdateDocumentParentID should re-parent a document. Used by
	// update_document.
	UpdateDocumentParentID(ctx context.Context, actor activity.Actor, id xid.ID, parentID null.Value[xid.ID], organizationID string) error

	// CheckDocumentCycle should report whether making parentID the parent
	// of id would create a cycle in the document tree. Used by
	// update_document to reject self and descendant parents.
	CheckDocumentCycle(ctx context.Context, id, parentID xid.ID, organizationID string) (bool, error)

	// FetchInheritingDocumentIDs should retrieve the IDs of a document
	// and of every document below it that follows the same rules.
	FetchInheritingDocumentIDs(ctx context.Context, id xid.ID, organizationID string) ([]xid.ID, error)
}

// DataSourceDB is the organisation's data sources as the tools look
// them up.
type DataSourceDB interface {
	// FetchDataSource should return a data source by id within the org.
	// Used by every data-source tool to resolve what it was asked about.
	FetchDataSource(ctx context.Context, id xid.ID, organizationID string) (*datasource.DataSource, error)

	// FetchDataSources should return every data source the org owns.
	// Used by list_data_sources.
	FetchDataSources(ctx context.Context, organizationID string) ([]datasource.DataSource, error)
}

// TagDB is the organisation's tags and their branch assignments as the
// tools read and change them.
type TagDB interface {
	// FetchTagTree should return the org's tags in display order, each
	// with the documents whose default branch carries it and whether the
	// given user hides it. Used by list_tags and every tag lookup.
	FetchTagTree(ctx context.Context, organizationID, userID string) (tag.Summaries, error)

	// FetchTag should return one tag of the org. Used by update_tag.
	FetchTag(ctx context.Context, id xid.ID, organizationID string) (*tag.Tag, error)

	// FetchBranchTags should return the tags a document's branch carries
	// in the tags' display order. Used by get_document.
	FetchBranchTags(ctx context.Context, organizationID string, documentID, branchID xid.ID) ([]tag.Tag, error)

	// InsertTag should store a new tag at the end of its org's tags,
	// refusing a name the org already uses. Used by create_tag.
	InsertTag(ctx context.Context, t tag.Tag) error

	// UpdateTag should rewrite a tag's name and colour within its org.
	// Used by update_tag.
	UpdateTag(ctx context.Context, t tag.Tag) error

	// DeleteTag should remove a tag and every assignment of it. Used by
	// delete_tag.
	DeleteTag(ctx context.Context, id xid.ID, organizationID string) error

	// UpdateTagTree should rewrite the display order of the org's tags to
	// the order of the given tree.
	UpdateTagTree(ctx context.Context, tree tag.Summaries, organizationID string) error
}

// HookDB is the freshness hooks on a document's branches as the tools
// read and change them.
type HookDB interface {
	// FetchDocumentHooksByBranchID should return every hook on a branch
	// within the org. Used by list_hooks.
	FetchDocumentHooksByBranchID(ctx context.Context, branchID xid.ID, organizationID string) ([]hook.Hook, error)

	// FetchDocumentHook should return a hook by id within the org. Used
	// by every hook write to resolve what it was asked about.
	FetchDocumentHook(ctx context.Context, id xid.ID, organizationID string) (*hook.Hook, error)
}

// Tx is the transactional half of DB, so a tool whose write spans
// tables can commit or abandon all of it at once.
//
//go:generate ../../../scripts/codegen/mock -t internal Tx tx
type Tx interface {
	sqlutil.Tx

	// InsertDocument should create a new document. Used by create_document.
	InsertDocument(ctx context.Context, doc document.Document) error

	// ReplaceDocumentRules should replace the access rules of a document.
	ReplaceDocumentRules(ctx context.Context, actor activity.Actor, rules access.Rules, organizationID string) error

	// DeleteDocument should remove a document and report the ids of the
	// document and of every cascade-deleted descendant. Used by
	// delete_document.
	DeleteDocument(ctx context.Context, id xid.ID, organizationID string) ([]xid.ID, error)

	// AssignBranchTag should make a document's branch carry a tag and
	// report whether it did not before. Used by set_tag_assignment.
	AssignBranchTag(ctx context.Context, organizationID string, documentID, branchID, tagID xid.ID) (bool, error)

	// UnassignBranchTag should stop a document's branch carrying a tag
	// and report whether it carried it. Used by set_tag_assignment.
	UnassignBranchTag(ctx context.Context, organizationID string, documentID, branchID, tagID xid.ID) (bool, error)

	// InsertDocumentActivityEntries should insert the activity entries.
	InsertDocumentActivityEntries(ctx context.Context, entries ...activity.Entry) error

	// RecordDocumentTagChange should record a tag assigned to or
	// unassigned from the document's branch. Used by set_tag_assignment.
	RecordDocumentTagChange(
		ctx context.Context,
		actor activity.Actor,
		tp activity.Type,
		doc document.Document,
		tagID xid.ID,
	) error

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
}

// HookManager runs hook writes.
//
//go:generate ../../../scripts/codegen/mock -t internal HookManager hook_manager
type HookManager interface {
	// CreateHook should create the hook on the branch of the document,
	// credited to the actor.
	CreateHook(ctx context.Context, ci hook.CreateInput, documentID xid.ID, organizationID string, actor activity.Actor) (*hook.Hook, error)

	// UpdateHook should replace the settings of the document's hook,
	// credited to the actor, and return the stored hook.
	UpdateHook(ctx context.Context, id, documentID xid.ID, organizationID string, ui hook.UpdateInput, actor activity.Actor) (*hook.Hook, error)

	// DeleteHook should tear the document's hook down and remove it,
	// credited to the actor.
	DeleteHook(ctx context.Context, id, documentID xid.ID, organizationID string, actor activity.Actor) error

	// ResetHook should reset the document's hook, credited to the actor,
	// and return the stored hook.
	ResetHook(ctx context.Context, id, documentID xid.ID, organizationID string, actor activity.Actor) (*hook.Hook, error)
}

// SearchQueue queues search jobs.
//
//go:generate ../../../scripts/codegen/mock -t internal SearchQueue search_queue
type SearchQueue interface {
	// Enqueue should queue the job on the transaction, to run once it
	// commits.
	Enqueue(ctx context.Context, tx sqlutil.Tx, j search.Job) error
}

// VariableManager runs the variable reads and writes and announces the
// writes.
//
//go:generate ../../../scripts/codegen/mock -t internal VariableManager variable_manager
type VariableManager interface {
	// FetchTree should fetch the organisation's groups, variables and
	// options in order, each variable with the user's own value.
	FetchTree(ctx context.Context, organizationID, userID string) (variable.Tree, error)

	// CreateGroup should create a group at the end of the organisation's
	// groups.
	CreateGroup(ctx context.Context, inp variable.GroupCreateInput, organizationID, userID string) (*variable.Group, error)

	// UpdateGroup should rename and/or recolour a group.
	UpdateGroup(ctx context.Context, id xid.ID, inp variable.GroupUpdateInput, organizationID string) error

	// DeleteGroup should delete an empty group.
	DeleteGroup(ctx context.Context, id xid.ID, organizationID string) error

	// CreateVariable should create a variable at the end of its group.
	CreateVariable(ctx context.Context, inp variable.Input, organizationID, userID string) (*variable.Variable, error)

	// UpdateVariable should replace a variable's definition.
	UpdateVariable(ctx context.Context, id xid.ID, inp variable.Input, organizationID string) error

	// DeleteVariable should delete a variable.
	DeleteVariable(ctx context.Context, id xid.ID, organizationID string) error

	// SetValue should set the user's own value.
	SetValue(ctx context.Context, id xid.ID, value, organizationID, userID string) error

	// SetDefaultValue should set the value everyone without their own
	// sees.
	SetDefaultValue(ctx context.Context, id xid.ID, value, organizationID string) error

	// ResetValue should remove the user's own value.
	ResetValue(ctx context.Context, id xid.ID, organizationID, userID string) error
}

// Searcher is the full-text search surface search_documents uses.
// The search index satisfies it.
//
//go:generate ../../../scripts/codegen/mock -t both Searcher searcher
type Searcher interface {
	// SearchDocumentBlocks should return blocks whose text matches the
	// query, scoped to the organization and the documents df lets
	// through, capped at limit hits.
	SearchDocumentBlocks(ctx context.Context, organizationID, query string, df search.DocumentFilter, limit int) ([]search.Block, error)
}

// AccessManager decides what the user may see and do.
//
//go:generate ../../../scripts/codegen/mock -t both AccessManager access_manager
type AccessManager interface {
	AccessChecker
	DocumentAccessChecker
	AccessReader
}

// AccessChecker checks what the user may do in the organisation.
type AccessChecker interface {
	// AllowsRole should check that a user holds at least the given role
	// in an organization, refusing a lower role or a former member with
	// org.ErrForbidden.
	AllowsRole(ctx context.Context, userID, organizationID string, least org.Role) error

	// AllowsResourceManaging should check that a member owns the organization
	// or manages the given resource.
	AllowsResourceManaging(ctx context.Context, userID, organizationID string, resource access.Resource) error
}

// DocumentAccessChecker checks what the user may do to documents.
type DocumentAccessChecker interface {
	// AllowsDocumentRole should check that a member holds at least the given
	// role on a document. A document hidden from them is not found.
	AllowsDocumentRole(ctx context.Context, userID, organizationID string, documentID xid.ID, least access.Role) error

	// AllowsDocumentMoving should check that a member may place a document
	// under the given parent.
	AllowsDocumentMoving(ctx context.Context, userID, organizationID string, documentID xid.ID, from, to null.Value[xid.ID]) error

	// AllowsDocumentDeleting should check that a member may delete a document
	// together with everything below it.
	AllowsDocumentDeleting(ctx context.Context, userID, organizationID string, documentID xid.ID) error
}

// AccessReader reads the roles the user holds on documents.
type AccessReader interface {
	// FetchDocumentRole should return the role a member holds on a
	// document.
	FetchDocumentRole(ctx context.Context, userID, organizationID string, documentID xid.ID) (access.Role, error)

	// FetchDocumentRoles should return the role of every document a
	// member is shown.
	FetchDocumentRoles(ctx context.Context, userID, organizationID string) (map[xid.ID]access.Role, error)

	// FetchViewableDocuments should return the documents a member can
	// view and the ones hidden from them.
	FetchViewableDocuments(ctx context.Context, userID, organizationID string) ([]xid.ID, []xid.ID, error)
}

// ConnectionResetter drops the editor connections of documents. The
// realtime client satisfies it.
//
//go:generate ../../../scripts/codegen/mock -t both ConnectionResetter connection_resetter
type ConnectionResetter interface {
	// ResetConnections should drop every connection to the given
	// documents and every connection of the given users.
	ResetConnections(ctx context.Context, documentIDs []xid.ID, userIDs []string) error
}

// TreeNotifier tells connected clients to refresh the document tree.
//
//go:generate ../../../scripts/codegen/mock -t internal TreeNotifier tree_notifier
type TreeNotifier interface {
	// NotifyTreeChange should tell subscribers that the document tree
	// of organizationID changed. Implementations must be safe to call
	// concurrently.
	NotifyTreeChange(organizationID string)
}

// AccessNotifier tells connected clients to refetch the access
// of documents.
//
//go:generate ../../../scripts/codegen/mock -t internal AccessNotifier access_notifier
type AccessNotifier interface {
	// NotifyDocumentAccessChange should tell the clients of each document,
	// and of every document that inherits its rules, that its access
	// changed.
	NotifyDocumentAccessChange(ctx context.Context, organizationID string, documentIDs ...xid.ID)
}

// TagNotifier tells connected clients to refresh the tag tree and a
// branch's tags.
//
//go:generate ../../../scripts/codegen/mock -t internal TagNotifier tag_notifier
type TagNotifier interface {
	// NotifyTreeChange should tell subscribers that the tag tree of
	// organizationID changed. Implementations must be safe to call
	// concurrently.
	NotifyTreeChange(organizationID string)

	// NotifyBranchTagsChange should tell the subscribers of the document
	// that the tags its branch branchID carries changed. Implementations
	// must be safe to call concurrently.
	NotifyBranchTagsChange(organizationID string, documentID, branchID xid.ID)
}

// EditApplier applies operations to a live document. edit.Client
// implements it.
//
//go:generate ../../../scripts/codegen/mock -t both EditApplier edit_applier
type EditApplier interface {
	// Apply should ship the operation batch to the realtime service
	// for the (documentID, branchID) document and return the per-op
	// outcome. A tool's writes are a person's, never core's own, so
	// this package always asks for an ordinary one.
	Apply(ctx context.Context, documentID, branchID xid.ID, ops []edit.Operation, actor activity.Actor, system bool) (edit.Result, error)

	// Flush should have the realtime service store what the editors of
	// the branch hold, returning once core has it.
	Flush(ctx context.Context, documentID, branchID xid.ID) error
}

// BaseStore holds each caller's base of a branch: what it last read or
// wrote.
//
//go:generate ../../../scripts/codegen/mock -t internal BaseStore base_store
type BaseStore interface {
	// Set should store the content under the key.
	Set(ctx context.Context, key string, content document.RootBlock) error

	// Get should return the content stored under the key, or an error
	// errutil.IsNotFound recognises.
	Get(ctx context.Context, key string) (*document.RootBlock, error)
}
