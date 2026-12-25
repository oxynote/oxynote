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

func Test_NewWriter(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.DiscardHandler)
	store := &StoreMock{}

	assert.Equal(t, &Writer{log: log, store: store}, NewWriter(log, store))
}

func Test_Writer_Run(t *testing.T) {
	t.Parallel()

	// the bubble of synctest starts its clock here.
	start := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

	cc := map[string]struct {
		Populated bool
		FailEmpty int
		Fail      func(call int) bool

		// From is when the first log the store holds in the end was written.
		From time.Time
		Err  error
	}{
		"Error returned by awaitStore": {
			FailEmpty: _storeAttempts,
			Err:       assert.AnError,
		},
		"Empty store": {
			From: start.AddDate(0, 0, -_backfillDays),
		},
		"Empty store that starts slowly": {
			FailEmpty: _storeAttempts - 1,
			From:      start.AddDate(0, 0, -_backfillDays),
		},
		"Populated store": {
			Populated: true,
			From:      start,
		},
		// the wait is part of the new logs, so a store that starts slowly
		// holds the same logs as the others.
		"Populated store that starts slowly": {
			Populated: true,
			FailEmpty: _storeAttempts - 1,
			From:      start,
		},
		"Failed backfill keeps the run going": {
			Fail: failCalls(1, _storeAttempts),
			From: start,
		},
		"Store that is down for a while": {
			Populated: true,
			Fail: func(int) bool {
				now := time.Now()

				return now.After(start.Add(10*time.Minute)) && now.Before(start.Add(30*time.Minute))
			},
			From: start,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Hour+time.Second)
				defer cancel()

				var logs []Log

				err := NewWriter(slog.New(slog.DiscardHandler), stubStore(c.Populated, c.FailEmpty, c.Fail, &logs)).Run(ctx)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				// the last run is on an interval that started with the wait.
				last := logs[len(logs)-1].Time
				assert.WithinDuration(t, start.Add(time.Hour), last, 2*_tick)
				assert.Equal(t, Between(c.From, last.Add(1)), logs)
			})
		})
	}
}

func Test_Writer_awaitStore(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Populated bool
		FailEmpty int
		Result    bool
		Err       error
	}{
		"Store never answers": {
			FailEmpty: _storeAttempts,
			Err:       assert.AnError,
		},
		"Empty store": {
			FailEmpty: 1,
			Result:    true,
		},
		"Populated store": {
			Populated: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				res, err := NewWriter(slog.New(slog.DiscardHandler), stubStore(c.Populated, c.FailEmpty, nil, nil)).awaitStore(t.Context())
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
		Fail func(call int) bool

		// Failures is how many ingests fail in a write that succeeds.
		Failures int

		// Written is how many logs a failed write leaves in the store.
		Written int
		Err     error
	}{
		"Error returned by Store.Ingest": {
			Fail: failCalls(1, _storeAttempts),
			Err:  assert.AnError,
		},
		"Error returned by Store.Ingest after the first batch": {
			Fail:    failCalls(2, 1+_storeAttempts),
			Written: _batchSize,
			Err:     assert.AnError,
		},
		"Short outage": {
			Fail:     failCalls(1, 1),
			Failures: 1,
		},
		"Successful write": {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				var logs []Log

				store := stubStore(false, 0, c.Fail, &logs)
				w := NewWriter(slog.New(slog.DiscardHandler), store)

				written, err := w.write(t.Context(), from, to)
				testutil.AssertEqualError(t, c.Err, err)

				want := Between(from, to)

				if err != nil {
					assert.Len(t, logs, c.Written)

					// writing the rest repeats and skips nothing.
					_, err = w.write(t.Context(), written, to)
					require.NoError(t, err)
					assert.Equal(t, want, logs)

					return
				}

				assert.Equal(t, to, written)
				assert.Equal(t, want, logs)
				assert.Len(t, store.IngestCalls(), c.Failures+len(slices.Collect(slices.Chunk(want, _batchSize))))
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
			FailFor: _storeAttempts,
			Calls:   _storeAttempts,
			Err:     assert.AnError,
		},
		"Context cancelled": {
			FailFor:   _storeAttempts,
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

				err := NewWriter(slog.New(slog.DiscardHandler), &StoreMock{}).retry(ctx, func() error {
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

// stubStore returns a store that holds logs when populated, fails its first
// failEmpty checks, and fails each ingest that fail reports by its count
// from 1. The logs it takes go into logs.
func stubStore(populated bool, failEmpty int, fail func(call int) bool, logs *[]Log) *StoreMock {
	store := &StoreMock{}

	store.IsEmptyFunc = func(context.Context) (bool, error) {
		if len(store.IsEmptyCalls()) <= failEmpty {
			return false, assert.AnError
		}

		return !populated, nil
	}

	store.IngestFunc = func(_ context.Context, batch []Log) error {
		if fail != nil && fail(len(store.IngestCalls())) {
			return assert.AnError
		}

		*logs = append(*logs, batch...)

		return nil
	}

	return store
}

// failCalls reports the calls from first to last, counted from 1.
func failCalls(first, last int) func(call int) bool {
	return func(call int) bool {
		return call >= first && call <= last
	}
}
