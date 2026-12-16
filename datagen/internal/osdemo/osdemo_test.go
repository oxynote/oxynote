package osdemo

import (
	"cmp"
	"context"
	"encoding/json"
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

// fakeStore stands in for an OpenSearch server.
type fakeStore struct {
	// countStatus is the status of a count, 200 when zero.
	countStatus int

	// countBody is the answer to a count, an empty index when empty.
	countBody string

	// createStatus is the status of an index creation, 200 when zero.
	createStatus int

	// bulkStatus is the status of a bulk request, 200 when zero.
	bulkStatus int

	// bulkBody is the answer to a bulk request, a success when empty.
	bulkBody string

	// err fails every request before the store answers it.
	err error

	// readErr fails the read of every answer's body.
	readErr error

	// onTick runs after each bulk request the size of a tick, with how
	// many there were so far.
	onTick func(ticks int)

	mu       sync.Mutex
	created  []string
	requests int
	ticks    int
	logs     []string
}

// respond answers a count or an index creation, or records the logs of a
// bulk request.
func (f *fakeStore) respond(r *http.Request) (*http.Response, error) {
	if f.err != nil {
		return nil, f.err
	}

	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body) //nolint:errcheck // a short body fails the test's assertions
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	switch r.URL.Path {
	case _countPath:
		return f.response(f.countStatus, cmp.Or(f.countBody, `{"count":0}`)), nil
	case _indexPath:
		f.created = append(f.created, r.Header.Get("Content-Type")+" "+string(body))

		return f.response(f.createStatus, `{"acknowledged":true}`), nil
	}

	f.requests++
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")

	for i := 1; i < len(lines); i += 2 {
		f.logs = append(f.logs, lines[i])
	}

	if len(lines) <= 2*demologs.MaxTickLogs {
		f.ticks++

		if f.onTick != nil {
			f.onTick(f.ticks)
		}
	}

	return f.response(f.bulkStatus, cmp.Or(f.bulkBody, `{"errors":false}`)), nil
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

// ingested returns the number of bulk requests and logs so far.
func (f *fakeStore) ingested() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.requests, len(f.logs)
}

// prepGenerator points a generator at the fake store.
func prepGenerator(t *testing.T, store *fakeStore) *Generator {
	t.Helper()

	client, mt := testutil.MockHTTP()
	mt.RegisterNoResponder(store.respond)

	g := NewGenerator(slog.New(slog.DiscardHandler), "http://opensearch:9200/")
	g.httpClient = client
	g.readyDelay = time.Millisecond

	return g
}

func Test_NewGenerator(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.DiscardHandler)

	g := NewGenerator(log, "http://opensearch:9200/")
	require.NotNil(t, g)

	assert.Equal(t, log, g.log)
	assert.Equal(t, "http://opensearch:9200", g.url)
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
			Store: &fakeStore{countStatus: http.StatusInternalServerError},
			Err:   assert.AnError,
		},
		"Failed backfill keeps the run going": {
			Store: &fakeStore{bulkStatus: http.StatusBadRequest},
		},
		"Successful run on an empty index": {
			Store:    &fakeStore{},
			Backfill: true,
		},
		"Successful run on a populated index": {
			Store: &fakeStore{countBody: `{"count":5}`},
		},
		"Failed tick keeps the run going": {
			Store: &fakeStore{countBody: `{"count":5}`, bulkStatus: http.StatusBadRequest},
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

			_, logs := store.ingested()
			if c.Backfill {
				assert.GreaterOrEqual(t, logs, 24*60)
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
			Store: &fakeStore{countStatus: http.StatusServiceUnavailable},
			Err:   assert.AnError,
		},
		"Context cancelled": {
			Store:    &fakeStore{countStatus: http.StatusServiceUnavailable},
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
		Store   *fakeStore
		Created bool
		Result  bool
		Err     error
	}{
		"Error returned by send": {
			Store: &fakeStore{countStatus: http.StatusBadRequest},
			Err:   assert.AnError,
		},
		"Error returned by the index creation": {
			Store:   &fakeStore{countStatus: http.StatusNotFound, createStatus: http.StatusBadRequest},
			Created: true,
			Err:     assert.AnError,
		},
		"Error returned by json.Unmarshal": {
			Store: &fakeStore{countBody: "x"},
			Err:   assert.AnError,
		},
		"Missing index": {
			Store:   &fakeStore{countStatus: http.StatusNotFound},
			Created: true,
			Result:  true,
		},
		"Empty index":     {Store: &fakeStore{}, Result: true},
		"Populated index": {Store: &fakeStore{countBody: `{"count":5}`}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := prepGenerator(t, c.Store).isEmpty(t.Context())
			testutil.AssertEqualError(t, c.Err, err)

			if c.Created {
				assert.Equal(t, []string{_jsonContentType + " " + _mapping}, c.Store.created)
			} else {
				assert.Empty(t, c.Store.created)
			}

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
			Store: &fakeStore{bulkStatus: http.StatusBadRequest},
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

			requests, logs := c.Store.ingested()
			assert.Greater(t, requests, 1)
			assert.GreaterOrEqual(t, logs, 2*24*60)
			assert.LessOrEqual(t, logs, 2*24*60*demologs.MaxTickLogs)
		})
	}
}

