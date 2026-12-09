// Package document provides HTTP handlers for managing documents.
package document

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/manager"
	"github.com/oxynote/oxynote/server/core/internal/notification"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/search"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// _contextKeyDocumentRole keys the caller's role on the path document,
// which RequireDocumentAccess stores on the request.
const _contextKeyDocumentRole contextKey = iota

var (
	// ErrInvalidDocumentParent is returned when a document would be moved
	// under itself or one of its own descendants.
	ErrInvalidDocumentParent = errutil.New(http.StatusBadRequest, "document.invalid_parent", "document cannot be moved under itself or its descendant")

	// ErrNoDocumentRole is returned when a request reaches a document
	// route without RequireDocumentAccess.
	ErrNoDocumentRole = errors.New("no document role on the request context")
)

// contextKey keys the values this package stores on a request context.
type contextKey int

// Handler holds dependencies required for tenant app-related operations.
type Handler struct {
	log         *slog.Logger
	db          DB
	hookMan     HookManager
	searcher    Searcher
	searchQueue SearchQueue
	notifPub    notification.Publisher
	storer      Storer
	checker     ContentChecker
	realtime    ConnectionResetter
	tags        TagNotifier
	maintainers MaintainersNotifier
	publicURL   string
	appURL      string

	tree struct {
		changeCallback func(organizationID string, parentId null.Value[xid.ID])
	}

	metadata struct {
		changeCallback func(organizationID string, doc documentCore.Document)
	}

	reviewers struct {
		changeCallback func(organizationID string, documentID xid.ID)
	}
}

// NewHandler creates a new handler instance with the provided logger and database.
func NewHandler(
	log *slog.Logger,
	db DB,
	hookMan HookManager,
	searcher Searcher,
	searchQueue SearchQueue,
	notifPub notification.Publisher,
	storer Storer,
	checker ContentChecker,
	realtime ConnectionResetter,
	tags TagNotifier,
	publicURL string,
	appURL string,
) *Handler {
	return &Handler{
		log:         log,
		db:          db,
		hookMan:     hookMan,
		searcher:    searcher,
		searchQueue: searchQueue,
		notifPub:    notifPub,
		storer:      storer,
		checker:     checker,
		realtime:    realtime,
		tags:        tags,
		publicURL:   publicURL,
		appURL:      appURL,
	}
}

// SetMaintainersNotifier wires the notifier a move uses to tell clients
// that the moved document's maintainers changed. Call it once during
// startup, before serving traffic.
func (h *Handler) SetMaintainersNotifier(maintainers MaintainersNotifier) {
	h.maintainers = maintainers
}

// RequireDocumentAccess resolves the caller's role on the path document
// and stores it on the request. A document the caller cannot see is not
// found, the same as one in another organization or one that exists
// nowhere.
func (h *Handler) RequireDocumentAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		session, ok := auth.RequireSession(h.log, w, r)
		if !ok {
			return
		}

		id, err := httpserver.ExtractNamedID(r, "documentId")
		if err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}

		role, err := h.fetchDocumentRole(r.Context(), session.UserID, session.ActiveOrganizationID, id)
		if err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}

		if err := role.Allows(access.RoleViewer); err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}

		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), _contextKeyDocumentRole, role)))
	})
}

