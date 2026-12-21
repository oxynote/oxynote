package processor

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/datasource/credentials"
	"github.com/oxynote/oxynote/server/core/internal/variable"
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

	// _openSearchMaxParents caps the parents looked up for a field. An index
	// maps at most 20 levels by default. Without a cap, the names of a long
	// dotted field add up to gigabytes.
	_openSearchMaxParents = 20

	// _openSearchQuery names the query in a request body.
	_openSearchQuery = "query"

	// _openSearchDocCountField is OpenSearch's own field from 2.x on. Unlike
	// its other own fields, it is mapped with an ordinary type.
	_openSearchDocCountField = "_doc_count"

	// _openSearchTokenScheme is the scheme an API token is sent under.
	_openSearchTokenScheme = "ApiKey"

	// _luceneLookBehind is how many bytes before a reference are searched for
	// an operator.
	_luceneLookBehind = 64

	// _luceneBoundNeeds is what a value has to be for a bound of a range.
	_luceneBoundNeeds = "some text other than *"
)

// _openSearchLevelFields are the fields a line's level is read from, the
// first one present winning.
var _openSearchLevelFields = []string{"level", "log.level", "severity", "severityText", "severity_text", "loglevel", "lvl"}

var (
	// _luceneTermEscaper escapes a value for a Lucene term. It leaves the
	// wildcards * and ? alone, because they match only within the term.
	_luceneTermEscaper = strings.NewReplacer(
		" ", `\ `, "\t", "\\\t", "\n", "\\\n", "\r", "\\\r", "\u3000", "\\\u3000",
		`\`, `\\`, `"`, `\"`, `/`, `\/`, `:`, `\:`, `^`, `\^`, `~`, `\~`,
		`+`, `\+`, `-`, `\-`, `!`, `\!`, `&`, `\&`, `|`, `\|`,
		`<`, `\<`, `>`, `\>`, `=`, `\=`,
		`(`, `\(`, `)`, `\)`, `[`, `\[`, `]`, `\]`, `{`, `\{`, `}`, `\}`,
	)

	// _lucenePhraseEscaper escapes a value for a Lucene phrase, which reads
	// a backslash as making the character after it plain text.
	_lucenePhraseEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

	// _luceneRangeEscaper escapes a value for a bound of a Lucene range,
	// quoted or not. A backslash does not keep a bound open there, so the
	// characters that could end it are written as their codes.
	_luceneRangeEscaper = strings.NewReplacer(
		`\`, `\u005c`, `"`, `\u0022`, " ", `\u0020`, `]`, `\u005d`, `}`, `\u007d`,
	)

	// _luceneOperatorPattern matches a text that ends with an operator
	// which takes the term after it.
	_luceneOperatorPattern = regexp.MustCompile(`(?:[:<>=]|&&|\|\||(?:^|[\s(])(?:[+\-!]|AND|OR|NOT))\s*$`)

	// _luceneBoundPattern matches a text that ends with the sign of an open
	// range.
	_luceneBoundPattern = regexp.MustCompile(`[<>]=?\s*$`)

	// _luceneTermStartPattern matches a text that a new term can follow.
	_luceneTermStartPattern = regexp.MustCompile(`(?:^|[\s\x{3000}(])$`)

	// _luceneTermEndPattern matches a text that can follow a whole term.
	_luceneTermEndPattern = regexp.MustCompile(`^(?:$|[\s\x{3000})^])`)

	// _luceneComparisonPattern matches a term without wildcards that
	// OpenSearch reads as an open range, even when its sign is escaped.
	_luceneComparisonPattern = regexp.MustCompile(`^[<>][^*?]*$`)

	// _luceneNumberStartPattern matches a text that ends where Lucene reads
	// the number of a ~ or ^, and captures the digits before its end.
	_luceneNumberStartPattern = regexp.MustCompile(`(?:^|[^\\])(?:\\\\)*[~^]([0-9.]*)$`)

	// _luceneNumberPattern matches a number that can follow a ~ or ^.
	_luceneNumberPattern = regexp.MustCompile(`^(?:\d+(?:\.\d+)?)?$`)

	// _luceneTermRestPattern matches a text that ends a term without giving it
	// wildcards.
	_luceneTermRestPattern = regexp.MustCompile(`^(?:[^\s\x{3000}()^*?~:"\\]|\\.)*(?:$|[\s\x{3000})^])`)

	// _luceneSignPattern matches a text that starts with a sign which is an
	// operator at the start of a term.
	_luceneSignPattern = regexp.MustCompile(`^[+\-!]`)

	// _luceneReferencesPattern matches references in a row at the start of a
	// text. A backslash before them makes the first character plain, which
	// escaping the value does anyway.
	_luceneReferencesPattern = regexp.MustCompile(`^\\?(?:\$[A-Za-z_][A-Za-z0-9_]*)+`)

	// _luceneSlashPattern matches a slash, or a backslash together with the
	// character it escapes.
	_luceneSlashPattern = regexp.MustCompile(`(?s)\\.|/`)
)

