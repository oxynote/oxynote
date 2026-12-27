// Package vlogsdemo fills the demo VictoriaLogs data source with the demo
// logs.
package vlogsdemo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/oxynote/oxynote/datagen/internal/demologs"
)

const (
	// _ingestPath is the JSON lines endpoint. Service and env form the
	// log stream.
	_ingestPath = "/insert/jsonline?_stream_fields=service,env&_time_field=@timestamp&_msg_field=message"

	// _queryPath is the LogsQL query endpoint.
	_queryPath = "/select/logsql/query"

	// _ingestContentType is the content type of the JSON lines endpoint.
	_ingestContentType = "application/stream+json"

	// _queryContentType is the content type of the query endpoint.
	_queryContentType = "application/x-www-form-urlencoded"
)

// Store writes the demo logs to VictoriaLogs.
type Store struct {
	// client sends the requests to VictoriaLogs.
	client *demologs.Client
}

// NewStore creates a fresh instance of Store.
func NewStore(httpClient *http.Client, url string) *Store {
	return &Store{
		client: demologs.NewClient(httpClient, url),
	}
}

// IsEmpty tells whether VictoriaLogs holds no logs.
func (s *Store) IsEmpty(ctx context.Context) (bool, error) {
	res, err := s.client.Send(ctx, http.MethodPost, _queryPath, _queryContentType, strings.NewReader("query=*&limit=1"))
	if err != nil {
		return false, err
	}

	return len(bytes.TrimSpace(res)) == 0, nil
}

// Ingest writes the logs to VictoriaLogs as JSON lines.
func (s *Store) Ingest(ctx context.Context, logs []demologs.Log) error {
	var body bytes.Buffer

	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)

	for _, l := range logs {
		if err := enc.Encode(l); err != nil {
			// NOCOV: a log holds only strings and a time.
			return fmt.Errorf("encoding log: %w", err)
		}
	}

	_, err := s.client.Send(ctx, http.MethodPost, _ingestPath, _ingestContentType, &body)

	return err
}
