// Package osdemo fills the demo OpenSearch and Elasticsearch data sources
// with the demo logs.
package osdemo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/oxynote/oxynote/datagen/internal/demologs"
)

const (
	// _index is the index the logs are written to.
	_index = "logs-demo"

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

// Store writes the demo logs to OpenSearch or Elasticsearch.
type Store struct {
	// client sends the requests to the store.
	client *demologs.Client
}

// NewStore creates a fresh instance of Store.
func NewStore(httpClient *http.Client, url string) *Store {
	return &Store{
		client: demologs.NewClient(httpClient, url),
	}
}

// IsEmpty tells whether the index holds no logs, and creates it when it
// does not exist.
func (s *Store) IsEmpty(ctx context.Context) (bool, error) {
	res, err := s.client.Get(ctx, _countPath)
	if err != nil {
		if !errors.Is(err, demologs.ErrNotFound) {
			return false, err
		}

		if _, err := s.client.Send(ctx, http.MethodPut, _indexPath, _jsonContentType, strings.NewReader(_mapping)); err != nil {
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

// Ingest writes the logs in one bulk request.
func (s *Store) Ingest(ctx context.Context, logs []demologs.Log) error {
	var body bytes.Buffer

	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)

	for _, l := range logs {
		body.Write(_bulkAction)

		if err := enc.Encode(l); err != nil {
			// NOCOV: a log holds only strings and a time.
			return fmt.Errorf("encoding log: %w", err)
		}
	}

	res, err := s.client.Send(ctx, http.MethodPost, _bulkPath, _bulkContentType, &body)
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
