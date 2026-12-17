package processor

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/datasource/credentials"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
)

const (
	// _openSearchSearchPath runs a search over the index.
	_openSearchSearchPath = "_search"

	// _openSearchFieldCapsPath lists the fields the index maps.
	_openSearchFieldCapsPath = "_field_caps"

	// _openSearchDefaultTimeField holds a line's time when the settings
	// name no other field.
	_openSearchDefaultTimeField = "@timestamp"

	// _openSearchDefaultMessageField holds a line's message when the
	// settings name no other field.
	_openSearchDefaultMessageField = "message"

	// _openSearchKeywordSuffix names the keyword copy that dynamic mapping
	// adds to every text field.
	_openSearchKeywordSuffix = ".keyword"

	// _openSearchTimeFormat reads a bound with up to nine fraction digits.
	_openSearchTimeFormat = "strict_date_optional_time_nanos"

	// _openSearchTimeLayout writes a bound with all nine fraction digits.
	_openSearchTimeLayout = "2006-01-02T15:04:05.000000000Z"

	// _openSearchMaxLevels caps the levels the volume counts per bucket.
	_openSearchMaxLevels = 100

	// _openSearchQuery names the query in a request body.
	_openSearchQuery = "query"

	// _openSearchDocCountField is OpenSearch's own field from 2.x on. Unlike
	// its other own fields, it is mapped with an ordinary type.
	_openSearchDocCountField = "_doc_count"

	// _openSearchTokenScheme is the scheme an API token is sent under.
	_openSearchTokenScheme = "ApiKey"
)

// _openSearchLevelFields are the fields a line's level is read from, the
// first one present winning.
var _openSearchLevelFields = []string{"level", "log.level", "severity", "severityText", "severity_text", "loglevel", "lvl"}

// ErrOpenSearchNoSort is returned when a hit comes back without the time
// it was sorted by.
var ErrOpenSearchNoSort = errors.New("opensearch returned a hit without a sort value")

// OpenSearchSettings holds the options an OpenSearch data source reads.
type OpenSearchSettings struct {
	// Index specifies the indices to read, such as logs-*.
	Index string `json:"index"`

	// TimeField specifies the field holding a line's time.
	TimeField string `json:"timeField"`

	// MessageField specifies the field holding a line's message.
	MessageField string `json:"messageField"`

	// LevelField specifies the field holding a line's level.
	LevelField string `json:"levelField"`
}

// OpenSearch represents an OpenSearch data source processor.
type OpenSearch struct {
	httpClient

	// log is the structured logger.
	log *slog.Logger

	// settings specifies the index and fields to read. The time and message
	// fields always hold a name.
	settings OpenSearchSettings
}

// NewOpenSearch creates a new OpenSearch data source processor.
func NewOpenSearch(log *slog.Logger, inp Input, settings OpenSearchSettings) *OpenSearch {
	settings.TimeField = cmp.Or(settings.TimeField, _openSearchDefaultTimeField)
	settings.MessageField = cmp.Or(settings.MessageField, _openSearchDefaultMessageField)

	return &OpenSearch{
		inp:         inp,
		tokenScheme: _openSearchTokenScheme,
		log:         log,
		settings:    settings,
	}
}

// Close closes the idle connections of the data source's own transport.
func (o *OpenSearch) Close() error {
	o.transport.close()

	return nil
}

// TestConnection tests the connection by reading the time field's mapping
// and running an empty search. It never reads the cluster's root, which
// needs a cluster permission a reader does not have.
func (o *OpenSearch) TestConnection(ctx context.Context) (ConnectionStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	// an invalid CA has its own status, so it is checked before any request.
	if _, err := o.authClient(); err != nil {
		if errors.Is(err, credentials.ErrInvalidCACertificate) {
			return ConnectionStatusInvalidCACertificate, nil
		}

		return "", err
	}

	caps, err := o.fieldCaps(ctx, nil, o.settings.TimeField)
	if err != nil {
		return o.connectionStatus(ctx, err), nil
	}

	if err := caps.checkTimeField(o.settings.TimeField); err != nil {
		return o.connectionStatus(ctx, fmt.Errorf("%w: %w", ErrInvalidConfiguration, err)), nil
	}

	if _, err := o.search[struct{}](ctx, map[string]any{"size": 0, "track_total_hits": false}); err != nil {
		return o.connectionStatus(ctx, err), nil
	}

	return ConnectionStatusSuccess, nil
}

