// Package osdemo fills the demo OpenSearch data source with generated logs.
package osdemo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/oxynote/oxynote/datagen/internal/demologs"
	"github.com/oxynote/oxynote/datagen/internal/mockmetrics"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
)

const (
	// _index is the index the logs are written to.
	_index = "logs-demo"

	// _backfillDays defines how much history an empty index is filled with.
	_backfillDays = 7

	// _backfillStep defines how much time one backfilled tick covers.
	_backfillStep = time.Minute

	// _tickInterval defines how often new logs are appended.
	_tickInterval = 5 * time.Second

	// _batchSize defines how many backfilled logs are sent in one request.
	_batchSize = 1000

	// _requestTimeout bounds a single request to OpenSearch.
	_requestTimeout = 30 * time.Second

	// _readyAttempts defines how many times a request to the store is tried
	// at startup.
	_readyAttempts = 30

	// _readyDelay defines the wait between those attempts.
	_readyDelay = 2 * time.Second

	// _countPath counts the logs of the index.
	_countPath = "/" + _index + "/_count"

	// _indexPath creates the index.
	_indexPath = "/" + _index

	// _bulkPath is the bulk endpoint.
	_bulkPath = "/_bulk"

	// _jsonContentType is the content type of a JSON body.
	_jsonContentType = "application/json"

	// _bulkContentType is the content type of the bulk endpoint.
	_bulkContentType = "application/x-ndjson"

	// _mapping maps the fields the data source reads. Keyword fields can
	// be counted, so the level and the service show in the volume.
	_mapping = `{"mappings":{"properties":{` +
		`"@timestamp":{"type":"date"},` +
		`"message":{"type":"text"},` +
		`"service":{"type":"keyword"},` +
		`"env":{"type":"keyword"},` +
		`"host":{"type":"keyword"},` +
		`"level":{"type":"keyword"}}}}`
)

// _bulkAction is the line before each log in a bulk request.
var _bulkAction = []byte(`{"create":{"_index":"` + _index + `"}}` + "\n")

// errMissingIndex is returned when the index does not exist.
var errMissingIndex = errors.New("missing index")

// entry is one log as OpenSearch stores it.
type entry struct {
	// Time specifies when the log was written, in RFC 3339.
	Time string `json:"@timestamp"`

	// Message specifies the log line.
	Message string `json:"message"`

	// Service specifies the service that wrote the log.
	Service string `json:"service"`

	// Env specifies the environment of the service.
	Env string `json:"env"`

	// Host specifies the machine that wrote the log.
	Host string `json:"host"`

	// Level specifies the severity of the log.
	Level string `json:"level"`
}

// Generator writes demo logs to OpenSearch.
type Generator struct {
	// log is the structured logger.
	log *slog.Logger

	// httpClient sends the requests to OpenSearch.
	httpClient *http.Client

	// url addresses the OpenSearch server.
	url string

	// logs generates the logs.
	logs *demologs.Generator

	// interval defines how often new logs are appended.
	interval time.Duration

	// backfillDays defines how much history an empty index is filled with.
	backfillDays int

	// readyDelay defines the wait between the startup attempts.
	readyDelay time.Duration
}

// NewGenerator creates a fresh instance of Generator.
func NewGenerator(log *slog.Logger, url string) *Generator {
	return &Generator{
		log:          log,
		httpClient:   &http.Client{Timeout: _requestTimeout},
		url:          strings.TrimRight(url, "/"),
		logs:         demologs.NewGenerator(mockmetrics.NewRand(timeutil.Now().UnixNano())),
		interval:     _tickInterval,
		backfillDays: _backfillDays,
		readyDelay:   _readyDelay,
	}
}

// Run creates the index and backfills history if the index is empty, then
// appends logs on each tick. It blocks until ctx is cancelled.
func (g *Generator) Run(ctx context.Context) error {
	empty, err := g.awaitStore(ctx)
	if err != nil {
		return fmt.Errorf("osdemo: check backfill: %w", err)
	}

	if empty {
		g.log.Info("osdemo: backfilling historical logs", slog.Int("days", g.backfillDays))

		// NOTE: a partial history is still a working demo, so the new logs
		// keep coming after a failed backfill.
		if err := g.backfill(ctx, timeutil.Now()); err != nil {
			g.log.Error("cannot backfill demo logs", slog.String("error", err.Error()))
		} else {
			g.log.Info("osdemo: backfill complete")
		}
	}

	timeutil.NewPeriodicExec(
		g.interval,
		0,
		func(ctx context.Context) {
			if err := g.ingest(ctx, g.newTick(timeutil.Now(), g.interval)); err != nil {
				g.log.Error("cannot insert demo logs", slog.String("error", err.Error()))
			}
		},
		nil,
		false,
	).Start(ctx)

	return nil
}

