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

	// _victoriaLogsLookupTimeout caps the lookups of one fetch, so a slow
	// lookup cannot use up the time the page needs.
	_victoriaLogsLookupTimeout = 2 * time.Second

	// _victoriaLogsExactTime formats a lookup time with all nine digits.
	// VictoriaLogs reads a shorter time as the whole second or millisecond
	// it names.
	_victoriaLogsExactTime = "2006-01-02T15:04:05.000000000Z07:00"
)

// _victoriaLogsStreamIDPattern matches a stream ID, which goes into a lookup
// query unquoted.
var _victoriaLogsStreamIDPattern = regexp.MustCompile(`^[0-9a-f]+$`)

var (
	// _logsQLWordPattern matches a value that is a LogsQL token without
	// quotes. A leading minus would negate it.
	_logsQLWordPattern = regexp.MustCompile(`^[\p{L}\p{N}_.][\p{L}\p{N}_.\-+/]*$`)

	// _logsQLReservedPattern matches the words that LogsQL only reads as a
	// word to search for in quotes.
	_logsQLReservedPattern = regexp.MustCompile(
		`(?i)^(?:and|or|not|in|contains_all|contains_any|contains_common_case|equals_common_case|options)$`,
	)

	// _logsQLLogicalPattern matches the words that join or negate filters.
	_logsQLLogicalPattern = regexp.MustCompile(`(?i)^(?:and|or|not)$`)

	// _logsQLOperatorPattern matches a text that ends with an operator
	// which takes the token after it.
	_logsQLOperatorPattern = regexp.MustCompile(`(?i)(?:[:=~<>!]|(?:^|[\s(:])(?:-|and|or|not))\s*$`)

	// _logsQLTokenStartPattern matches a text that a new token can follow.
	_logsQLTokenStartPattern = regexp.MustCompile(`(?:^|[\s:=~<>!(\[{,|*]|(?:^|[\s(:!])-)$`)

	// _logsQLTokenEndPattern matches a text that can follow a whole token.
	_logsQLTokenEndPattern = regexp.MustCompile(`^(?:$|[\s:=~<>!)\]},|*])`)
)

// _victoriaLogsLevelFields are the fields a log's level is read from, the
// first one present winning. VictoriaLogs stores an OpenTelemetry log's
// level in severity.
var _victoriaLogsLevelFields = []string{"level", "detected_level", "lvl", "loglevel", "severity"}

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

	res, err := vl.fetchJSON[victoriaLogsHitsResponse](ctx, _victoriaLogsHitsPath, params, nil)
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

	return LogLine{
		Time:   t.UTC(),
		Level:  newLogLevel(parseVictoriaLogsLevel(labels, fields)),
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
// taking the fields in their order across every map.
func parseVictoriaLogsLevel(mm ...map[string]string) string {
	for _, f := range _victoriaLogsLevelFields {
		for _, m := range mm {
			if v := m[f]; v != "" {
				return v
			}
		}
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
// backticks. Outside of them the whole token around a value goes into
// quotes when it needs them.
func LogsQLStrings(q string) []variable.String {
	return variable.EscapedStrings(q, `"'`, func(q string, at, _ int) variable.String {
		from, to := logsQLTokenBounds(q, at)

		return variable.String{
			From:  from,
			To:    to,
			Whole: true,
			Escape: func(v string) (string, bool) {
				return logsQLToken(v, q[:from], q[to:])
			},
			Needs: "one word",
		}
	})
}

// logsQLTokenBounds returns the offsets of the token around the reference
// at q[at]. A sign or a slash belongs to the token unless it starts it,
// where a minus negates the token.
func logsQLTokenBounds(q string, at int) (int, int) {
	inToken := func(c byte) bool {
		return isWordByte(c) || c >= utf8.RuneSelf || c == '$' || c == '.'
	}
	joins := func(c byte) bool {
		return c == '-' || c == '+' || c == '/'
	}

	from, to := at, at
	for from > 0 && (inToken(q[from-1]) || (from > 1 && joins(q[from-1]) && inToken(q[from-2]))) {
		from--
	}

	for to < len(q) && (inToken(q[to]) || joins(q[to])) {
		to++
	}

	return from, to
}

// logsQLToken returns v written as one LogsQL token between the texts before
// and after it. It returns false when v would change how the query around it
// reads.
func logsQLToken(v, before, after string) (string, bool) {
	plain := _logsQLWordPattern.MatchString(v)
	operand := _logsQLOperatorPattern.MatchString(before)

	starts := _logsQLTokenStartPattern.MatchString(before)
	if starts && _logsQLReservedPattern.MatchString(v) {
		// a name in front of an argument list is meant as syntax.
		plain = strings.HasPrefix(strings.TrimSpace(after), "(") && !_logsQLLogicalPattern.MatchString(v)
	}

	// quotes would turn a function's name into a word.
	if !starts || !_logsQLTokenEndPattern.MatchString(after) {
		return v, plain || (v == "" && !operand)
	}

	// a word that is no operand may be syntax, such as the desc of a sort
	// pipe, which VictoriaLogs does not read in quotes.
	if !operand && (plain || v == "") {
		return v, true
	}

	prefix, body, suffix := "", v, ""

	// a * next to a quoted token is a wildcard, except in a regular
	// expression.
	if s, ok := strings.CutSuffix(v, "*"); ok && !strings.HasSuffix(strings.TrimSpace(before), "~") {
		body, suffix = s, "*"

		if s, ok = strings.CutPrefix(body, "*"); ok {
			prefix, body = "*", s
		}

		// LogsQL reads =* as an error, but not =""*.
		if body == "" && !strings.HasSuffix(before, "=") {
			return "*", true
		}
	}

	return prefix + strconv.Quote(body) + suffix, true
}