// connectionStatus returns the status a failed connection test reports.
// The error is logged, because the status does not name its cause, such
// as the action a 403 refused.
func (o *OpenSearch) connectionStatus(ctx context.Context, err error) ConnectionStatus {
	o.log.WarnContext(ctx, "cannot connect to opensearch", slog.String("error", err.Error()))

	switch {
	case errors.Is(err, ErrUnauthorized):
		return ConnectionStatusUnauthorized
	case errors.Is(err, ErrInvalidConfiguration):
		return ConnectionStatusInvalidConfiguration
	default:
		return ConnectionStatusUnreachable
	}
}

// Logs reads one page of the logs a Lucene query matches in the window.
func (o *OpenSearch) Logs(ctx context.Context, q string, tr TimeRange, page LogsPage) (*LogsResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	caps, err := o.fieldCaps(ctx, &tr, o.settings.TimeField)
	if err != nil {
		return nil, err
	}

	// a cursor counts in the unit of the sort values. A date field cuts the
	// ns off a bound, so an asc read would fetch the same ms again and
	// again. So the sort uses ns only when every index keeps ns.
	unit := time.Millisecond
	if types := caps.Fields[o.settings.TimeField]; len(types) == 1 && types["date_nanos"] != nil {
		unit = time.Nanosecond
	}

	return PageLogs(ctx, o.fetchLines(q, unit), tr, page, unit)
}

// LogsVolume counts the logs a Lucene query matches per time bucket,
// split by level. A bucket starting at t covers [t, t + step). The first
// and last bucket are whole, so they can count logs just outside the
// window. A log without a level counts as unknown.
func (o *OpenSearch) LogsVolume(ctx context.Context, q string, tr TimeRange) (*QueryResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	buckets := tr.VolumeBuckets()
	window := buckets.Range()

	field, err := o.aggregatableField(ctx, window, o.levelFields()...)
	if err != nil {
		return nil, err
	}

	histogram := map[string]any{
		"date_histogram": map[string]any{
			"field":          o.settings.TimeField,
			"fixed_interval": formatInterval(buckets.Step),
		},
	}

	if field != "" {
		histogram["aggs"] = map[string]any{
			"levels": map[string]any{
				// NOTE: no "missing" value, because a numeric level field
				// cannot parse one that is not a number.
				"terms": map[string]any{"field": field, "size": _openSearchMaxLevels},
			},
		}
	}

	body := o.searchBody(q, window, 0)
	body["aggs"] = map[string]any{"volume": histogram}

	res, err := o.search[openSearchVolumeAggregations](ctx, body)
	if err != nil {
		return nil, err
	}

	counts := LogVolume{}

	for _, b := range res.Aggregations.Volume.Buckets {
		startSec := time.UnixMilli(b.Key).Unix()

		unknown := b.DocCount

		for _, l := range b.Levels.Buckets {
			counts.Add(newLogLevel(l.value()), startSec, float64(l.DocCount))
			unknown -= l.DocCount
		}

		if unknown > 0 {
			counts.Add(LogLevelUnknown, startSec, float64(unknown))
		}
	}

	return counts.Result(buckets), nil
}

// LogFields lists the fields the indices holding logs in the window map,
// sorted. A keyword copy is listed as the text field it copies. The time
// and message fields are left out, because a line carries them in its own
// place. q is ignored, because the mapping does not depend on it.
func (o *OpenSearch) LogFields(ctx context.Context, _ string, tr TimeRange) (*LogFieldsResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	caps, err := o.fieldCaps(ctx, &tr, "*")
	if err != nil {
		return nil, err
	}

	var names []string

	for name, types := range caps.Fields {
		parent, copied := strings.CutSuffix(name, _openSearchKeywordSuffix)
		if copied && caps.Fields[parent] != nil {
			continue
		}

		if name != o.settings.TimeField && name != o.settings.MessageField && name != _openSearchDocCountField && types.isLeaf() {
			names = append(names, name)
		}
	}

	res := &LogFieldsResult{Fields: make([]LogField, 0, len(names))}

	for _, name := range slices.Sorted(slices.Values(names)) {
		res.Fields = append(res.Fields, LogField{Name: name, Kind: LogFieldKindField})
	}

	return res, nil
}

