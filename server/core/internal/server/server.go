// Package server provides a simple HTTP server for Oxynote.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/guregu/null/v5"
	githubCore "github.com/oxynote/oxynote/server/core/internal/apps/github"
	slackCore "github.com/oxynote/oxynote/server/core/internal/apps/slack"
	"github.com/oxynote/oxynote/server/core/internal/apps/webchange"
	assistantCore "github.com/oxynote/oxynote/server/core/internal/assistant"
	datasourceCore "github.com/oxynote/oxynote/server/core/internal/datasource"
	hookCore "github.com/oxynote/oxynote/server/core/internal/document/hook"
	notificationCore "github.com/oxynote/oxynote/server/core/internal/notification"
	"github.com/oxynote/oxynote/server/core/internal/realtime"
	"github.com/oxynote/oxynote/server/core/internal/search"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/access"
	accessGroup "github.com/oxynote/oxynote/server/core/internal/server/internal/access/group"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/assistant"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/block"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/datasource"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/document/files"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/document/history"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/email"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/github"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/mcp"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/notification"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/slack"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/tag"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/user"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/oxynote/oxynote/server/core/pkg/metricutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/oxynote/wetsocks/wsserver"
)

// Options holds all server options.
type Options struct {
	// PublicURL is the public URL of the server.
	PublicURL string

	// AppURL is the web app's base URL, which links to pages start with.
	AppURL string

	// Version specifies the version the server reports. Empty reports
	// an empty version.
	Version string

	// Host specifies the interface the server binds to. Empty binds
	// all interfaces.
	Host string

	// Port specifies which port should be used by the server.
	Port uint

	// Origins specifies the allowed origins for CORS requests.
	Origins []string

	// Secure enables additional security-related features.
	// Note that most of the security settings should be handled
	// by a reverse proxy, this option just updates a few internal
	// processes all of which expect a reverse proxy to be working as
	// well.
	Secure bool

	// Assistant reports the AI assistant capability decided at boot:
	// whether the configured model runs the assistant, and which model
	// it is. It is snapshotted into the capabilities endpoint verbatim.
	Assistant AssistantCapability

	// Auth contains options for authentication.
	Auth auth.Options

	// MCP contains options for the MCP surface.
	MCP mcp.Options
}

// AuthOptions aliases the internal auth package's options so that cmd
// wiring can populate them without importing an internal package.
type AuthOptions = auth.Options

// MCPOptions aliases the internal mcp package's options so that cmd
// wiring can populate them without importing an internal package.
type MCPOptions = mcp.Options

// validate validates remote server options.
func (o Options) validate() error {
	if o.Port != 0 && o.Port < 1024 {
		return errors.New("invalid port")
	}

	if !o.MCP.Enabled() {
		return nil
	}

	return o.MCP.Validate()
}

// Server handles remote connections to the system.
type Server struct {
	log    *slog.Logger
	http   *http.Server
	fc     metricutil.Factory
	client *http.Client

	// access decides the per-route role checks.
	access AccessManager

	ws wsserver.Pool

	// capabilities is the deployment's optional-service availability,
	// snapshotted at construction since configuration cannot change at
	// runtime.
	capabilities Capabilities

	// releases reports the latest release.
	releases ReleaseChecker

	handlers struct {
		user         *user.Handler
		organization *org.Handler
		document     *document.Handler
		tag          *tag.Handler
		access       *access.Handler
		accessGroup  *accessGroup.Handler
		variable     *variable.Handler
		activity     *activity.Handler
		history      *history.Handler
		comment      *comment.Handler
		files        *files.Handler
		hook         *hook.Handler
		github       *github.Handler
		slack        *slack.Handler
		notification *notification.Handler
		datasource   *datasource.Handler
		block        *block.Handler
		email        *email.Handler
		ai           *assistant.Handler
		mcp          *mcp.Handler
	}

	opts Options
}

