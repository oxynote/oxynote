package vlogsdemo

import (
	"cmp"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/oxynote/oxynote/datagen/internal/demologs"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// fakeStore stands in for a VictoriaLogs server.
type fakeStore struct {
	// queryBody is the answer to a query.
	queryBody string

	// queryStatus is the status of a query, 200 when zero.
	queryStatus int

	// ingestStatus is the status of an ingest, 200 when zero.
	ingestStatus int

	// err fails every request before the store answers it.
	err error

	// readErr fails the read of every answer's body.
	readErr error

	// onTick runs after each ingest the size of a tick, with how many
	// there were so far.
	onTick func(ticks int)

	mu       sync.Mutex
	requests int
	ticks    int
	lines    []string
}

// respond answers a query or records the ingested lines.
func (f *fakeStore) respond(r *http.Request) (*http.Response, error) {
	if f.err != nil {
		return nil, f.err
	}

	body, _ := io.ReadAll(r.Body) //nolint:errcheck // a short body fails the test's assertions

	if r.URL.Path == _queryPath {
		return f.response(f.queryStatus, f.queryBody), nil
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.requests++
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	f.lines = append(f.lines, lines...)

	if len(lines) <= demologs.MaxTickLogs {
		f.ticks++

		if f.onTick != nil {
			f.onTick(f.ticks)
		}
	}

	return f.response(f.ingestStatus, ""), nil
}

// response returns an answer with the status, 200 when zero, and the body.
func (f *fakeStore) response(status int, body string) *http.Response {
	var r io.Reader = strings.NewReader(body)
	if f.readErr != nil {
		r = iotest.ErrReader(f.readErr)
	}

	return &http.Response{
		StatusCode: cmp.Or(status, http.StatusOK),
		Body:       io.NopCloser(r),
	}
}

// ingested returns the number of ingest requests and lines so far.
func (f *fakeStore) ingested() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.requests, len(f.lines)
}

// prepGenerator points a generator at the fake store.
func prepGenerator(t *testing.T, store *fakeStore) *Generator {
	t.Helper()

	client, mt := testutil.MockHTTP()
	mt.RegisterNoResponder(store.respond)

	g := NewGenerator(slog.New(slog.DiscardHandler), "http://victorialogs:9428/")
	g.httpClient = client
	g.readyDelay = time.Millisecond

	return g
}

func Test_NewGenerator(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.DiscardHandler)

	g := NewGenerator(log, "http://victorialogs:9428/")
	require.NotNil(t, g)

	assert.Equal(t, log, g.log)
	assert.Equal(t, "http://victorialogs:9428", g.url)
	assert.Equal(t, _requestTimeout, g.httpClient.Timeout)
	assert.NotNil(t, g.logs)
	assert.Equal(t, _tickInterval, g.interval)
	assert.Equal(t, _backfillDays, g.backfillDays)
	assert.Equal(t, _readyDelay, g.readyDelay)
}

func Test_Generator_Run(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Store    *fakeStore
		Err      error
		Backfill bool
	}{
		"Error returned by awaitStore": {
			Store: &fakeStore{queryStatus: http.StatusInternalServerError},
			Err:   assert.AnError,
		},
		"Failed backfill keeps the run going": {
			Store: &fakeStore{ingestStatus: http.StatusBadRequest},
		},
		"Successful run on an empty store": {
			Store:    &fakeStore{},
			Backfill: true,
		},
		"Successful run on a populated store": {
			Store: &fakeStore{queryBody: `{"_msg":"x"}`},
		},
		"Failed tick keeps the run going": {
			Store: &fakeStore{queryBody: `{"_msg":"x"}`, ingestStatus: http.StatusBadRequest},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			store := c.Store
			g := prepGenerator(t, store)
			g.interval = time.Millisecond
			g.backfillDays = 1

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			store.onTick = func(ticks int) {
				if ticks > 1 {
					cancel()
				}
			}

			err := g.Run(ctx)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			_, lines := store.ingested()
			if c.Backfill {
				assert.GreaterOrEqual(t, lines, 24*60)
			}
		})
	}
}