// LogFieldValues lists the values one field takes in the logs a Lucene
// query matches in the window, most common first, each counted. A text
// field is read through its keyword copy. A field that cannot be counted
// either way has no values.
func (o *OpenSearch) LogFieldValues(ctx context.Context, field, q string, tr TimeRange) (*LogFieldValuesResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	aggField, err := o.aggregatableField(ctx, tr, field)
	if err != nil {
		return nil, err
	}

	res := &LogFieldValuesResult{Values: []LogFieldValue{}}

	if aggField == "" {
		return res, nil
	}

	body := o.searchBody(q, tr, 0)
	body["aggs"] = map[string]any{
		"values": map[string]any{
			"terms": map[string]any{"field": aggField, "size": _maxLogFieldValues},
		},
	}

	found, err := o.search[openSearchValuesAggregations](ctx, body)
	if err != nil {
		return nil, err
	}

	for _, b := range found.Aggregations.Values.Buckets {
		res.Values = append(res.Values, LogFieldValue{Value: b.value(), Count: null.IntFrom(b.DocCount)})
	}

	return res, nil
}

// fetchLines returns the fetcher that reads q's logs, their time taken from
// the sort value in unit. The time in the source is not used, because it
// can be written in any format the mapping accepts.
func (o *OpenSearch) fetchLines(q string, unit time.Duration) LogsFetcher {
	numericType := "date"
	if unit == time.Nanosecond {
		numericType = "date_nanos"
	}

	return func(ctx context.Context, from, end time.Time, limit int, order LogsOrder) ([]LogLine, error) {
		body := o.searchBody(q, TimeRange{From: from, To: end}, limit)
		body["sort"] = []any{
			map[string]any{
				// an index that does not map the time field would fail the
				// sort. It holds no logs in the window, so it sorts as a date.
				o.settings.TimeField: map[string]any{"order": order, "numeric_type": numericType, "unmapped_type": "date"},
			},
		}

		res, err := o.search[struct{}](ctx, body)
		if err != nil {
			return nil, err
		}

		lines := make([]LogLine, 0, len(res.Hits.Hits))

		for _, h := range res.Hits.Hits {
			if len(h.Sort) == 0 {
				return nil, ErrOpenSearchNoSort
			}

			lines = append(lines, o.logLine(h.Source, time.Unix(0, h.Sort[0]*int64(unit))))
		}

		return lines, nil
	}
}

// logLine returns the source of a hit as a line written at t.
func (o *OpenSearch) logLine(source openSearchSource, t time.Time) LogLine {
	fields := map[string]string{}
	source.flatten("", fields)
	lists := map[string][]string{}
	source.listFields("", lists)
	delete(lists, o.settings.MessageField)
	delete(lists, o.settings.TimeField)

	line := fields[o.settings.MessageField]
	delete(fields, o.settings.MessageField)
	delete(fields, o.settings.TimeField)

	var lvl string

	// TODO: once #552 merges, read the level from the message when no
	// field holds one, with the parser it adds for VictoriaLogs.
	for _, f := range o.levelFields() {
		if lvl = fields[f]; lvl != "" {
			break
		}
	}

	return LogLine{
		Time:             t.UTC(),
		Level:            newLogLevel(lvl),
		Line:             line,
		Labels:           map[string]string{},
		Fields:           fields,
		ListFields:       lists,
		StoredFieldsOnly: true,
	}
}

// levelFields returns the fields a line's level is read from: the one the
// settings name, or the usual ones.
func (o *OpenSearch) levelFields() []string {
	if o.settings.LevelField != "" {
		return []string{o.settings.LevelField}
	}

	return _openSearchLevelFields
}