// NewServer creates a fresh instance of a server.
// If central auth is nil, the default users are enabled.
func NewServer(
	log *slog.Logger,
	opts Options,
	db DB,
	accessMan AccessManager,
	fc metricutil.Factory,
	storageClient Storer,
	contentChecker document.ContentChecker,
	realtimeClient *realtime.Client,
	assistantMan *assistantCore.Manager,
	datasourceMan *datasourceCore.Manager,
	blockRunner block.Runner,
	githubMan *githubCore.Manager,
	slackMan *slackCore.Manager,
	webchangeClient *webchange.Client,
	hookMan HookManager,
	variableMan VariableManager,
	searcher document.Searcher,
	searchQueue SearchQueue,
	notifier Notifier,
	emailSender email.Sender,
	releases ReleaseChecker,
	client *http.Client,
) (*Server, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}

	srv := &Server{
		log:      log.With("component", "server"),
		opts:     opts,
		fc:       fc,
		client:   client,
		access:   accessMan,
		releases: releases,
		capabilities: Capabilities{
			GitHub:          githubMan.Configured(),
			Slack:           slackMan.Configured(),
			AIAssistant:     opts.Assistant,
			ChangeDetection: webchangeClient.Configured(),
			MCP:             opts.MCP.Enabled(),
		},
	}

	srv.handlers.user = user.NewHandler(log, db, storageClient, opts.PublicURL)
	srv.handlers.tag = tag.NewHandler(log, db, accessMan)
	srv.handlers.document = document.NewHandler(
		log,
		db,
		accessMan,
		hookMan,
		searcher,
		searchQueue,
		notifier,
		storageClient,
		contentChecker,
		realtimeClient,
		srv.handlers.tag,
		opts.PublicURL,
		opts.AppURL,
	)
	srv.handlers.access = access.NewHandler(log, db, accessMan, realtimeClient, srv.handlers.document, srv.handlers.tag)
	srv.handlers.document.SetAccessNotifier(srv.handlers.access)
	srv.handlers.organization = org.NewHandler(
		log,
		db,
		storageClient,
		githubMan,
		webchangeClient,
		searchQueue,
		notifier,
		srv.handlers.access,
		opts.PublicURL,
	)
	srv.handlers.accessGroup = accessGroup.NewHandler(
		log,
		db,
		storageClient,
		realtimeClient,
		srv.handlers.document,
		srv.handlers.tag,
		srv.handlers.access,
		opts.PublicURL,
	)
	srv.handlers.variable = variable.NewHandler(log, variableMan)
	srv.handlers.activity = activity.NewHandler(log, db)
	srv.handlers.history = history.NewHandler(log, db)
	srv.handlers.comment = comment.NewHandler(log, db, accessMan, notifier)
	srv.handlers.files = files.NewHandler(log, db, storageClient, opts.PublicURL)
	srv.handlers.hook = hook.NewHandler(log, db, accessMan, hookMan)

	// The assistant's CRUD tools mutate the document tree directly
	// via the DB layer, bypassing the HTTP handlers that normally
	// fire tree-change events. Hand it the document handler so its
	// tools can notify sidebar subscribers after create/delete/move/
	// rename/set-icon.
	assistantMan.SetTreeNotifier(srv.handlers.document)
	assistantMan.SetTagNotifier(srv.handlers.tag)
	assistantMan.SetAccessNotifier(srv.handlers.access)
	hookMan.BindHookChange(func(h hookCore.Hook) {
		srv.handlers.hook.NotifyHooksChange(h.OrganizationID.String, h.DocumentID, h.BranchID)
	})
	variableMan.BindChange(srv.handlers.variable.NotifyChange)

	// the MCP handler serves the assistant's tool registry over the
	// Model Context Protocol; it must be built after the tree notifier
	// is wired so MCP-driven mutations notify sidebars too.
	if opts.MCP.Enabled() {
		mcpHandler, err := mcp.NewHandler(log, assistantMan, db, accessMan, client, opts.MCP)
		if err != nil {
			return nil, fmt.Errorf("building mcp handler: %w", err)
		}

		srv.handlers.mcp = mcpHandler
	}

	srv.handlers.github = github.NewHandler(log, db, githubMan)
	srv.handlers.slack = slack.NewHandler(log, db, client, slackMan)
	srv.handlers.notification = notification.NewHandler(log, db, notifier)
	srv.handlers.datasource = datasource.NewHandler(log, db, datasourceMan, variableMan)
	srv.handlers.block = block.NewHandler(log, blockRunner)
	srv.handlers.email = email.NewHandler(log, emailSender)

	wsAcceptOpts := websocket.AcceptOptions{
		OriginPatterns:     opts.Origins,
		InsecureSkipVerify: !opts.Secure,
	}
	srv.handlers.ai = assistant.NewHandler(
		log,
		accessMan,
		assistantMan,
		wsAcceptOpts,
	)

	srv.http = &http.Server{
		ReadTimeout:       time.Minute,
		ReadHeaderTimeout: time.Minute,
		Addr:              fmt.Sprintf("%s:%d", opts.Host, opts.Port),
		Handler:           srv.httpRouter(),
		ErrorLog:          logutil.NewDebugWriter(log, "EOF").StdLogger(),
	}

	srv.ws = wsserver.New(log, srv.wsRouter(), wsserver.Options{
		AcceptOptions: wsAcceptOpts,
		BaseContext: func(r *http.Request) (context.Context, error) {
			session, err := auth.ExtractSessionFromContext(r.Context())
			if err != nil {
				return nil, err
			}

			return auth.AddSessionToContext(context.Background(), session), nil
		},
	})

	return srv, nil
}

// Listen starts listening for incoming connections.
func (s *Server) Listen() {
	s.log.Info("listening")

	err := s.http.ListenAndServe()
	if !errors.Is(err, http.ErrServerClosed) {
		s.log.Error("cannot terminate gracefully", slog.String("error", err.Error()))
	}
}

