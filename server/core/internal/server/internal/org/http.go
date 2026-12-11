// Package org provides HTTP handlers for organization operations.
package org

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/access/group"
	"github.com/oxynote/oxynote/server/core/internal/apps/github"
	"github.com/oxynote/oxynote/server/core/internal/apps/webchange"
	"github.com/oxynote/oxynote/server/core/internal/datasource"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/notification"
	orgCore "github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/search"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/internal/storage"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// ErrNoOrganizationMembers is returned when an organization has no members.
var ErrNoOrganizationMembers = errutil.New(http.StatusBadRequest, "organization.no_members", "organization has no members")

// Handler holds dependencies required for organization-related operations.
type Handler struct {
	log             *slog.Logger
	db              DB
	storer          Storer
	githubMan       *github.Manager
	webchangeClient *webchange.Client
	searchQueue     SearchQueue
	notifPub        NotificationPublisher
	maintainers     MaintainersNotifier
	publicURL       string
}

// NewHandler creates a new handler instance with the provided logger and
// database. publicURL is the origin the Location of a logo is built on.
func NewHandler(
	log *slog.Logger,
	db DB,
	storer Storer,
	githubMan *github.Manager,
	webchangeClient *webchange.Client,
	searchQueue SearchQueue,
	notifPub NotificationPublisher,
	maintainers MaintainersNotifier,
	publicURL string,
) *Handler {
	return &Handler{
		log:             log,
		db:              db,
		storer:          storer,
		githubMan:       githubMan,
		webchangeClient: webchangeClient,
		searchQueue:     searchQueue,
		notifPub:        notifPub,
		maintainers:     maintainers,
		publicURL:       publicURL,
	}
}

// InitializeOrganization prepares the organization for document management.
func (h *Handler) InitializeOrganization(w http.ResponseWriter, r *http.Request) {
	id, err := h.extractOrganizationParameter(r)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	members, err := h.db.FetchOrganizationMembers(r.Context(), id)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if len(members) == 0 {
		httpserver.RespondError(h.log, w, ErrNoOrganizationMembers)
		return
	}

	// the demo data sources are inserted before the transaction opens: a
	// failed statement aborts a Postgres transaction, so logging and
	// carrying on inside one would only move the failure to the commit.
	// The welcome document drops its charts when the metrics source is
	// missing rather than pointing them at an id that was never stored.
	// A failure is logged rather than returned: the demo content is a
	// nicety, and an organization without it is still fully initialized.
	var metricsDataSourceID null.Value[xid.ID]

	demoDataSources, err := datasource.NewDemoDataSources(id)
	if err != nil {
		// NOCOV: the demo inputs are constants that pass Validate.
		httpserver.RespondError(h.log, w, err)
		return
	}

	for _, ds := range demoDataSources {
		if err = h.db.InsertDataSource(r.Context(), ds); err != nil {
			h.log.Error(
				"cannot insert demo data source",
				slog.String("type", string(ds.Type)),
				slog.String("error", err.Error()),
			)

			continue
		}

		if ds.Type == datasource.TypePrometheus {
			metricsDataSourceID = null.ValueFrom(ds.ID)
		}
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	doc, err := document.NewWelcomeDocument(id, members[0], metricsDataSourceID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.InsertDocument(r.Context(), doc); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.InsertDocumentActivityEntries(r.Context(), activity.NewDocumentCreated(activity.UserActor(members[0]), doc)); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.ReplaceDocumentRules(r.Context(), access.CreatorRules(doc.ID, members[0]), id); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var productionID xid.ID

	for i, inp := range tag.SeedTags() {
		t, terr := tag.NewTag(inp, id, members[0])
		if terr != nil {
			// NOCOV: the seed tags are constants that pass Validate.
			httpserver.RespondError(h.log, w, terr)
			return
		}

		if i == 0 {
			productionID = t.ID
		}

		if err = tx.InsertTag(r.Context(), t); err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}
	}

	if _, err = tx.AssignBranchTag(r.Context(), id, doc.ID, doc.BranchID, productionID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	builtins := variable.SeedBuiltins(id)

	if err = tx.CreateVariableGroup(r.Context(), builtins.Group); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	for _, v := range builtins.Variables {
		if err = tx.CreateVariable(r.Context(), v.Variable); err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}
	}

	if err = h.searchQueue.Enqueue(r.Context(), tx, search.BranchScope(id, doc.ID, doc.BranchID)); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	err = tx.Commit()
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(
		h.log,
		w,
		doc,
		http.StatusCreated,
	)
}

// UploadOrganizationLogo handles the upload of an organization's logo.
func (h *Handler) UploadOrganizationLogo(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	file, err := httpserver.FormFile(w, r, "logo", storage.ImagePolicy.MaxUploadBytes(), storage.ErrSizeLimitExceeded)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}
	defer file.Close() //nolint:errcheck // error provides no meaningful info

	data, contentType, err := storage.ReadObject(file, storage.ImagePolicy)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	logoLocation, err := h.storeLogo(r.Context(), session.ActiveOrganizationID, data, contentType)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(
		h.log,
		w,
		nil,
		http.StatusCreated,
		httpserver.LocationHeader(logoLocation),
	)
}

