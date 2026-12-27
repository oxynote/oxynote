package demologs

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
)

const (
	// _backfillDays defines how much history an empty store is filled with.
	_backfillDays = 7

	// _interval defines how often new logs are written.
	_interval = 5 * time.Second

	// _batchSize defines how many logs are written in one request.
	_batchSize = 1000

	// _storeAttempts defines how many times a request to the store is
	// tried.
	_storeAttempts = 30

	// _retryDelay defines the wait between those attempts.
	_retryDelay = 2 * time.Second
)

// Writer fills a store with the demo logs and keeps adding the new ones.
type Writer struct {
	// log is the structured logger.
	log *slog.Logger

	// store is where the logs go.
	store Store
}

// NewWriter creates a fresh instance of Writer.
func NewWriter(log *slog.Logger, store Store) *Writer {
	return &Writer{
		log:   log,
		store: store,
	}
}

// Run backfills history if the store is empty, then writes the new logs on
// each interval. It blocks until ctx is cancelled.
func (w *Writer) Run(ctx context.Context) error {
	// the logs are written up to here. It is set before the wait, because
	// the stores start at their own pace and still have to agree.
	written := timeutil.Now()

	empty, err := w.awaitStore(ctx)
	if err != nil {
		return fmt.Errorf("checking the store: %w", err)
	}

	if empty {
		w.log.Info("backfilling historical logs", slog.Int("days", _backfillDays))

		// NOTE: a partial history is still a working demo, so the new logs
		// keep coming after a failed backfill.
		if _, err := w.write(ctx, written.AddDate(0, 0, -_backfillDays), written); err != nil {
			w.log.Error("cannot backfill demo logs", slog.String("error", err.Error()))
		} else {
			w.log.Info("backfill complete")
		}
	}

	timeutil.NewPeriodicExec(
		_interval,
		0,
		func(ctx context.Context) {
			var err error

			// the next run continues after the last log that was written.
			written, err = w.write(ctx, written, timeutil.Now())
			if err != nil {
				w.log.Error("cannot write demo logs", slog.String("error", err.Error()))
			}
		},
		nil,
		false,
	).Start(ctx)

	return nil
}

// awaitStore waits until the store answers, and tells whether it is empty.
// A store may still be starting when the writer does.
func (w *Writer) awaitStore(ctx context.Context) (bool, error) {
	var empty bool

	err := w.retry(ctx, func() error {
		var err error

		empty, err = w.store.IsEmpty(ctx)

		return err
	})

	return empty, err
}

// write writes the logs of a period in batches, and retries each one so
// that a short outage leaves no gap. It returns the time up to which the
// logs are written.
func (w *Writer) write(ctx context.Context, from, to time.Time) (time.Time, error) {
	for batch := range slices.Chunk(Between(from, to), _batchSize) {
		err := w.retry(ctx, func() error {
			return w.store.Ingest(ctx, batch)
		})
		if err != nil {
			return from, err
		}

		from = batch[len(batch)-1].Time.Add(1)
	}

	return to, nil
}

// retry runs f until it succeeds, its attempts run out or ctx is done.
func (w *Writer) retry(ctx context.Context, f func() error) error {
	return backoff.Retry(
		f,
		backoff.WithContext(
			backoff.WithMaxRetries(backoff.NewConstantBackOff(_retryDelay), _storeAttempts-1),
			ctx,
		),
	)
}

// Store is what the demo logs are written to.
//
//go:generate ../../../server/core/scripts/codegen/mock -t internal Store store
type Store interface {
	// IsEmpty should tell whether the store holds nothing yet. It should
	// fail while the store still loads its data, and is then asked again.
	IsEmpty(ctx context.Context) (bool, error)

	// Ingest should write the logs.
	Ingest(ctx context.Context, logs []Log) error
}
