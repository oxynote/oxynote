// Package assistant runs the AI chat over an organisation's documents.
// The Manager holds the shared dependencies, and each connected user
// gets a session that runs the agent once per message. The model comes
// from the provider package as an eino interface, so no vendor SDK is
// imported here.
package assistant

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/gomodule/redigo/redis"
	"github.com/jellydator/xync"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/apps/github"
	"github.com/oxynote/oxynote/server/core/internal/apps/webchange"
	"github.com/oxynote/oxynote/server/core/internal/assistant/persist"
	"github.com/oxynote/oxynote/server/core/internal/assistant/protocol"
	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/memkit"
	"github.com/oxynote/oxynote/server/core/pkg/metricutil"
	"github.com/oxynote/oxynote/server/core/pkg/redkit"
)

// ErrNotConfigured is returned when the assistant is not configured on this
// deployment.
var ErrNotConfigured = errutil.New(http.StatusConflict, "assistant.not_configured", "assistant is not configured")

// _sessionExpiration is how long an idle conversation is retained.
// Conversations resume from this history for this long.
const _sessionExpiration = time.Hour * 24 * 7

// _confirmExpiration is how long a write waits for the user's approval.
// The write is built again on approval, from a base that expires
// _baseExpiration after the caller's last read or write. A short wait
// makes an expired base rare, but not impossible.
const _confirmExpiration = 5 * time.Minute

// _baseExpiration is how long a caller's base of a branch is kept. Each
// read and write starts it again.
const _baseExpiration = 15 * time.Minute

// Manager holds dependencies shared across assistant sessions.
type Manager struct {
	log            *slog.Logger
	db             tools.DB
	search         tools.Searcher
	documentMan    tools.DocumentManager
	searchQueue    tools.SearchQueue
	runners        tools.DataSourceRunners
	model          model.ToolCallingChatModel
	summary        model.ToolCallingChatModel
	applier        tools.EditApplier
	realtime       tools.ConnectionResetter
	tree           tools.TreeNotifier
	tags           tools.TagNotifier
	documentAccess tools.AccessNotifier

	githubMan       *github.Manager
	webchangeClient *webchange.Client
	hookMan         tools.HookManager
	variableMan     tools.VariableManager

	history     *persist.History
	checkpoints *persist.Checkpoints
	pendings    *persist.Pendings
	blobs       persist.BlobStore

	// bases holds each caller's base of a branch. It stays in process,
	// since the search index already pins a deployment to one core.
	bases tools.BaseStore

	// stores holds the conversation stores themselves, which the
	// persist types above wrap. Start runs the background maintenance
	// of each; the shared byte store appears once, so it is swept once.
	stores []persist.Starter

	// turns tracks the conversation keys with a turn in flight. The
	// claim lives here rather than on the session because every
	// connection of the same (org, user) shares one history, pending
	// record and checkpoint. Two turns running at once, even from
	// different connections, would overwrite each other's state.
	turns struct {
		mu sync.Mutex
		m  map[string]struct{}
	}

	// loadToolsOnRequest keeps the grouped tools out of a conversation
	// until the model loads them, which needs a model that expands tool
	// references.
	loadToolsOnRequest bool

	metrics *metrics
}

// NewManager creates a fresh instance of Manager. summaryModel
// summarises long conversations and may be chatModel itself.
// providerName labels the token metrics. loadToolsOnRequest says whether
// the model expands tool references, so grouped tools can load on
// request. The tree notifier is wired later through SetTreeNotifier,
// because server.NewServer builds the handler that implements it.
func NewManager(
	log *slog.Logger,
	db tools.DB,
	pool *redis.Pool,
	chatModel model.ToolCallingChatModel,
	summaryModel model.ToolCallingChatModel,
	fc metricutil.Factory,
	editClient tools.EditApplier,
	realtime tools.ConnectionResetter,
	searcher tools.Searcher,
	documentMan tools.DocumentManager,
	searchQueue tools.SearchQueue,
	runners tools.DataSourceRunners,
	githubMan *github.Manager,
	webchangeClient *webchange.Client,
	hookMan tools.HookManager,
	variableMan tools.VariableManager,
	providerName string,
	loadToolsOnRequest bool,
) *Manager {
	if summaryModel == nil {
		summaryModel = chatModel
	}

	log = log.With("component", "assistant")

	// the checkpoint of a paused turn and the results offloaded out of
	// the conversation share one byte store: both are opaque payloads
	// belonging to the same conversation, expiring with it.
	var (
		blobs    persist.BlobStore
		history  persist.HistoryStore
		pendings persist.PendingStore
	)

	if pool != nil {
		blobs = redkit.NewBytesStore(pool, _sessionExpiration)
		history = redkit.NewValueStore[[]*schema.Message](pool, _sessionExpiration)
		pendings = redkit.NewValueStore[persist.PendingConfirm](pool, _confirmExpiration)
	} else {
		blobs = memkit.NewBytesStore(_sessionExpiration, 0)
		history = memkit.NewValueStore[[]*schema.Message](_sessionExpiration)
		pendings = memkit.NewValueStore[persist.PendingConfirm](_confirmExpiration)
	}

	bases := memkit.NewValueStore[document.RootBlock](_baseExpiration)

	m := &Manager{
		log:         log,
		db:          db,
		search:      searcher,
		documentMan: documentMan,
		searchQueue: searchQueue,
		runners:     runners,
		model:       chatModel,
		summary:     summaryModel,
		applier:     editClient,
		realtime:    realtime,

		githubMan:       githubMan,
		webchangeClient: webchangeClient,
		hookMan:         hookMan,
		variableMan:     variableMan,

		history:     persist.NewHistory(log, history),
		checkpoints: persist.NewCheckpoints(log, blobs),
		pendings:    persist.NewPendings(log, pendings),
		blobs:       blobs,
		bases:       bases,

		stores: []persist.Starter{blobs, history, pendings, bases},

		loadToolsOnRequest: loadToolsOnRequest,

		metrics: newMetrics(fc, providerName),
	}

	m.turns.m = make(map[string]struct{})

	return m
}