// awaitStore waits until the store answers, creates the index when it is
// missing, and tells whether the index is empty. OpenSearch takes a while
// to start, so it may not answer yet when the generator starts.
func (g *Generator) awaitStore(ctx context.Context) (bool, error) {
	var empty bool

	err := g.retry(ctx, func() error {
		var err error

		empty, err = g.isEmpty(ctx)

		return err
	})

	return empty, err
}

// retry runs f until it succeeds, its attempts run out or ctx is done.
func (g *Generator) retry(ctx context.Context, f func() error) error {
	return backoff.Retry(
		f,
		backoff.WithContext(
			backoff.WithMaxRetries(backoff.NewConstantBackOff(g.readyDelay), _readyAttempts-1),
			ctx,
		),
	)
}

// isEmpty tells whether the index holds no logs, and creates it when it
// does not exist.
func (g *Generator) isEmpty(ctx context.Context) (bool, error) {
	res, err := g.send(ctx, http.MethodGet, _countPath, _jsonContentType, nil)
	if err != nil {
		if !errors.Is(err, errMissingIndex) {
			return false, err
		}

		if _, err := g.send(ctx, http.MethodPut, _indexPath, _jsonContentType, strings.NewReader(_mapping)); err != nil {
			return false, fmt.Errorf("creating index: %w", err)
		}

		return true, nil
	}

	var count struct {
		Count int `json:"count"`
	}

	if err := json.Unmarshal(res, &count); err != nil {
		return false, fmt.Errorf("decoding count: %w", err)
	}

	return count.Count == 0, nil
}

// backfill writes backfillDays of history up to now, in batches.
func (g *Generator) backfill(ctx context.Context, now time.Time) error {
	var batch []entry

	for t := now.AddDate(0, 0, -g.backfillDays); t.Before(now); t = t.Add(_backfillStep) {
		batch = append(batch, g.newTick(t, _backfillStep)...)
		if len(batch) < _batchSize {
			continue
		}

		if err := g.ingestBatch(ctx, batch); err != nil {
			return err
		}

		batch = nil
	}

	return g.ingestBatch(ctx, batch)
}

// ingestBatch sends one backfilled batch, and retries it so that a short
// outage leaves no gap in the history.
func (g *Generator) ingestBatch(ctx context.Context, batch []entry) error {
	return g.retry(ctx, func() error {
		return g.ingest(ctx, batch)
	})
}

// newTick generates the logs of one tick, spread over the span before t.
func (g *Generator) newTick(t time.Time, span time.Duration) []entry {
	logs := g.logs.NewTick(t, span)
	entries := make([]entry, len(logs))

	for i, l := range logs {
		entries[i] = entry{
			Time:    l.Time.Format(time.RFC3339Nano),
			Message: l.Message,
			Service: l.Service,
			Env:     l.Env,
			Host:    l.Host,
			Level:   l.Level,
		}
	}

	return entries
}

// ingest sends the logs to OpenSearch in one bulk request.
func (g *Generator) ingest(ctx context.Context, entries []entry) error {
	if len(entries) == 0 {
		return nil
	}

	var body bytes.Buffer

	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)

	for _, e := range entries {
		body.Write(_bulkAction)

		if err := enc.Encode(e); err != nil {
			// NOCOV: an entry holds only strings.
			return fmt.Errorf("encoding log: %w", err)
		}
	}

	res, err := g.send(ctx, http.MethodPost, _bulkPath, _bulkContentType, &body)
	if err != nil {
		return err
	}

	// the bulk endpoint answers 200 even when some logs fail.
	var bulk struct {
		Errors bool `json:"errors"`
	}

	if err := json.Unmarshal(res, &bulk); err != nil {
		return fmt.Errorf("decoding bulk response: %w", err)
	}

	if bulk.Errors {
		return fmt.Errorf("bulk request failed: %.500s", res)
	}

	return nil
}

// send sends a request to OpenSearch and returns the response body.
func (g *Generator) send(ctx context.Context, method, path, contentType string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, g.url+path, body)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}

	// OpenSearch refuses an empty content type, even without a body.
	req.Header.Set("Content-Type", contentType)

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("sending request: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // error provides no meaningful info

	res, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		return res, nil
	case http.StatusNotFound:
		return nil, errMissingIndex
	default:
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, res)
	}
}
