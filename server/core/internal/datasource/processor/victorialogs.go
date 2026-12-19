package processor

import (
	"bufio"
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
	"unicode/utf8"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/datasource/credentials"
	"github.com/oxynote/oxynote/server/core/internal/variable"
)

const (
	// _victoriaLogsQueryPath returns the logs a query matches.
	_victoriaLogsQueryPath = "/select/logsql/query"

	// _victoriaLogsBuildinfoPath reports the VictoriaLogs version.
	_victoriaLogsBuildinfoPath = "/select/buildinfo"

	// _victoriaLogsHitsPath counts the logs a query matches per time
	// bucket.
	_victoriaLogsHitsPath = "/select/logsql/hits"

	// _victoriaLogsFieldNamesPath lists the field names of the logs a
	// query matches.
	_victoriaLogsFieldNamesPath = "/select/logsql/field_names"

	// _victoriaLogsStreamFieldNamesPath lists the stream field names of
	// the logs a query matches.
	_victoriaLogsStreamFieldNamesPath = "/select/logsql/stream_field_names"

	// _victoriaLogsFieldValuesPath lists the values one field takes in the
	// logs a query matches.
	_victoriaLogsFieldValuesPath = "/select/logsql/field_values"

	// _victoriaLogsMatchAll is the query that matches every log. The
	// endpoints refuse an empty one.
	_victoriaLogsMatchAll = "*"

	// _victoriaLogsTime is the field holding a log's time.
	_victoriaLogsTime = "_time"

	// _victoriaLogsMsg is the field holding a log's message.
	_victoriaLogsMsg = "_msg"

	// _victoriaLogsStream is the field holding a log's stream fields, as
	// {name="value",...}.
	_victoriaLogsStream = "_stream"

	// _victoriaLogsStreamID is the field holding a log's stream ID.
	_victoriaLogsStreamID = "_stream_id"

	// _victoriaLogsMaxLookupLen caps one lookup query, in bytes. VictoriaLogs
	// refuses a query over 16 KiB by default.
	_victoriaLogsMaxLookupLen = 15000

	// _victoriaLogsMaxQueryLen is the length of the longest query that
	// VictoriaLogs accepts by default, in bytes.
	_victoriaLogsMaxQueryLen = 16 << 10

	// _victoriaLogsLookupTimeout caps the lookups of one fetch, so a slow
	// lookup cannot use up the time the page needs.
	_victoriaLogsLookupTimeout = 2 * time.Second

	// _victoriaLogsLevelTimeout caps the count that reads levels from the
	// messages, so a slow one does not hold back the volume for long.
	_victoriaLogsLevelTimeout = 5 * time.Second

	// _victoriaLogsExactTime formats a lookup time with all nine digits.
	// VictoriaLogs reads a shorter time as the whole second or millisecond
	// it names.
	_victoriaLogsExactTime = "2006-01-02T15:04:05.000000000Z07:00"
)

// _victoriaLogsStreamIDPattern matches a stream ID, which goes into a lookup
// query unquoted.
var _victoriaLogsStreamIDPattern = regexp.MustCompile(`^[0-9a-f]+$`)

