package persist

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_NewOffload(t *testing.T) {
	t.Parallel()

	store := &BlobStoreMock{}

	o := NewOffload(store)
	require.NotNil(t, o)
	assert.Same(t, store, o.store)
}

func Test_offloadKey(t *testing.T) {
	t.Parallel()

	sessionCtx := WithSessionKey(t.Context(), SessionKey("org", "user"))

	cc := map[string]struct {
		Ctx    context.Context
		Inp    string
		Result string
		Err    error
	}{
		"Plain path": {
			Ctx:    sessionCtx,
			Inp:    "trunc/abc",
			Result: "assistant:offload:assistant:session:org:user:trunc/abc",
		},
		"Leading slash trimmed": {
			Ctx:    sessionCtx,
			Inp:    "/trunc/abc",
			Result: "assistant:offload:assistant:session:org:user:trunc/abc",
		},
		"Empty path": {
			Ctx:    sessionCtx,
			Inp:    "",
			Result: "assistant:offload:assistant:session:org:user:",
		},
		"Missing session key": {
			Ctx: t.Context(),
			Inp: "trunc/abc",
			Err: ErrMissingSessionKey,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			got, err := offloadKey(c.Ctx, c.Inp)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, got)
		})
	}
}

func Test_Offload_Write(t *testing.T) {
	t.Parallel()

	sessionCtx := WithSessionKey(t.Context(), SessionKey("org", "user"))

	cc := map[string]struct {
		Ctx   context.Context
		Store *BlobStoreMock
		Req   *filesystem.WriteRequest
		Calls int
		Err   error
	}{
		"Stored": {
			Ctx:   sessionCtx,
			Store: &BlobStoreMock{},
			Req:   &filesystem.WriteRequest{FilePath: "trunc/1", Content: "payload"},
			Calls: 1,
		},
		"Missing session key": {
			Ctx:   t.Context(),
			Store: &BlobStoreMock{},
			Req:   &filesystem.WriteRequest{FilePath: "trunc/1", Content: "payload"},
			Err:   fmt.Errorf("offloading tool result: %w", ErrMissingSessionKey),
		},
		"Error returned by store.Set": {
			Ctx: sessionCtx,
			Store: &BlobStoreMock{
				SetFunc: func(_ context.Context, _ string, _ []byte) error {
					return assert.AnError
				},
			},
			Req:   &filesystem.WriteRequest{FilePath: "trunc/1", Content: "payload"},
			Calls: 1,
			Err:   assert.AnError,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := NewOffload(c.Store).Write(c.Ctx, c.Req)

			require.Len(t, c.Store.SetCalls(), c.Calls)

			if c.Calls > 0 {
				assert.Equal(t, "assistant:offload:assistant:session:org:user:trunc/1", c.Store.SetCalls()[0].Key)
			}

			testutil.AssertEqualError(t, c.Err, err)
		})
	}
}

func Test_Offload_Read(t *testing.T) {
	t.Parallel()

	sessionCtx := WithSessionKey(t.Context(), SessionKey("org", "user"))

	newSeededStore := func(t *testing.T) *BlobStoreMock {
		t.Helper()

		var (
			mu   sync.Mutex
			data = map[string][]byte{}
		)

		store := &BlobStoreMock{
			SetFunc: func(_ context.Context, key string, value []byte) error {
				mu.Lock()
				defer mu.Unlock()

				data[key] = append([]byte(nil), value...)

				return nil
			},
			GetFunc: func(_ context.Context, key string) ([]byte, error) {
				mu.Lock()
				defer mu.Unlock()

				val, ok := data[key]
				if !ok {
					return nil, errutil.ErrNotFound
				}

				return val, nil
			},
		}

		require.NoError(t, NewOffload(store).Write(sessionCtx, &filesystem.WriteRequest{
			FilePath: "/trunc/1",
			Content:  "payload",
		}))

		return store
	}

	cc := map[string]struct {
		Ctx    context.Context
		Store  *BlobStoreMock
		Calls  int
		Result string
		Err    error
	}{
		"Stored output is returned": {
			Ctx:    sessionCtx,
			Store:  newSeededStore(t),
			Calls:  1,
			Result: "payload",
		},
		"Different user in same organisation cannot read output": {
			Ctx:   WithSessionKey(t.Context(), SessionKey("org", "other-user")),
			Store: newSeededStore(t),
			Calls: 1,
			Err:   errors.New(`no stored output at "trunc/1"; it has expired, so re-run the tool`),
		},
		"Same user in different organisation cannot read output": {
			Ctx:   WithSessionKey(t.Context(), SessionKey("other-org", "user")),
			Store: newSeededStore(t),
			Calls: 1,
			Err:   errors.New(`no stored output at "trunc/1"; it has expired, so re-run the tool`),
		},
		"Missing session key": {
			Ctx:   t.Context(),
			Store: &BlobStoreMock{},
			Err:   fmt.Errorf("reading offloaded tool result: %w", ErrMissingSessionKey),
		},
		"Expired output tells the model to re-run the tool": {
			Ctx: sessionCtx,
			Store: &BlobStoreMock{
				GetFunc: func(_ context.Context, _ string) ([]byte, error) {
					return nil, errutil.ErrNotFound
				},
			},
			Calls: 1,
			Err:   errors.New(`no stored output at "trunc/1"; it has expired, so re-run the tool`),
		},
		"Error returned by store.Get": {
			Ctx: sessionCtx,
			Store: &BlobStoreMock{
				GetFunc: func(_ context.Context, _ string) ([]byte, error) {
					return nil, assert.AnError
				},
			},
			Calls: 1,
			Err:   assert.AnError,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewOffload(c.Store).Read(c.Ctx, "trunc/1")
			assert.Len(t, c.Store.GetCalls(), c.Calls)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Offload_ConversationIsolation(t *testing.T) {
	t.Parallel()

	var (
		mu   sync.Mutex
		data = map[string][]byte{}
	)

	store := &BlobStoreMock{
		SetFunc: func(_ context.Context, key string, value []byte) error {
			mu.Lock()
			defer mu.Unlock()

			data[key] = append([]byte(nil), value...)

			return nil
		},
		GetFunc: func(_ context.Context, key string) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()

			val, ok := data[key]
			if !ok {
				return nil, errutil.ErrNotFound
			}

			return val, nil
		},
	}

	o := NewOffload(store)
	ctxA := WithSessionKey(t.Context(), SessionKey("org-a", "user-a"))
	ctxB := WithSessionKey(t.Context(), SessionKey("org-b", "user-b"))

	require.NoError(t, o.Write(ctxA, &filesystem.WriteRequest{
		FilePath: "/tmp/trunc/call-1",
		Content:  "secret-payload",
	}))

	gotA, err := o.Read(ctxA, "/tmp/trunc/call-1")
	require.NoError(t, err)
	assert.Equal(t, "secret-payload", gotA)

	_, err = o.Read(ctxB, "/tmp/trunc/call-1")
	testutil.AssertEqualError(
		t,
		errors.New(`no stored output at "/tmp/trunc/call-1"; it has expired, so re-run the tool`),
		err,
	)
}
