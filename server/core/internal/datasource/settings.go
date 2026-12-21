package datasource

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"strings"

	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

// ErrInvalidSettings is returned when data source settings do not decode
// into the options the type reads, or miss a required one.
var ErrInvalidSettings = errutil.New(
	http.StatusBadRequest,
	"data_source.invalid_settings",
	"data source settings must hold every required option and no unknown one",
)

// Settings holds the options a data source's type reads, as JSON. The
// type's own method, such as OpenSearch, decodes them.
type Settings json.RawMessage

// validate reports whether the settings decode into the options the type
// reads. A type that reads none takes only an empty object.
func (s Settings) validate(ty Type) error {
	switch ty {
	case TypeOpenSearch, TypeElasticsearch:
		_, err := s.openSearch()

		return err
	default:
		if len(s) == 0 {
			return nil
		}

		return s.decode(&struct{}{})
	}
}

// openSearch returns the settings of an OpenSearch or Elasticsearch data
// source, with the white space around each value removed. The index cannot
// be . or .., which would leave its own path segment.
func (s Settings) openSearch() (processor.OpenSearchSettings, error) {
	var res processor.OpenSearchSettings
	if err := s.decode(&res); err != nil {
		return processor.OpenSearchSettings{}, err
	}

	res.Index = strings.TrimSpace(res.Index)
	res.TimeField = strings.TrimSpace(res.TimeField)
	res.MessageField = strings.TrimSpace(res.MessageField)
	res.LevelField = strings.TrimSpace(res.LevelField)

	if res.Index == "" || res.Index == "." || res.Index == ".." {
		return processor.OpenSearchSettings{}, ErrInvalidSettings
	}

	return res, nil
}

// decode decodes the settings into v, refusing an option v does not hold.
// Names match exactly and appear once, because the database reorders the
// keys, so an option given twice could change value once stored.
func (s Settings) decode(v any) error {
	if err := jsonv2.Unmarshal(s, v, jsonv2.RejectUnknownMembers(true)); err != nil {
		return ErrInvalidSettings
	}

	return nil
}

// MarshalJSON returns the settings, or an empty object when there are
// none.
func (s Settings) MarshalJSON() ([]byte, error) {
	if len(s) == 0 {
		return []byte("{}"), nil
	}

	return s, nil
}

// UnmarshalJSON keeps a copy of the settings. Null leaves none, so it is
// stored as an empty object.
func (s *Settings) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*s = nil

		return nil
	}

	*s = bytes.Clone(data)

	return nil
}

// Value transforms the settings into a database entry.
func (s Settings) Value() (driver.Value, error) {
	return s.MarshalJSON()
}

// Scan transforms a database entry into settings.
func (s *Settings) Scan(src any) error {
	switch v := src.(type) {
	case []byte:
		// the driver owns the bytes and may reuse them for the next row.
		*s = bytes.Clone(v)
	case string:
		*s = Settings(v)
	default:
		return errors.New("invalid settings type")
	}

	return nil
}
