// Package auth validates sessions and resolves request identity.
package auth

import (
	"context"
	"encoding/json"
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
// checks run under ctx, the publish's context. A failed check is logged
// and skips the subscriber, or every subscriber when the rules fail.
func FilterDocumentViewer(ctx context.Context, log *slog.Logger, accessMan ViewerChecker, organizationID string, documentID xid.ID) func(context.Context, string) bool {
	// every subscriber shares the rules, so they are read once.
	newCheck := sync.OnceValues(func() (func(string) (bool, error), bool) {
		canView, err := accessMan.NewViewerCheck(ctx, organizationID, documentID)
		if err != nil {
			// a document deleted since the change has no one to tell.
			if !errutil.IsNotFound(err) {
				log.Error("cannot fetch document rules",
					slog.String("document_id", documentID.String()),
					slog.String("error", err.Error()),
				)
			}

			return nil, false
		}

		return canView, true
	})

	return func(subCtx context.Context, _ string) bool {
		if wsserver.TopicParamFromContext(subCtx, "documentId") != documentID.String() {
			return false
		}

		session, err := ExtractSessionFromContext(subCtx)
		if err != nil || session.ActiveOrganizationID != organizationID {
			return false
		}

		canView, ok := newCheck()
		if !ok {
			return false
		}

		viewer, err := canView(session.UserID)
		if err != nil {
			log.Error("cannot fetch subscriber",
				slog.String("user_id", session.UserID),
				slog.String("error", err.Error()),
			)

			return false
		}

		return viewer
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
func RequireRole(log *slog.Logger, accessMan AccessManager, least org.Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			session, ok := RequireSession(log, w, r)
			if !ok {
				return
			}

			if err := accessMan.AllowsRole(r.Context(), session.UserID, session.ActiveOrganizationID, least); err != nil {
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
func RequireResourceManager(log *slog.Logger, accessMan AccessManager, resource access.Resource) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			session, ok := RequireSession(log, w, r)
			if !ok {
				return
			}

			if err := accessMan.AllowsResourceManaging(r.Context(), session.UserID, session.ActiveOrganizationID, resource); err != nil {
				httpserver.RespondError(log, w, err)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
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

// AccessManager decides the organization role and resource rights a
// route needs.
//
//go:generate ../../../../scripts/codegen/mock -t internal AccessManager access_manager
type AccessManager interface {
	// AllowsRole should check that a user holds at least the given role
	// in an organization.
	AllowsRole(ctx context.Context, userID, organizationID string, least org.Role) error

	// AllowsResourceManaging should check that a member owns the organization
	// or manages the given resource.
	AllowsResourceManaging(ctx context.Context, userID, organizationID string, resource access.Resource) error
}

// ViewerChecker decides who can view a document.
//
//go:generate ../../../../scripts/codegen/mock -t internal ViewerChecker viewer_checker
type ViewerChecker interface {
	// NewViewerCheck should read the rules of a document once and return
	// a check reporting whether a user is a member who can view it.
	NewViewerCheck(ctx context.Context, organizationID string, documentID xid.ID) (func(userID string) (bool, error), error)
}