// Start runs the background maintenance of the conversation stores
// until ctx is cancelled. It blocks, so the caller owns the goroutine it
// runs on.
func (m *Manager) Start(ctx context.Context) {
	supv := xync.NewSupervisor(xync.WithSupervisorBaseContext(ctx))
	defer supv.Close()

	for _, s := range m.stores {
		supv.Go(s.Start)
	}

	supv.Wait()
}

// Configured reports whether the assistant is configured on this
// deployment: a manager built without a chat model has nothing to run a
// conversation on.
func (m *Manager) Configured() bool {
	return m.model != nil
}

// SetTreeNotifier wires the tree-change notifier the assistant uses to
// broadcast sidebar refresh events after document tree mutations. Call
// this once during startup, after the document handler that satisfies
// tools.TreeNotifier is constructed. The setter is not safe for
// concurrent use with Chat; wire it before serving traffic.
func (m *Manager) SetTreeNotifier(tree tools.TreeNotifier) {
	m.tree = tree
}

// SetTagNotifier wires the tag-tree-change notifier the assistant uses
// to broadcast sidebar refresh events after tag mutations. Like
// SetTreeNotifier, call it once during startup, before serving traffic.
func (m *Manager) SetTagNotifier(tags tools.TagNotifier) {
	m.tags = tags
}

// SetAccessNotifier wires the notifier a move uses to tell clients
// that the moved document's access changed. Like SetTreeNotifier,
// call it once during startup, before serving traffic.
func (m *Manager) SetAccessNotifier(documentAccess tools.AccessNotifier) {
	m.documentAccess = documentAccess
}

// ToolSet builds the tool registry for one organization and the actor
// working in it from the manager's shared wiring. The MCP surface uses it
// to serve the same tools the assistant's sessions get, scoped the same
// way.
func (m *Manager) ToolSet(orgID string, actor activity.Actor) *tools.Set {
	return tools.New(tools.NewDeps(
		m.log,
		m.db,
		m.search,
		m.documentMan,
		m.searchQueue,
		m.runners,
		m.githubMan,
		m.webchangeClient,
		m.hookMan,
		m.variableMan,
		m.applier,
		m.realtime,
		m.tree,
		m.tags,
		m.documentAccess,
		persist.NewOffload(m.blobs, persist.SessionKey(orgID, actor.UserID.String)),
		m.bases,
		orgID,
		actor,
	))
}

// claimTurn claims the conversation key for one turn, reporting whether
// the claim succeeded. It fails while a turn of the same (org, user) runs
// on any connection.
func (m *Manager) claimTurn(key string) bool {
	m.turns.mu.Lock()
	defer m.turns.mu.Unlock()

	if _, ok := m.turns.m[key]; ok {
		return false
	}

	m.turns.m[key] = struct{}{}

	return true
}

// releaseTurn releases the conversation key a turn claimed.
func (m *Manager) releaseTurn(key string) {
	m.turns.mu.Lock()
	defer m.turns.mu.Unlock()

	delete(m.turns.m, key)
}

// Chat runs an assistant chat over the connection for the organisation
// and user. It reads messages until the connection closes: io.EOF
// returns nil, any other failure is returned. The client names the open
// document with set_active_document right after connecting.
func (m *Manager) Chat(ctx context.Context, orgID, userID string, conn protocol.SessionConn) error {
	s, err := m.newSession(ctx, orgID, userID, conn)
	if err != nil {
		return err
	}

	defer s.Close() //nolint:errcheck // Close never returns a meaningful error

	for {
		msg, err := conn.Read(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}

			return fmt.Errorf("reading client message: %w", err)
		}

		// a member removed while the chat is open must stop reading, so
		// the membership is checked again before each message.
		if err = access.AllowsRole(ctx, m.db, userID, orgID, org.RoleMember); err != nil {
			return err
		}

		s.Process(ctx, msg)
	}
}