// ErrOpenSearchNoSort is returned when a hit comes back without the time
// it was sorted by.
var ErrOpenSearchNoSort = errors.New("the search returned a hit without a sort value")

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

// OpenSearch represents an OpenSearch data source processor. It serves
// Elasticsearch too, which answers every request the processor sends in
// the same way.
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

	// a keyword copy is not in a hit's source, so lines read the field it
	// copies. The volume still counts the copy.
	settings.LevelField = strings.TrimSuffix(settings.LevelField, _openSearchKeywordSuffix)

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

	// a search that left out a shard or a cluster passes here. The logs
	// query then fails with the reason, which no status can name.
	if _, err := o.postJSON[struct{}](ctx, _openSearchSearchPath, nil, map[string]any{"size": 0, "track_total_hits": false}); err != nil {
		return o.connectionStatus(ctx, err), nil
	}

	return ConnectionStatusSuccess, nil
}

// connectionStatus returns the status a failed connection test reports.
// The error is logged, because the status does not name its cause, such
// as the action a 403 refused.
func (o *OpenSearch) connectionStatus(ctx context.Context, err error) ConnectionStatus {
	o.log.WarnContext(ctx, "cannot connect to data source", slog.String("error", err.Error()))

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
			lvl := parseLevel([]string{field}, map[string]string{field: l.value()})
			counts.Add(newLogLevel(lvl), startSec, float64(l.DocCount))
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

	line := fields[o.settings.MessageField]
	delete(fields, o.settings.MessageField)
	delete(fields, o.settings.TimeField)

	lvl := parseLevel(o.levelFields(), fields)

	// a log without a level field can still write its level in the
	// message. The volume cannot read it there, so it counts such a log
	// as unknown.
	if lvl == "" {
		lvl = parseMessageLevel(o.levelFields(), line)
	}

	return LogLine{
		Time:             t.UTC(),
		Level:            newLogLevel(lvl),
		Line:             line,
		Labels:           map[string]string{},
		Fields:           fields,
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

	// q keeps its spaces, because the last one may be escaped.
	if s := strings.TrimSpace(q); s != "" && s != "*" {
		filter = append(filter, map[string]any{
			"query_string": map[string]any{_openSearchQuery: q, "default_field": o.settings.MessageField},
		})
	}

	return map[string]any{"bool": map[string]any{"filter": filter}}
}

// aggregatableField returns the first of the fields that every index
// holding logs in the window can count per value, as itself, through its
// keyword copy or as a key of a flattened field, or "" when none can. A key
// comes last, because the mapping cannot tell whether a log holds it.
func (o *OpenSearch) aggregatableField(ctx context.Context, tr TimeRange, fields ...string) (string, error) {
	names := slices.Clone(fields)

	for _, f := range fields {
		names = append(names, f+_openSearchKeywordSuffix)
		// the parents are asked for too, so a flattened one can be found.
		names = append(names, openSearchParents(f)...)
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

	for _, f := range fields {
		if caps.isFlattenedKey(f) {
			return f, nil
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

	if c := res.Clusters; c.Skipped+c.Partial+c.Failed > 0 {
		reason := "the search left out some clusters"

		for _, name := range slices.Sorted(maps.Keys(c.Details)) {
			if f := c.Details[name].Failures; len(f) > 0 {
				reason = name + ": " + f[0].Reason.Reason

				break
			}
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

// openSearchFailure is why a shard or a cluster was left out of a search.
type openSearchFailure struct {
	// Reason specifies the error.
	Reason openSearchCause `json:"reason"`
}

// openSearchFieldType is what the indices that map a field as one type can
// do with it.
type openSearchFieldType struct {
	// Aggregatable indicates that the field can be counted per value.
	Aggregatable bool `json:"aggregatable"`

	// MetadataField indicates that the field is the engine's own, such as
	// _tier. Only Elasticsearch says so.
	MetadataField bool `json:"metadata_field"` //nolint:tagliatelle // opensearch wire format
}

// openSearchFieldTypes holds a field's caps per type. A field mapped
// differently in two indices has two types.
type openSearchFieldTypes map[string]*openSearchFieldType

// isLeaf reports whether the field holds values of its own. An object
// holds only fields, and a type starting with _ is the engine's own, such
// as _id. Elasticsearch maps some of its own fields with an ordinary type,
// but it marks them as metadata.
func (ft openSearchFieldTypes) isLeaf() bool {
	for t, c := range ft {
		if t == "object" || t == "nested" || strings.HasPrefix(t, "_") || c.MetadataField {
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

// isFlattenedKey reports whether the field is a key of a field that every
// index maps as flattened, so the key can be counted per value. Field caps
// list such a key only on Elasticsearch 7.
func (fc openSearchFieldCaps) isFlattenedKey(field string) bool {
	for _, p := range openSearchParents(field) {
		if types := fc.Fields[p]; len(types) == 1 && types["flattened"] != nil && types.isAggregatable() {
			return true
		}
	}

	return false
}

// openSearchParents returns the dotted parents of a field, the outermost
// first, up to _openSearchMaxParents of them.
func openSearchParents(field string) []string {
	var parents []string

	for i := range len(field) {
		if len(parents) == _openSearchMaxParents {
			break
		}

		if field[i] == '.' {
			parents = append(parents, field[:i])
		}
	}

	return parents
}

// openSearchSource is a log as it was sent.
type openSearchSource map[string]any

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
		Failures []openSearchFailure `json:"failures"`
	} `json:"_shards"` //nolint:tagliatelle // opensearch wire format

	// Clusters specifies how many clusters a cross-cluster search left out
	// in whole or in part, and why. Such a search still answers 200.
	Clusters struct {
		// Skipped specifies how many clusters could not be searched.
		Skipped int `json:"skipped"`

		// Partial specifies how many clusters answered only in part.
		Partial int `json:"partial"`

		// Failed specifies how many clusters failed.
		Failed int `json:"failed"`

		// Details specifies, per cluster, why it was left out.
		Details map[string]struct {
			// Failures specifies why the cluster was left out.
			Failures []openSearchFailure `json:"failures"`
		} `json:"details"`
	} `json:"_clusters"` //nolint:tagliatelle // opensearch wire format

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

// LuceneStrings returns the parts of q, a Lucene query, that a value is
// escaped for, as the classic query parser reads them: each phrase, pattern
// and bound of a range, and the references outside of them. An escaped value
// never reaches past the part it stands in.
func LuceneStrings(q string) []variable.String {
	var res []variable.String

	for i := 0; i < len(q); i++ {
		if part, ok := luceneTermPart(q, i); ok {
			res = append(res, part)
			i = part.To - 1

			continue
		}

		switch q[i] {
		case '\\':
			i++
		case '"':
			end := lucenePhraseEnd(q, i)

			res = append(res, variable.String{
				From:      i + 1,
				To:        end,
				Backslash: true,
				Escape: func(v string) (string, bool) {
					return _lucenePhraseEscaper.Replace(v), true
				},
			})
			i = end
		case '[', '{':
			end := luceneRangeEnd(q, i)
			res = append(res, luceneRangeParts(q, i+1, end)...)
			i = end
		case '/':
			end := luceneRegexpEnd(q, i)
			if end == 0 {
				continue
			}

			res = append(res, variable.String{
				From:      i + 1,
				To:        end - 1,
				Backslash: true,
				Escape:    escapeLuceneRegexp,
				Needs:     "a pattern that does not end with a backslash",
			})
			i = end - 1
		}
	}

	return res
}

// luceneTermPart returns the part that holds the references starting at
// q[from], outside a phrase, a range and a pattern. It returns false when
// none starts there.
func luceneTermPart(q string, from int) (variable.String, bool) {
	refs := _luceneReferencesPattern.FindString(q[from:])
	if refs == "" {
		return variable.String{}, false
	}

	end := from + len(refs)

	// the patterns read their whole text, so they only get its end. The
	// spaces before the reference count as one, or an operator before many
	// of them would be cut off.
	trimmed := strings.TrimRight(q[:from], " \t\r\n\u3000")

	before := trimmed[max(0, len(trimmed)-_luceneLookBehind):]
	if len(trimmed) < from {
		before += " "
	}

	if number := _luceneNumberStartPattern.FindStringSubmatch(before); number != nil {
		return variable.String{
			From:  from,
			To:    end,
			Whole: true,
			Escape: func(v string) (string, bool) {
				if refs[0] == '\\' {
					v = v[1:]
				}

				// anything after the number would be a new term.
				return v, _luceneNumberPattern.MatchString(number[1] + v)
			},
			Needs: "a number",
		}, true
	}

	operand := _luceneOperatorPattern.MatchString(before)
	bound := _luceneBoundPattern.MatchString(before)
	starts := operand || _luceneTermStartPattern.MatchString(before)
	alone := starts && _luceneTermEndPattern.MatchString(q[end:])
	signed := starts && _luceneSignPattern.MatchString(q[end:])

	return variable.String{
		From:  from,
		To:    end,
		Whole: true,
		Escape: func(v string) (string, bool) {
			if refs[0] == '\\' {
				v = v[1:]
			}

			// a second sign would change the range, even when it is escaped.
			if bound && v != "" && strings.IndexByte("<>=", v[0]) >= 0 {
				return "", false
			}

			// the operator would take the next term instead, and a sign after
			// the value would become an operator.
			if v == "" && (operand || signed) {
				return emptyLuceneTerm(q[end:]), true
			}

			// only a phrase keeps the sign as text, but it cannot hold the
			// rest of the term.
			if starts && _luceneComparisonPattern.MatchString(v) && _luceneTermRestPattern.MatchString(q[end:]) {
				return `"` + _lucenePhraseEscaper.Replace(v) + `"`, alone
			}

			return escapeLuceneTerm(v), true
		},
		Needs: "a value that does not start with <, > or =",
	}, true
}

// emptyLuceneTerm returns what stands for an empty value that an operator
// takes, when after is the text that follows it.
func emptyLuceneTerm(after string) string {
	switch {
	case after == "", strings.HasPrefix(after, "\u3000"), strings.IndexByte(" \t\r\n)^~", after[0]) >= 0:
		return `""`
	case strings.IndexByte("+-!&|:=<>/", after[0]) >= 0:
		// the term goes on with a character that is an operator at its
		// start.
		return `\`
	default:
		return ""
	}
}

// luceneRangeParts returns the parts of the range in q[from:to], the text
// between its brackets: each quoted bound, and the references outside of
// quotes.
func luceneRangeParts(q string, from, to int) []variable.String {
	var res []variable.String

	for i := from; i < to; i++ {
		if isLuceneBoundQuote(q, i) {
			end := min(lucenePhraseEnd(q, i), to)

			res = append(res, variable.String{
				From:      i + 1,
				To:        end,
				Backslash: true,
				Escape:    escapeLuceneBound,
				Needs:     _luceneBoundNeeds,
			})
			i = end

			continue
		}

		refs := _luceneReferencesPattern.FindString(q[i:to])
		if refs == "" {
			continue
		}

		end := i + len(refs)
		alone := (i == from || q[i-1] == ' ') && (end == to || q[end] == ' ')

		res = append(res, variable.String{
			From:  i,
			To:    end,
			Whole: true,
			Escape: func(v string) (string, bool) {
				if refs[0] == '\\' {
					v = v[1:]
				}

				// OpenSearch reads "" as two quotes here, not as no text.
				if v == "" && alone {
					return "", false
				}

				return escapeLuceneBound(v)
			},
			Needs: _luceneBoundNeeds,
		})
		i = end - 1
	}

	return res
}

// escapeLuceneTerm returns v written as one Lucene term, or as a part of
// one.
func escapeLuceneTerm(v string) string {
	switch v {
	case "AND", "OR", "NOT":
		return `\` + v
	default:
		return _luceneTermEscaper.Replace(v)
	}
}

// escapeLuceneBound returns v written as a bound of a Lucene range. It
// returns false for a *, which leaves the range open even when it is
// escaped.
func escapeLuceneBound(v string) (string, bool) {
	if v == "*" {
		return "", false
	}

	if v == "TO" {
		return `\TO`, true
	}

	return _luceneRangeEscaper.Replace(v), true
}

// escapeLuceneRegexp returns v written into a Lucene pattern, where it
// keeps its meaning as a regular expression. It returns false when v ends
// with a backslash, which would escape what follows it.
func escapeLuceneRegexp(v string) (string, bool) {
	if strings.HasSuffix(v, `\`) {
		return "", false
	}

	return _luceneSlashPattern.ReplaceAllStringFunc(v, func(m string) string {
		if m == "/" {
			return `\/`
		}

		return m
	}), true
}

// lucenePhraseEnd returns the offset of the quote that closes the phrase
// starting at q[from], or the length of q when none does.
func lucenePhraseEnd(q string, from int) int {
	for i := from + 1; i < len(q); i++ {
		switch q[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}

	return len(q)
}

// luceneRangeEnd returns the offset of the bracket that closes the range
// starting at q[from], or the length of q when none does.
func luceneRangeEnd(q string, from int) int {
	for i := from + 1; i < len(q); i++ {
		switch {
		case isLuceneBoundQuote(q, i):
			i = lucenePhraseEnd(q, i)
		case q[i] == ']', q[i] == '}':
			return i
		}
	}

	return len(q)
}

// isLuceneBoundQuote reports whether q[i], inside a range, is a quote that
// starts a quoted bound. A quote inside a bound is plain text.
func isLuceneBoundQuote(q string, i int) bool {
	return q[i] == '"' && (strings.IndexByte("[{ \t\r\n", q[i-1]) >= 0 || strings.HasSuffix(q[:i], "\u3000"))
}

// luceneRegexpEnd returns the offset after the pattern that starts with
// the slash at q[from], or 0 when no slash closes it. The first slash
// without a backslash before it closes the pattern. When there is none, the
// last slash does.
func luceneRegexpEnd(q string, from int) int {
	end := 0

	for i := from + 1; i < len(q); i++ {
		if q[i] != '/' {
			continue
		}

		end = i + 1

		if q[i-1] != '\\' {
			return end
		}
	}

	return end
}