var (
	// _logsQLWordPattern matches a text that LogsQL reads as one word
	// without quotes, with an optional * at its end or on both ends.
	_logsQLWordPattern = regexp.MustCompile(
		`^(?:\*|[\p{L}\p{N}_.\-+/]+(?::+[\p{L}\p{N}_.\-+/]+)*\*?|\*[\p{L}\p{N}_.\-+/]+\*)$`,
	)

	// _logsQLMathWordPattern matches a name or a number without an operator
	// of the math pipe.
	_logsQLMathWordPattern = regexp.MustCompile(`^(?:-?\d)?[\p{L}\p{N}_.]*$`)

	// _logsQLLogicalPattern matches the words that join or negate filters.
	_logsQLLogicalPattern = regexp.MustCompile(`(?i)^(?:and|or|not)$`)

	// _logsQLFunctionPattern matches a text whose first word can name a filter
	// function. New versions add functions, but every longer name has an
	// underscore. VictoriaLogs v1.40.0 reads even "in-x (y)" as the function.
	_logsQLFunctionPattern = regexp.MustCompile(`(?i)^(?:exact|i|in|options|range|re|seq|\w*_\w*)(?:\W|$)`)

	// _logsQLMathPattern matches a text that ends in a math pipe.
	_logsQLMathPattern = regexp.MustCompile(`(?i)\|\s*(?:math|eval)\s[^|]*$`)

	// _logsQLValuePattern matches a text that ends in the value of a field or
	// in a range, where a colon is plain text.
	_logsQLValuePattern = regexp.MustCompile(`(?:[:=~<>]\s*!?[^\s()\[\]{},|]*|(?:\[|(?:^|[^\w.])_time\s*:\s*\()[^\])]*)$`)

	// _logsQLSignPattern matches a text that a negative number can follow.
	// After a colon, a minus negates the filter instead.
	_logsQLSignPattern = regexp.MustCompile(`(?i)(?:[=~<>]\s*|\[[^\])]*|\brange\s*\([^)]*)$`)

	// _logsQLComparisonPattern matches a text that ends with an operator which
	// takes any word after it as text. After a colon, not and the name of a
	// function are still syntax.
	_logsQLComparisonPattern = regexp.MustCompile(`[=~<>]\s*$`)

	// _logsQLOperatorPattern matches a text that ends with an operator
	// which takes the token after it.
	_logsQLOperatorPattern = regexp.MustCompile(`(?i)(?:[:=~<>!]|(?:^|[\s(:])(?:-|and|or|not))\s*$`)

	// _logsQLNumberPattern matches a text that ends where LogsQL reads a
	// number, after a comparison or in a range.
	_logsQLNumberPattern = regexp.MustCompile(`(?i)(?:[<>]=?|\brange\s*[(\[][^)\]]*)\s*$`)

	// _logsQLGroupPattern matches a text that starts with a separate group.
	_logsQLGroupPattern = regexp.MustCompile(`^\s+\(`)

	// _logsQLTokenStartPattern matches a text that a new token can follow.
	_logsQLTokenStartPattern = regexp.MustCompile(`(?:^|[\s:=~<>!(\[{,|*]|(?:^|[\s(:!])-)$`)

	// _logsQLTokenEndPattern matches a text that can follow a whole token.
	_logsQLTokenEndPattern = regexp.MustCompile(`^(?:$|[\s:=~<>!)\]},|*])`)
)

// _victoriaLogsLevelFields are the fields a log's level is read from, the
// first one present winning. VictoriaLogs stores an OpenTelemetry log's
// level in severity.
var _victoriaLogsLevelFields = []string{"level", "detected_level", "lvl", "loglevel", "severity"}

// _pinoLevels maps the level numbers of pino and bunyan to level names.
var _pinoLevels = map[string]string{
	"10": "trace",
	"20": "debug",
	"30": "info",
	"40": "warn",
	"50": "error",
	"60": "fatal",
}

// _victoriaLogsLevelNames are the level names a message is searched for.
var _victoriaLogsLevelNames = slices.Sorted(maps.Keys(_logLevelNames))

var (
	// _victoriaLogsLogfmtPattern matches a key=value pair of a logfmt message.
	// The value is in group 2 when quoted and in group 3 when bare. A quoted
	// value is matched whole, so a pair inside it is not read as a field.
	_victoriaLogsLogfmtPattern = regexp.MustCompile(`(?:^| )([^ =]+)=(?:"((?:[^"\\]|\\.)*)"|([^ ]+))`)

	// _victoriaLogsLevelPattern matches a word written as a level: ERROR,
	// [error] or error:. The extract_regexp pipe writes each group to the
	// field of the same name, so both names must be level fields.
	_victoriaLogsLevelPattern = regexp.MustCompile(fmt.Sprintf(
		`\b(?:(?P<level>%s)\b|(?P<lvl>(?i:%s))[\]:])`,
		strings.ToUpper(strings.Join(_victoriaLogsLevelNames, "|")),
		strings.Join(_victoriaLogsLevelNames, "|"),
	))
)

// _victoriaLogsLevelPipes are the pipes that read the level of a log stored
// without one from its message, as parseVictoriaLogsMessageLevel does.
var _victoriaLogsLevelPipes = createVictoriaLogsLevelPipes()

