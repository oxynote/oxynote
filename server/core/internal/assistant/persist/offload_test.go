package persist

import (
	"context"
	"errors"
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
	key := SessionKey("org", "user")

	o := NewOffload(store, key)
	require.NotNil(t, o)
	assert.Same(t, store, o.store)
	assert.Equal(t, key, o.sessionKey)
}

func Test_Offload_offloadKey(t *testing.T) {
	t.Parallel()

	o := NewOffload(&BlobStoreMock{}, SessionKey("org", "user"))

	cc := map[string]struct {
		Inp    string
		Result string
	}{
		"Plain path": {
			Inp:    "trunc/abc",
			Result: "assistant:offload:assistant:session:org:user:trunc/abc",
		},
		"Leading slash trimmed": {
			Inp:    "/trunc/abc",
			Result: "assistant:offload:assistant:session:org:user:trunc/abc",
		},
		"Empty path": {
			Inp:    "",
			Result: "assistant:offload:assistant:session:org:user:",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, o.offloadKey(c.Inp))
		})
	}
}

func Test_Offload_Write(t *testing.T) {
	t.Parallel()

	sessionKey := SessionKey("org", "user")

	cc := map[string]struct {
		Store *BlobStoreMock
		Req   *filesystem.WriteRequest
		Calls int
		Err   error
	}{
		"Stored": {
			Store: &BlobStoreMock{},
			Req:   &filesystem.WriteRequest{FilePath: "trunc/1", Content: "payload"},
			Calls: 1,
		},
		"Error returned by store.Set": {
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

			err := NewOffload(c.Store, sessionKey).Write(t.Context(), c.Req)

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

	sessionKey := SessionKey("org", "user")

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

		require.NoError(t, NewOffload(store, sessionKey).Write(t.Context(), &filesystem.WriteRequest{
			FilePath: "/trunc/1",
			Content:  "payload",
		}))

		return store
	}

	cc := map[string]struct {
		SessionKey string
		Store      *BlobStoreMock
		Calls      int
		Result     string
		Err        error
	}{
		"Stored output is returned": {
			SessionKey: sessionKey,
			Store:      newSeededStore(t),
			Calls:      1,
			Result:     "payload",
		},
		"Different user in same organisation cannot read output": {
			SessionKey: SessionKey("org", "other-user"),
			Store:      newSeededStore(t),
			Calls:      1,
			Err:        errors.New(`no stored output at "trunc/1"; it has expired, so re-run the tool`),
		},
		"Same user in different organisation cannot read output": {
			SessionKey: SessionKey("other-org", "user"),
			Store:      newSeededStore(t),
			Calls:      1,
			Err:        errors.New(`no stored output at "trunc/1"; it has expired, so re-run the tool`),
		},
		"Expired output tells the model to re-run the tool": {
			SessionKey: sessionKey,
			Store: &BlobStoreMock{
				GetFunc: func(_ context.Context, _ string) ([]byte, error) {
					return nil, errutil.ErrNotFound
				},
			},
			Calls: 1,
			Err:   errors.New(`no stored output at "trunc/1"; it has expired, so re-run the tool`),
		},
		"Error returned by store.Get": {
			SessionKey: sessionKey,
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

			res, err := NewOffload(c.Store, c.SessionKey).Read(t.Context(), "trunc/1")
			assert.Len(t, c.Store.GetCalls(), c.Calls)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}