// searchBody returns the body of a search for q's logs in the window. It
// asks for size hits and does not count the matches.
func (o *OpenSearch) searchBody(q string, tr TimeRange, size int) map[string]any {
	return map[string]any{"size": size, "track_total_hits": false, _openSearchQuery: o.windowQuery(q, tr)}
}

// windowQuery returns the query that matches q's logs in the window, every
// log when q is empty or *. Bare words in q search the message field, so a
// bare * would match only the logs that have a message.
func (o *OpenSearch) windowQuery(q string, tr TimeRange) map[string]any {
	filter := []any{
		map[string]any{
			"range": map[string]any{
				o.settings.TimeField: map[string]any{
					"gte":    tr.From.UTC().Format(_openSearchTimeLayout),
					"lt":     tr.To.UTC().Format(_openSearchTimeLayout),
					"format": _openSearchTimeFormat,
				},
			},
		},
	}

	if q = strings.TrimSpace(q); q != "" && q != "*" {
		filter = append(filter, map[string]any{
			"query_string": map[string]any{_openSearchQuery: q, "default_field": o.settings.MessageField},
		})
	}

	return map[string]any{"bool": map[string]any{"filter": filter}}
}

// aggregatableField returns the first of the fields that every index
// holding logs in the window can count per value, as itself or through its
// keyword copy, or "" when none can.
func (o *OpenSearch) aggregatableField(ctx context.Context, tr TimeRange, fields ...string) (string, error) {
	names := slices.Clone(fields)

	for _, f := range fields {
		names = append(names, f+_openSearchKeywordSuffix)
	}

	caps, err := o.fieldCaps(ctx, &tr, names...)
	if err != nil {
		return "", err
	}

	for _, f := range fields {
		for _, name := range []string{f, f + _openSearchKeywordSuffix} {
			if caps.Fields[name].isAggregatable() {
				return name, nil
			}
		}
	}

	return "", nil
}

// fieldCaps returns how the indices map the fields. A window limits it to
// the indices holding logs in that window.
func (o *OpenSearch) fieldCaps(ctx context.Context, tr *TimeRange, fields ...string) (openSearchFieldCaps, error) {
	body := map[string]any{}

	if tr != nil {
		body["index_filter"] = o.windowQuery("", *tr)
	}

	return o.postJSON[openSearchFieldCaps](ctx, _openSearchFieldCapsPath, url.Values{"fields": {strings.Join(fields, ",")}}, body)
}

// search runs the search the body describes. A search that timed out or
// failed on some shards fails whole, so a page never silently misses lines.
func (o *OpenSearch) search[A any](ctx context.Context, body map[string]any) (openSearchSearchResponse[A], error) {
	res, err := o.postJSON[openSearchSearchResponse[A]](ctx, _openSearchSearchPath, nil, body)
	if err != nil {
		return res, err
	}

	if res.TimedOut {
		return res, NewInvalidQueryError("the search timed out, so narrow the query or the range")
	}

	if res.Shards.Failed > 0 {
		reason := "the search failed on some shards"
		if len(res.Shards.Failures) > 0 {
			reason = res.Shards.Failures[0].Reason.Reason
		}

		return res, NewInvalidQueryError(strutil.Ellipsize(reason, _maxErrorMessageSize))
	}

	return res, nil
}

