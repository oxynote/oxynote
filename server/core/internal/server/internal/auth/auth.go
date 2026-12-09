// Package auth validates sessions and resolves request identity.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"

	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/wetsocks/wsserver"
	"github.com/rs/xid"
)

// _contextKey is a custom type for context keys to avoid collisions.
type _contextKey int

// _contextKeySession is the key used to store the user ID in the context.
const _contextKeySession _contextKey = iota

// Options specifies options for auth.
type Options struct {
	// BetterAuthURL is the URL of the Better Auth server.
	BetterAuthURL string
}

// Session represents a Better Auth session stored in Redis.
type Session struct {
	// UserID is the ID of the user associated with the session.
	UserID string `json:"userId"`

	// ActiveOrganizationID is the ID of the active organization for the session.
	ActiveOrganizationID string `json:"activeOrganizationId"`
}

// Middleware is a middleware that extracts and validates Better Auth sessions from Redis.
// It adds the user ID to the request context if the session is valid.
func Middleware(log *slog.Logger, opt Options, client *http.Client) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()

			session, err := getSession(ctx, client, opt.BetterAuthURL, r.Cookies())
			if err != nil {
				httpserver.RespondError(log, w, err)
				return
			}

			log.Debug("authenticated request", slog.Any("session", session))

			next.ServeHTTP(
				w,
				r.WithContext(AddSessionToContext(ctx, session)),
			)
		})
	}
}

// FilterOrganization returns a filter function that checks if the session's
// active organization ID matches the provided organization ID.
func FilterOrganization(organizationID string) func(context.Context, string) bool {
	return func(ctx context.Context, _ string) bool {
		session, err := ExtractSessionFromContext(ctx)
		if err != nil {
			return false
		}

		return session.ActiveOrganizationID == organizationID
	}
}

// FilterDocumentViewer returns a filter function that passes the
// subscribers of the document's topic who can view the document. The
// queries run under ctx, the publish's context. A failed query is logged
// and skips the subscriber, or every subscriber when the rules fail.
func FilterDocumentViewer(ctx context.Context, log *slog.Logger, db ViewerDB, organizationID string, documentID xid.ID) func(context.Context, string) bool {
	// every subscriber shares the rules, so they are read once.
	rules := sync.OnceValues(func() (access.Rules, bool) {
		rr, err := db.FetchDocumentRules(ctx, documentID, organizationID)
		if err != nil {
			// a document deleted since the change has no one to tell.
			if errutil.IsNotFound(err) {
				return access.Rules{}, false
			}

			log.Error("cannot fetch document rules",
				slog.String("document_id", documentID.String()),
				slog.String("error", err.Error()),
			)

			return access.Rules{}, false
		}

		return rr, true
	})

	return func(subCtx context.Context, _ string) bool {
		if wsserver.TopicParamFromContext(subCtx, "documentId") != documentID.String() {
			return false
		}

		session, err := ExtractSessionFromContext(subCtx)
		if err != nil || session.ActiveOrganizationID != organizationID {
			return false
		}

		rr, ok := rules()
		if !ok {
			return false
		}

		caller, err := FetchCaller(ctx, db, session.UserID, organizationID)
		if err != nil {
			if errors.Is(err, org.ErrForbidden) {
				return false
			}

			log.Error("cannot fetch subscriber",
				slog.String("user_id", session.UserID),
				slog.String("error", err.Error()),
			)

			return false
		}

		return rr.RoleFor(caller).Allows(access.RoleViewer) == nil
	}
}

// FilterUser returns a filter function that checks if the session's
// user ID matches the provided user ID.
func FilterUser(organizationID, userID string) func(context.Context, string) bool {
	return func(ctx context.Context, _ string) bool {
		session, err := ExtractSessionFromContext(ctx)
		if err != nil {
			return false
		}

		return session.ActiveOrganizationID == organizationID && session.UserID == userID
	}
}

// AddSessionToContext adds the session to the context.
func AddSessionToContext(ctx context.Context, session Session) context.Context {
	return context.WithValue(ctx, _contextKeySession, session)
}

// ExtractSessionFromContext extracts the session from the context.
func ExtractSessionFromContext(ctx context.Context) (Session, error) {
	session, ok := ctx.Value(_contextKeySession).(Session)
	if !ok {
		return Session{}, httpserver.ErrNotAuthenticated
	}

	return session, nil
}

// RequireSession extracts the session the middleware stored on the request
// context. When there is none, it responds not-authenticated and reports
// false, so a handler only has to bail out.
func RequireSession(log *slog.Logger, w http.ResponseWriter, r *http.Request) (Session, bool) {
	session, err := ExtractSessionFromContext(r.Context())
	if err != nil {
		httpserver.RespondError(log, w, err)
		return Session{}, false
	}

	return session, true
}