func Test_Generator_awaitStore(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Store    *fakeStore
		Canceled bool
		Result   bool
		Err      error
	}{
		"Store never answers": {
			Store: &fakeStore{queryStatus: http.StatusServiceUnavailable},
			Err:   assert.AnError,
		},
		"Context cancelled": {
			Store:    &fakeStore{queryStatus: http.StatusServiceUnavailable},
			Canceled: true,
			Err:      assert.AnError,
		},
		"Store answers": {Store: &fakeStore{}, Result: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.Canceled {
				cancel()
			}

			res, err := prepGenerator(t, c.Store).awaitStore(ctx)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Generator_retry(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		FailFor  int
		Canceled bool
		Calls    int
		Err      error
	}{
		"Attempts run out": {
			FailFor: _readyAttempts,
			Calls:   _readyAttempts,
			Err:     assert.AnError,
		},
		"Context cancelled": {
			FailFor:  _readyAttempts,
			Canceled: true,
			Calls:    1,
			Err:      assert.AnError,
		},
		"Succeeds after a failure": {FailFor: 1, Calls: 2},
		"Succeeds at once":         {Calls: 1},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.Canceled {
				cancel()
			}

			calls := 0

			err := prepGenerator(t, &fakeStore{}).retry(ctx, func() error {
				calls++

				if calls <= c.FailFor {
					return assert.AnError
				}

				return nil
			})
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Calls, calls)
		})
	}
}

func Test_Generator_isEmpty(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Store  *fakeStore
		Result bool
		Err    error
	}{
		"Error returned by post": {
			Store: &fakeStore{queryStatus: http.StatusBadRequest},
			Err:   assert.AnError,
		},
		"Empty store":     {Store: &fakeStore{queryBody: "\n"}, Result: true},
		"Populated store": {Store: &fakeStore{queryBody: `{"_msg":"x"}`}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := prepGenerator(t, c.Store).isEmpty(t.Context())
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Generator_backfill(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Store *fakeStore
		Err   error
	}{
		"Error returned by ingest": {
			Store: &fakeStore{ingestStatus: http.StatusBadRequest},
			Err:   assert.AnError,
		},
		"Successful backfill": {Store: &fakeStore{}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			g := prepGenerator(t, c.Store)
			g.backfillDays = 2

			err := g.backfill(t.Context(), time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			requests, lines := c.Store.ingested()
			assert.Greater(t, requests, 1)
			assert.GreaterOrEqual(t, lines, 2*24*60)
			assert.LessOrEqual(t, lines, 2*24*60*demologs.MaxTickLogs)
		})
	}
}

func Test_Generator_newTick(t *testing.T) {
	t.Parallel()

	var (
		g    = NewGenerator(slog.New(slog.DiscardHandler), "http://x")
		now  = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		span = time.Minute
	)

	for range 100 {
		entries := g.newTick(now, span)
		require.NotEmpty(t, entries)
		require.LessOrEqual(t, len(entries), demologs.MaxTickLogs)

		for _, e := range entries {
			at, err := time.Parse(time.RFC3339Nano, e.Time)
			require.NoError(t, err)
			assert.False(t, at.After(now))
			assert.True(t, at.After(now.Add(-span)))
			assert.True(t, strings.HasPrefix(e.Host, e.Service+"-"))
			assert.NotEmpty(t, e.Message)
			assert.NotEmpty(t, e.Env)
			assert.NotEmpty(t, e.Level)
		}
	}
}

func Test_Generator_ingest(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Store *fakeStore
		Err   error
	}{
		"Error returned by post": {
			Store: &fakeStore{ingestStatus: http.StatusBadRequest},
			Err:   assert.AnError,
		},
		"Successful ingest": {Store: &fakeStore{ingestStatus: http.StatusNoContent}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := prepGenerator(t, c.Store).ingest(t.Context(), []entry{
				{Time: "2026-01-01T00:00:00Z", Message: "<a>", Service: "api"},
				{Time: "2026-01-01T00:00:01Z", Message: "b", Service: "api"},
			})
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			require.Len(t, c.Store.lines, 2)
			assert.Contains(t, c.Store.lines[0], `"_msg":"<a>"`)
		})
	}
}

func Test_Generator_post(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		URL    string
		Store  *fakeStore
		Result string
		Err    error
	}{
		"Error returned by http.NewRequestWithContext": {
			URL:   "http://bad host",
			Store: &fakeStore{},
			Err:   assert.AnError,
		},
		"Error returned by httpClient.Do": {
			Store: &fakeStore{err: assert.AnError},
			Err:   assert.AnError,
		},
		"Error returned by io.ReadAll": {
			Store: &fakeStore{readErr: assert.AnError},
			Err:   assert.AnError,
		},
		"Unexpected status": {
			Store: &fakeStore{queryStatus: http.StatusBadGateway},
			Err:   assert.AnError,
		},
		"Successful request": {
			Store:  &fakeStore{queryBody: "ok"},
			Result: "ok",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			g := prepGenerator(t, c.Store)
			if c.URL != "" {
				g.url = c.URL
			}

			res, err := g.post(t.Context(), _queryPath, "text/plain", strings.NewReader("x"))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, string(res))
		})
	}
}