// postJSON sends the body as JSON to the path under the index and decodes
// the answer as T, numbers in the source kept as written.
func (o *OpenSearch) postJSON[T any](ctx context.Context, path string, params url.Values, body map[string]any) (T, error) {
	var res T

	client, err := o.authClient()
	if err != nil {
		return res, err
	}

	// an escaped index cannot climb out of its path segment.
	target, err := url.JoinPath(o.inp.URL(), url.PathEscape(o.settings.Index), path)
	if err != nil {
		return res, fmt.Errorf("building url: %w", err)
	}

	if len(params) > 0 {
		target += "?" + params.Encode()
	}

	data, err := json.Marshal(body)
	if err != nil {
		// NOCOV: the bodies hold only strings, numbers, maps and slices.
		return res, fmt.Errorf("encoding request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(data))
	if err != nil {
		// NOCOV: url.JoinPath already parsed the same target.
		return res, fmt.Errorf("creating request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	status, respBody, err := send(client, req)
	if err != nil {
		return res, err
	}

	if status != http.StatusOK {
		return res, openSearchResponseError(status, respBody)
	}

	dec := json.NewDecoder(bytes.NewReader(respBody))
	dec.UseNumber()

	if err := dec.Decode(&res); err != nil {
		var zero T

		return zero, fmt.Errorf("decoding response: %w", err)
	}

	return res, nil
}

// openSearchCause is one error OpenSearch answers with.
type openSearchCause struct {
	// Reason specifies the error's message.
	Reason string `json:"reason"`
}

// openSearchFieldType is what the indices that map a field as one type can
// do with it.
type openSearchFieldType struct {
	// Aggregatable indicates that the field can be counted per value.
	Aggregatable bool `json:"aggregatable"`
}

// openSearchFieldTypes holds a field's caps per type. A field mapped
// differently in two indices has two types.
type openSearchFieldTypes map[string]*openSearchFieldType

// isLeaf reports whether the field holds values of its own. An object
// holds only fields, and a type starting with _ is OpenSearch's own, such
// as _id.
func (ft openSearchFieldTypes) isLeaf() bool {
	for t := range ft {
		if t == "object" || t == "nested" || strings.HasPrefix(t, "_") {
			return false
		}
	}

	return true
}

// isAggregatable reports whether every index can count the field per
// value.
func (ft openSearchFieldTypes) isAggregatable() bool {
	for _, c := range ft {
		if !c.Aggregatable {
			return false
		}
	}

	return len(ft) > 0
}

// openSearchFieldCaps is the answer of the field capabilities endpoint.
type openSearchFieldCaps struct {
	// Indices specifies the indices the answer covers.
	Indices []string `json:"indices"`

	// Fields specifies the types of each field.
	Fields map[string]openSearchFieldTypes `json:"fields"`
}

// checkTimeField reports whether an index matches and every index that
// maps the field maps it as a date.
func (fc openSearchFieldCaps) checkTimeField(field string) error {
	if len(fc.Indices) == 0 {
		return errors.New("no index matches")
	}

	types := fc.Fields[field]
	if len(types) == 0 {
		return fmt.Errorf("no index maps %s", field)
	}

	for t := range types {
		if t != "date" && t != "date_nanos" {
			return fmt.Errorf("%s is mapped as %s", field, t)
		}
	}

	return nil
}

// openSearchSource is a log as it was sent.
type openSearchSource map[string]any

// listFields preserves scalar array elements at their indexed field paths.
func (s openSearchSource) listFields(prefix string, out map[string][]string) {
	for k, v := range s {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}

		switch v := v.(type) {
		case map[string]any:
			openSearchSource(v).listFields(key, out)
		case []any:
			values := make([]string, 0, len(v))
			for _, item := range v {
				switch item := item.(type) {
				case string:
					values = append(values, item)
				case json.Number:
					values = append(values, item.String())
				case bool:
					values = append(values, strconv.FormatBool(item))
				case nil:
				default:
					values = nil
				}
				if values == nil {
					break
				}
			}
			if values == nil {
				values = []string{}
			}
			out[key] = values
		}
	}
}

// flatten adds every value of the source to out as text, keyed by its
// dotted path under prefix. An array is kept whole, as JSON, and a null is
// left out.
func (s openSearchSource) flatten(prefix string, out map[string]string) {
	for k, v := range s {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}

		switch v := v.(type) {
		case map[string]any:
			openSearchSource(v).flatten(key, out)
		case string:
			out[key] = v
		case json.Number:
			out[key] = v.String()
		case bool:
			out[key] = strconv.FormatBool(v)
		case []any:
			data, err := json.Marshal(v)
			if err != nil {
				// NOCOV: the array was decoded from JSON.
				continue
			}

			out[key] = string(data)
		}
	}
}

// openSearchHit is one log a search returns.
type openSearchHit struct {
	// Source specifies the log as it was sent.
	Source openSearchSource `json:"_source"` //nolint:tagliatelle // opensearch wire format

	// Sort specifies the values the hit was sorted by.
	Sort []int64 `json:"sort"`
}

// openSearchSearchResponse is the answer of the search endpoint, with
// aggregations of type A.
type openSearchSearchResponse[A any] struct {
	// TimedOut specifies whether the search stopped at the cluster's search
	// timeout and answered what it had read so far.
	TimedOut bool `json:"timed_out"` //nolint:tagliatelle // opensearch wire format

	// Shards specifies how many shards failed, and why.
	Shards struct {
		// Failed specifies how many shards failed.
		Failed int `json:"failed"`

		// Failures specifies why they failed.
		Failures []struct {
			// Reason specifies the error.
			Reason openSearchCause `json:"reason"`
		} `json:"failures"`
	} `json:"_shards"` //nolint:tagliatelle // opensearch wire format

	// Hits specifies the logs.
	Hits struct {
		// Hits specifies the logs.
		Hits []openSearchHit `json:"hits"`
	} `json:"hits"`

	// Aggregations specifies the counts asked for.
	Aggregations A `json:"aggregations"`
}

// openSearchTermsBucket is one value a terms aggregation counts.
type openSearchTermsBucket struct {
	// Key specifies the value, a string or a number.
	Key any `json:"key"`

	// KeyAsString specifies the value as text, for a date or a boolean.
	KeyAsString string `json:"key_as_string"` //nolint:tagliatelle // opensearch wire format

	// DocCount specifies how many logs hold the value.
	DocCount int64 `json:"doc_count"` //nolint:tagliatelle // opensearch wire format
}

// value returns the bucket's value as text.
func (b openSearchTermsBucket) value() string {
	if b.KeyAsString != "" {
		return b.KeyAsString
	}

	return fmt.Sprint(b.Key)
}

// openSearchTerms is the answer of a terms aggregation.
type openSearchTerms struct {
	// Buckets specifies the values, most common first.
	Buckets []openSearchTermsBucket `json:"buckets"`
}

// openSearchVolumeAggregations is the answer of the volume search.
type openSearchVolumeAggregations struct {
	// Volume specifies the time buckets.
	Volume struct {
		// Buckets specifies the time buckets, oldest first.
		Buckets []struct {
			// Key specifies the bucket's start, in unix ms.
			Key int64 `json:"key"`

			// DocCount specifies how many logs fall in the bucket.
			DocCount int64 `json:"doc_count"` //nolint:tagliatelle // opensearch wire format

			// Levels specifies the bucket's count per level. It is empty
			// when no level field was found.
			Levels openSearchTerms `json:"levels"`
		} `json:"buckets"`
	} `json:"volume"`
}

// openSearchValuesAggregations is the answer of the field values search.
type openSearchValuesAggregations struct {
	// Values specifies the field's values.
	Values openSearchTerms `json:"values"`
}

// openSearchResponseError returns the error a non-200 answer describes. A
// refused permission and a missing index carry OpenSearch's reason, which
// names the action or the index.
func openSearchResponseError(status int, body []byte) error {
	var wrapped struct {
		// Error specifies the error and the errors that caused it.
		Error struct {
			// Type specifies the error's kind, such as
			// index_not_found_exception.
			Type string `json:"type"`

			// Reason specifies the error's message.
			Reason string `json:"reason"`

			// RootCause specifies the errors that caused it.
			RootCause []openSearchCause `json:"root_cause"` //nolint:tagliatelle // opensearch wire format
		} `json:"error"`
	}

	// a proxy, or a newer security plugin, can answer in plain text.
	msg := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &wrapped) == nil {
		reason := wrapped.Error.Reason
		if len(wrapped.Error.RootCause) > 0 {
			reason = wrapped.Error.RootCause[0].Reason
		}

		msg = cmp.Or(reason, msg)
	}

	switch {
	case status == http.StatusForbidden:
		return fmt.Errorf("%w: %s", ErrUnauthorized, msg)
	case status == http.StatusNotFound && wrapped.Error.Type == "index_not_found_exception":
		return fmt.Errorf("%w: %s", ErrInvalidConfiguration, msg)
	default:
		return statusError(status, msg)
	}
}