func Test_Generator_ingestBatch(t *testing.T) {
	t.Parallel()

	store := &fakeStore{}

	err := prepGenerator(t, store).ingestBatch(t.Context(), []entry{{Message: "a"}})
	require.NoError(t, err)

	requests, logs := store.ingested()
	assert.Equal(t, 1, requests)
	assert.Equal(t, 1, logs)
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
		Store   *fakeStore
		Entries []entry
		Logs    int
		Err     error
	}{
		"Error returned by send": {
			Store:   &fakeStore{bulkStatus: http.StatusBadRequest},
			Entries: []entry{{Message: "a"}},
			Logs:    1,
			Err:     assert.AnError,
		},
		"Error returned by json.Unmarshal": {
			Store:   &fakeStore{bulkBody: "x"},
			Entries: []entry{{Message: "a"}},
			Logs:    1,
			Err:     assert.AnError,
		},
		"Failed logs": {
			Store:   &fakeStore{bulkBody: `{"errors":true}`},
			Entries: []entry{{Message: "a"}},
			Logs:    1,
			Err:     assert.AnError,
		},
		"No logs": {Store: &fakeStore{}},
		"Successful ingest": {
			Store: &fakeStore{},
			Entries: []entry{
				{Time: "2026-01-01T00:00:00Z", Message: "<a>", Service: "api"},
				{Time: "2026-01-01T00:00:01Z", Message: "b", Service: "api"},
			},
			Logs: 2,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := prepGenerator(t, c.Store).ingest(t.Context(), c.Entries)
			testutil.AssertEqualError(t, c.Err, err)

			requests, logs := c.Store.ingested()
			assert.Equal(t, min(len(c.Entries), 1), requests)
			assert.Equal(t, c.Logs, logs)

			if err != nil || logs == 0 {
				return
			}

			var first map[string]string

			require.NoError(t, json.Unmarshal([]byte(c.Store.logs[0]), &first))
			assert.Equal(t, "<a>", first["message"])
			assert.Equal(t, "2026-01-01T00:00:00Z", first["@timestamp"])
		})
	}
}

func Test_Generator_send(t *testing.T) {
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
		"Missing index": {
			Store: &fakeStore{countStatus: http.StatusNotFound},
			Err:   errMissingIndex,
		},
		"Unexpected status": {
			Store: &fakeStore{countStatus: http.StatusBadGateway},
			Err:   assert.AnError,
		},
		"Successful request": {
			Store:  &fakeStore{countBody: "ok"},
			Result: "ok",
		},
		"Created": {
			Store:  &fakeStore{countStatus: http.StatusCreated, countBody: "ok"},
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

			res, err := g.send(t.Context(), http.MethodGet, _countPath, _jsonContentType, nil)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, string(res))
		})
	}
}