// ErrVictoriaLogsNoTime is returned when the query returns a row without
// a time, such as the rows of a stats pipe.
var ErrVictoriaLogsNoTime = NewInvalidQueryError("the query returned a row without _time")

// VictoriaLogs represents a VictoriaLogs data source processor.
type VictoriaLogs struct {
	httpClient

	// log is the structured logger.
	log *slog.Logger
}

// NewVictoriaLogs creates a new VictoriaLogs data source processor.
func NewVictoriaLogs(log *slog.Logger, inp Input) *VictoriaLogs {
	return &VictoriaLogs{
		inp: inp,
		log: log,
	}
}

// Close closes the idle connections of the data source's own transport.
func (vl *VictoriaLogs) Close() error {
	vl.transport.close()

	return nil
}

// TestConnection tests the connection to the VictoriaLogs data source by
// reading its version.
func (vl *VictoriaLogs) TestConnection(ctx context.Context) (ConnectionStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	client, err := vl.authClient()
	if err != nil {
		if errors.Is(err, credentials.ErrInvalidCACertificate) {
			return ConnectionStatusInvalidCACertificate, nil
		}

		return "", err
	}

	status, body, err := vl.doRequest(ctx, client, http.MethodGet, _victoriaLogsBuildinfoPath, nil, nil)
	if err != nil {
		return ConnectionStatusUnreachable, nil
	}

	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ConnectionStatusUnauthorized, nil
	case status != http.StatusOK:
		return ConnectionStatusUnreachable, nil
	}

	var res struct {
		// Data specifies the build VictoriaLogs reports.
		Data struct {
			// Version specifies the VictoriaLogs version.
			Version string `json:"version"`
		} `json:"data"`
	}

	// a 200 without a version comes from something other than
	// VictoriaLogs.
	if json.Unmarshal(body, &res) != nil || res.Data.Version == "" {
		return ConnectionStatusUnreachable, nil
	}

	return ConnectionStatusSuccess, nil
}

// Logs reads one page of the logs a LogsQL query matches in the window.
func (vl *VictoriaLogs) Logs(ctx context.Context, q string, tr TimeRange, page LogsPage) (*LogsResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	return PageLogs(ctx, vl.fetchLines(q, tr.To), tr, page, time.Nanosecond)
}

// LogsVolume counts the logs a LogsQL query matches per time bucket,
// split by level. A bucket starting at t covers [t, t + step). The first
// and last bucket are whole, so they can count logs just outside the
// window.
func (vl *VictoriaLogs) LogsVolume(ctx context.Context, q string, tr TimeRange) (*QueryResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	buckets := tr.VolumeBuckets()
	params := createVictoriaLogsWindowParams(q, buckets.Range())
	// the whole buckets can end past the window, so time keeps relative
	// filters on the window's end, as the lines do.
	params.Set("time", tr.To.UTC().Format(time.RFC3339Nano))
	params.Set("step", formatInterval(buckets.Step))

	for _, f := range _victoriaLogsLevelFields {
		params.Add("field", f)
	}

	res, err := vl.fetchHits(ctx, params)
	if err != nil {
		return nil, err
	}

	counts := LogVolume{}

	for _, h := range res.Hits {
		lvl := newLogLevel(parseVictoriaLogsLevel(h.Fields))

		for i, ts := range h.Timestamps {
			if i < len(h.Values) {
				counts.Add(lvl, ts.Unix(), h.Values[i])
			}
		}
	}

	return counts.Result(buckets), nil
}

// fetchHits counts the logs of params by their stored level. When some have
// none, it counts again with the level read from the message. If that fails,
// it keeps the first count.
func (vl *VictoriaLogs) fetchHits(ctx context.Context, params url.Values) (victoriaLogsHitsResponse, error) {
	stored, err := vl.fetchJSON[victoriaLogsHitsResponse](ctx, _victoriaLogsHitsPath, params, nil)
	if err != nil || !stored.missesLevel() {
		return stored, err
	}

	ctx, cancel := context.WithTimeout(ctx, _victoriaLogsLevelTimeout)
	defer cancel()

	// the pipes go on their own line, because a # comment at the end of the
	// query would hide them.
	detected := maps.Clone(params)
	detected.Set("query", params.Get("query")+"\n"+_victoriaLogsLevelPipes)

	res, err := vl.fetchJSON[victoriaLogsHitsResponse](ctx, _victoriaLogsHitsPath, detected, nil)
	if err != nil {
		vl.log.WarnContext(ctx, "cannot read levels from messages", slog.String("error", err.Error()))

		return stored, nil
	}

	return res, nil
}