// storeLogo stores the organization's logo and points the organization at
// it, returning the logo's location. The object is removed again when the
// organization cannot be updated.
func (h *Handler) storeLogo(ctx context.Context, organizationID string, data []byte, contentType string) (string, error) {
	logoFolder := orgCore.LogoFolder(organizationID)

	if err := h.storer.Upload(ctx, logoFolder, organizationID, data, contentType); err != nil {
		return "", fmt.Errorf("uploading logo: %w", err)
	}

	logoLocation := httpserver.CacheBust(h.publicURL + orgCore.LogoPath)

	if err := h.db.UpdateOrganizationLogo(ctx, organizationID, logoLocation); err != nil {
		derr := h.storer.Delete(ctx, logoFolder, organizationID)
		if derr != nil {
			h.log.Error("deleting object after DB failure", slog.String("error", derr.Error()))
		}

		return "", fmt.Errorf("updating organization logo: %w", err)
	}

	return logoLocation, nil
}

// RetrieveOrganizationLogo handles the retrieval of an organization's logo.
func (h *Handler) RetrieveOrganizationLogo(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	logoFolder := orgCore.LogoFolder(session.ActiveOrganizationID)

	obj, found, err := h.storer.Retrieve(r.Context(), logoFolder, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if !found {
		httpserver.RespondError(h.log, w, errutil.ErrNotFound)
		return
	}

	defer obj.Body.Close() //nolint:errcheck // error provides no meaningful info

	httpserver.ServeObject(
		h.log,
		w,
		r,
		obj.ETag,
		obj.ContentType,
		obj.Body,
	)
}

// TeardownOrganization releases everything an organization owns outside of
// Postgres before the organization row itself is deleted. It runs while every
// row still exists, since the deletion cascades them away: hooks lose the
// state their external watchers are addressed by, and documents lose the ids
// their search entries are filtered by.
func (h *Handler) TeardownOrganization(w http.ResponseWriter, r *http.Request) {
	id, err := h.extractOrganizationParameter(r)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	hooks, err := h.db.FetchDocumentHooksByOrganizationID(r.Context(), id)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	inp := hook.NewInput(id, h.githubMan, h.webchangeClient)

	for _, hk := range hooks {
		if err = hk.Delete(r.Context(), inp); err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	if err = h.searchQueue.Enqueue(r.Context(), tx, search.OrganizationScope(id)); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.DeleteSlackAppsByOrganizationID(r.Context(), id); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = tx.DeleteGithubInstallationsByOrganizationID(r.Context(), id); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	err = tx.Commit()
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the logo and the group images are the organization's own objects;
	// the documents' files are left to the file manager, which reclaims
	// them once the cascade nulls their foreign keys.
	err = h.storer.Delete(r.Context(), orgCore.LogoFolder(id), id)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	groups, err := h.db.FetchAccessGroups(r.Context(), id)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	for _, g := range groups {
		if !g.Image.Valid {
			continue
		}

		if err = h.storer.Delete(r.Context(), group.ImageFolder(id), g.ID.String()); err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}
	}

	httpserver.Respond(
		h.log,
		w,
		nil,
		http.StatusNoContent,
	)
}

// LeaveOrganization drops a member's access before they leave the
// organization, while their membership still exists. Every document left
// without a maintainer or an admin is announced.
func (h *Handler) LeaveOrganization(w http.ResponseWriter, r *http.Request) {
	id, err := h.extractOrganizationParameter(r)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	userID, err := httpserver.ExtractParam(r, "userId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	departure, err := h.db.DeleteMemberAccess(r.Context(), id, userID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.maintainers.NotifyMaintainersChange(r.Context(), id, departure.MaintainedIDs...)

	// the access is already gone, so a failed notice must not stop the
	// member from leaving. It is logged instead.
	for _, documentID := range departure.NoMaintainerIDs {
		if err = h.notifyMaintainerMissing(r.Context(), id, userID, documentID); err != nil {
			h.log.Error(
				"cannot notify about a missing maintainer",
				slog.String("document_id", documentID.String()),
				slog.String("error", err.Error()),
			)
		}
	}

	for _, documentID := range departure.NoAdminIDs {
		if err = h.notifyAdminMissing(r.Context(), id, userID, documentID); err != nil {
			h.log.Error(
				"cannot notify about a missing admin",
				slog.String("document_id", documentID.String()),
				slog.String("error", err.Error()),
			)
		}
	}

	httpserver.Respond(
		h.log,
		w,
		nil,
		http.StatusNoContent,
	)
}

// notifyMaintainerMissing tells the admins of a document that it has no
// maintainer, or the owners other than the leaving user when it has no
// admin either.
func (h *Handler) notifyMaintainerMissing(ctx context.Context, organizationID, userID string, documentID xid.ID) error {
	doc, err := h.db.FetchDocument(ctx, documentID, organizationID, document.DefaultBranch)
	if err != nil {
		return err
	}

	recipients, err := h.db.FetchDocumentAdmins(ctx, documentID, organizationID)
	if err != nil {
		return err
	}

	if len(recipients) == 0 {
		recipients, err = h.fetchOtherOwners(ctx, organizationID, userID)
		if err != nil {
			return err
		}
	}

	h.notifPub.PublishNotifications(
		organizationID,
		notification.NewDocumentMaintainerMissingNotification(doc.ID, doc.BranchID),
		recipients...,
	)

	return nil
}

// notifyAdminMissing tells the owners other than the leaving user that a
// document has no admin.
func (h *Handler) notifyAdminMissing(ctx context.Context, organizationID, userID string, documentID xid.ID) error {
	doc, err := h.db.FetchDocument(ctx, documentID, organizationID, document.DefaultBranch)
	if err != nil {
		return err
	}

	recipients, err := h.fetchOtherOwners(ctx, organizationID, userID)
	if err != nil {
		return err
	}

	h.notifPub.PublishNotifications(
		organizationID,
		notification.NewDocumentAdminMissingNotification(doc.ID, doc.BranchID),
		recipients...,
	)

	return nil
}

// fetchOtherOwners retrieves the owners of an organization other than the
// given user.
func (h *Handler) fetchOtherOwners(ctx context.Context, organizationID, userID string) ([]string, error) {
	owners, err := h.db.FetchOrganizationOwners(ctx, organizationID)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(owners, func(id string) bool {
		return id == userID
	}), nil
}

// extractOrganizationParameter extracts the document ID from the request parameters.
func (h *Handler) extractOrganizationParameter(r *http.Request) (string, error) {
	return httpserver.ExtractParam(r, "organizationId")
}

// DB is an interface that combines sqlutil.DB and DBAgent.
//
//go:generate ../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	sqlutil.DB
	DBAgent
}

// NotificationPublisher publishes notifications.
//
//go:generate ../../../../scripts/codegen/mock -t internal NotificationPublisher notification_publisher
type NotificationPublisher interface {
	// PublishNotifications should store the notification for each user
	// and deliver it.
	PublishNotifications(organizationID string, nc notification.Core, userIDs ...string)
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

// SearchQueue queues search jobs.
//
//go:generate ../../../../scripts/codegen/mock -t internal SearchQueue search_queue
type SearchQueue interface {
	// Enqueue should queue the job on the transaction, to run once it
	// commits.
	Enqueue(ctx context.Context, tx sqlutil.Tx, j search.Job) error
}

// Tx is an interface that combines sqlutil.Tx and DBAgent.
//
//go:generate ../../../../scripts/codegen/mock -t internal Tx tx
type Tx interface {
	sqlutil.Tx
	DBAgent
}

// DBAgent is an interface that handles communication with the document database.
type DBAgent interface {
	SeedDBAgent
	AccessDBAgent

	// InsertDataSource inserts a data source into the database.
	InsertDataSource(ctx context.Context, ds *datasource.DataSource) error

	// InsertDocument should insert the document.
	InsertDocument(ctx context.Context, doc document.Document) error

	// InsertDocumentActivityEntries should insert the activity entries.
	InsertDocumentActivityEntries(ctx context.Context, entries ...activity.Entry) error

	// FetchDocumentHooksByOrganizationID should return every hook of the
	// organization.
	FetchDocumentHooksByOrganizationID(ctx context.Context, organizationID string) ([]hook.Hook, error)

	// DeleteSlackAppsByOrganizationID should remove the organization's slack
	// apps together with the workspace tokens they hold.
	DeleteSlackAppsByOrganizationID(ctx context.Context, organizationID string) error

	// DeleteGithubInstallationsByOrganizationID should remove the
	// organization's github installations.
	DeleteGithubInstallationsByOrganizationID(ctx context.Context, organizationID string) error

	// UpdateOrganizationLogo should update the organization's logo URL.
	UpdateOrganizationLogo(ctx context.Context, organizationID, logo string) error

	// FetchOrganizationMembers should return all member user IDs for the organization.
	FetchOrganizationMembers(ctx context.Context, organizationID string) ([]string, error)
}

// AccessDBAgent is an interface that handles communication with the
// document access database.
type AccessDBAgent interface {
	// ReplaceDocumentRules should replace the access rules of a document.
	ReplaceDocumentRules(ctx context.Context, rules access.Rules, organizationID string) error

	// DeleteMemberAccess should delete a member's grants and group
	// memberships, and return the documents whose maintainers or admins
	// this changed.
	DeleteMemberAccess(ctx context.Context, organizationID, userID string) (access.Departure, error)

	// FetchDocument should retrieve a document on the named branch.
	FetchDocument(ctx context.Context, id xid.ID, organizationID, branchName string) (*document.Document, error)

	// FetchDocumentAdmins should retrieve the users who are admins of a
	// document.
	FetchDocumentAdmins(ctx context.Context, documentID xid.ID, organizationID string) ([]string, error)

	// FetchOrganizationOwners should retrieve the users who own an
	// organization.
	FetchOrganizationOwners(ctx context.Context, organizationID string) ([]string, error)

	// FetchAccessGroups should retrieve the access groups of an
	// organization.
	FetchAccessGroups(ctx context.Context, organizationID string) ([]group.Group, error)
}

// SeedDBAgent is an interface that handles communication with the tag and
// variable database, covering what seeding an organization needs.
type SeedDBAgent interface {
	// InsertTag should store a new tag at the end of its organization's tags.
	InsertTag(ctx context.Context, t tag.Tag) error

	// AssignBranchTag should make a document's branch carry a tag.
	AssignBranchTag(ctx context.Context, organizationID string, documentID, branchID, tagID xid.ID) (bool, error)

	// CreateVariableGroup should store a new group at the end of its
	// organization's groups.
	CreateVariableGroup(ctx context.Context, g variable.Group) error

	// CreateVariable should store a new variable at the end of its group,
	// with its options.
	CreateVariable(ctx context.Context, v variable.Variable) error
}

// Storer is an interface that defines methods for uploading and retrieving objects.
//
//go:generate ../../../../scripts/codegen/mock -t internal Storer
type Storer interface {
	// Upload should store the object's bytes under the given content
	// type.
	Upload(ctx context.Context, folder, id string, data []byte, contentType string) error

	// Retrieve retrieves an object by its ID.
	Retrieve(ctx context.Context, folder, id string) (*storage.ObjectInfo, bool, error)

	// Delete deletes an object by its ID.
	Delete(ctx context.Context, folder, id string) error
}