// RequireDocumentRole lets a request through only when the role that
// RequireDocumentAccess stored reaches the given least role.
func (h *Handler) RequireDocumentRole(least access.Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			role, err := extractDocumentRole(r.Context())
			if err != nil {
				httpserver.RespondError(h.log, w, err)
				return
			}

			if err := role.Allows(least); err != nil {
				httpserver.RespondError(h.log, w, err)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// fetchDocumentRole returns the role a member of the organization holds on
// a document. A document outside the organization is not found.
func (h *Handler) fetchDocumentRole(ctx context.Context, userID, organizationID string, id xid.ID) (access.Role, error) {
	caller, err := auth.FetchCaller(ctx, h.db, userID, organizationID)
	if err != nil {
		return "", err
	}

	return h.callerDocumentRole(ctx, caller, organizationID, id)
}

// callerDocumentRole returns the role the caller holds on a document.
func (h *Handler) callerDocumentRole(ctx context.Context, caller access.Caller, organizationID string, id xid.ID) (access.Role, error) {
	rules, err := h.db.FetchDocumentRules(ctx, id, organizationID)
	if err != nil {
		return "", err
	}

	return rules.RoleFor(caller), nil
}

// allowsNewChild checks that the session's member may add a document
// under the parent, which needs editor on it.
func (h *Handler) allowsNewChild(ctx context.Context, session auth.Session, parentID xid.ID) error {
	role, err := h.fetchDocumentRole(ctx, session.UserID, session.ActiveOrganizationID, parentID)
	if err != nil {
		return err
	}

	return role.Allows(access.RoleEditor)
}

// allowsMove checks that the session's member may place the document
// under the given parent. A new parent can change the rules the document
// follows, so only its admins move it there.
func (h *Handler) allowsMove(
	ctx context.Context,
	session auth.Session,
	doc documentCore.Document,
	parentID null.Value[xid.ID],
) error {
	caller, err := auth.FetchCaller(ctx, h.db, session.UserID, session.ActiveOrganizationID)
	if err != nil {
		return err
	}

	role, err := h.callerDocumentRole(ctx, caller, session.ActiveOrganizationID, doc.ID)
	if err != nil {
		return err
	}

	if doc.ParentID == parentID {
		return role.Allows(access.RoleEditor)
	}

	if err = role.Allows(access.RoleAdmin); err != nil {
		return err
	}

	if !parentID.Valid {
		return nil
	}

	parentRole, err := h.callerDocumentRole(ctx, caller, session.ActiveOrganizationID, parentID.V)
	if err != nil {
		return err
	}

	return parentRole.Allows(access.RoleEditor)
}

// FetchDocumentMaintainers handles the retrieval of document maintainers by document ID.
func (h *Handler) FetchDocumentMaintainers(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	maintainers, err := h.db.FetchDocumentMaintainers(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(
		h.log,
		w,
		maintainers,
		http.StatusOK,
	)
}

// VerifyDocumentAccess responds with the caller's role on the document.
func (h *Handler) VerifyDocumentAccess(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.RequireSession(h.log, w, r); !ok {
		return
	}

	role, err := extractDocumentRole(r.Context())
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(
		h.log,
		w,
		struct {
			Role access.Role `json:"role"`
		}{
			Role: role,
		},
		http.StatusOK,
	)
}

// FetchBranchReviewers handles the retrieval of reviewers for a specific document branch.
func (h *Handler) FetchBranchReviewers(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	branchID, err := httpserver.ExtractNamedID(r, "branchId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	branchDoc, err := h.db.FetchDocumentByBranchID(r.Context(), branchID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if branchDoc.ID != id {
		httpserver.RespondError(h.log, w, documentCore.ErrBranchMismatch)
		return
	}

	reviewers, err := h.db.FetchBranchReviewers(r.Context(), branchID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(
		h.log,
		w,
		reviewers,
		http.StatusOK,
	)
}

// RequestBranchReviewer handles requesting a reviewer for a specific document branch.
func (h *Handler) RequestBranchReviewer(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	branchID, err := httpserver.ExtractNamedID(r, "branchId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	branchDoc, err := h.db.FetchDocumentByBranchID(r.Context(), branchID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if branchDoc.ID != id {
		httpserver.RespondError(h.log, w, documentCore.ErrBranchMismatch)
		return
	}

	var inp struct {
		UserID string `json:"userId"`
	}

	if err = httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// a user outside the organization is refused like one who cannot view
	// the document.
	role, err := h.fetchDocumentRole(r.Context(), inp.UserID, session.ActiveOrganizationID, id)
	if err != nil {
		if errors.Is(err, org.ErrForbidden) {
			httpserver.RespondError(h.log, w, access.ErrReviewerNoAccess)
			return
		}

		httpserver.RespondError(h.log, w, err)

		return
	}

	if role.Allows(access.RoleViewer) != nil {
		httpserver.RespondError(h.log, w, access.ErrReviewerNoAccess)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	reset, err := upsertBranchReviewer(
		r.Context(),
		tx,
		branchDoc.BranchID,
		inp.UserID,
		session.ActiveOrganizationID,
		false,
	)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	entry := activity.NewReviewRequested(activity.UserActor(session.UserID), *branchDoc, inp.UserID, reset)

	if err = tx.InsertDocumentActivityEntries(r.Context(), entry); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.notifPub.PublishNotifications(
		session.ActiveOrganizationID,
		notification.NewDocumentReviewRequestNotification(session.UserID, branchDoc.ID, branchDoc.BranchID),
		inp.UserID,
	)

	if h.reviewers.changeCallback != nil {
		h.reviewers.changeCallback(session.ActiveOrganizationID, id)
	}

	httpserver.Respond(
		h.log,
		w,
		nil,
		http.StatusCreated,
		// the reviewer is addressable only through the collection plus the
		// user it belongs to, which is the same shape its delete takes.
		httpserver.LocationHeader(r.URL.Path+"?userId="+url.QueryEscape(inp.UserID)),
	)
}

// RemoveBranchReviewer handles removing a reviewer from a specific document branch.
func (h *Handler) RemoveBranchReviewer(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	branchID, err := httpserver.ExtractNamedID(r, "branchId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	userID := r.URL.Query().Get("userId")
	if userID == "" {
		httpserver.RespondError(h.log, w, httpserver.ErrInvalidForm)
		return
	}

	branchDoc, err := h.db.FetchDocumentByBranchID(r.Context(), branchID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the change event is published under the path document id, so a
	// mismatched request would announce the removal to watchers of an
	// unrelated document.
	if branchDoc.ID != id {
		httpserver.RespondError(h.log, w, documentCore.ErrBranchMismatch)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	removed, err := tx.DeleteBranchReviewer(r.Context(), branchID, userID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if removed {
		entry := activity.NewReviewWithdrawn(activity.UserActor(session.UserID), *branchDoc, userID)

		if err = tx.InsertDocumentActivityEntries(r.Context(), entry); err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if h.reviewers.changeCallback != nil {
		h.reviewers.changeCallback(session.ActiveOrganizationID, id)
	}

	httpserver.Respond(
		h.log,
		w,
		nil,
		http.StatusNoContent,
	)
}

// UpdateDocumentTree handles the update of the document tree. The sort
// index counts only the siblings the caller is shown.
func (h *Handler) UpdateDocumentTree(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	var data documentCore.SwapInput

	if err := httpserver.DecodeJSON(r, &data); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	doc, err := tx.FetchDocument(r.Context(), data.ID, session.ActiveOrganizationID, documentCore.DefaultBranch)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.allowsMove(r.Context(), session, *doc, data.ParentID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	changedParentID := doc.ParentID != data.ParentID

	if data.ParentID.Valid {
		var cycle bool

		cycle, err = tx.CheckDocumentCycle(r.Context(), doc.ID, data.ParentID.V, session.ActiveOrganizationID)
		if err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}

		if cycle {
			httpserver.RespondError(h.log, w, ErrInvalidDocumentParent)
			return
		}
	}

	tree, err := tx.FetchDocumentTreeByDocumentParentID(r.Context(), data.ParentID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if changedParentID {
		if err = reparentDocument(r.Context(), tx, *doc, data.ParentID); err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}

		tree = append(tree, documentCore.Summary{
			ID:           doc.ID,
			DocumentName: doc.DocumentName,
			Icon:         doc.Icon,
			Protected:    doc.Protected,
		})
	}

	// the roles are read after the move, because the document may now
	// inherit other rules.
	roles, err := auth.FetchDocumentRoles(r.Context(), tx, session.UserID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	swappedTree, err := tree.SwapShown(data.ID, data.SortIndex, roles)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	err = tx.UpdateDocumentTree(r.Context(), swappedTree, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	err = tx.Commit()
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.NotifyTreeChange(session.ActiveOrganizationID, data.ParentID)

	if changedParentID {
		h.NotifyTreeChange(session.ActiveOrganizationID, doc.ParentID)
		h.resetDocumentConnections(r.Context(), doc.ID, session.ActiveOrganizationID)

		// a tag lists each tagged document with its subtree, filtered by
		// roles the move may have changed.
		h.tags.NotifyTreeChange(session.ActiveOrganizationID)
	}

	// a document that inherits takes its new parent's maintainers.
	if changedParentID && h.maintainers != nil {
		h.maintainers.NotifyMaintainersChange(r.Context(), session.ActiveOrganizationID, doc.ID)
	}

	httpserver.Respond(
		h.log,
		w,
		swappedTree.Shown(roles),
		http.StatusOK,
	)
}

// reparentDocument takes the document out of its old parent's children
// and gives it the new parent.
func reparentDocument(ctx context.Context, tx Tx, doc documentCore.Document, parentID null.Value[xid.ID]) error {
	previousTree, err := tx.FetchDocumentTreeByDocumentParentID(ctx, doc.ParentID, doc.OrganizationID)
	if err != nil {
		return err
	}

	removedTree, err := previousTree.Remove(doc.ID)
	if err != nil {
		return err
	}

	if len(removedTree) != 1 {
		if err = tx.UpdateDocumentTree(ctx, removedTree, doc.OrganizationID); err != nil {
			return err
		}
	}

	return tx.UpdateDocumentParentID(ctx, doc.ID, parentID, doc.OrganizationID)
}

// FetchDocumentTree handles the retrieval of the document tree the caller
// is shown.
func (h *Handler) FetchDocumentTree(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	ds, err := h.db.FetchDocumentTree(r.Context(), session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	roles, err := auth.FetchDocumentRoles(r.Context(), h.db, session.UserID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(
		h.log,
		w,
		ds.Shown(roles),
		http.StatusOK,
	)
}

// SearchDocuments handles the search for document branches matching a
// query, one page at a time.
func (h *Handler) SearchDocuments(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	var inp struct {
		Query             string `schema:"q"`
		Limit             int    `schema:"limit"`
		HitsLimit         int    `schema:"hitsLimit"`
		CurrentDocumentID xid.ID `schema:"currentDocId"`
		NextToken         string `schema:"nextToken"`
	}

	if err := httpserver.DecodeForm(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	gq := search.GroupQuery{
		OrganizationID: session.ActiveOrganizationID,
		Query:          inp.Query,
		Limit:          search.GroupLimit(inp.Limit),
		HitsLimit:      inp.HitsLimit,
		PageToken:      inp.NextToken,
	}

	if !inp.CurrentDocumentID.IsZero() {
		gq.CurrentDocumentID = null.ValueFrom(inp.CurrentDocumentID)
	}

	visible, hidden, err := auth.FetchViewableDocuments(r.Context(), h.db, session.UserID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	gq.Documents = search.NewDocumentFilter(visible, hidden)

	page, err := h.searcher.SearchGroups(r.Context(), gq)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	docs, err := h.db.FetchDocumentsByBranchIDs(r.Context(), page.BranchIDs(), session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, search.NewResponse(page, docs), http.StatusOK)
}

// FetchRecentlyViewedDocuments handles the listing of the document
// branches the user opened most recently, from anywhere unless the
// request names an origin.
func (h *Handler) FetchRecentlyViewedDocuments(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	inp := struct {
		From  search.ViewFrom `schema:"from"`
		Limit int             `schema:"limit"`
	}{
		From: search.ViewFromAll,
	}

	if err := httpserver.DecodeForm(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	docs, err := h.db.FetchRecentlyViewedDocuments(
		r.Context(),
		session.UserID,
		session.ActiveOrganizationID,
		inp.From,
		search.GroupLimit(inp.Limit),
	)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	roles, err := auth.FetchDocumentRoles(r.Context(), h.db, session.UserID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the limit applies before the filter, so a member can get fewer
	// documents than they asked for.
	docs = slices.DeleteFunc(docs, func(d search.RecentDocument) bool {
		return roles[d.ID].Allows(access.RoleViewer) != nil
	})

	httpserver.Respond(h.log, w, search.NewRecentResponse(docs), http.StatusOK)
}

// SearchDocumentsLegacy handles the search for blocks matching a query,
// answered as a flat list.
func (h *Handler) SearchDocumentsLegacy(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	visible, hidden, err := auth.FetchViewableDocuments(r.Context(), h.db, session.UserID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	data, err := h.searcher.SearchDocuments(
		r.Context(),
		session.ActiveOrganizationID,
		r.URL.Query().Get("q"),
		search.NewDocumentFilter(visible, hidden),
	)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write(data) //nolint:errcheck,gosec // client write errors provide no meaningful info
}

// CreateDocument handles the creation of a new document.
func (h *Handler) CreateDocument(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	var di documentCore.CreateInput

	if err := httpserver.DecodeJSON(r, &di); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	doc, err := documentCore.NewDocument(di, session.ActiveOrganizationID, session.UserID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	entry := activity.NewDocumentCreated(activity.UserActor(session.UserID), doc)

	if err := h.insertDocumentTx(r.Context(), doc, null.Value[xid.ID]{}, entry, null.Value[xid.ID]{}, nil, session); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if h.tree.changeCallback != nil {
		h.tree.changeCallback(session.ActiveOrganizationID, doc.ParentID)
	}

	httpserver.Respond(
		h.log,
		w,
		doc,
		http.StatusCreated,
	)
}

// UpdateBranchReviewApproval handles setting the current user's approval state on a branch.
func (h *Handler) UpdateBranchReviewApproval(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	branchID, err := httpserver.ExtractNamedID(r, "branchId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	branchDoc, err := h.db.FetchDocumentByBranchID(r.Context(), branchID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the change event is published under the path document id, so a
	// mismatched request would announce the approval to watchers of an
	// unrelated document.
	if branchDoc.ID != id {
		httpserver.RespondError(h.log, w, documentCore.ErrBranchMismatch)
		return
	}

	var inp struct {
		Approved bool `json:"approved"`
	}

	if err = httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	var changed bool

	// approving makes the user a reviewer. Unapproving only changes an
	// approval the user already holds.
	if inp.Approved {
		changed, err = upsertBranchReviewer(
			r.Context(),
			tx,
			branchDoc.BranchID,
			session.UserID,
			session.ActiveOrganizationID,
			true,
		)
	} else {
		changed, err = tx.UpdateBranchReviewer(r.Context(), documentCore.BranchReviewer{
			BranchID:       branchDoc.BranchID,
			UserID:         session.UserID,
			OrganizationID: session.ActiveOrganizationID,
		})
	}

	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if changed {
		tp := activity.TypeReviewUnapproved
		if inp.Approved {
			tp = activity.TypeReviewApproved
		}

		entry := activity.NewReviewEntry(activity.UserActor(session.UserID), tp, *branchDoc)

		if err = tx.InsertDocumentActivityEntries(r.Context(), entry); err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if h.reviewers.changeCallback != nil {
		h.reviewers.changeCallback(session.ActiveOrganizationID, id)
	}

	httpserver.Respond(
		h.log,
		w,
		branchDoc,
		http.StatusOK,
	)
}

// DeleteDocument handles the deletion of a document by its ID.
func (h *Handler) DeleteDocument(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	doc, err := h.db.FetchDocument(r.Context(), id, session.ActiveOrganizationID, documentCore.DefaultBranch)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	caller, err := auth.FetchCaller(r.Context(), h.db, session.UserID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	subtree, err := h.db.FetchSubtreeAccess(r.Context(), doc.ID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = subtree.AllowsDelete(caller); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the document's hooks, and those of its descendants, lose their
	// document with it. The hook manager tears down what they hold.
	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	// the delete reports the ids of the document and its cascade-deleted
	// descendants; queuing their index removal from them in the same
	// transaction is this handler's job, since after the commit nothing
	// else knows what went away.
	ids, err := tx.DeleteDocument(r.Context(), doc.ID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	for _, id := range ids {
		if err = h.searchQueue.Enqueue(r.Context(), tx, search.DocumentScope(session.ActiveOrganizationID, id)); err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}
	}

	err = tx.Commit()
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if h.tree.changeCallback != nil {
		h.tree.changeCallback(session.ActiveOrganizationID, doc.ParentID)
	}

	httpserver.Respond(
		h.log,
		w,
		doc,
		http.StatusOK,
	)
}

// DuplicateDocument handles the duplication of a document by its ID.
func (h *Handler) DuplicateDocument(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	doc, err := h.db.FetchDocument(r.Context(), id, session.ActiveOrganizationID, documentCore.DefaultBranch)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	duplDoc, files, newBlockIDs := doc.Duplicate(session.UserID)

	entry := activity.NewDocumentDuplicated(activity.UserActor(session.UserID), duplDoc, doc.ID)

	if err := h.insertDocumentTx(r.Context(), duplDoc, null.ValueFrom(doc.ID), entry, null.ValueFrom(doc.BranchID), newBlockIDs, session); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.copyDocumentFiles(r.Context(), files, doc.ID, duplDoc.ID, session.ActiveOrganizationID)

	if h.tree.changeCallback != nil {
		h.tree.changeCallback(session.ActiveOrganizationID, duplDoc.ParentID)
	}

	httpserver.Respond(
		h.log,
		w,
		duplDoc,
		http.StatusCreated,
	)
}

// copyDocumentFiles gives the duplicated document its own copies of the
// source document's files.
//
// It runs after the document is committed, and each copy writes its row
// before the object: a crash can then only leave a row without an object,
// which the file manager reaps, whereas an object without a row would be
// invisible to every cleanup path. A failure here leaves the duplicate with
// broken images rather than failing the duplication outright — the document
// exists, and deleting it reclaims whatever was copied.
func (h *Handler) copyDocumentFiles(
	ctx context.Context,
	files map[string]string,
	fromDocumentID xid.ID,
	toDocumentID xid.ID,
	organizationID string,
) {
	for oldID, newID := range files {
		f, err := h.db.FetchDocumentFile(ctx, oldID, organizationID)
		if err != nil {
			// the content referenced a file that has no row, so there is
			// nothing to copy; the duplicate keeps the dangling reference
			// its source already had.
			h.log.Warn(
				"cannot fetch document file for duplication",
				slog.String("error", err.Error()),
				slog.String("file_id", oldID),
			)

			continue
		}

		// the content can name a file of another document, which may be
		// hidden from the caller. So only the source's own files are
		// copied, as a download of the source would serve.
		if f.DocumentID != null.ValueFrom(fromDocumentID) {
			h.log.Warn(
				"cannot duplicate a file of another document",
				slog.String("file_id", oldID),
			)

			continue
		}

		fromFolder, fromKey := path.Split(f.StorageKey)
		toFolder, toKey := path.Split(file.Key(organizationID, toDocumentID, newID))

		err = h.db.InsertDocumentFile(ctx, file.NewFile(
			newID,
			f.Location,
			path.Join(toFolder, toKey),
			toDocumentID,
			organizationID,
			f.Name,
			f.Size,
			f.ContentType,
		))
		if err != nil {
			logutil.Critical(h.log, err).Error(
				"cannot insert duplicated document file",
				slog.String("file_id", newID),
			)

			continue
		}

		err = h.storer.Copy(ctx, fromFolder, fromKey, toFolder, toKey)
		if err != nil {
			logutil.Critical(h.log, err).Error(
				"cannot copy duplicated document file",
				slog.String("file_id", newID),
			)
		}
	}
}

// upsertBranchReviewer records the reviewer's approval state in the
// transaction and reports whether it changed, inserting the row when the
// user is not yet a reviewer of the branch. PreviouslyApproved is never
// written here: UpdateBranchReviewer persists currently_approved alone,
// and the promotion on merge owns the other column.
func upsertBranchReviewer(
	ctx context.Context,
	tx Tx,
	branchID xid.ID,
	userID string,
	organizationID string,
	approved bool,
) (bool, error) {
	reviewer := documentCore.BranchReviewer{
		BranchID:          branchID,
		UserID:            userID,
		OrganizationID:    organizationID,
		CurrentlyApproved: approved,
	}

	changed, err := tx.UpdateBranchReviewer(ctx, reviewer)
	if err != nil || changed {
		return changed, err
	}

	inserted, err := tx.InsertBranchReviewer(ctx, reviewer)
	if err != nil {
		return false, err
	}

	if inserted {
		// a user who was no reviewer had no approval to take back.
		return approved, nil
	}

	// another transaction added the reviewer after the update looked, so
	// a second update sees that row.
	return tx.UpdateBranchReviewer(ctx, reviewer)
}

// insertDocumentTx inserts a new document together with its activity
// entry, its search job, the boundary history entry of its first content
// and its rules, and slots it at the top of its parent's tree, all in one
// transaction. A duplicate takes the rules of rulesFromID as they are; a
// new top-level document starts with its creator's rules, and a nested one
// inherits. A document duplicated from a branch also takes that branch's
// tags and its hooks, re-anchored through newBlockIDs. Copied hooks are set
// up after the commit. The tree-change notification is left to the caller,
// since it must not fire before the commit.
func (h *Handler) insertDocumentTx(
	ctx context.Context,
	doc documentCore.Document,
	rulesFromID null.Value[xid.ID],
	entry activity.Entry,
	sourceBranchID null.Value[xid.ID],
	newBlockIDs map[string]string,
	session auth.Session,
) error {
	if doc.ParentID.Valid {
		if err := h.allowsNewChild(ctx, session, doc.ParentID.V); err != nil {
			return err
		}
	}

	tx, err := sqlutil.BeginTx[Tx](ctx, h.db)
	if err != nil {
		return err
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	if err = h.insertDocument(ctx, tx, doc, entry, sourceBranchID, newBlockIDs, session); err != nil {
		return err
	}

	switch {
	case rulesFromID.Valid:
		err = tx.CopyDocumentRules(ctx, rulesFromID.V, doc.ID, session.ActiveOrganizationID)
	case !doc.ParentID.Valid:
		err = tx.ReplaceDocumentRules(ctx, access.CreatorRules(doc.ID, session.UserID), session.ActiveOrganizationID)
	}

	if err != nil {
		return err
	}

	if err = moveDocumentToTop(ctx, tx, doc, session.ActiveOrganizationID); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return err
	}

	if sourceBranchID.Valid {
		h.hookMan.SetUpBranch(ctx, doc.BranchID, session.ActiveOrganizationID)
	}

	return nil
}

// insertDocument writes a new document in tx with everything a create
// writes beside it: its history entry, activity entry and search job. A
// copy of another branch also gets its hooks and tags.
func (h *Handler) insertDocument(
	ctx context.Context,
	tx Tx,
	doc documentCore.Document,
	entry activity.Entry,
	sourceBranchID null.Value[xid.ID],
	newBlockIDs map[string]string,
	session auth.Session,
) error {
	if err := tx.InsertDocument(ctx, doc); err != nil {
		return err
	}

	// the copies go in before the entry is recorded, so it lists them.
	if sourceBranchID.Valid {
		err := manager.CopyHooks(ctx, tx, sourceBranchID.V, doc.BranchID, doc.ID, session.ActiveOrganizationID, newBlockIDs)
		if err != nil {
			return err
		}
	}

	err := tx.RecordDocumentBranchHistoryEntry(
		ctx,
		doc.BranchID,
		session.ActiveOrganizationID,
		null.StringFrom(session.UserID),
		true,
	)
	if err != nil {
		return err
	}

	if err := tx.InsertDocumentActivityEntries(ctx, entry); err != nil {
		return err
	}

	if sourceBranchID.Valid {
		if err := tx.CopyBranchTags(ctx, session.ActiveOrganizationID, sourceBranchID.V, doc.BranchID); err != nil {
			return err
		}
	}

	return h.searchQueue.Enqueue(ctx, tx, search.BranchScope(session.ActiveOrganizationID, doc.ID, doc.BranchID))
}

// moveDocumentToTop puts a new document first among its siblings, where a
// create shows it.
func moveDocumentToTop(ctx context.Context, tx Tx, doc documentCore.Document, organizationID string) error {
	tree, err := tx.FetchDocumentTreeByDocumentParentID(ctx, doc.ParentID, organizationID)
	if err != nil {
		return err
	}

	swappedTree, err := tree.Swap(doc.ID, 0)
	if err != nil {
		return err
	}

	return tx.UpdateDocumentTree(ctx, swappedTree, organizationID)
}

// resetDocumentConnections drops the connections to a document and to
// every document that follows its rules, so each one learns its new
// role. The move has committed, so a failure is only logged, and a
// client that leaves does not stop the reset.
func (h *Handler) resetDocumentConnections(ctx context.Context, documentID xid.ID, organizationID string) {
	ctx = context.WithoutCancel(ctx)

	ids, err := h.db.FetchInheritingDocumentIDs(ctx, documentID, organizationID)
	if err != nil {
		logutil.Critical(h.log, err).Error("cannot fetch the documents whose connections to reset")
		return
	}

	if err = h.realtime.ResetConnections(ctx, ids, nil); err != nil {
		logutil.Critical(h.log, err).Error("cannot reset document connections")
	}
}

// extractDocumentRole returns the role RequireDocumentAccess stored on the
// context.
func extractDocumentRole(ctx context.Context) (access.Role, error) {
	role, ok := ctx.Value(_contextKeyDocumentRole).(access.Role)
	if !ok {
		return "", ErrNoDocumentRole
	}

	return role, nil
}

// ConnectionResetter drops the open document connections that a change
// of access makes stale.
//
//go:generate ../../../../scripts/codegen/mock -t internal ConnectionResetter connection_resetter
type ConnectionResetter interface {
	// ResetConnections should drop every connection to the given
	// documents and every connection of the given users.
	ResetConnections(ctx context.Context, documentIDs []xid.ID, userIDs []string) error
}

// HookManager sets up the hooks a branch operation copied.
//
//go:generate ../../../../scripts/codegen/mock -t internal HookManager hook_manager
type HookManager interface {
	// SetUpBranch should set up the branch's hooks that are not set up
	// yet, leaving any it cannot to a later pass.
	SetUpBranch(ctx context.Context, branchID xid.ID, organizationID string)
}

// MaintainersNotifier tells connected clients to refetch the maintainers
// of documents.
//
//go:generate ../../../../scripts/codegen/mock -t internal MaintainersNotifier maintainers_notifier
type MaintainersNotifier interface {
	// NotifyMaintainersChange should tell the clients of each document,
	// and of every document that inherits its rules, that its
	// maintainers changed.
	NotifyMaintainersChange(ctx context.Context, organizationID string, documentIDs ...xid.ID)
}

// DB is an interface that combines sqlutil.DB and DBAgent.
//
//go:generate ../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	sqlutil.DB
	DBAgent
	auth.DB
	auth.DocumentDB
}

// Tx is an interface that combines sqlutil.Tx and DBAgent.
//
//go:generate ../../../../scripts/codegen/mock -t internal Tx tx
type Tx interface {
	sqlutil.Tx
	DBAgent
	auth.DocumentDB
}

// DBAgent is an interface that handles communication with the document database.
//
//nolint:interfacebloat // facade composed of the agent interfaces
type DBAgent interface {
	ActivityDBAgent
	HooksDBAgent
	ReviewersDBAgent
	DocumentsDBAgent
	BranchesDBAgent
	BranchViewsDBAgent
	TreeDBAgent
	MaintainersDBAgent
	FilesDBAgent
	TagsDBAgent

	// DeleteDocumentCommentsByBranchID should soft-delete all comments for
	// a branch.
	DeleteDocumentCommentsByBranchID(ctx context.Context, branchID xid.ID, organizationID string) error
}

// ActivityDBAgent is an interface that handles communication with the
// activity log database.
type ActivityDBAgent interface {
	// InsertDocumentActivityEntries should insert the activity entries.
	InsertDocumentActivityEntries(ctx context.Context, entries ...activity.Entry) error

	// RecordDocumentContentEdit should credit a persist of the branch to
	// each editor.
	RecordDocumentContentEdit(ctx context.Context, doc documentCore.Document, editors []activity.Actor) error
}

// HooksDBAgent is an interface that handles communication with the document
// hooks database, covering the hook operations needed by document and branch
// lifecycle handlers (forking, merging and duplicating).
type HooksDBAgent interface {
	// InsertDocumentHook should insert the document hook.
	InsertDocumentHook(ctx context.Context, hk hook.Hook) error

	// FetchDocumentHooksByBranchID should fetch all hooks for a specific branch.
	FetchDocumentHooksByBranchID(ctx context.Context, branchID xid.ID, organizationID string) ([]hook.Hook, error)

	// DetachDocumentHooksByBranchID should cut every hook of a branch loose
	// from its branch and document so the hook manager job tears it down.
	DetachDocumentHooksByBranchID(ctx context.Context, branchID xid.ID, organizationID string) error
}

// DocumentsDBAgent is an interface that handles communication with the
// document entity database.
type DocumentsDBAgent interface {
	// InsertDocument should insert the document.
	InsertDocument(ctx context.Context, doc documentCore.Document) error

	// CheckDocumentCycle should report whether making parentID the parent of id
	// would create a cycle in the document tree.
	CheckDocumentCycle(ctx context.Context, id, parentID xid.ID, organizationID string) (bool, error)

	// FetchDocument should fetch a document joined against the given branch for the given id.
	FetchDocument(ctx context.Context, id xid.ID, organizationID, branchName string) (*documentCore.Document, error)

	// FetchDocumentByBranchID should fetch a document joined against the branch
	// identified by branchID.
	FetchDocumentByBranchID(ctx context.Context, branchID xid.ID, organizationID string) (*documentCore.Document, error)

	// FetchDocumentUnsafeByBranchID should fetch the document joined against
	// the branch identified by branchID without checking organization ownership.
	// This is intended only for internal system use cases.
	FetchDocumentUnsafeByBranchID(ctx context.Context, branchID xid.ID) (*documentCore.Document, error)

	// UpdateDocument should update the document.
	UpdateDocument(ctx context.Context, doc documentCore.Document) error

	// RecordDocumentBranchHistoryEntry should record the branch as it
	// stands, with its hooks.
	RecordDocumentBranchHistoryEntry(
		ctx context.Context,
		branchID xid.ID,
		organizationID string,
		by null.String,
		boundary bool,
	) error

	// DeleteDocument should delete the document and report the ids of
	// the document and of every cascade-deleted descendant.
	DeleteDocument(ctx context.Context, id xid.ID, organizationID string) ([]xid.ID, error)

	// FetchOrganizationSlug should fetch the slug of the organization, which
	// links to its documents carry.
	FetchOrganizationSlug(ctx context.Context, organizationID string) (string, error)
}

// BranchesDBAgent is an interface that handles communication with the
// document branches database.
type BranchesDBAgent interface {
	// FetchDocumentBranchesUnsafe should fetch all branches for a document as
	// lightweight summaries without checking organization ownership.
	// This is intended only for internal system use cases.
	FetchDocumentBranchesUnsafe(ctx context.Context, docID xid.ID) ([]documentCore.BranchSummary, error)

	// InsertDocumentBranch should insert a branch row for an existing document.
	InsertDocumentBranch(ctx context.Context, doc documentCore.Document) error

	// FetchDocumentBranches should fetch all branches for a document as lightweight summaries.
	FetchDocumentBranches(ctx context.Context, docID xid.ID, organizationID string) ([]documentCore.BranchSummary, error)

	// CountDocumentBranches should return the number of branches for a document.
	CountDocumentBranches(ctx context.Context, docID xid.ID, organizationID string) (int, error)

	// DeleteDocumentBranchByID should delete a branch identified by its ID.
	DeleteDocumentBranchByID(ctx context.Context, branchID xid.ID, organizationID string) error

	// UpdateDocumentBranchMetadata should update the name and protection status of a branch
	// without modifying content or inserting a history entry.
	UpdateDocumentBranchMetadata(ctx context.Context, doc documentCore.Document) error

	// CopyBranchTags should make the target branch carry every tag the
	// source branch carries, on top of its own.
	CopyBranchTags(ctx context.Context, organizationID string, fromBranchID, toBranchID xid.ID) error

	// ReplaceBranchTags should make the target branch carry exactly the
	// tags the source branch carries.
	ReplaceBranchTags(ctx context.Context, organizationID string, fromBranchID, toBranchID xid.ID) error

	// FetchDocumentsByBranchIDs should fetch the documents joined against
	// each of the given branches within the organization.
	FetchDocumentsByBranchIDs(ctx context.Context, branchIDs []xid.ID, organizationID string) ([]documentCore.Document, error)
}

// BranchViewsDBAgent is an interface that handles communication with the
// document branch views database.
type BranchViewsDBAgent interface {
	// UpsertDocumentBranchView should record that the user viewed the
	// branch from the given origin at the given time.
	UpsertDocumentBranchView(
		ctx context.Context,
		userID string,
		organizationID string,
		branchID xid.ID,
		from search.ViewFrom,
		viewedAt time.Time,
	) error

	// FetchRecentlyViewedDocuments should fetch up to limit branches the
	// user viewed from the given origin in the organization, most recent
	// first.
	FetchRecentlyViewedDocuments(
		ctx context.Context,
		userID string,
		organizationID string,
		from search.ViewFrom,
		limit int,
	) ([]search.RecentDocument, error)

	// FetchDocumentBranchViews should fetch the latest view of the branch
	// by each user in the organization, most recent first.
	FetchDocumentBranchViews(
		ctx context.Context,
		branchID xid.ID,
		organizationID string,
	) ([]documentCore.BranchView, error)
}

// TreeDBAgent is an interface that handles communication with the document
// tree database.
type TreeDBAgent interface {
	// FetchDocumentTree should fetch the document tree.
	FetchDocumentTree(ctx context.Context, organizationID string) (documentCore.Summaries, error)

	// FetchDocumentTreeByParentID should fetch the document tree for the given parent id.
	FetchDocumentTreeByDocumentParentID(ctx context.Context, parentID null.Value[xid.ID], organizationID string) (documentCore.Summaries, error)

	// UpdateDocumentTree should update the tree of the document childrens.
	UpdateDocumentTree(ctx context.Context, ss documentCore.Summaries, organizationID string) error

	// UpdateDocumentParentID should update the parent id of the document.
	UpdateDocumentParentID(ctx context.Context, id xid.ID, parentID null.Value[xid.ID], organizationID string) error
}

// MaintainersDBAgent is an interface that handles communication with the
// document rules and maintainers database.
type MaintainersDBAgent interface {
	// FetchDocumentRules should retrieve the access rules a document
	// follows.
	FetchDocumentRules(ctx context.Context, documentID xid.ID, organizationID string) (access.Rules, error)

	// FetchSubtreeAccess should retrieve who created a document and each
	// document below it, and the rules they follow.
	FetchSubtreeAccess(ctx context.Context, id xid.ID, organizationID string) (access.Subtree, error)

	// FetchInheritingDocumentIDs should retrieve the IDs of a document
	// and of every document below it that follows the same rules.
	FetchInheritingDocumentIDs(ctx context.Context, id xid.ID, organizationID string) ([]xid.ID, error)

	// CopyDocumentRules should give a new document the rules fromID owns,
	// as they are.
	CopyDocumentRules(ctx context.Context, fromID, documentID xid.ID, organizationID string) error

	// ReplaceDocumentRules should replace the access rules of a document.
	ReplaceDocumentRules(ctx context.Context, rules access.Rules, organizationID string) error

	// FetchDocumentMaintainers should fetch the document maintainers.
	FetchDocumentMaintainers(ctx context.Context, documentID xid.ID, organizationID string) ([]string, error)
}

// ReviewersDBAgent is an interface that handles communication with the branch reviewers database.
type ReviewersDBAgent interface {
	// FetchBranchReviewers should fetch all reviewers for a branch.
	FetchBranchReviewers(ctx context.Context, branchID xid.ID, organizationID string) ([]documentCore.BranchReviewer, error)

	// InsertBranchReviewer should insert a reviewer for a branch and
	// report whether it did, leaving a reviewer the branch already has as
	// it is.
	InsertBranchReviewer(ctx context.Context, reviewer documentCore.BranchReviewer) (bool, error)

	// UpdateBranchReviewer should store a reviewer's approval and report
	// whether it changed.
	UpdateBranchReviewer(ctx context.Context, reviewer documentCore.BranchReviewer) (bool, error)

	// DeleteBranchReviewer should remove a reviewer from a branch and
	// report whether the user was one.
	DeleteBranchReviewer(ctx context.Context, branchID xid.ID, userID, organizationID string) (bool, error)

	// PromoteBranchApprovals should promote reviewer approvals from one branch to another.
	PromoteBranchApprovals(ctx context.Context, fromBranchID, toBranchID xid.ID, organizationID string) error
}

// FilesDBAgent is an interface that handles communication with the document
// files database, covering the file operations needed when a document is
// duplicated.
type FilesDBAgent interface {
	// FetchDocumentFile should fetch the document file for the given block id.
	FetchDocumentFile(ctx context.Context, id, organizationID string) (*file.File, error)

	// InsertDocumentFile should insert the document file.
	InsertDocumentFile(ctx context.Context, f file.File) error
}

// TagsDBAgent is an interface that handles communication with the tags
// database, covering the tags an import gives its pages.
type TagsDBAgent interface {
	// FetchTagTree should fetch the organization's tags in their display
	// order.
	FetchTagTree(ctx context.Context, organizationID, userID string) (tag.Summaries, error)

	// InsertTag should store a new tag at the end of its organization's tags.
	InsertTag(ctx context.Context, t tag.Tag) error

	// AssignBranchTag should make a document's branch carry a tag and
	// report whether it did not before.
	AssignBranchTag(ctx context.Context, organizationID string, documentID, branchID, tagID xid.ID) (bool, error)

	// RecordDocumentTagChange should record a tag assigned to or
	// unassigned from the document's branch.
	RecordDocumentTagChange(
		ctx context.Context,
		actor activity.Actor,
		tp activity.Type,
		doc documentCore.Document,
		tagID xid.ID,
	) error
}

// Storer is an interface that defines the object storage operations needed
// when a document is duplicated.
//
//go:generate ../../../../scripts/codegen/mock -t internal Storer
type Storer interface {
	// Copy should copy an object within the storage.
	Copy(ctx context.Context, srcFolder, srcID, dstFolder, dstID string) error

	// Upload should store the object's bytes under the given content
	// type.
	Upload(ctx context.Context, folder, id string, data []byte, contentType string) error
}

// SearchQueue queues search jobs.
//
//go:generate ../../../../scripts/codegen/mock -t internal SearchQueue search_queue
type SearchQueue interface {
	// Enqueue should queue the job on the transaction, to run once it
	// commits.
	Enqueue(ctx context.Context, tx sqlutil.Tx, j search.Job) error
}

// Searcher is the full-text search surface the search endpoint answers
// from.
//
//go:generate ../../../../scripts/codegen/mock -t internal Searcher searcher
type Searcher interface {
	// SearchDocuments should find the blocks matching the query, as a
	// flat JSON list.
	SearchDocuments(ctx context.Context, organizationID, query string, df search.DocumentFilter) ([]byte, error)

	// SearchGroups should find one page of the branches matching the
	// query.
	SearchGroups(ctx context.Context, gq search.GroupQuery) (search.GroupPage, error)

	// SearchBranch should find one page of the hits of one branch.
	SearchBranch(ctx context.Context, bq search.BranchQuery) (search.BranchPage, error)
}