// LogFields lists the field names the logs a LogsQL query matches carry in
// the window, every log when q is empty. Stream fields are labels.
func (vl *VictoriaLogs) LogFields(ctx context.Context, q string, tr TimeRange) (*LogFieldsResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	params := createVictoriaLogsWindowParams(q, tr)

	streams, err := vl.fetchJSON[victoriaLogsListResponse](ctx, _victoriaLogsStreamFieldNamesPath, params, nil)
	if err != nil {
		return nil, err
	}

	all, err := vl.fetchJSON[victoriaLogsListResponse](ctx, _victoriaLogsFieldNamesPath, params, nil)
	if err != nil {
		return nil, err
	}

	labels := streams.names()
	res := &LogFieldsResult{Fields: make([]LogField, 0, len(all.Values))}

	for _, name := range slices.Sorted(slices.Values(labels)) {
		res.Fields = append(res.Fields, LogField{Name: name, Kind: LogFieldKindLabel})
	}

	var fields []string

	for _, name := range all.names() {
		if !slices.Contains(labels, name) && !isVictoriaLogsInternal(name) {
			fields = append(fields, name)
		}
	}

	for _, name := range slices.Sorted(slices.Values(fields)) {
		res.Fields = append(res.Fields, LogField{Name: name, Kind: LogFieldKindField})
	}

	return res, nil
}

// LogFieldValues lists the values one field takes in the logs a LogsQL
// query matches in the window, every log when q is empty. A value is
// counted unless the list was cut, as VictoriaLogs then counts none. The
// logs without the field, which VictoriaLogs lists as an empty value, are
// left out.
func (vl *VictoriaLogs) LogFieldValues(ctx context.Context, field, q string, tr TimeRange) (*LogFieldValuesResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	params := createVictoriaLogsWindowParams(q, tr)
	params.Set("field", field)
	params.Set("limit", strconv.Itoa(_maxLogFieldValues))

	values, err := vl.fetchJSON[victoriaLogsListResponse](ctx, _victoriaLogsFieldValuesPath, params, nil)
	if err != nil {
		return nil, err
	}

	res := &LogFieldValuesResult{Values: make([]LogFieldValue, 0, len(values.Values))}

	listed := slices.DeleteFunc(values.Values, func(v victoriaLogsValue) bool { return v.Value == "" })

	for _, v := range listed[:min(len(listed), _maxLogFieldValues)] {
		res.Values = append(res.Values, LogFieldValue{Value: v.Value, Count: null.NewInt(v.Hits, v.Hits > 0)})
	}

	return res, nil
}

// fetchLines returns the fetcher that reads q's logs from VictoriaLogs,
// with relative filters such as _time:5m counted back from at.
//
// The limit arg picks the newest logs. Only v1.54.0 can pick the oldest
// with it, so an asc read picks them with a sort pipe after q instead.
// The pipe goes on its own line, because a # comment at the end of q
// would hide it.
func (vl *VictoriaLogs) fetchLines(q string, at time.Time) LogsFetcher {
	return func(ctx context.Context, from, end time.Time, limit int, order LogsOrder) ([]LogLine, error) {
		params := createVictoriaLogsWindowParams(q, TimeRange{From: from, To: end})

		// relative filters count back from the time arg, which is end when
		// unset. A page moves end, so time stays at the window's end.
		params.Set("time", at.UTC().Format(time.RFC3339Nano))

		if order == LogsOrderAsc {
			params.Set("query", fmt.Sprintf("%s\n| sort by (%s asc) limit %d", params.Get("query"), _victoriaLogsTime, limit))
		} else {
			params.Set("limit", strconv.Itoa(limit))
		}

		rows, err := vl.fetchRows(ctx, http.MethodGet, params)
		if err != nil {
			return nil, err
		}

		stored := vl.fetchStoredRows(ctx, rows)

		lines := make([]LogLine, 0, len(rows))

		for _, row := range rows {
			line, err := row.logLine()
			if err != nil {
				return nil, err
			}

			key, ok := row.key()
			if s, found := stored[key]; ok && found {
				s.splitLine(&line)
			}

			lines = append(lines, line)
		}

		// before v1.53.0 the sort pipe can return logs out of order after
		// pipes such as unpack_json, so they are sorted here.
		order.SortLines(lines)

		return lines, nil
	}
}

