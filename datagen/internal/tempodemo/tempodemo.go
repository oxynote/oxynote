// Package tempodemo fills the demo Tempo data source with a trace for every
// demo log that has a trace ID.
package tempodemo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/oxynote/oxynote/datagen/internal/demologs"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
)

const (
	// _readyPath answers 200 once Tempo has loaded its blocks.
	_readyPath = "/ready"

	// _searchPath is the TraceQL search endpoint.
	_searchPath = "/api/search"

	// _searchWindow is the longest period Tempo searches.
	_searchWindow = 7 * 24 * time.Hour

	// _ingestPath is the OTLP endpoint.
	_ingestPath = "/v1/traces"
)

// Store writes the traces of the demo logs to Tempo.
type Store struct {
	// queries reads from Tempo.
	queries *demologs.Client

	// otlp writes to Tempo, which listens for it on a port of its own.
	otlp *demologs.Client
}

// NewStore creates a fresh instance of Store.
func NewStore(httpClient *http.Client, queryURL, otlpURL string) *Store {
	return &Store{
		queries: demologs.NewClient(httpClient, queryURL),
		otlp:    demologs.NewClient(httpClient, otlpURL),
	}
}

// IsEmpty tells whether Tempo holds no traces of the last _searchWindow.
func (s *Store) IsEmpty(ctx context.Context) (bool, error) {
	// until Tempo is ready, a search misses the traces of an earlier run.
	if _, err := s.queries.Get(ctx, _readyPath); err != nil {
		return false, err
	}

	now := timeutil.Now()
	params := url.Values{
		"q":     {"{}"},
		"limit": {"1"},
		"start": {strconv.FormatInt(now.Add(-_searchWindow).Unix(), 10)},
		"end":   {strconv.FormatInt(now.Unix(), 10)},
	}

	res, err := s.queries.Get(ctx, _searchPath+"?"+params.Encode())
	if err != nil {
		return false, err
	}

	var found struct {
		Traces []json.RawMessage `json:"traces"`
	}

	if err := json.Unmarshal(res, &found); err != nil {
		return false, fmt.Errorf("decoding search response: %w", err)
	}

	return len(found.Traces) == 0, nil
}

// Ingest writes the trace of each log that has one to Tempo.
func (s *Store) Ingest(ctx context.Context, logs []demologs.Log) error {
	req := exportRequest{
		ResourceSpans: []resourceSpans{},
	}

	for _, l := range logs {
		if l.TraceID != "" {
			req.ResourceSpans = append(req.ResourceSpans, newTrace(l))
		}
	}

	body, err := json.Marshal(req)
	if err != nil {
		// NOCOV: a trace holds only strings and numbers.
		return fmt.Errorf("encoding traces: %w", err)
	}

	_, err = s.otlp.Send(ctx, http.MethodPost, _ingestPath, "application/json", bytes.NewReader(body))

	return err
}
