package assistant

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/gomodule/redigo/redis"
	mock "github.com/oxynote/oxynote/server/core/internal/_mock"
	"github.com/oxynote/oxynote/server/core/internal/apps/github"
	"github.com/oxynote/oxynote/server/core/internal/apps/webchange"
	"github.com/oxynote/oxynote/server/core/internal/assistant/persist"
	persistMock "github.com/oxynote/oxynote/server/core/internal/assistant/persist/_mock"
	protocolMock "github.com/oxynote/oxynote/server/core/internal/assistant/protocol/_mock"
	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
	toolsMock "github.com/oxynote/oxynote/server/core/internal/assistant/tools/_mock"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/memkit"
	"github.com/oxynote/oxynote/server/core/pkg/metricutil"
	"github.com/oxynote/oxynote/server/core/pkg/redkit"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.IgnoreBleveWorkers())
}

// stubSearchQueue satisfies the tools' SearchQueue. Its methods are never
// called.
type stubSearchQueue struct {
	tools.SearchQueue
}

// stubHookManager satisfies the tools' HookManager. Its methods are never
// called.
type stubHookManager struct {
	tools.HookManager
}

// stubVariableManager satisfies the tools' VariableManager. Its methods are
// never called.
type stubVariableManager struct {
	tools.VariableManager
}

// stubChatModel answers with the given messages in order, repeating the
// last one, so a test never hangs the agent loop. Every answer is a
// fresh copy, because the agent stamps an id on each one it receives.
func stubChatModel(responses ...*schema.Message) *mock.ChatModel {
	var (
		mu  sync.Mutex
		idx int
	)

	next := func() *schema.Message {
		mu.Lock()
		defer mu.Unlock()

		if len(responses) == 0 {
			return schema.AssistantMessage("done", nil)
		}

		if idx > len(responses)-1 {
			idx = len(responses) - 1
		}

		res := *responses[idx]
		idx++

		return &res
	}

	cm := &mock.ChatModel{
		GenerateFunc: func(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
			return next(), nil
		},
		StreamFunc: func(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
			return schema.StreamReaderFromArray([]*schema.Message{next()}), nil
		},
	}

	// the agent binds its tools before the first call, and the stub
	// default would hand it a nil model to run with.
	cm.WithToolsFunc = func(_ []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
		return cm, nil
	}

	return cm
}

// stores are the mocked stores a test manager persists through, kept
// reachable so a test can decide what a session reads back or assert on
// what it wrote. The manager only ever sees them through persist, which
// keeps them to itself.
type stores struct {
	history  *persistMock.HistoryStore
	blobs    *persistMock.BlobStore
	pendings *persistMock.PendingStore
}

// storeCalls are the calls a test expects each store method to receive.
// A session reads the history and the pending record once as it starts,
// so those count too.
type storeCalls struct {
	HistoryGet    int
	HistorySet    int
	HistoryDelete int
	BlobGet       int
	BlobSet       int
	BlobDelete    int
	PendingGet    int
	PendingSet    int
	PendingDelete int
}

// assertCalls checks how many calls each store method received.
func (st *stores) assertCalls(t *testing.T, exp storeCalls) {
	t.Helper()

	assert.Len(t, st.history.GetCalls(), exp.HistoryGet, "history.Get")
	assert.Len(t, st.history.SetCalls(), exp.HistorySet, "history.Set")
	assert.Len(t, st.history.DeleteCalls(), exp.HistoryDelete, "history.Delete")
	assert.Len(t, st.blobs.GetCalls(), exp.BlobGet, "blobs.Get")
	assert.Len(t, st.blobs.SetCalls(), exp.BlobSet, "blobs.Set")
	assert.Len(t, st.blobs.DeleteCalls(), exp.BlobDelete, "blobs.Delete")
	assert.Len(t, st.pendings.GetCalls(), exp.PendingGet, "pendings.Get")
	assert.Len(t, st.pendings.SetCalls(), exp.PendingSet, "pendings.Set")
	assert.Len(t, st.pendings.DeleteCalls(), exp.PendingDelete, "pendings.Delete")
}