// fetchStoredRows returns the stored copy of each row, read without the
// query's pipes, because VictoriaLogs mixes stored fields with the ones
// the query made. A row with no copy, or with several, is left out.
func (vl *VictoriaLogs) fetchStoredRows(ctx context.Context, rows []victoriaLogsRow) map[victoriaLogsRowKey]victoriaLogsRow {
	// a whole timestamp group can hold _maxTimestampGroup rows. Its lines
	// stay unsplit, as after a failed lookup, instead of taking dozens of
	// lookups. Most could not be split anyway, because lines that share a
	// stream and a time share a key.
	if len(rows) > _maxLogsLimit+1 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, _victoriaLogsLookupTimeout)
	defer cancel()

	copies := map[victoriaLogsRowKey][]victoriaLogsRow{}

	for _, lookup := range newVictoriaLogsLookups(rows) {
		found, err := vl.fetchRows(ctx, http.MethodPost, createVictoriaLogsWindowParams(lookup.query, lookup.tr))
		if err != nil {
			// the page still loads, only with its fields unsplit.
			vl.log.WarnContext(ctx, "cannot read stored logs", slog.String("error", err.Error()))

			return nil
		}

		for _, f := range found {
			if key, ok := f.key(); ok {
				copies[key] = append(copies[key], f)
			}
		}
	}

	stored := make(map[victoriaLogsRowKey]victoriaLogsRow, len(copies))

	for key, cc := range copies {
		if len(cc) == 1 {
			stored[key] = cc[0]
		}
	}

	return stored
}

// fetchRows reads the rows of the query endpoint, one JSON row per line.
func (vl *VictoriaLogs) fetchRows(ctx context.Context, method string, params url.Values) ([]victoriaLogsRow, error) {
	body, err := vl.fetch(ctx, method, _victoriaLogsQueryPath, params, nil)
	if err != nil {
		return nil, err
	}

	var rows []victoriaLogsRow

	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(nil, _maxHTTPResponseSize)

	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}

		var row victoriaLogsRow

		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			return nil, fmt.Errorf("decoding victorialogs log: %w", err)
		}

		rows = append(rows, row)
	}

	if err := sc.Err(); err != nil {
		// NOCOV: the body is in memory and under the scanner's cap.
		return nil, fmt.Errorf("reading victorialogs logs: %w", err)
	}

	return rows, nil
}

// victoriaLogsRowKey identifies a stored log by its stream and time.
type victoriaLogsRowKey struct {
	// streamID specifies the log's stream.
	streamID string

	// time specifies the log's time.
	time time.Time
}

// victoriaLogsLookup is one query that reads the stored copies of part of
// a page's logs, and the window they fall in.
type victoriaLogsLookup struct {
	// query specifies the filter that matches each log by stream and time.
	query string

	// tr specifies the window, which ends just after the newest log.
	tr TimeRange
}

// newVictoriaLogsLookups returns the queries that read the stored copies
// of the rows, each under _victoriaLogsMaxLookupLen. A row without a valid
// key has no copy to read. Rows that share a key, such as the rows of an
// unroll pipe, get one term. Two lookups would each return the stored log,
// and it would look like two copies.
func newVictoriaLogsLookups(rows []victoriaLogsRow) []victoriaLogsLookup {
	var lookups []victoriaLogsLookup

	seen := map[victoriaLogsRowKey]struct{}{}

	for _, row := range rows {
		key, ok := row.key()
		if !ok {
			continue
		}

		if _, found := seen[key]; found {
			continue
		}

		seen[key] = struct{}{}

		term := fmt.Sprintf(
			"(%s:%s %s:%s)",
			_victoriaLogsStreamID,
			key.streamID,
			_victoriaLogsTime,
			key.time.Format(_victoriaLogsExactTime),
		)
		end := key.time.Add(time.Nanosecond)

		n := len(lookups)
		if n == 0 || len(lookups[n-1].query)+len(" or ")+len(term) > _victoriaLogsMaxLookupLen {
			lookups = append(lookups, victoriaLogsLookup{
				query: term,
				tr:    TimeRange{From: key.time, To: end},
			})

			continue
		}

		l := &lookups[n-1]
		l.query += " or " + term

		if key.time.Before(l.tr.From) {
			l.tr.From = key.time
		}

		if end.After(l.tr.To) {
			l.tr.To = end
		}
	}

	return lookups
}