// RequireRole is a middleware that lets a request through only when the
// session's user holds at least the given role in the active organization.
// It reads the role on every request, so a role change applies at once.
func RequireRole(log *slog.Logger, db RoleDB, least org.Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			session, ok := RequireSession(log, w, r)
			if !ok {
				return
			}

			role, err := FetchRole(r.Context(), db, session.UserID, session.ActiveOrganizationID)
			if err != nil {
				httpserver.RespondError(log, w, err)
				return
			}

			if err := role.Allows(least); err != nil {
				httpserver.RespondError(log, w, err)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// RequireResourceManager is a middleware that lets a request through only
// when the session's user owns the organization or manages the given
// resource.
func RequireResourceManager(log *slog.Logger, db DB, resource access.Resource) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			session, ok := RequireSession(log, w, r)
			if !ok {
				return
			}

			manager, err := CanManageResource(r.Context(), db, session, resource)
			if err != nil {
				httpserver.RespondError(log, w, err)
				return
			}

			if !manager {
				httpserver.RespondError(log, w, access.ErrForbiddenResource)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// CanManageResource reports whether the session's user owns the organization
// or manages the given resource.
func CanManageResource(ctx context.Context, db DB, session Session, resource access.Resource) (bool, error) {
	role, err := FetchRole(ctx, db, session.UserID, session.ActiveOrganizationID)
	if err != nil {
		return false, err
	}

	if role == org.RoleOwner {
		return true, nil
	}

	return db.CanManageResource(ctx, resource, session.UserID, session.ActiveOrganizationID)
}

// FetchCaller returns a member of the organization with their role and
// access groups.
func FetchCaller(ctx context.Context, db CallerDB, userID, organizationID string) (access.Caller, error) {
	role, err := FetchRole(ctx, db, userID, organizationID)
	if err != nil {
		return access.Caller{}, err
	}

	groupIDs, err := db.FetchUserAccessGroupIDs(ctx, userID, organizationID)
	if err != nil {
		return access.Caller{}, err
	}

	return access.NewCaller(userID, groupIDs, role), nil
}

// FetchDocumentRoles returns the role of every document a member of the
// organization is shown: each one they can view, and each hidden ancestor
// of those as access.RoleHidden.
func FetchDocumentRoles(ctx context.Context, db DocumentDB, userID, organizationID string) (map[xid.ID]access.Role, error) {
	caller, err := FetchCaller(ctx, db, userID, organizationID)
	if err != nil {
		return nil, err
	}

	ix, err := db.FetchAccessIndex(ctx, organizationID)
	if err != nil {
		return nil, err
	}

	return ix.Shown(caller), nil
}

// FetchViewableDocuments returns the documents a member of the
// organization can view and the ones hidden from them.
func FetchViewableDocuments(ctx context.Context, db DocumentDB, userID, organizationID string) ([]xid.ID, []xid.ID, error) {
	caller, err := FetchCaller(ctx, db, userID, organizationID)
	if err != nil {
		return nil, nil, err
	}

	ix, err := db.FetchAccessIndex(ctx, organizationID)
	if err != nil {
		return nil, nil, err
	}

	visible, hidden := ix.Viewable(caller)

	return visible, hidden, nil
}

// FetchRole returns the role a user holds in an organization. A user who
// is not a member is refused with org.ErrForbidden, like a role that is
// too low.
func FetchRole(ctx context.Context, db RoleDB, userID, organizationID string) (org.Role, error) {
	role, err := db.FetchOrganizationMemberRole(ctx, organizationID, userID)
	if err != nil {
		if errutil.IsNotFound(err) {
			return "", org.ErrForbidden
		}

		return "", err
	}

	return role, nil
}

// HasActiveOrganization reports whether a validated identity may reach
// the handlers: a user together with the organization their work is
// scoped to. A session without an active organization (e.g. right after
// signup, before one is selected) must not: every query is scoped by the
// organization id, and a write would create rows under an empty one. The
// cookie session path and the MCP bearer verifier both ask it.
func HasActiveOrganization(userID, organizationID string) bool {
	return userID != "" && organizationID != ""
}

// getSession forwards the request to the Better Auth server to retrieve session information.
func getSession(ctx context.Context, client *http.Client, url string, cookies []*http.Cookie) (Session, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return Session{}, err
	}

	for _, reqCookie := range cookies {
		req.AddCookie(reqCookie)
	}

	resp, err := client.Do(req)
	if err != nil {
		return Session{}, err
	}
	defer resp.Body.Close() //nolint:errcheck // error provides no meaningful info

	if resp.StatusCode != http.StatusOK {
		return Session{}, httpserver.ErrNotAuthenticated
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return Session{}, err
	}

	var payload struct {
		Session Session `json:"session"`
	}

	err = json.Unmarshal(data, &payload)
	if err != nil {
		return Session{}, err
	}

	if !HasActiveOrganization(payload.Session.UserID, payload.Session.ActiveOrganizationID) {
		return Session{}, httpserver.ErrNotAuthenticated
	}

	return payload.Session, nil
}

// DB is the database the manager checks read.
//
//go:generate ../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	RoleDB

	// CanManageResource should report whether a user manages a
	// resource of an organization.
	CanManageResource(ctx context.Context, resource access.Resource, userID, organizationID string) (bool, error)
}

// DocumentDB reads the caller and the access index of an organization.
//
//go:generate ../../../../scripts/codegen/mock -t internal DocumentDB document_db
type DocumentDB interface {
	CallerDB

	// FetchAccessIndex should retrieve the parent of every document in
	// the organization and the rules of each one that owns them.
	FetchAccessIndex(ctx context.Context, organizationID string) (access.Index, error)
}

// ViewerDB reads the caller and the rules a document follows.
//
//go:generate ../../../../scripts/codegen/mock -t internal ViewerDB viewer_db
type ViewerDB interface {
	CallerDB

	// FetchDocumentRules should retrieve the access rules a document
	// follows.
	FetchDocumentRules(ctx context.Context, documentID xid.ID, organizationID string) (access.Rules, error)
}

// CallerDB is the database FetchCaller reads.
//
//go:generate ../../../../scripts/codegen/mock -t internal CallerDB caller_db
type CallerDB interface {
	RoleDB

	// FetchUserAccessGroupIDs should retrieve the access groups a user is
	// in within an organization.
	FetchUserAccessGroupIDs(ctx context.Context, userID, organizationID string) ([]xid.ID, error)
}

// RoleDB is the database the role checks read.
type RoleDB interface {
	// FetchOrganizationMemberRole should retrieve the role a user holds
	// in an organization.
	FetchOrganizationMemberRole(ctx context.Context, organizationID, userID string) (org.Role, error)
}