// testManagerStores builds a Manager alongside the stores it persists
// through, for tests that drive or assert on what was stored. The stores
// are in-memory rather than don't-care, because a turn that pauses has to
// read back the checkpoint and confirmation it just wrote.
func testManagerStores() (*Manager, *stores) {
	var (
		mu       sync.Mutex
		blobs    = map[string][]byte{}
		confirms = map[string]persist.PendingConfirm{}
	)

	st := &stores{
		history: &persistMock.HistoryStore{},
		blobs: &persistMock.BlobStore{
			GetFunc: func(_ context.Context, key string) ([]byte, error) {
				mu.Lock()
				defer mu.Unlock()

				value, ok := blobs[key]
				if !ok {
					return nil, errutil.ErrNotFound
				}

				return value, nil
			},
			SetFunc: func(_ context.Context, key string, value []byte) error {
				mu.Lock()
				defer mu.Unlock()

				blobs[key] = value

				return nil
			},
			DeleteFunc: func(_ context.Context, key string) error {
				mu.Lock()
				defer mu.Unlock()

				delete(blobs, key)

				return nil
			},
		},
		pendings: &persistMock.PendingStore{
			GetFunc: func(_ context.Context, key string) (*persist.PendingConfirm, error) {
				mu.Lock()
				defer mu.Unlock()

				value, ok := confirms[key]
				if !ok {
					return nil, errutil.ErrNotFound
				}

				return &value, nil
			},
			SetFunc: func(_ context.Context, key string, value persist.PendingConfirm) error {
				mu.Lock()
				defer mu.Unlock()

				confirms[key] = value

				return nil
			},
			DeleteFunc: func(_ context.Context, key string) error {
				mu.Lock()
				defer mu.Unlock()

				delete(confirms, key)

				return nil
			},
		},
	}

	log := slog.New(slog.DiscardHandler)

	m := &Manager{
		log:         log,
		db:          &toolsMock.DB{},
		search:      &toolsMock.Searcher{},
		searchQueue: &stubSearchQueue{},
		applier:     &toolsMock.EditApplier{},
		history:     persist.NewHistory(log, st.history),
		checkpoints: persist.NewCheckpoints(log, st.blobs),
		pendings:    persist.NewPendings(log, st.pendings),
		offload:     persist.NewOffload(st.blobs),
		bases:       memkit.NewValueStore[document.RootBlock](time.Hour),
		metrics:     newMetrics(metricutil.NewFactory("test", prometheus.NewRegistry()), "claude"),
		model:       stubChatModel(),
		summary:     stubChatModel(),
	}

	m.turns.m = make(map[string]struct{})

	return m, st
}

func Test_Manager_Configured(t *testing.T) {
	t.Parallel()

	m, _ := testManagerStores()
	assert.True(t, m.Configured())
	assert.False(t, (&Manager{}).Configured())
}

func Test_NewManager(t *testing.T) {
	cc := map[string]struct {
		Pool   *redis.Pool
		Blobs  any
		Values any
	}{
		"Without a pool the conversation is kept in memory": {
			Blobs:  &memkit.BytesStore{},
			Values: &memkit.ValueStore[[]*schema.Message]{},
		},
		"With a pool the conversation is kept in redis": {
			Pool:   &redis.Pool{},
			Blobs:  &redkit.BytesStore{},
			Values: &redkit.ValueStore[[]*schema.Message]{},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			fc := metricutil.NewFactory("test", prometheus.NewRegistry())
			gh := &github.Manager{}
			wc := &webchange.Client{}
			hm := &stubHookManager{}
			vm := &stubVariableManager{}
			m := NewManager(slog.New(slog.DiscardHandler), nil, c.Pool, nil, nil, fc, nil, nil, &stubSearchQueue{}, nil, gh, wc, hm, vm, "claude", true)

			require.NotNil(t, m)
			assert.NotNil(t, m.log)
			assert.NotNil(t, m.history)
			assert.NotNil(t, m.checkpoints)
			assert.NotNil(t, m.pendings)
			assert.NotNil(t, m.offload)
			assert.NotNil(t, m.metrics)
			assert.NotNil(t, m.turns.m)
			assert.Same(t, gh, m.githubMan)
			assert.Same(t, wc, m.webchangeClient)
			assert.Same(t, hm, m.hookMan)
			assert.Same(t, vm, m.variableMan)
			assert.True(t, m.loadToolsOnRequest)
			assert.Nil(t, m.tree)
			assert.Nil(t, m.tags)

			// the checkpoint and the offloaded results share one byte
			// store, so three stores back the four persist types, and
			// the bases add a fourth. The shared byte store is swept
			// once.
			require.Len(t, m.stores, 4)
			assert.IsType(t, c.Blobs, m.stores[0])
			assert.IsType(t, c.Values, m.stores[1])
			assert.IsType(t, &memkit.ValueStore[document.RootBlock]{}, m.stores[3])
			assert.Same(t, m.stores[3], m.bases)

			// an unset summarization model falls back to the chat
			// model, so summarization costs nothing to configure.
			assert.Equal(t, m.model, m.summary)
		})
	}
}