// Close performs clean up operations.
func (s *Server) Close() error {
	if err := s.http.Shutdown(context.Background()); err != nil {
		return err
	}

	s.log.Debug("closed")

	return nil
}

// fetchVersion retrieves the exec's version.
func (s *Server) fetchVersion(w http.ResponseWriter, _ *http.Request) {
	httpserver.Respond(s.log, w, struct {
		Version string `json:"version"`
	}{
		Version: s.opts.Version,
	}, http.StatusOK)
}

// bindVersionPing publishes version information every 5th second.
func (s *Server) bindVersionPing(tpc wsserver.Topic) {
	// the subscribe and unsubscribe callbacks are dispatched as independent
	// goroutines, so they can overlap and even arrive out of order; a stale
	// unsubscribe must not cancel a newer subscription's cron. First-subs
	// and last-unsubs alternate at the topic, so the cron follows the
	// balance of observed transitions instead of the latest event.
	var (
		mu     sync.Mutex
		starts uint64
		stops  uint64
		ctx    context.Context
		cancel context.CancelFunc
		cr     = timeutil.NewCron(s.log)
	)

	_, err := cr.AddFunc("*/5 * * * * *", func() {
		mu.Lock()
		pubCtx := ctx
		mu.Unlock()

		if pubCtx == nil {
			return
		}

		tpc.PublishMany(pubCtx, struct {
			Version string `json:"version"`
		}{
			Version: s.opts.Version,
		}, nil)
	})
	if err != nil {
		// NOCOV: an error is returned only if the spec, which
		// in this case is constant, is invalid.
		s.log.Error("cannot set up cron", "error", err.Error())
		return
	}

	tpc.OnFirstSub(func(_ context.Context) {
		mu.Lock()
		defer mu.Unlock()

		starts++

		if starts <= stops || cancel != nil {
			return
		}

		// this context deliberately outlives the closure; OnLastUnsub
		// cancels it.
		ctx, cancel = context.WithCancel(context.Background()) //nolint:gosec,fatcontext // cancel is invoked by the OnLastUnsub callback

		cr.Start()
	})

	tpc.OnLastUnsub(func(_ context.Context) {
		mu.Lock()
		defer mu.Unlock()

		stops++

		if starts > stops || cancel == nil {
			return
		}

		cancel()

		ctx, cancel = nil, nil //nolint:fatcontext // cleared so the next subscription starts a fresh context

		cr.Stop()
	})
}

// DB is an interface that handles communication with the database.
//
//go:generate ../../scripts/codegen/mock -t internal DB db
//nolint:interfacebloat // facade composed of the handlers' interfaces
type DB interface {
	document.DB
	activity.DB
	history.DB
	comment.DB
	files.DB
	hook.DB
	user.DB
	org.DB
	github.DB
	slack.DB
	notification.DB
	datasource.DB
	mcp.DB
	tag.DB
	access.DB
	accessGroup.DB
}

// AccessManager decides what a member may see and do.
//
//go:generate ../../scripts/codegen/mock -t internal AccessManager access_manager
type AccessManager interface {
	auth.AccessManager
	document.AccessManager
	comment.AccessManager
	hook.AccessManager
	access.Manager
	tag.AccessManager
	assistant.RoleChecker
	mcp.AccessManager
}

// HookManager runs the hook writes and sets up the hooks a branch operation
// copied.
//
//go:generate ../../scripts/codegen/mock -t internal HookManager hook_manager
type HookManager interface {
	hook.Manager
	document.HookManager

	// BindHookChange should set the function called with every hook the
	// manager stores, changes or deletes.
	BindHookChange(fn func(hookCore.Hook))
}

// VariableManager runs the variable writes and announces them.
//
//go:generate ../../scripts/codegen/mock -t internal VariableManager variable_manager
type VariableManager interface {
	variable.Manager

	// BindChange should set the function called after every write, with
	// the user whose own value changed or a null user for a change of the
	// organization's variables.
	BindChange(fn func(organizationID string, userID null.String))
}

// Storer is an interface that defines methods for uploading and retrieving objects.
//
//go:generate ../../scripts/codegen/mock -t internal Storer
type Storer interface {
	org.Storer
	user.Storer
	files.Storer
	document.Storer
}

// SearchQueue queues search jobs.
//
//go:generate ../../scripts/codegen/mock -t internal SearchQueue search_queue
type SearchQueue interface {
	// Enqueue should queue the job on the transaction, to run once it
	// commits.
	Enqueue(ctx context.Context, tx sqlutil.Tx, j search.Job) error
}

// Notifier is an interface that combines notificationCore.Notifier and
// notificationCore.Publisher.
//
//go:generate ../../scripts/codegen/mock -t internal Notifier
type Notifier interface {
	notificationCore.Receiver
	notificationCore.Publisher
}