// victoriaLogsHitsResponse is the answer of the hits endpoint.
type victoriaLogsHitsResponse struct {
	// Hits specifies one series per distinct set of level fields.
	Hits []struct {
		// Fields specifies the level fields of the series.
		Fields map[string]string `json:"fields"`

		// Timestamps specifies the start of each bucket.
		Timestamps []time.Time `json:"timestamps"`

		// Values specifies the count of each bucket.
		Values []float64 `json:"values"`
	} `json:"hits"`
}

// missesLevel reports whether some of the counted logs have no level.
func (vhr victoriaLogsHitsResponse) missesLevel() bool {
	for _, h := range vhr.Hits {
		if parseVictoriaLogsLevel(h.Fields) == "" {
			return true
		}
	}

	return false
}

// victoriaLogsValue is one name or value of a listing, with how many logs
// carry it.
type victoriaLogsValue struct {
	// Value specifies the name or value.
	Value string `json:"value"`

	// Hits specifies how many logs carry it. It is zero when VictoriaLogs
	// cut the listing.
	Hits int64 `json:"hits"`
}

// victoriaLogsListResponse is the answer to a request that lists names or
// values.
type victoriaLogsListResponse struct {
	// Values specifies the names or values.
	Values []victoriaLogsValue `json:"values"`
}

// names returns the listed names, in their order.
func (vlr victoriaLogsListResponse) names() []string {
	names := make([]string, 0, len(vlr.Values))

	for _, v := range vlr.Values {
		names = append(names, v.Value)
	}

	return names
}

// victoriaLogsRow is one log as the query endpoint returns it, every
// field a string.
type victoriaLogsRow map[string]string

// key returns the row's stream and time, and whether both are valid. A
// query can drop or rewrite either field.
func (vr victoriaLogsRow) key() (victoriaLogsRowKey, bool) {
	id := vr[_victoriaLogsStreamID]

	t, err := time.Parse(time.RFC3339Nano, vr[_victoriaLogsTime])
	if err != nil || !_victoriaLogsStreamIDPattern.MatchString(id) {
		return victoriaLogsRowKey{}, false
	}

	return victoriaLogsRowKey{streamID: id, time: t.UTC()}, true
}

// splitLine moves each field of line that the stored row lacks, or holds
// with another value, from Fields to Parsed.
func (vr victoriaLogsRow) splitLine(line *LogLine) {
	parsed := map[string]string{}

	for k, v := range line.Fields {
		if s, ok := vr[k]; !ok || s != v {
			parsed[k] = v
			delete(line.Fields, k)
		}
	}

	if len(parsed) > 0 {
		line.Parsed = parsed
	}

	line.StoredFieldsOnly = true
}

// logLine returns the row as a normalized line.
func (vr victoriaLogsRow) logLine() (LogLine, error) {
	raw, ok := vr[_victoriaLogsTime]
	if !ok {
		return LogLine{}, ErrVictoriaLogsNoTime
	}

	// a pipe can overwrite _time and _stream, so a value that does not
	// parse is the query's fault.
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return LogLine{}, NewInvalidQueryError(fmt.Sprintf("the query returned a _time that is not a time: %q", raw))
	}

	labels, err := parseVictoriaLogsStream(vr[_victoriaLogsStream])
	if err != nil {
		return LogLine{}, NewInvalidQueryError(err.Error())
	}

	fields := make(map[string]string, len(vr))

	for k, v := range vr {
		if _, ok := labels[k]; !ok && !isVictoriaLogsInternal(k) {
			fields[k] = v
		}
	}

	lvl := parseVictoriaLogsLevel(labels, fields)
	if lvl == "" {
		lvl = parseVictoriaLogsMessageLevel(vr[_victoriaLogsMsg])
	}

	return LogLine{
		Time:   t.UTC(),
		Level:  newLogLevel(lvl),
		Line:   vr[_victoriaLogsMsg],
		Labels: labels,
		Fields: fields,
	}, nil
}

