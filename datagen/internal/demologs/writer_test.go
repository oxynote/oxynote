package demologs

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeStore is a store in memory.
type fakeStore struct {
	// populated indicates the store held logs before the writer started.
	populated bool

	// failEmpty and failIngest are how many calls fail before one succeeds.
	failEmpty, failIngest int

	// failAfter is how many calls of Ingest succeed before those fail.
	failAfter int

	// down is a period in which no log can be written.
	down [2]time.Time

	checks int
	calls  int
	logs   []Log
}

// IsEmpty tells whether the store is empty.
func (f *fakeStore) IsEmpty(context.Context) (bool, error) {
	f.checks++

	if f.checks <= f.failEmpty {
		return false, assert.AnError
	}

	return !f.populated, nil
}

// Ingest records the logs.
func (f *fakeStore) Ingest(_ context.Context, logs []Log) error {
	f.calls++

	failed := f.calls > f.failAfter && f.calls <= f.failAfter+f.failIngest
	if now := time.Now(); failed || (now.After(f.down[0]) && now.Before(f.down[1])) {
		return assert.AnError
	}

	f.logs = append(f.logs, logs...)

	return nil
}

func Test_NewWriter(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.DiscardHandler)
	store := &fakeStore{}

	assert.Equal(t, &Writer{log: log, store: store}, NewWriter(log, store))
}

func Test_Writer_Run(t *testing.T) {
	t.Parallel()

	// the bubble of synctest starts its clock here.
	start := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

	cc := map[string]struct {
		Store *fakeStore

		// From is when the first log the store holds in the end was written.
		From time.Time
		Err  error
	}{
		"Error returned by awaitStore": {
			Store: &fakeStore{failEmpty: _attempts},
			Err:   assert.AnError,
		},
		"Empty store": {
			Store: &fakeStore{},
			From:  start.AddDate(0, 0, -_backfillDays),
		},
		"Empty store that starts slowly": {
			Store: &fakeStore{failEmpty: _attempts - 1},
			From:  start.AddDate(0, 0, -_backfillDays),
		},
		"Populated store": {
			Store: &fakeStore{populated: true},
			From:  start,
		},
		// the wait is part of the new logs, so a store that starts slowly
		// holds the same logs as the others.
		"Populated store that starts slowly": {
			Store: &fakeStore{populated: true, failEmpty: _attempts - 1},
			From:  start,
		},
		"Failed backfill keeps the run going": {
			Store: &fakeStore{failIngest: _attempts},
			From:  start,
		},
		"Store that is down for a while": {
			Store: &fakeStore{populated: true, down: [2]time.Time{start.Add(10 * time.Minute), start.Add(30 * time.Minute)}},
			From:  start,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Hour+time.Second)
				defer cancel()

				err := NewWriter(slog.New(slog.DiscardHandler), c.Store).Run(ctx)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				// the last run is on an interval that started with the wait.
				last := c.Store.logs[len(c.Store.logs)-1].Time
				assert.WithinDuration(t, start.Add(time.Hour), last, 2*_tick)
				assert.Equal(t, Between(c.From, last.Add(1)), c.Store.logs)
			})
		})
	}
}

func Test_Writer_awaitStore(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Store  *fakeStore
		Result bool
		Err    error
	}{
		"Store never answers": {
			Store: &fakeStore{failEmpty: _attempts},
			Err:   assert.AnError,
		},
		"Empty store": {
			Store:  &fakeStore{failEmpty: 1},
			Result: true,
		},
		"Populated store": {
			Store: &fakeStore{populated: true},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				res, err := NewWriter(slog.New(slog.DiscardHandler), c.Store).awaitStore(t.Context())
				testutil.AssertEqualError(t, c.Err, err)
				assert.Equal(t, c.Result, res)
			})
		})
	}
}

func Test_Writer_write(t *testing.T) {
	t.Parallel()

	to := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	from := to.AddDate(0, 0, -2)

	cc := map[string]struct {
		Store *fakeStore

		// Written is how many logs a failed write leaves in the store.
		Written int
		Err     error
	}{
		"Error returned by Store.Ingest": {
			Store: &fakeStore{failIngest: _attempts},
			Err:   assert.AnError,
		},
		"Error returned by Store.Ingest after the first batch": {
			Store:   &fakeStore{failAfter: 1, failIngest: _attempts},
			Written: _batchSize,
			Err:     assert.AnError,
		},
		"Short outage": {
			Store: &fakeStore{failIngest: 1},
		},
		"Successful write": {
			Store: &fakeStore{},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				w := NewWriter(slog.New(slog.DiscardHandler), c.Store)

				written, err := w.write(t.Context(), from, to)
				testutil.AssertEqualError(t, c.Err, err)

				want := Between(from, to)

				if err != nil {
					assert.Len(t, c.Store.logs, c.Written)

					// writing the rest repeats and skips nothing.
					_, err = w.write(t.Context(), written, to)
					require.NoError(t, err)
					assert.Equal(t, want, c.Store.logs)

					return
				}

				assert.Equal(t, to, written)
				assert.Equal(t, want, c.Store.logs)
				assert.Equal(t, c.Store.failIngest+len(slices.Collect(slices.Chunk(want, _batchSize))), c.Store.calls)
			})
		})
	}
}

func Test_Writer_retry(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		FailFor   int
		Cancelled bool
		Calls     int
		Err       error
	}{
		"Attempts run out": {
			FailFor: _attempts,
			Calls:   _attempts,
			Err:     assert.AnError,
		},
		"Context cancelled": {
			FailFor:   _attempts,
			Cancelled: true,
			Calls:     1,
			Err:       assert.AnError,
		},
		"Succeeds after a failure": {FailFor: 1, Calls: 2},
		"Succeeds at once":         {Calls: 1},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				if c.Cancelled {
					cancel()
				}

				start := time.Now()
				calls := 0

				err := NewWriter(slog.New(slog.DiscardHandler), &fakeStore{}).retry(ctx, func() error {
					calls++

					if calls <= c.FailFor {
						return assert.AnError
					}

					return nil
				})
				testutil.AssertEqualError(t, c.Err, err)
				assert.Equal(t, c.Calls, calls)
				assert.Equal(t, time.Duration(c.Calls-1)*_retryDelay, time.Since(start))
			})
		})
	}
}