func Test_Manager_Start(t *testing.T) {
	t.Parallel()

	var started sync.WaitGroup

	started.Add(3)

	newStore := func() *persistMock.BlobStore {
		return &persistMock.BlobStore{
			StartFunc: func(ctx context.Context) {
				started.Done()

				<-ctx.Done()
			},
		}
	}

	stores := []*persistMock.BlobStore{newStore(), newStore(), newStore()}

	m := &Manager{
		stores: []persist.Starter{stores[0], stores[1], stores[2]},
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan struct{})

	go func() {
		defer close(done)

		m.Start(ctx)
	}()

	started.Wait()

	// every store runs until the manager's context is cancelled, and
	// the manager blocks for as long as they do.
	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("manager did not stop")
	}

	for _, s := range stores {
		assert.Len(t, s.StartCalls(), 1)
	}
}

func Test_Manager_SetTreeNotifier(t *testing.T) {
	t.Parallel()

	m, _ := testManagerStores()
	require.Nil(t, m.tree)

	m.SetTreeNotifier(nil)
	assert.Nil(t, m.tree)
}

func Test_Manager_SetTagNotifier(t *testing.T) {
	t.Parallel()

	m, _ := testManagerStores()
	require.Nil(t, m.tags)

	m.SetTagNotifier(nil)
	assert.Nil(t, m.tags)
}

func Test_Manager_SetMaintainersNotifier(t *testing.T) {
	t.Parallel()

	m, _ := testManagerStores()
	require.Nil(t, m.maintainers)

	m.SetMaintainersNotifier(nil)
	assert.Nil(t, m.maintainers)
}

func Test_Manager_ToolSet(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Role       org.Role
		Tools      int
		WriteNames []string
	}{
		// the full registry: ten document tools, five tag tools, eight
		// variable tools, four hook tools, six data-source tools and the
		// offloaded-result reader.
		"Editor set": {
			Role:  org.RoleEditor,
			Tools: 34,
			WriteNames: []string{
				"create_document",
				"delete_document",
				"update_document",
				"insert_blocks",
				"replace_blocks",
				"delete_block",
				"move_block",
				"create_tag",
				"update_tag",
				"delete_tag",
				"set_tag_assignment",
				"create_variable_group",
				"update_variable_group",
				"delete_variable_group",
				"create_variable",
				"update_variable",
				"delete_variable",
				"set_variable_value",
				"create_hook",
				"update_hook",
				"delete_hook",
			},
		},
		// the twelve reads, the offloaded-result reader and the one write
		// a viewer may make, to their own variable values.
		"Viewer set": {
			Role:       org.RoleViewer,
			Tools:      14,
			WriteNames: []string{"set_variable_value"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			m, _ := testManagerStores()

			s := m.ToolSet("org1", activity.AssistantActor("user1"), c.Role)
			require.NotNil(t, s)

			assert.Len(t, s.Tools(), c.Tools)
			assert.Equal(t, c.WriteNames, s.WriteNames())
		})
	}
}