// parseVictoriaLogsStream returns the fields of a stream written as
// {name="value",...}, each value a quoted Go string.
func parseVictoriaLogsStream(raw string) (map[string]string, error) {
	labels := map[string]string{}

	rest, ok := strings.CutPrefix(raw, "{")
	if !ok {
		if raw == "" {
			return labels, nil
		}

		return nil, fmt.Errorf("victorialogs stream %q does not start with {", raw)
	}

	for rest != "}" {
		name, after, found := strings.Cut(rest, "=")
		if !found || name == "" {
			return nil, fmt.Errorf("victorialogs stream %q has a field without a name", raw)
		}

		quoted, err := strconv.QuotedPrefix(after)
		if err != nil {
			return nil, fmt.Errorf("parsing victorialogs stream %q: %w", raw, err)
		}

		value, err := strconv.Unquote(quoted)
		if err != nil {
			// NOCOV: QuotedPrefix only returns what Unquote accepts.
			return nil, fmt.Errorf("parsing victorialogs stream %q: %w", raw, err)
		}

		labels[name] = value
		rest = after[len(quoted):]

		if next, ok := strings.CutPrefix(rest, ","); ok {
			rest = next
		} else if rest != "}" {
			return nil, fmt.Errorf("victorialogs stream %q is not closed", raw)
		}
	}

	return labels, nil
}

// parseVictoriaLogsLevel returns the first non-empty level field in mm,
// taking the fields in their order across every map. A pino number is
// returned as its name.
func parseVictoriaLogsLevel(mm ...map[string]string) string {
	for _, f := range _victoriaLogsLevelFields {
		for _, m := range mm {
			v := m[f]
			if v == "" {
				continue
			}

			// severity holds OpenTelemetry numbers, where 20 is an error.
			if name, ok := _pinoLevels[v]; ok && f != "severity" {
				return name
			}

			return v
		}
	}

	return ""
}

// parseVictoriaLogsMessageLevel returns the level written in a message: in a
// level field of a JSON or logfmt message, or else in the first word written
// as a level. The words of a JSON message are not searched.
func parseVictoriaLogsMessageLevel(msg string) string {
	fields := map[string]string{}

	if strings.HasPrefix(msg, "{") {
		var obj map[string]any

		if json.Unmarshal([]byte(msg), &obj) != nil {
			return ""
		}

		for _, f := range _victoriaLogsLevelFields {
			switch v := obj[f].(type) {
			case string:
				fields[f] = v
			case float64:
				fields[f] = strconv.FormatFloat(v, 'f', -1, 64)
			}
		}

		return parseVictoriaLogsLevel(fields)
	}

	for _, m := range _victoriaLogsLogfmtPattern.FindAllStringSubmatch(msg, -1) {
		fields[m[1]] = m[2] + m[3]
	}

	if lvl := parseVictoriaLogsLevel(fields); lvl != "" {
		return lvl
	}

	if m := _victoriaLogsLevelPattern.FindStringSubmatch(msg); m != nil {
		return m[1] + m[2]
	}

	return ""
}

// isVictoriaLogsInternal reports whether a field is one VictoriaLogs
// keeps for itself, which the line carries in its own place.
func isVictoriaLogsInternal(name string) bool {
	switch name {
	case _victoriaLogsTime, _victoriaLogsMsg, _victoriaLogsStream, _victoriaLogsStreamID:
		return true
	default:
		return false
	}
}