func Test_Manager_claimTurn(t *testing.T) {
	t.Parallel()

	// held until released, and per key: another conversation's turns
	// are not serialized with this one's.
	cc := map[string]struct {
		Held   []string
		Key    string
		Result bool
	}{
		"Free key is claimed": {
			Key:    "k1",
			Result: true,
		},
		"Held key is refused": {
			Held: []string{"k1"},
			Key:  "k1",
		},
		"Claim is per key": {
			Held:   []string{"k1"},
			Key:    "k2",
			Result: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			m, _ := testManagerStores()

			for _, key := range c.Held {
				require.True(t, m.claimTurn(key))
			}

			assert.Equal(t, c.Result, m.claimTurn(c.Key))
		})
	}
}

func Test_Manager_releaseTurn(t *testing.T) {
	t.Parallel()

	m, _ := testManagerStores()

	require.True(t, m.claimTurn("k1"))
	m.releaseTurn("k1")

	assert.True(t, m.claimTurn("k1"))
}

func Test_Manager_Chat(t *testing.T) {
	t.Parallel()

	// oneMessage answers one message, then the client's close.
	oneMessage := func() *protocolMock.SessionConn {
		var sent bool

		return &protocolMock.SessionConn{
			ReadFunc: func(_ context.Context) ([]byte, error) {
				if sent {
					return nil, io.EOF
				}

				sent = true

				return []byte(`{"type":"nonsense"}`), nil
			},
		}
	}

	cc := map[string]struct {
		OmitSummary bool
		NotMember   bool
		MemberErr   error
		Conn        *protocolMock.SessionConn
		Reads       int
		MemberCalls int
		Writes      int
		Stores      storeCalls
		Err         error
	}{
		"Error returned by newSession": {
			// without a summary model the agent cannot be built, so the
			// chat ends before it reads or restores anything.
			OmitSummary: true,
			Conn:        &protocolMock.SessionConn{},
			Err:         assert.AnError,
		},
		"Messages are dispatched until the client closes": {
			Conn: func() *protocolMock.SessionConn {
				var sent bool

				return &protocolMock.SessionConn{
					ReadFunc: func(_ context.Context) ([]byte, error) {
						if sent {
							return nil, io.EOF
						}

						sent = true

						return []byte(`{"type":"nonsense"}`), nil
					},
				}
			}(),
			Reads:       2,
			MemberCalls: 1,
			Writes:      1,
			Stores:      storeCalls{HistoryGet: 1, PendingGet: 1},
		},
		"Clean client close ends the chat": {
			Conn: &protocolMock.SessionConn{
				ReadFunc: func(_ context.Context) ([]byte, error) {
					return nil, io.EOF
				},
			},
			Reads:  1,
			Stores: storeCalls{HistoryGet: 1, PendingGet: 1},
		},
		"User removed while the chat is open": {
			NotMember:   true,
			Conn:        oneMessage(),
			Reads:       1,
			MemberCalls: 1,
			Stores:      storeCalls{HistoryGet: 1, PendingGet: 1},
			Err:         org.ErrForbidden,
		},
		"Error returned by DB.CheckOrganizationMember": {
			MemberErr:   assert.AnError,
			Conn:        oneMessage(),
			Reads:       1,
			MemberCalls: 1,
			Stores:      storeCalls{HistoryGet: 1, PendingGet: 1},
			Err:         assert.AnError,
		},
		"Error returned by conn.Read": {
			Conn: &protocolMock.SessionConn{
				ReadFunc: func(_ context.Context) ([]byte, error) {
					return nil, assert.AnError
				},
			},
			Reads:  1,
			Stores: storeCalls{HistoryGet: 1, PendingGet: 1},
			Err:    assert.AnError,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			cm := stubChatModel()

			m, st := testManagerStores()
			m.model = cm

			if c.OmitSummary {
				m.summary = nil
			}

			db := &toolsMock.DB{
				CheckOrganizationMemberFunc: func(context.Context, string, string) (bool, error) {
					return !c.NotMember, c.MemberErr
				},
			}
			m.db = db

			err := m.Chat(t.Context(), "org", "user", org.RoleEditor, c.Conn)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.Conn.ReadCalls(), c.Reads)
			assert.Len(t, db.CheckOrganizationMemberCalls(), c.MemberCalls)
			assert.Len(t, c.Conn.WriteJSONCalls(), c.Writes)
			assert.Empty(t, cm.StreamCalls())
			st.assertCalls(t, c.Stores)
		})
	}
}