// createVictoriaLogsLevelPipes returns the pipes of _victoriaLogsLevelPipes.
// Each one runs only on the logs that have no level yet. The contains_any
// filter skips most messages much faster than the pattern does.
func createVictoriaLogsLevelPipes() string {
	words := make([]string, 0, len(_victoriaLogsLevelNames))

	for _, name := range _victoriaLogsLevelNames {
		words = append(words, name+", "+strings.ToUpper(name)+", "+strings.ToUpper(name[:1])+name[1:])
	}

	return fmt.Sprintf(
		`| unpack_json if (%[1]s _msg:="{"*) from _msg fields (%[2]s)
| unpack_logfmt if (%[1]s !_msg:="{"*) from _msg fields (%[2]s)
| extract_regexp if (%[1]s !_msg:="{"* _msg:contains_any(%[3]s)) %[4]q from _msg`,
		strings.Join(_victoriaLogsLevelFields, `:"" `)+`:""`,
		strings.Join(_victoriaLogsLevelFields, ", "),
		strings.Join(words, ", "),
		_victoriaLogsLevelPattern,
	)
}

// createVictoriaLogsWindowParams returns the params that scope a request
// to the window and to q, every log when q is empty. The end is exclusive.
func createVictoriaLogsWindowParams(q string, tr TimeRange) url.Values {
	return url.Values{
		"query": {cmp.Or(q, _victoriaLogsMatchAll)},
		"start": {tr.From.UTC().Format(time.RFC3339Nano)},
		"end":   {tr.To.UTC().Format(time.RFC3339Nano)},
	}
}

// LogsQLStrings returns the parts of q, a LogsQL query, that a value is
// escaped for. A token is quoted in double quotes, single quotes or
// backticks. Outside of them a value has to be one word.
func LogsQLStrings(q string) []variable.String {
	parts := variable.EscapedStrings(q, `"'`, false, func(q string, at int) variable.String {
		from, to := wordAround(q, at, func(i int) bool {
			return isWordByte(q[i]) || q[i] >= utf8.RuneSelf || q[i] == '$' || q[i] == '.'
		})

		return variable.String{
			From:  from,
			To:    to,
			Whole: true,
			Escape: func(v string) (string, bool) {
				return logsQLWord(strings.TrimSpace(v), q[:from], q[to:])
			},
			Needs: "one word or number, as the variable is not in quotes",
		}
	})

	for i, part := range parts {
		// a value takes longer to check in a longer query.
		if len(q) > _victoriaLogsMaxQueryLen {
			parts[i].Whole = false
			parts[i].Needs = "in a query of at most 16 KiB"
			parts[i].Escape = func(string) (string, bool) { return "", false }

			continue
		}

		// VictoriaLogs exits on a lone minus in quotes here, but it refuses
		// one without quotes.
		if part.Whole || !_logsQLNumberPattern.MatchString(q[:part.From-1]) {
			continue
		}

		minus := strings.Contains(q[part.From:part.To], "-")

		parts[i].Needs = "a number"
		parts[i].Escape = func(v string) (string, bool) {
			res, ok := part.Escape(v)

			return res, ok && v != "-" && (v != "" || !minus)
		}
	}

	return parts
}

// logsQLWord returns v written without quotes between the texts before and
// after it. It returns false when LogsQL would read v as more than one word.
func logsQLWord(v, before, after string) (string, bool) {
	starts := _logsQLTokenStartPattern.MatchString(before)

	if v == "" {
		// a minus after the value would negate the rest.
		if starts && strings.HasPrefix(after, "-") {
			return "", false
		}

		// the operator would take the next word instead.
		if _logsQLOperatorPattern.MatchString(before) {
			return `""`, true
		}

		return "", true
	}

	if _logsQLMathPattern.MatchString(before) {
		return v, _logsQLMathWordPattern.MatchString(v)
	}

	compared := _logsQLComparisonPattern.MatchString(before)

	switch {
	case !_logsQLWordPattern.MatchString(v),
		!compared && _logsQLLogicalPattern.MatchString(v),
		// the name of a function would take the group as its arguments.
		!compared && _logsQLFunctionPattern.MatchString(v) && _logsQLGroupPattern.MatchString(after),
		v[0] == '-' && !_logsQLSignPattern.MatchString(before),
		strings.Contains(v, ":") && !_logsQLValuePattern.MatchString(before),
		len(v) > 1 && v[0] == '*' && !starts,
		strings.HasSuffix(v, "*") && !_logsQLTokenEndPattern.MatchString(after):
		return "", false
	default:
		return v, true
	}
}
