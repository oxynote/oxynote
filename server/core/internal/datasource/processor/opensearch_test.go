package processor

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/orlangure/gnomock"
	"github.com/oxynote/oxynote/server/core/internal/datasource/credentials"
	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// _openSearchDateIndex holds the corpus with its time in ms.
	_openSearchDateIndex = "logs-date"

	// _openSearchNanosIndex holds the corpus with its time in ns.
	_openSearchNanosIndex = "logs-nanos"

	// _openSearchUntimedIndex holds one log and does not map the time field.
	_openSearchUntimedIndex = "logs-untimed"
)

// _openSearchImages are the images the integration tests run against:
// the oldest supported and the newest OpenSearch, then Elasticsearch.
var _openSearchImages = []string{
	"opensearchproject/opensearch:1.3.20",
	"opensearchproject/opensearch:3.10.1",
	"elasticsearch:8.19.26",
	"elasticsearch:9.6.0",
}

// _openSearchAddrs maps an image to the address of its container.
var _openSearchAddrs = map[string]string{}

// startOpenSearch starts a container of the given image holding the
// corpus, with security off.
func startOpenSearch(image string, corpus []corpusLine) (*gnomock.Container, error) {
	// each engine ignores the other's variables, but a variable with dots
	// is a setting, and OpenSearch refuses one it does not know.
	security := "DISABLE_SECURITY_PLUGIN=true"
	if strings.HasPrefix(image, "elasticsearch:") {
		security = "xpack.security.enabled=false"
	}

	return gnomock.StartCustom(
		"docker.io/"+image,
		gnomock.DefaultTCP(9200),
		gnomock.WithEnv("discovery.type=single-node"),
		gnomock.WithEnv(security),
		gnomock.WithEnv("DISABLE_INSTALL_DEMO_CONFIG=true"),
		gnomock.WithEnv("OPENSEARCH_JAVA_OPTS=-Xms512m -Xmx512m"),
		gnomock.WithEnv("ES_JAVA_OPTS=-Xms512m -Xmx512m"),
		gnomock.WithTimeout(3*time.Minute),
		gnomock.WithHealthCheck(func(ctx context.Context, c *gnomock.Container) error {
			// opensearch refuses an empty content type, even without a body.
			_, err := containerRequest(ctx, http.MethodGet, "http://"+c.DefaultAddress()+"/_cluster/health", "application/json", nil)

			return err
		}),
		gnomock.WithInit(func(ctx context.Context, c *gnomock.Container) error {
			return pushOpenSearchCorpus(ctx, c.DefaultAddress(), corpus)
		}),
	)
}

// pushOpenSearchCorpus loads the corpus into an index that keeps its time
// in ms and one that keeps it in ns. Every other field is mapped
// dynamically, as text with a keyword copy. A third index holds one log
// without a time, which logs-* matches too. The load refreshes the
// indices, so the logs are readable once it returns.
func pushOpenSearchCorpus(ctx context.Context, addr string, corpus []corpusLine) error {
	var body bytes.Buffer

	enc := json.NewEncoder(&body)

	for _, index := range []string{_openSearchDateIndex, _openSearchNanosIndex} {
		timeType := "date"
		if index == _openSearchNanosIndex {
			timeType = "date_nanos"
		}

		mapping := fmt.Sprintf(`{"mappings":{"properties":{"@timestamp":{"type":%q}}}}`, timeType)
		if _, err := containerRequest(ctx, http.MethodPut, "http://"+addr+"/"+index, "application/json", []byte(mapping)); err != nil {
			return err
		}

		for _, l := range corpus {
			if err := enc.Encode(map[string]any{"index": map[string]string{"_index": index}}); err != nil {
				return err
			}

			if err := enc.Encode(map[string]string{
				"@timestamp":   l.Time.Format(time.RFC3339Nano),
				"message":      l.Message,
				"service_name": l.Service,
				"env":          "prod",
				"level":        l.Level,
				"trace_id":     l.TraceID,
				"seq":          strconv.Itoa(l.Seq),
			}); err != nil {
				return err
			}
		}
	}

	if err := enc.Encode(map[string]any{"index": map[string]string{"_index": _openSearchUntimedIndex}}); err != nil {
		return err
	}

	if err := enc.Encode(map[string]string{"message": "no time"}); err != nil {
		return err
	}

	res, err := containerRequest(ctx, http.MethodPost, "http://"+addr+"/_bulk?refresh=true", "application/x-ndjson", body.Bytes())
	if err != nil {
		return err
	}

	var answer struct {
		Errors bool `json:"errors"`
	}

	if err := json.Unmarshal(res, &answer); err != nil {
		return err
	}

	if answer.Errors {
		return fmt.Errorf("opensearch refused some logs: %s", res[:min(len(res), 2000)])
	}

	return nil
}

// prepOpenSearch returns a processor reading the index of the container of
// the given image.
func prepOpenSearch(t *testing.T, image string, settings OpenSearchSettings) *OpenSearch {
	t.Helper()

	return NewOpenSearch(slog.New(slog.DiscardHandler), prepHTTPInput(t, "http://"+_openSearchAddrs[image], nil), settings)
}

// prepOpenSearchHandler returns a processor reading the index "logs" from
// the handler.
func prepOpenSearchHandler(t *testing.T, h http.Handler) *OpenSearch {
	t.Helper()

	return NewOpenSearch(slog.New(slog.DiscardHandler), prepHTTPInput(t, "", h), OpenSearchSettings{Index: "logs"})
}

// openSearchAnswer is the status and body an endpoint answers with.
type openSearchAnswer struct {
	Status int
	Body   string
}

// openSearchHandler answers each endpoint of the index "logs" with the
// given status and body.
func openSearchHandler(answers map[string]openSearchAnswer) http.Handler {
	mux := http.NewServeMux()

	for endpoint, a := range answers {
		mux.Handle("/logs/"+endpoint, testutil.JSONHandler("/logs/"+endpoint, a.Status, a.Body))
	}

	return mux
}

// openSearchSearchHandler answers the field caps of the index "logs" with
// caps, and a search with answer once check has seen the search's body.
func openSearchSearchHandler(t *testing.T, caps string, check func(body map[string]any), answer string) http.Handler {
	t.Helper()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := caps

		if r.URL.Path == "/logs/_search" {
			check(decodeOpenSearchRequest(t, r))

			body = answer
		}

		_, err := w.Write([]byte(body))
		assert.NoError(t, err)
	})
}

// openSearchTestdata returns a recorded answer from testdata, such as
// opensearch/forbidden.json.
func openSearchTestdata(t *testing.T, name string) string {
	t.Helper()

	data, err := os.ReadFile("testdata/" + name) //nolint:gosec // the name is one of this package's own fixtures
	require.NoError(t, err)

	return string(data)
}

// decodeOpenSearchRequest decodes the JSON body of a request.
func decodeOpenSearchRequest(t *testing.T, r *http.Request) map[string]any {
	t.Helper()

	data, err := io.ReadAll(r.Body)
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, json.Unmarshal(data, &body))

	return body
}

// walkOpenSearch pages through the window with Logs from the first page,
// then back from the last page through the previous cursors. It returns
// the lines of each walk.
func walkOpenSearch(t *testing.T, o *OpenSearch, q string, tr TimeRange, page LogsPage) ([]LogLine, []LogLine) {
	t.Helper()

	walk := func(page LogsPage) ([]LogLine, *LogsResult) {
		var lines []LogLine

		for {
			res, err := o.Logs(t.Context(), q, tr, page)
			require.NoError(t, err)

			lines = append(lines, res.Lines...)

			if !res.NextCursor.Valid {
				return lines, res
			}

			page.Cursor = res.NextCursor
		}
	}

	lines, last := walk(page)

	back := make([]LogLine, 0, len(lines))
	for _, l := range slices.Backward(last.Lines) {
		back = append(back, l)
	}

	if last.PreviousCursor.Valid {
		more, _ := walk(LogsPage{Limit: page.Limit, Order: oppositeLogsOrder(page.Order), Cursor: last.PreviousCursor})
		back = append(back, more...)
	}

	return lines, back
}

// assertOpenSearchCorpusLines checks that lines are in the given order and
// hold each wanted line copies times. Each copy has the line's time cut to
// unit, its level, message and fields.
func assertOpenSearchCorpusLines(
	t *testing.T,
	order LogsOrder,
	want map[string]corpusLine,
	lines []LogLine,
	unit time.Duration,
	copies int,
) {
	t.Helper()

	assertLinesOrdered(t, order, lines)
	require.Len(t, lines, copies*len(want), "a line was read twice or missed")

	got := map[string][]LogLine{}

	for _, l := range lines {
		got[l.Fields["seq"]] = append(got[l.Fields["seq"]], l)
	}

	for seq, w := range want {
		require.Len(t, got[seq], copies, "line %s", seq)

		for _, g := range got[seq] {
			assert.True(t, w.Time.Truncate(unit).Equal(g.Time), "line %s time", seq)
			assert.Equal(t, newLogLevel(w.Level), g.Level, "line %s level", seq)
			assert.Equal(t, w.Message, g.Line, "line %s message", seq)
			assert.Equal(t, map[string]string{
				"service_name": w.Service,
				"env":          "prod",
				"level":        w.Level,
				"trace_id":     w.TraceID,
				"seq":          seq,
			}, g.Fields, "line %s fields", seq)
		}
	}
}

func Test_NewOpenSearch(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Settings OpenSearchSettings
		Result   OpenSearchSettings
	}{
		"Index only": {
			Settings: OpenSearchSettings{Index: "logs-*"},
			Result:   OpenSearchSettings{Index: "logs-*", TimeField: "@timestamp", MessageField: "message"},
		},
		"Every field": {
			Settings: OpenSearchSettings{Index: "logs-*", TimeField: "ts", MessageField: "msg", LevelField: "lvl"},
			Result:   OpenSearchSettings{Index: "logs-*", TimeField: "ts", MessageField: "msg", LevelField: "lvl"},
		},
		"Level field named with its keyword suffix": {
			Settings: OpenSearchSettings{Index: "logs-*", LevelField: "level.keyword"},
			Result:   OpenSearchSettings{Index: "logs-*", TimeField: "@timestamp", MessageField: "message", LevelField: "level"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			log := slog.New(slog.DiscardHandler)
			inp := &InputMock{}

			o := NewOpenSearch(log, inp, c.Settings)
			require.NotNil(t, o)
			assert.Same(t, inp, o.inp)
			assert.Same(t, log, o.log)
			assert.Equal(t, _openSearchTokenScheme, o.tokenScheme)
			assert.Equal(t, c.Result, o.settings)
		})
	}
}

func Test_OpenSearch_Close(t *testing.T) {
	t.Parallel()

	assert.NoError(t, NewOpenSearch(slog.New(slog.DiscardHandler), &InputMock{}, OpenSearchSettings{}).Close())
}

func Test_OpenSearch_TestConnection(t *testing.T) {
	caps := `{"indices":["logs"],"fields":{"@timestamp":{"date":{"type":"date","aggregatable":true}}}}`

	cc := map[string]struct {
		Inp      *InputMock
		Handler  http.Handler
		Image    string
		Settings OpenSearchSettings
		Result   ConnectionStatus
		Logged   string
		Err      error
	}{
		"Error returned by httpClient.authClient": {
			Inp: &InputMock{
				CredentialsFunc: func() credentials.Credentials { return stubCredentials(`{`) },
			},
			Err: assert.AnError,
		},
		"Invalid CA certificate": {
			Inp: &InputMock{
				URLFunc:         func() string { return "https://opensearch.test" },
				CredentialsFunc: func() credentials.Credentials { return caCredentials("not a certificate") },
			},
			Result: ConnectionStatusInvalidCACertificate,
		},
		"Unreachable data source": {
			Inp:    &InputMock{URLFunc: func() string { return "http://127.0.0.1:1" }},
			Result: ConnectionStatusUnreachable,
			Logged: "cannot connect to data source",
		},
		"Refused login": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusUnauthorized, Body: openSearchTestdata(t, "opensearch/unauthorized-3.10.txt")},
			}),
			Result: ConnectionStatusUnauthorized,
			Logged: "cannot connect to data source",
		},
		"Refused login on Elasticsearch": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusUnauthorized, Body: openSearchTestdata(t, "elasticsearch/unauthorized.json")},
			}),
			Result: ConnectionStatusUnauthorized,
			Logged: "cannot connect to data source",
		},
		"Search the role does not allow on Elasticsearch": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusOK, Body: caps},
				"_search":     {Status: http.StatusForbidden, Body: openSearchTestdata(t, "elasticsearch/forbidden.json")},
			}),
			Result: ConnectionStatusUnauthorized,
			Logged: "action [indices:data/read/search] is unauthorized for user [noperm]",
		},
		"Search the role does not allow": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusOK, Body: caps},
				"_search":     {Status: http.StatusForbidden, Body: openSearchTestdata(t, "opensearch/forbidden.json")},
			}),
			Result: ConnectionStatusUnauthorized,
			Logged: "no permissions for [indices:data/read/search]",
		},
		"Index that does not exist": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusNotFound, Body: openSearchTestdata(t, "opensearch/index-not-found.json")},
			}),
			Result: ConnectionStatusInvalidConfiguration,
			Logged: "no such index [missing-index]",
		},
		"Time field that is not a date": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusOK, Body: `{"indices":["logs"],"fields":{"@timestamp":{"keyword":{"aggregatable":true}}}}`},
			}),
			Result: ConnectionStatusInvalidConfiguration,
			Logged: "@timestamp is mapped as keyword",
		},
		"Search that fails": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusOK, Body: caps},
				"_search":     {Status: http.StatusInternalServerError, Body: `{}`},
			}),
			Result: ConnectionStatusUnreachable,
			Logged: "cannot connect to data source",
		},
		"Search that skipped a cluster": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusOK, Body: caps},
				"_search":     {Status: http.StatusOK, Body: openSearchTestdata(t, "elasticsearch/clusters-skipped.json")},
			}),
			Result: ConnectionStatusSuccess,
		},
		"Search that failed on some shards": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusOK, Body: caps},
				"_search":     {Status: http.StatusOK, Body: `{"_shards":{"failed":1},"_clusters":{"partial":1}}`},
			}),
			Result: ConnectionStatusSuccess,
		},
		"Successful connection with an API token": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "ApiKey "+_testToken {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}

				body := `{"_shards":{"failed":0},"hits":{"hits":[]}}`
				if r.URL.Path == "/logs/_field_caps" {
					body = caps
				}

				_, err := w.Write([]byte(body))
				assert.NoError(t, err)
			}),
			Result: ConnectionStatusSuccess,
		},
		"Index pattern that matches nothing": {
			Image:    _openSearchImages[0],
			Settings: OpenSearchSettings{Index: "nothing-*"},
			Result:   ConnectionStatusInvalidConfiguration,
			Logged:   "no index matches",
		},
		"Time field that is text": {
			Image:    _openSearchImages[1],
			Settings: OpenSearchSettings{Index: _openSearchDateIndex, TimeField: "service_name"},
			Result:   ConnectionStatusInvalidConfiguration,
			Logged:   "service_name is mapped as text",
		},
		"Successful connection on the oldest OpenSearch": {
			Image:    _openSearchImages[0],
			Settings: OpenSearchSettings{Index: "logs-*"},
			Result:   ConnectionStatusSuccess,
		},
		"Successful connection on the newest OpenSearch": {
			Image:    _openSearchImages[1],
			Settings: OpenSearchSettings{Index: "logs-*"},
			Result:   ConnectionStatusSuccess,
		},
		"Successful connection on the oldest Elasticsearch": {
			Image:    _openSearchImages[2],
			Settings: OpenSearchSettings{Index: "logs-*"},
			Result:   ConnectionStatusSuccess,
		},
		"Successful connection on the newest Elasticsearch": {
			Image:    _openSearchImages[3],
			Settings: OpenSearchSettings{Index: "logs-*"},
			Result:   ConnectionStatusSuccess,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var o *OpenSearch

			switch {
			case c.Image != "":
				o = prepOpenSearch(t, c.Image, c.Settings)
			case c.Inp != nil:
				o = NewOpenSearch(slog.New(slog.DiscardHandler), c.Inp, OpenSearchSettings{Index: "logs"})
			default:
				o = prepOpenSearchHandler(t, c.Handler)
				o.inp.(*InputMock).CredentialsFunc = func() credentials.Credentials {
					return stubCredentials(`{"kind":"token","token":"` + _testToken + `"}`)
				}
			}

			var buf bytes.Buffer

			o.log = slog.New(slog.NewTextHandler(&buf, nil))

			res, err := o.TestConnection(t.Context())
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, res)

			if c.Logged == "" {
				assert.Empty(t, buf.String())
			} else {
				assert.Contains(t, buf.String(), c.Logged)
			}
		})
	}
}

func Test_OpenSearch_connectionStatus(t *testing.T) {
	cc := map[string]struct {
		Err    error
		Result ConnectionStatus
	}{
		"Refused login": {
			Err:    fmt.Errorf("%w: no permissions", ErrUnauthorized),
			Result: ConnectionStatusUnauthorized,
		},
		"Settings that do not match the index": {
			Err:    fmt.Errorf("%w: no such index", ErrInvalidConfiguration),
			Result: ConnectionStatusInvalidConfiguration,
		},
		"Any other error": {
			Err:    ErrRateLimited,
			Result: ConnectionStatusUnreachable,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			o := NewOpenSearch(slog.New(slog.NewTextHandler(&buf, nil)), &InputMock{}, OpenSearchSettings{})
			assert.Equal(t, c.Result, o.connectionStatus(t.Context(), c.Err))
			assert.Contains(t, buf.String(), c.Err.Error())
		})
	}
}

func Test_OpenSearch_Logs(t *testing.T) {
	nanosCaps := `{"indices":["logs"],"fields":{"@timestamp":{"date_nanos":{"aggregatable":true}}}}`

	cc := map[string]struct {
		Handler http.Handler
		Index   string
		Query   string
		Page    LogsPage
		Match   func(corpusLine) bool

		// Unit is the precision the index keeps the corpus's times in.
		Unit time.Duration

		// Copies is how many times the index holds each corpus line.
		Copies int

		Result *LogsResult
		Err    error
	}{
		"Error returned by OpenSearch.fieldCaps": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusNotFound, Body: openSearchTestdata(t, "opensearch/index-not-found.json")},
			}),
			Page: LogsPage{Limit: 10},
			Err:  fmt.Errorf("%w: no such index [missing-index]", ErrInvalidConfiguration),
		},
		"Error returned by OpenSearch.search": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusOK, Body: nanosCaps},
				"_search":     {Status: http.StatusOK, Body: openSearchTestdata(t, "opensearch/shard-failures.json")},
			}),
			Page: LogsPage{Limit: 10},
			Err:  NewInvalidQueryError("Failed to parse query [level:(error]"),
		},
		"Hits of an index that keeps ns": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := nanosCaps

				if r.URL.Path == "/logs/_search" {
					sort := decodeOpenSearchRequest(t, r)["sort"].([]any)[0].(map[string]any)["@timestamp"].(map[string]any)
					assert.Equal(t, "date_nanos", sort["numeric_type"])

					body = `{"_shards":{"failed":0},"hits":{"hits":[` +
						`{"_source":{"@timestamp":"x","message":"second","level":"warn"},"sort":[2000]},` +
						`{"_source":{"@timestamp":"x","message":"first"},"sort":[1000]}]}}`
				}

				_, err := w.Write([]byte(body))
				assert.NoError(t, err)
			}),
			Page: LogsPage{Limit: 10},
			Result: &LogsResult{
				Status: QueryStatusOK,
				Lines: []LogLine{
					{Time: time.Unix(0, 2000).UTC(), Level: LogLevelWarning, Line: "second", Labels: map[string]string{}, Fields: map[string]string{"level": "warn"}, StoredFieldsOnly: true},
					{Time: time.Unix(0, 1000).UTC(), Level: LogLevelUnknown, Line: "first", Labels: map[string]string{}, Fields: map[string]string{}, StoredFieldsOnly: true},
				},
				PreviousCursor: null.ValueFrom(newCursor(time.Unix(0, 2001), time.Nanosecond)),
			},
		},
		"Every line of the ms index, newest first": {
			Index:  _openSearchDateIndex,
			Page:   LogsPage{Limit: 100, Order: LogsOrderDesc},
			Unit:   time.Millisecond,
			Copies: 1,
		},
		"Every line of the ms index, oldest first": {
			Index:  _openSearchDateIndex,
			Page:   LogsPage{Limit: 100, Order: LogsOrderAsc},
			Unit:   time.Millisecond,
			Copies: 1,
		},
		"Every line of the ns index, newest first": {
			Index:  _openSearchNanosIndex,
			Page:   LogsPage{Limit: 100, Order: LogsOrderDesc},
			Unit:   time.Nanosecond,
			Copies: 1,
		},
		"Every line of the ns index, oldest first": {
			Index:  _openSearchNanosIndex,
			Page:   LogsPage{Limit: 100, Order: LogsOrderAsc},
			Unit:   time.Nanosecond,
			Copies: 1,
		},
		// one index keeps ms, so the walk counts in ms and reads each line
		// of both indices once. A third index does not map the time field,
		// so it must not fail the sort.
		"Every line of both indices, oldest first": {
			Index:  "logs-*",
			Page:   LogsPage{Limit: 100, Order: LogsOrderAsc},
			Unit:   time.Millisecond,
			Copies: 2,
		},
		// the corpus holds lines with an empty message, which * matches too.
		"Lines matching everything": {
			Index:  _openSearchDateIndex,
			Query:  "*",
			Page:   LogsPage{Limit: 100, Order: LogsOrderDesc},
			Unit:   time.Millisecond,
			Copies: 1,
		},
		"Lines matching a field": {
			Index:  _openSearchNanosIndex,
			Query:  "level:error",
			Page:   LogsPage{Limit: 100, Order: LogsOrderDesc},
			Match:  func(cl corpusLine) bool { return cl.Level == "error" },
			Unit:   time.Nanosecond,
			Copies: 1,
		},
		// "checkout" is also a service name, but a bare word searches only
		// the message.
		"Lines matching a bare word": {
			Index:  _openSearchDateIndex,
			Query:  "checkout",
			Page:   LogsPage{Limit: 100, Order: LogsOrderDesc},
			Match:  func(cl corpusLine) bool { return strings.Contains(cl.Message, "checkout") },
			Unit:   time.Millisecond,
			Copies: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Handler != nil {
				res, err := prepOpenSearchHandler(t, c.Handler).Logs(t.Context(), c.Query, TimeRange{From: time.Unix(0, 0), To: time.Unix(0, 4000)}, c.Page)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				for i := range res.Lines {
					res.Lines[i].ID = ""
				}

				assert.Equal(t, c.Result, res)

				return
			}

			match := c.Match
			if match == nil {
				match = func(corpusLine) bool { return true }
			}

			want := corpusWhere(_logsWindow, match)

			for _, img := range _openSearchImages {
				t.Run(path.Base(img), func(t *testing.T) {
					t.Parallel()

					lines, back := walkOpenSearch(t, prepOpenSearch(t, img, OpenSearchSettings{Index: c.Index}), c.Query, _logsWindow, c.Page)
					assertOpenSearchCorpusLines(t, c.Page.Order, want, lines, c.Unit, c.Copies)
					assertOpenSearchCorpusLines(t, oppositeLogsOrder(c.Page.Order), want, back, c.Unit, c.Copies)
				})
			}
		})
	}
}

func Test_OpenSearch_LogsVolume(t *testing.T) {
	// a range from 60 to 80 seconds counts in one-second buckets.
	window := TimeRange{From: time.Unix(60, 0), To: time.Unix(80, 0)}

	// volume returns the volume aggregation of a search body.
	volume := func(body map[string]any) map[string]any {
		return body["aggs"].(map[string]any)["volume"].(map[string]any)
	}

	cc := map[string]struct {
		Handler    http.Handler
		LevelField string
		Range      TimeRange
		Result     *QueryResult
		Err        error
	}{
		"Level field named with its keyword suffix": {
			Handler: openSearchSearchHandler(
				t,
				`{"indices":["logs"],"fields":{"level.keyword":{"keyword":{"aggregatable":true}}}}`,
				func(map[string]any) {},
				`{"_shards":{"failed":0},"aggregations":{"volume":{"buckets":[`+
					`{"key":66000,"doc_count":2,"levels":{"buckets":[{"key":"WARN","doc_count":2}]}}]}}}`,
			),
			LevelField: "level.keyword",
			Range:      window,
			Result: &QueryResult{
				Status: QueryStatusOK,
				Data: []QueryResultSeries{
					{Labels: map[string]string{"level": "warning"}, Metrics: volumePoints(map[int64]float64{66: 2}, 60, 79, 1)},
				},
			},
		},
		"Error returned by OpenSearch.aggregatableField": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusTooManyRequests, Body: `{}`},
			}),
			Range: window,
			Err:   ErrRateLimited,
		},
		"Error returned by OpenSearch.search": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusOK, Body: `{"indices":["logs"],"fields":{}}`},
				"_search":     {Status: http.StatusBadRequest, Body: openSearchTestdata(t, "opensearch/field-expansion.json")},
			}),
			Range: window,
			Err:   NewInvalidQueryError("failed to create query: field expansion for [*] matches too many fields, limit: 1024, got: 2203"),
		},
		"No level field": {
			Handler: openSearchSearchHandler(
				t,
				`{"indices":["logs"],"fields":{"level":{"text":{"aggregatable":false}}}}`,
				func(body map[string]any) { assert.NotContains(t, volume(body), "aggs") },
				`{"_shards":{"failed":0},"aggregations":{"volume":{"buckets":[{"key":66000,"doc_count":2}]}}}`,
			),
			Range: window,
			Result: &QueryResult{
				Status: QueryStatusOK,
				Data: []QueryResultSeries{
					{Labels: map[string]string{"level": "unknown"}, Metrics: volumePoints(map[int64]float64{66: 2}, 60, 79, 1)},
				},
			},
		},
		"Levels counted through the keyword copy": {
			Handler: openSearchSearchHandler(
				t,
				`{"indices":["logs"],"fields":{"level":{"text":{"aggregatable":false}},"level.keyword":{"keyword":{"aggregatable":true}}}}`,
				func(body map[string]any) {
					assert.Equal(t, "1s", volume(body)["date_histogram"].(map[string]any)["fixed_interval"])
					assert.Equal(t, "level.keyword", volume(body)["aggs"].(map[string]any)["levels"].(map[string]any)["terms"].(map[string]any)["field"])
				},
				`{"_shards":{"failed":0},"aggregations":{"volume":{"buckets":[`+
					`{"key":66000,"doc_count":3,"levels":{"buckets":[{"key":"warn","doc_count":2}]}},`+
					`{"key":70000,"doc_count":1,"levels":{"buckets":[{"key":"WARNING","doc_count":1}]}}]}}}`,
			),
			Range: window,
			Result: &QueryResult{
				Status: QueryStatusOK,
				Data: []QueryResultSeries{
					{Labels: map[string]string{"level": "unknown"}, Metrics: volumePoints(map[int64]float64{66: 1}, 60, 79, 1)},
					{Labels: map[string]string{"level": "warning"}, Metrics: volumePoints(map[int64]float64{66: 2, 70: 1}, 60, 79, 1)},
				},
			},
		},
		// the minute buckets start at 60s and end at 3720s, past the window.
		"Window off bucket starts": {
			Handler: openSearchSearchHandler(
				t,
				`{"indices":["logs"],"fields":{}}`,
				func(body map[string]any) {
					assert.Equal(t, "1m", volume(body)["date_histogram"].(map[string]any)["fixed_interval"])

					filter := body[_openSearchQuery].(map[string]any)["bool"].(map[string]any)["filter"].([]any)
					assert.Equal(t, map[string]any{
						"gte":    "1970-01-01T00:01:00.000000000Z",
						"lt":     "1970-01-01T01:02:00.000000000Z",
						"format": _openSearchTimeFormat,
					}, filter[0].(map[string]any)["range"].(map[string]any)["@timestamp"])
				},
				`{"_shards":{"failed":0},"aggregations":{"volume":{"buckets":[{"key":120000,"doc_count":1}]}}}`,
			),
			Range: TimeRange{From: time.Unix(90, 0), To: time.Unix(3690, 0)},
			Result: &QueryResult{
				Status: QueryStatusOK,
				Data: []QueryResultSeries{
					{Labels: map[string]string{"level": "unknown"}, Metrics: volumePoints(map[int64]float64{120: 1}, 60, 3660, 60)},
				},
			},
		},
		"Numeric levels": {
			Handler: openSearchSearchHandler(
				t,
				`{"indices":["logs"],"fields":{"level":{"long":{"aggregatable":true}}}}`,
				func(body map[string]any) {
					assert.Equal(t, map[string]any{
						"field": "level",
						"size":  float64(_openSearchMaxLevels),
					}, volume(body)["aggs"].(map[string]any)["levels"].(map[string]any)["terms"])
				},
				`{"_shards":{"failed":0},"aggregations":{"volume":{"buckets":[`+
					`{"key":66000,"doc_count":3,"levels":{"buckets":[{"key":17,"doc_count":2}]}}]}}}`,
			),
			Range: window,
			Result: &QueryResult{
				Status: QueryStatusOK,
				Data: []QueryResultSeries{
					{Labels: map[string]string{"level": "error"}, Metrics: volumePoints(map[int64]float64{66: 2}, 60, 79, 1)},
					{Labels: map[string]string{"level": "unknown"}, Metrics: volumePoints(map[int64]float64{66: 1}, 60, 79, 1)},
				},
			},
		},
		"Pino levels": {
			Handler: openSearchSearchHandler(
				t,
				`{"indices":["logs"],"fields":{"level":{"long":{"aggregatable":true}}}}`,
				func(map[string]any) {},
				`{"_shards":{"failed":0},"aggregations":{"volume":{"buckets":[`+
					`{"key":66000,"doc_count":2,"levels":{"buckets":[{"key":30,"doc_count":2}]}}]}}}`,
			),
			Range: window,
			Result: &QueryResult{
				Status: QueryStatusOK,
				Data: []QueryResultSeries{
					{Labels: map[string]string{"level": "info"}, Metrics: volumePoints(map[int64]float64{66: 2}, 60, 79, 1)},
				},
			},
		},
		"Volume of the corpus": {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Handler != nil {
				o := NewOpenSearch(
					slog.New(slog.DiscardHandler),
					prepHTTPInput(t, "", c.Handler),
					OpenSearchSettings{Index: "logs", LevelField: c.LevelField},
				)

				res, err := o.LogsVolume(t.Context(), "", c.Range)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				assert.Equal(t, c.Result, res)

				return
			}

			want := map[string]float64{}

			for _, l := range corpusWhere(_logsWindow, func(corpusLine) bool { return true }) {
				want[string(newLogLevel(l.Level))]++
			}

			for _, img := range _openSearchImages {
				t.Run(path.Base(img), func(t *testing.T) {
					t.Parallel()

					res, err := prepOpenSearch(t, img, OpenSearchSettings{Index: _openSearchNanosIndex}).LogsVolume(t.Context(), "", _logsWindow)
					require.NoError(t, err)

					got := map[string]float64{}

					for _, s := range res.Data {
						for _, p := range s.Metrics {
							got[s.Labels["level"]] += p[1].(float64)
						}
					}

					assert.Equal(t, want, got)
				})
			}
		})
	}
}

func Test_OpenSearch_LogFields(t *testing.T) {
	cc := map[string]struct {
		Handler http.Handler
		Result  *LogFieldsResult
		Err     error
	}{
		"Error returned by OpenSearch.fieldCaps": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusForbidden, Body: openSearchTestdata(t, "opensearch/forbidden.json")},
			}),
			Err: fmt.Errorf("%w: %s", ErrUnauthorized, "no permissions for [indices:data/read/search] and User [name=oxy_read, backend_roles=[], requestedTenant=null]"),
		},
		"Fields without copies, objects or the engine's own": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusOK, Body: `{"indices":["logs"],"fields":{` +
					`"@timestamp":{"date":{}},"message":{"text":{}},"message.keyword":{"keyword":{}},` +
					`"service":{"text":{}},"service.keyword":{"keyword":{}},"code":{"long":{},"keyword":{}},` +
					`"http":{"object":{}},"http.status":{"long":{}},"spans":{"nested":{}},"_id":{"_id":{}},"_doc_count":{"long":{}},` +
					`"_tier":{"keyword":{"metadata_field":true,"aggregatable":true}},` +
					`"other.keyword":{"keyword":{}}}}`},
			}),
			Result: &LogFieldsResult{Fields: []LogField{
				{Name: "code", Kind: LogFieldKindField},
				{Name: "http.status", Kind: LogFieldKindField},
				{Name: "other.keyword", Kind: LogFieldKindField},
				{Name: "service", Kind: LogFieldKindField},
			}},
		},
		"Fields of the corpus": {
			Result: &LogFieldsResult{Fields: []LogField{
				{Name: "env", Kind: LogFieldKindField},
				{Name: "level", Kind: LogFieldKindField},
				{Name: "seq", Kind: LogFieldKindField},
				{Name: "service_name", Kind: LogFieldKindField},
				{Name: "trace_id", Kind: LogFieldKindField},
			}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Handler != nil {
				res, err := prepOpenSearchHandler(t, c.Handler).LogFields(t.Context(), "", _logsWindow)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				assert.Equal(t, c.Result, res)

				return
			}

			for _, img := range _openSearchImages {
				t.Run(path.Base(img), func(t *testing.T) {
					t.Parallel()

					res, err := prepOpenSearch(t, img, OpenSearchSettings{Index: "logs-*"}).LogFields(t.Context(), "level:error", _logsWindow)
					require.NoError(t, err)
					assert.Equal(t, c.Result, res)
				})
			}
		})
	}
}

func Benchmark_OpenSearch_LogFields(b *testing.B) {
	// the field caps of an Elasticsearch 9.6 OTel stream: 629 fields, each
	// attribute under its full name and its passthrough alias.
	caps, err := os.ReadFile("testdata/elasticsearch/field-caps-otel.json")
	require.NoError(b, err)

	srv := httptest.NewServer(testutil.JSONHandler("/logs/_field_caps", http.StatusOK, string(caps)))
	b.Cleanup(srv.Close)

	o := NewOpenSearch(slog.New(slog.DiscardHandler), &InputMock{URLFunc: func() string { return srv.URL }}, OpenSearchSettings{Index: "logs"})

	for b.Loop() {
		_, err := o.LogFields(b.Context(), "", _logsWindow)
		require.NoError(b, err)
	}
}

func Test_OpenSearch_LogFieldValues(t *testing.T) {
	cc := map[string]struct {
		Handler http.Handler
		Field   string
		Result  *LogFieldValuesResult
		Err     error
	}{
		"Error returned by OpenSearch.aggregatableField": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusInternalServerError, Body: `{}`},
			}),
			Field: "service",
			Err:   ErrUnreachable,
		},
		"Field that cannot be counted": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusOK, Body: `{"indices":["logs"],"fields":{"message":{"text":{"aggregatable":false}}}}`},
			}),
			Field:  "message",
			Result: &LogFieldValuesResult{Values: []LogFieldValue{}},
		},
		"Error returned by OpenSearch.search": {
			Handler: openSearchHandler(map[string]openSearchAnswer{
				"_field_caps": {Status: http.StatusOK, Body: `{"indices":["logs"],"fields":{"service":{"keyword":{"aggregatable":true}}}}`},
				"_search":     {Status: http.StatusBadRequest, Body: openSearchTestdata(t, "opensearch/text-terms.json")},
			}),
			Field: "service",
			Err: NewInvalidQueryError("Text fields are not optimised for operations that require per-document field data like aggregations " +
				"and sorting, so these operations are disabled by default. Please use a keyword field instead. Alternatively, set " +
				"fielddata=true on [message] in order to load field data by uninverting the inverted index. Note that this can use " +
				"significant memory."),
		},
		"Values of a key of a flattened field": {
			Handler: openSearchSearchHandler(t, `{"indices":["logs"],"fields":{"labels":{"flattened":{"aggregatable":true}}}}`, func(body map[string]any) {
				assert.Equal(t, "labels.app", body["aggs"].(map[string]any)["values"].(map[string]any)["terms"].(map[string]any)["field"])
			}, `{"_shards":{"failed":0},"aggregations":{"values":{"buckets":[{"key":"api","doc_count":3}]}}}`),
			Field:  "labels.app",
			Result: &LogFieldValuesResult{Values: []LogFieldValue{{Value: "api", Count: null.IntFrom(3)}}},
		},
		"Values of numbers and booleans": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := `{"indices":["logs"],"fields":{"ok":{"boolean":{"aggregatable":true}}}}`

				if r.URL.Path == "/logs/_search" {
					terms := decodeOpenSearchRequest(t, r)["aggs"].(map[string]any)["values"].(map[string]any)["terms"].(map[string]any)
					assert.Equal(t, "ok", terms["field"])

					body = `{"_shards":{"failed":0},"aggregations":{"values":{"buckets":[` +
						`{"key":1,"key_as_string":"true","doc_count":5},{"key":12345678901234567890,"doc_count":2}]}}}`
				}

				_, err := w.Write([]byte(body))
				assert.NoError(t, err)
			}),
			Field: "ok",
			Result: &LogFieldValuesResult{Values: []LogFieldValue{
				{Value: "true", Count: null.IntFrom(5)},
				{Value: "12345678901234567890", Count: null.IntFrom(2)},
			}},
		},
		"Values of the corpus": {
			Field: "service_name",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Handler != nil {
				res, err := prepOpenSearchHandler(t, c.Handler).LogFieldValues(t.Context(), c.Field, "", _logsWindow)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				assert.Equal(t, c.Result, res)

				return
			}

			want := map[string]int64{}

			for _, l := range corpusWhere(_logsWindow, func(cl corpusLine) bool { return cl.Level == "error" }) {
				want[l.Service]++
			}

			for _, img := range _openSearchImages {
				t.Run(path.Base(img), func(t *testing.T) {
					t.Parallel()

					res, err := prepOpenSearch(t, img, OpenSearchSettings{Index: _openSearchDateIndex}).LogFieldValues(t.Context(), c.Field, "level:error", _logsWindow)
					require.NoError(t, err)

					got := map[string]int64{}

					for _, val := range res.Values {
						got[val.Value] = val.Count.Int64
					}

					assert.Equal(t, want, got)
				})
			}
		})
	}
}

func Test_OpenSearch_fetchLines(t *testing.T) {
	cc := map[string]struct {
		Unit    time.Duration
		Order   LogsOrder
		Answer  string
		Numeric string
		Result  []LogLine
		Err     error
	}{
		"Error returned by OpenSearch.search": {
			Unit:    time.Millisecond,
			Order:   LogsOrderDesc,
			Answer:  `{"_shards":{"failed":1}}`,
			Numeric: "date",
			Err:     NewInvalidQueryError("the search failed on some shards"),
		},
		"Hit without a sort value": {
			Unit:    time.Millisecond,
			Order:   LogsOrderDesc,
			Answer:  `{"_shards":{"failed":0},"hits":{"hits":[{"_source":{}}]}}`,
			Numeric: "date",
			Err:     ErrOpenSearchNoSort,
		},
		"Hits in ms": {
			Unit:    time.Millisecond,
			Order:   LogsOrderAsc,
			Answer:  `{"_shards":{"failed":0},"hits":{"hits":[{"_source":{"message":"a"},"sort":[1500]}]}}`,
			Numeric: "date",
			Result: []LogLine{
				{Time: time.UnixMilli(1500).UTC(), Level: LogLevelUnknown, Line: "a", Labels: map[string]string{}, Fields: map[string]string{}, StoredFieldsOnly: true},
			},
		},
		"Hits in ns": {
			Unit:    time.Nanosecond,
			Order:   LogsOrderDesc,
			Answer:  `{"_shards":{"failed":0},"hits":{"hits":[{"_source":{"message":"a"},"sort":[1795608000600000001]}]}}`,
			Numeric: "date_nanos",
			Result: []LogLine{
				{Time: time.Unix(0, 1795608000600000001).UTC(), Level: LogLevelUnknown, Line: "a", Labels: map[string]string{}, Fields: map[string]string{}, StoredFieldsOnly: true},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := decodeOpenSearchRequest(t, r)
				assert.InDelta(t, 3, body["size"], 0)
				assert.Equal(t, false, body["track_total_hits"])
				assert.Equal(t, []any{
					map[string]any{"@timestamp": map[string]any{"order": string(c.Order), "numeric_type": c.Numeric, "unmapped_type": "date"}},
				}, body["sort"])

				_, err := w.Write([]byte(c.Answer))
				assert.NoError(t, err)
			})

			res, err := prepOpenSearchHandler(t, h).fetchLines("", c.Unit)(t.Context(), time.Unix(0, 0), time.Unix(10, 0), 3, c.Order)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_OpenSearch_logLine(t *testing.T) {
	t.Parallel()

	at := time.Unix(10, 0)

	cc := map[string]struct {
		Settings OpenSearchSettings
		Source   string
		Result   LogLine
	}{
		"Message, time and level taken from the default fields": {
			Settings: OpenSearchSettings{Index: "logs"},
			Source:   `{"@timestamp":"x","message":"m","log":{"level":"ERROR"},"severity":"info","n":1.50,"ok":true,"tags":["a",{"b":1}],"gone":null}`,
			Result: LogLine{
				Time:   at.UTC(),
				Level:  LogLevelError,
				Line:   "m",
				Labels: map[string]string{},
				Fields: map[string]string{
					"log.level": "ERROR",
					"severity":  "info",
					"n":         "1.50",
					"ok":        "true",
					"tags":      `["a",{"b":1}]`,
				},
				StoredFieldsOnly: true,
			},
		},
		"Pino level": {
			Settings: OpenSearchSettings{Index: "logs"},
			Source:   `{"message":"m","level":20}`,
			Result: LogLine{
				Time:             at.UTC(),
				Level:            LogLevelDebug,
				Line:             "m",
				Labels:           map[string]string{},
				Fields:           map[string]string{"level": "20"},
				StoredFieldsOnly: true,
			},
		},
		"OpenTelemetry severity number": {
			Settings: OpenSearchSettings{Index: "logs"},
			Source:   `{"message":"m","severity":20}`,
			Result: LogLine{
				Time:             at.UTC(),
				Level:            LogLevelError,
				Line:             "m",
				Labels:           map[string]string{},
				Fields:           map[string]string{"severity": "20"},
				StoredFieldsOnly: true,
			},
		},
		"OpenTelemetry severity number field the settings name": {
			Settings: OpenSearchSettings{Index: "logs", LevelField: "severity_number"},
			Source:   `{"message":"m","severity_number":20}`,
			Result: LogLine{
				Time:             at.UTC(),
				Level:            LogLevelError,
				Line:             "m",
				Labels:           map[string]string{},
				Fields:           map[string]string{"severity_number": "20"},
				StoredFieldsOnly: true,
			},
		},
		"Level read from the message": {
			Settings: OpenSearchSettings{Index: "logs"},
			Source:   `{"message":"level=warn msg=retry","app":"api"}`,
			Result: LogLine{
				Time:             at.UTC(),
				Level:            LogLevelWarning,
				Line:             "level=warn msg=retry",
				Labels:           map[string]string{},
				Fields:           map[string]string{"app": "api"},
				StoredFieldsOnly: true,
			},
		},
		"Level field named with its keyword suffix": {
			Settings: OpenSearchSettings{Index: "logs", LevelField: "level.keyword"},
			Source:   `{"message":"ERROR disk full","level":"info"}`,
			Result: LogLine{
				Time:             at.UTC(),
				Level:            LogLevelInfo,
				Line:             "ERROR disk full",
				Labels:           map[string]string{},
				Fields:           map[string]string{"level": "info"},
				StoredFieldsOnly: true,
			},
		},
		"Level field read before the message": {
			Settings: OpenSearchSettings{Index: "logs"},
			Source:   `{"message":"ERROR disk full","level":"info"}`,
			Result: LogLine{
				Time:             at.UTC(),
				Level:            LogLevelInfo,
				Line:             "ERROR disk full",
				Labels:           map[string]string{},
				Fields:           map[string]string{"level": "info"},
				StoredFieldsOnly: true,
			},
		},
		"Level read from an ECS message": {
			Settings: OpenSearchSettings{Index: "logs"},
			Source:   `{"message":"{\"log.level\":\"ERROR\",\"message\":\"disk full\"}"}`,
			Result: LogLine{
				Time:             at.UTC(),
				Level:            LogLevelError,
				Line:             `{"log.level":"ERROR","message":"disk full"}`,
				Labels:           map[string]string{},
				Fields:           map[string]string{},
				StoredFieldsOnly: true,
			},
		},
		"Fields the settings name": {
			Settings: OpenSearchSettings{Index: "logs", TimeField: "ts", MessageField: "msg", LevelField: "sev"},
			Source:   `{"ts":"x","msg":"m","sev":"warn","level":"error","message":"kept"}`,
			Result: LogLine{
				Time:             at.UTC(),
				Level:            LogLevelWarning,
				Line:             "m",
				Labels:           map[string]string{},
				Fields:           map[string]string{"sev": "warn", "level": "error", "message": "kept"},
				StoredFieldsOnly: true,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			dec := json.NewDecoder(strings.NewReader(c.Source))
			dec.UseNumber()

			var source openSearchSource
			require.NoError(t, dec.Decode(&source))

			o := NewOpenSearch(slog.New(slog.DiscardHandler), &InputMock{}, c.Settings)
			assert.Equal(t, c.Result, o.logLine(source, at))
		})
	}
}

func Test_OpenSearch_levelFields(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Settings OpenSearchSettings
		Result   []string
	}{
		"No level field set": {
			Result: _openSearchLevelFields,
		},
		"Level field set": {
			Settings: OpenSearchSettings{LevelField: "sev"},
			Result:   []string{"sev"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, NewOpenSearch(slog.New(slog.DiscardHandler), &InputMock{}, c.Settings).levelFields())
		})
	}
}

func Test_OpenSearch_searchBody(t *testing.T) {
	t.Parallel()

	tr := TimeRange{From: time.Unix(0, 0), To: time.Unix(60, 0)}
	o := NewOpenSearch(slog.New(slog.DiscardHandler), &InputMock{}, OpenSearchSettings{})

	assert.Equal(t, map[string]any{
		"size":             5,
		"track_total_hits": false,
		"query":            o.windowQuery("level:error", tr),
	}, o.searchBody("level:error", tr, 5))
}

func Test_OpenSearch_windowQuery(t *testing.T) {
	t.Parallel()

	tr := TimeRange{From: time.Unix(0, 1), To: time.Unix(60, 0)}
	window := map[string]any{
		"range": map[string]any{
			"ts": map[string]any{
				"gte":    "1970-01-01T00:00:00.000000001Z",
				"lt":     "1970-01-01T00:01:00.000000000Z",
				"format": "strict_date_optional_time_nanos",
			},
		},
	}

	cc := map[string]struct {
		Query  string
		Result map[string]any
	}{
		"Empty query": {
			Result: map[string]any{"bool": map[string]any{"filter": []any{window}}},
		},
		"Query matching every log": {
			Query:  " * ",
			Result: map[string]any{"bool": map[string]any{"filter": []any{window}}},
		},
		"Query that ends with an escaped space": {
			Query: `level:error\ `,
			Result: map[string]any{"bool": map[string]any{"filter": []any{
				window,
				map[string]any{"query_string": map[string]any{"query": `level:error\ `, "default_field": "msg"}},
			}}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			o := NewOpenSearch(slog.New(slog.DiscardHandler), &InputMock{}, OpenSearchSettings{TimeField: "ts", MessageField: "msg"})
			assert.Equal(t, c.Result, o.windowQuery(c.Query, tr))
		})
	}
}

func Test_OpenSearch_aggregatableField(t *testing.T) {
	caps := `{"indices":["logs"],"fields":{` +
		`"level":{"text":{"aggregatable":false}},` +
		`"level.keyword":{"keyword":{"aggregatable":true}},` +
		`"severity":{"keyword":{"aggregatable":true}},` +
		`"labels":{"flattened":{"aggregatable":true}}}}`

	cc := map[string]struct {
		Status int
		Fields []string
		Asked  string
		Result string
		Err    error
	}{
		"Error returned by OpenSearch.fieldCaps": {
			Status: http.StatusInternalServerError,
			Fields: []string{"level"},
			Asked:  "level,level.keyword",
			Err:    ErrUnreachable,
		},
		"Field no index maps": {
			Fields: []string{"lvl"},
			Asked:  "lvl,lvl.keyword",
		},
		"Field itself": {
			Fields: []string{"severity", "level"},
			Asked:  "severity,level,severity.keyword,level.keyword",
			Result: "severity",
		},
		"Field through its keyword copy": {
			Fields: []string{"lvl", "level", "severity"},
			Asked:  "lvl,level,severity,lvl.keyword,level.keyword,severity.keyword",
			Result: "level.keyword",
		},
		"Mapped field before a key of a flattened field": {
			Fields: []string{"labels.lvl", "severity"},
			Asked:  "labels.lvl,severity,labels.lvl.keyword,labels,severity.keyword",
			Result: "severity",
		},
		"Key of a flattened field": {
			Fields: []string{"log.level", "labels.level.name"},
			Asked:  "log.level,labels.level.name,log.level.keyword,log,labels.level.name.keyword,labels,labels.level",
			Result: "labels.level.name",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, c.Asked, r.URL.Query().Get("fields"))
				assert.Contains(t, decodeOpenSearchRequest(t, r), "index_filter")
				w.WriteHeader(cmp.Or(c.Status, http.StatusOK))

				_, err := w.Write([]byte(caps))
				assert.NoError(t, err)
			})

			res, err := prepOpenSearchHandler(t, h).aggregatableField(t.Context(), _logsWindow, c.Fields...)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_OpenSearch_fieldCaps(t *testing.T) {
	cc := map[string]struct {
		Range  *TimeRange
		Fields []string
	}{
		"Every index": {
			Fields: []string{"@timestamp"},
		},
		"Indices holding logs in a window": {
			Range:  &TimeRange{From: time.Unix(0, 0), To: time.Unix(60, 0)},
			Fields: []string{"level", "level.keyword"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			want := map[string]any{}

			if c.Range != nil {
				// a JSON round trip gives the filter the types the request
				// decodes to.
				data, err := json.Marshal(NewOpenSearch(slog.New(slog.DiscardHandler), &InputMock{}, OpenSearchSettings{}).windowQuery("", *c.Range))
				require.NoError(t, err)

				var filter map[string]any
				require.NoError(t, json.Unmarshal(data, &filter))

				want["index_filter"] = filter
			}

			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, strings.Join(c.Fields, ","), r.URL.Query().Get("fields"))
				assert.Equal(t, want, decodeOpenSearchRequest(t, r))

				_, err := w.Write([]byte(`{"indices":["logs"],"fields":{"level":{"keyword":{"aggregatable":true}}}}`))
				assert.NoError(t, err)
			})

			res, err := prepOpenSearchHandler(t, h).fieldCaps(t.Context(), c.Range, c.Fields...)
			require.NoError(t, err)
			assert.Equal(t, openSearchFieldCaps{
				Indices: []string{"logs"},
				Fields:  map[string]openSearchFieldTypes{"level": {"keyword": {Aggregatable: true}}},
			}, res)
		})
	}
}

func Test_OpenSearch_search(t *testing.T) {
	cc := map[string]struct {
		Status int
		Body   string
		Hits   []openSearchHit
		Err    error
	}{
		"Error returned by OpenSearch.postJSON": {
			Status: http.StatusBadRequest,
			Body:   openSearchTestdata(t, "opensearch/field-expansion.json"),
			Err:    NewInvalidQueryError("failed to create query: field expansion for [*] matches too many fields, limit: 1024, got: 2203"),
		},
		"Search that timed out": {
			Status: http.StatusOK,
			Body:   `{"timed_out":true,"_shards":{"failed":0},"hits":{"hits":[]}}`,
			Err:    NewInvalidQueryError("the search timed out, so narrow the query or the range"),
		},
		"Search that failed on some shards": {
			Status: http.StatusOK,
			Body:   openSearchTestdata(t, "opensearch/shard-failures.json"),
			Err:    NewInvalidQueryError("Failed to parse query [level:(error]"),
		},
		"Shard failures without a reason": {
			Status: http.StatusOK,
			Body:   `{"_shards":{"failed":1}}`,
			Err:    NewInvalidQueryError("the search failed on some shards"),
		},
		"Search that skipped a cluster": {
			Status: http.StatusOK,
			Body:   openSearchTestdata(t, "elasticsearch/clusters-skipped.json"),
			Err:    NewInvalidQueryError("gone: Unable to connect to [gone]"),
		},
		"Search that ran on part of a cluster": {
			Status: http.StatusOK,
			Body:   `{"_shards":{"failed":0},"_clusters":{"partial":1,"details":{"a":{},"b":{}}}}`,
			Err:    NewInvalidQueryError("the search left out some clusters"),
		},
		"Search that failed on two clusters": {
			Status: http.StatusOK,
			Body: `{"_shards":{"failed":0},"_clusters":{"failed":2,"details":{` +
				`"b":{"failures":[{"reason":{"reason":"b is down"}}]},"a":{"failures":[{"reason":{"reason":"a is down"}}]}}}}`,
			Err: NewInvalidQueryError("a: a is down"),
		},
		"Successful search": {
			Status: http.StatusOK,
			Body:   `{"_shards":{"failed":0},"_clusters":{"total":2,"successful":2},"hits":{"hits":[{"_source":{"message":"m"},"sort":[5]}]}}`,
			Hits:   []openSearchHit{{Source: openSearchSource{"message": "m"}, Sort: []int64{5}}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			o := prepOpenSearchHandler(t, testutil.JSONHandler("/logs/_search", c.Status, c.Body))

			res, err := o.search[struct{}](t.Context(), map[string]any{})
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Hits, res.Hits.Hits)
		})
	}
}

func Test_OpenSearch_postJSON(t *testing.T) {
	cc := map[string]struct {
		Inp    *InputMock
		Index  string
		Status int
		Answer string
		Result map[string]any
		Err    error
	}{
		"Error returned by httpClient.authClient": {
			Inp: &InputMock{
				URLFunc:         func() string { return "http://opensearch.test" },
				CredentialsFunc: func() credentials.Credentials { return stubCredentials(`{`) },
			},
			Index: "logs",
			Err:   assert.AnError,
		},
		"Error returned by url.JoinPath": {
			Inp: &InputMock{
				URLFunc:         func() string { return "http://opensearch.test/%" },
				CredentialsFunc: func() credentials.Credentials { return credentials.Credentials{} },
			},
			Index: "logs",
			Err:   assert.AnError,
		},
		"Error returned by send": {
			Inp: &InputMock{
				URLFunc:         func() string { return "http://127.0.0.1:1" },
				CredentialsFunc: func() credentials.Credentials { return credentials.Credentials{} },
			},
			Index: "logs",
			Err:   assert.AnError,
		},
		"Error returned by openSearchResponseError": {
			Index:  "logs",
			Status: http.StatusNotFound,
			Answer: openSearchTestdata(t, "opensearch/index-not-found.json"),
			Err:    fmt.Errorf("%w: no such index [missing-index]", ErrInvalidConfiguration),
		},
		"Answer that does not decode": {
			Index:  "logs",
			Answer: `{`,
			Err:    assert.AnError,
		},
		// a slash in the index stays inside the index's path segment.
		"Index with a slash": {
			Index:  "../_cluster",
			Answer: `{"n":12345678901234567890}`,
			Result: map[string]any{"n": json.Number("12345678901234567890")},
		},
		"Index pattern": {
			Index:  "logs-*,other",
			Answer: `{"n":1.50}`,
			Result: map[string]any{"n": json.Number("1.50")},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			inp := c.Inp
			if inp == nil {
				h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, http.MethodPost, r.Method)
					assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
					assert.Equal(t, "/"+url.PathEscape(c.Index)+"/_search", r.URL.EscapedPath())
					assert.Equal(t, "x", r.URL.Query().Get("fields"))
					assert.Equal(t, map[string]any{"size": float64(0)}, decodeOpenSearchRequest(t, r))
					w.WriteHeader(cmp.Or(c.Status, http.StatusOK))

					_, err := w.Write([]byte(c.Answer))
					assert.NoError(t, err)
				})

				inp = prepHTTPInput(t, "", h)
			}

			o := NewOpenSearch(slog.New(slog.DiscardHandler), inp, OpenSearchSettings{Index: c.Index})

			res, err := o.postJSON[map[string]any](t.Context(), _openSearchSearchPath, map[string][]string{"fields": {"x"}}, map[string]any{"size": 0})
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_openSearchFieldTypes_isLeaf(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Types  openSearchFieldTypes
		Result bool
	}{
		"Object":              {Types: openSearchFieldTypes{"object": {}}, Result: false},
		"Nested":              {Types: openSearchFieldTypes{"nested": {}}, Result: false},
		"OpenSearch's own":    {Types: openSearchFieldTypes{"_id": {}}, Result: false},
		"Elasticsearch's own": {Types: openSearchFieldTypes{"keyword": {MetadataField: true}}, Result: false},
		"Object in one index": {Types: openSearchFieldTypes{"keyword": {}, "object": {}}, Result: false},
		"Value":               {Types: openSearchFieldTypes{"keyword": {}}, Result: true},
		"Values of two types": {Types: openSearchFieldTypes{"keyword": {}, "long": {}}, Result: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Types.isLeaf())
		})
	}
}

func Test_openSearchFieldTypes_isAggregatable(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Types  openSearchFieldTypes
		Result bool
	}{
		"No types":                      {Result: false},
		"Aggregatable":                  {Types: openSearchFieldTypes{"keyword": {Aggregatable: true}}, Result: true},
		"Not aggregatable":              {Types: openSearchFieldTypes{"text": {Aggregatable: false}}, Result: false},
		"Not aggregatable in one index": {Types: openSearchFieldTypes{"keyword": {Aggregatable: true}, "text": {}}, Result: false},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Types.isAggregatable())
		})
	}
}

func Test_openSearchFieldCaps_checkTimeField(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Caps openSearchFieldCaps
		Err  error
	}{
		"No index": {
			Err: errors.New("no index matches"),
		},
		"Field no index maps": {
			Caps: openSearchFieldCaps{Indices: []string{"logs"}},
			Err:  errors.New("no index maps ts"),
		},
		"Field that is text in one index": {
			Caps: openSearchFieldCaps{Indices: []string{"a", "b"}, Fields: map[string]openSearchFieldTypes{"ts": {"date": {}, "text": {}}}},
			Err:  errors.New("ts is mapped as text"),
		},
		"Field in ms and ns": {
			Caps: openSearchFieldCaps{Indices: []string{"a", "b"}, Fields: map[string]openSearchFieldTypes{"ts": {"date": {}, "date_nanos": {}}}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Caps.checkTimeField("ts"))
		})
	}
}

func Test_openSearchFieldCaps_isFlattenedKey(t *testing.T) {
	t.Parallel()

	caps := openSearchFieldCaps{Fields: map[string]openSearchFieldTypes{
		"labels":  {"flattened": {Aggregatable: true}},
		"tags":    {"flattened": {Aggregatable: true}, "keyword": {Aggregatable: true}},
		"blob":    {"flattened": {Aggregatable: false}},
		"service": {"object": {}},
	}}

	cc := map[string]struct {
		Field  string
		Result bool
	}{
		"Field without a parent":            {Field: "labels", Result: false},
		"Key of a flattened field":          {Field: "labels.app", Result: true},
		"Key deep in a flattened field":     {Field: "labels.k8s.pod", Result: true},
		"Field of an object":                {Field: "service.name", Result: false},
		"Flattened in only one index":       {Field: "tags.env", Result: false},
		"Flattened field that cannot count": {Field: "blob.size", Result: false},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, caps.isFlattenedKey(c.Field))
		})
	}
}

func Test_openSearchParents(t *testing.T) {
	t.Parallel()

	capped := make([]string, 0, _openSearchMaxParents)

	for i := range _openSearchMaxParents {
		capped = append(capped, "a"+strings.Repeat(".a", i))
	}

	cc := map[string]struct {
		Field  string
		Result []string
	}{
		"No parent":       {Field: "level"},
		"Several parents": {Field: "labels.k8s.pod", Result: []string{"labels", "labels.k8s"}},
		"More parents than an index maps": {
			Field:  strings.Repeat("a.", 1000) + "x",
			Result: capped,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, openSearchParents(c.Field))
		})
	}
}

func Test_openSearchSource_flatten(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Source openSearchSource
		Result map[string]string
	}{
		"Nothing": {
			Source: openSearchSource{},
			Result: map[string]string{},
		},
		"Nested objects": {
			Source: openSearchSource{"a": map[string]any{"b": map[string]any{"c": "x"}}, "a.d": "y"},
			Result: map[string]string{"a.b.c": "x", "a.d": "y"},
		},
		"Every kind of value": {
			Source: openSearchSource{
				"s":    "text",
				"n":    json.Number("1e3"),
				"b":    false,
				"arr":  []any{json.Number("1"), "two", map[string]any{"x": nil}},
				"null": nil,
			},
			Result: map[string]string{"s": "text", "n": "1e3", "b": "false", "arr": `[1,"two",{"x":null}]`},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			out := map[string]string{}
			c.Source.flatten("", out)
			assert.Equal(t, c.Result, out)
		})
	}
}

func Test_openSearchTermsBucket_value(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Bucket openSearchTermsBucket
		Result string
	}{
		"Text":    {Bucket: openSearchTermsBucket{Key: "web"}, Result: "web"},
		"Number":  {Bucket: openSearchTermsBucket{Key: json.Number("42")}, Result: "42"},
		"Boolean": {Bucket: openSearchTermsBucket{Key: json.Number("1"), KeyAsString: "true"}, Result: "true"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Bucket.value())
		})
	}
}

func Test_openSearchResponseError(t *testing.T) {
	cc := map[string]struct {
		Status int
		Body   string
		Err    error
	}{
		"Refused login without a body": {
			Status: http.StatusUnauthorized,
			Body:   openSearchTestdata(t, "opensearch/unauthorized-1.3.json"),
			Err:    ErrUnauthorized,
		},
		"Refused login in plain text": {
			Status: http.StatusUnauthorized,
			Body:   openSearchTestdata(t, "opensearch/unauthorized-3.10.txt"),
			Err:    ErrUnauthorized,
		},
		"Missing permission": {
			Status: http.StatusForbidden,
			Body:   openSearchTestdata(t, "opensearch/forbidden.json"),
			Err:    fmt.Errorf("%w: %s", ErrUnauthorized, "no permissions for [indices:data/read/search] and User [name=oxy_read, backend_roles=[], requestedTenant=null]"),
		},
		"Refused login on Elasticsearch": {
			Status: http.StatusUnauthorized,
			Body:   openSearchTestdata(t, "elasticsearch/unauthorized.json"),
			Err:    ErrUnauthorized,
		},
		"Missing permission on Elasticsearch": {
			Status: http.StatusForbidden,
			Body:   openSearchTestdata(t, "elasticsearch/forbidden.json"),
			Err: fmt.Errorf("%w: %s", ErrUnauthorized, "action [indices:data/read/search] is unauthorized for user [noperm] "+
				"with effective roles [], this action is granted by the index privileges [read,all]"),
		},
		"Redirect": {
			Status: http.StatusFound,
			Err:    ErrRedirected,
		},
		"Index that does not exist": {
			Status: http.StatusNotFound,
			Body:   openSearchTestdata(t, "opensearch/index-not-found.json"),
			Err:    fmt.Errorf("%w: no such index [missing-index]", ErrInvalidConfiguration),
		},
		"Path that does not exist": {
			Status: http.StatusNotFound,
			Body:   `404 page not found`,
			Err:    ErrEndpointNotFound,
		},
		"Rate limit": {
			Status: http.StatusTooManyRequests,
			Err:    ErrRateLimited,
		},
		"Server error": {
			Status: http.StatusServiceUnavailable,
			Err:    ErrUnreachable,
		},
		"Query error with root causes": {
			Status: http.StatusBadRequest,
			Body:   openSearchTestdata(t, "opensearch/field-expansion.json"),
			Err:    NewInvalidQueryError("failed to create query: field expansion for [*] matches too many fields, limit: 1024, got: 2203"),
		},
		"Query error without root causes": {
			Status: http.StatusBadRequest,
			Body:   `{"error":{"type":"parse_exception","reason":"bad request"}}`,
			Err:    NewInvalidQueryError("bad request"),
		},
		"Query error in plain text": {
			Status: http.StatusBadRequest,
			Body:   "bad\n",
			Err:    NewInvalidQueryError("bad"),
		},
		"Query error without a body": {
			Status: http.StatusBadRequest,
			Err:    NewInvalidQueryError("the data source rejected the query"),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, openSearchResponseError(c.Status, []byte(c.Body)))
		})
	}
}

func Test_LuceneStrings(t *testing.T) {
	t.Parallel()

	values := map[string]string{
		"v":     `a "b]`,
		"env":   "prod eu",
		"op":    "OR",
		"empty": "",
		"o":     "O",
		"r":     "R",
		"regex": "a/b|c",
		"slash": `a\`,
		"star":  "*",
		"eq":    "=2",
		"none":  `<n"o>`,
		"some":  "<n*",
		"num":   "5",
	}

	cc := map[string]struct {
		Query  string
		Result string
		Err    error
	}{
		"Value of two words":              {Query: `level:$env x`, Result: `level:prod\ eu x`},
		"Value inside a term":             {Query: `level:a-$env*`, Result: `level:a-prod\ eu*`},
		"Value as a field":                {Query: `$env:x`, Result: `prod\ eu:x`},
		"Value in a group":                {Query: `level:($env OR $op)`, Result: `level:(prod\ eu OR \OR)`},
		"Value in a phrase":               {Query: `msg:"$v" $v`, Result: `msg:"a \"b]" a\ \"b\]`},
		"Value after an escaped quote":    {Query: `msg:"x\"$v"`, Result: `msg:"x\"a \"b]"`},
		"Phrase that no quote closes":     {Query: `"$v`, Result: `"a \"b]`},
		"Phrase that ends in a backslash": {Query: `$env "\`, Result: `prod\ eu "\`},
		"Escaped quote outside a phrase":  {Query: `a\"$v`, Result: `a\"a\ \"b\]`},
		"Value in a range":                {Query: `n:[$v TO "$v"} $env`, Result: `n:[a\u0020\u0022b\u005d TO "a\u0020\u0022b\u005d"} prod\ eu`},
		"Value in a pattern":              {Query: `/$regex"/ x:$env`, Result: `/a\/b|c"/ x:prod\ eu`},
		"Value that a pattern cannot hold": {
			Query: `/$slash/`,
			Err:   assert.AnError,
		},
		"Escaped references":                  {Query: `"\$env" /\$env/ k:["\$env" TO b]`, Result: `"\$env" /\$env/ k:["\$env" TO b]`},
		"Bound that leaves the range open":    {Query: `k:[$star TO b]`, Err: assert.AnError},
		"Quoted bound that does the same":     {Query: `k:["$star" TO b]`, Err: assert.AnError},
		"Slash that no slash closes":          {Query: `a/b "$v"`, Result: `a/b "a \"b]"`},
		"Empty value on its own":              {Query: `$empty`, Result: ``},
		"Empty value after a term":            {Query: `level:error $empty`, Result: `level:error `},
		"Empty value inside a term":           {Query: `level:api-$empty`, Result: `level:api-`},
		"Empty value in a phrase":             {Query: `level:"$empty"`, Result: `level:""`},
		"Empty value at the end of a group":   {Query: `(level:$empty)`, Result: `(level:"")`},
		"Empty value before more of a term":   {Query: `level:$empty-x y`, Result: `level:\-x y`},
		"Empty value before another":          {Query: `level:$empty$env y`, Result: `level:prod\ eu y`},
		"Two empty values":                    {Query: `level:$empty$empty y`, Result: `level:"" y`},
		"Two values that make an operator":    {Query: `$o$r`, Result: `\OR`},
		"Backslash before a value":            {Query: `level:\$env x`, Result: `level:prod\ eu x`},
		"Backslash before no value":           {Query: `level:\$1 x`, Result: `level:\$1 x`},
		"Empty bound":                         {Query: `k:[$empty TO b]`, Err: assert.AnError},
		"Empty quoted bound":                  {Query: `k:["$empty" TO b]`, Result: `k:["" TO b]`},
		"Bound with more text":                {Query: `k:[a$empty TO \$env]`, Result: `k:[a TO prod\u0020eu]`},
		"Empty value after a field":           {Query: `level:$empty x`, Result: `level:"" x`},
		"Empty value after a field and space": {Query: `level: $empty x`, Result: `level: "" x`},
		"Empty value after a comparison":      {Query: `n:>=$empty x`, Result: `n:>="" x`},
		"Empty value after a sign":            {Query: `x -$empty y`, Result: `x -"" y`},
		"Empty value after an operator word":  {Query: `x AND NOT $empty y`, Result: `x AND NOT "" y`},
		"Comparison sign in a whole term":     {Query: `$none x:$none (-$none)`, Result: `"<n\"o>" x:"<n\"o>" (-"<n\"o>")`},
		"Comparison sign inside a term":       {Query: `a-$none`, Result: `a-\<n\"o\>`},
		"Comparison sign before more text":    {Query: `x:$none*`, Result: `x:\<n\"o\>*`},
		"Comparison sign with a wildcard":     {Query: `x:$some`, Result: `x:\<n*`},
		"Comparison sign after another":       {Query: `n:>=$none`, Err: assert.AnError},
		"Equals sign after a comparison":      {Query: `n:>$eq`, Err: assert.AnError},
		"Comparison sign before plain text":   {Query: `x:$none-api`, Err: assert.AnError},
		"Comparison sign before a wildcard":   {Query: `x:$none-ap?`, Result: `x:\<n\"o\>-ap?`},
		"Empty value before a minus":          {Query: `x $empty-api`, Result: `x \-api`},
		"Empty value before a minus in group": {Query: `x ($empty-api)`, Result: `x (\-api)`},
		"Empty value before a colon":          {Query: `x $empty:api`, Result: `x :api`},
		"Number of a phrase":                  {Query: `msg:"a b"~$num x`, Result: `msg:"a b"~5 x`},
		"Wildcard after a number":             {Query: `msg:"a b"~5$star x`, Err: assert.AnError},
		"Word for a number":                   {Query: `msg:a^$env x`, Err: assert.AnError},
		"Empty value for a number":            {Query: `msg:a~$empty x`, Result: `msg:a~ x`},
		"Escape in a value for a number":      {Query: `msg:a^$slash`, Err: assert.AnError},
		"Escaped reference for a number":      {Query: `msg:a^\$num x`, Result: `msg:a^5 x`},
		"Empty value after many spaces":       {Query: "level:" + strings.Repeat(" ", 70) + "$empty x", Result: "level:" + strings.Repeat(" ", 70) + `"" x`},
		"Operator after a quote in a range":   {Query: `k:[a"b TO c] $op x`, Result: `k:[a"b TO c] \OR x`},
		"Value after an escaped sign":         {Query: `msg:a\~$star`, Result: `msg:a\~*`},
		"Empty value after a symbol":          {Query: `x && $empty y`, Result: `x && "" y`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := variable.Substitute(values, LuceneStrings, c.Query)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, []string{c.Result}, res)
		})
	}

	for _, img := range _openSearchImages {
		t.Run(path.Base(img), func(t *testing.T) {
			t.Parallel()

			o := prepOpenSearch(t, img, OpenSearchSettings{Index: _openSearchDateIndex})

			for _, q := range []string{`level.keyword:$v`, `level.keyword:"$v"`, `x:y OR level.keyword:($v)`, `level.keyword:[$v TO "$v"]`} {
				assertOddLevels(t, q, LuceneStrings, o.Logs)
			}
		})
	}
}

func Test_luceneTermPart(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Query string
		From  int
		// To is the end of the part. There is no part when it is zero.
		To     int
		Value  string
		Result string
	}{
		"No reference":                    {Query: `a $b`},
		"Backslash before no reference":   {Query: `\a`},
		"References in a row":             {Query: `a:$b$c-d`, From: 2, To: 6, Value: "x y", Result: `x\ y`},
		"Backslash before a reference":    {Query: `\$b`, To: 3, Value: `\x y`, Result: `x\ y`},
		"Empty value after an operator":   {Query: `a:$b`, From: 2, To: 4, Result: `""`},
		"Comparison sign in a whole term": {Query: `a:$b`, From: 2, To: 4, Value: "<n", Result: `"<n"`},
		"Comparison sign inside a term":   {Query: `a:c-$b`, From: 4, To: 6, Value: "<n", Result: `\<n`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			part, ok := luceneTermPart(c.Query, c.From)
			require.Equal(t, c.To > 0, ok)

			if !ok {
				return
			}

			assert.Equal(t, c.From, part.From)
			assert.Equal(t, c.To, part.To)
			assert.True(t, part.Whole)

			res, ok := part.Escape(c.Value)
			assert.True(t, ok)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_emptyLuceneTerm(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		After  string
		Result string
	}{
		"End of the query": {After: "", Result: `""`},
		"Space":            {After: " x", Result: `""`},
		"Wide space":       {After: "\u3000x", Result: `""`},
		"End of a group":   {After: ")", Result: `""`},
		"Boost":            {After: "^2", Result: `""`},
		"Operator":         {After: "-x", Result: `\`},
		"Wildcard":         {After: "*", Result: ""},
		"More text":        {After: ".x", Result: ""},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, emptyLuceneTerm(c.After))
		})
	}
}

func Test_luceneRangeParts(t *testing.T) {
	t.Parallel()

	parts := luceneRangeParts(`["$a" TO b$c$d]`, 1, 15)
	require.Len(t, parts, 2)
	assert.Equal(t, []int{2, 4}, []int{parts[0].From, parts[0].To})
	assert.False(t, parts[0].Whole)
	assert.Equal(t, []int{10, 14}, []int{parts[1].From, parts[1].To})
	assert.True(t, parts[1].Whole)
}

func Test_escapeLuceneTerm(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Value  string
		Result string
	}{
		"Plain word":            {Value: "prod", Result: "prod"},
		"Wildcards":             {Value: "pro?-*", Result: `pro?\-*`},
		"Operator word":         {Value: "AND", Result: `\AND`},
		"Word with an operator": {Value: "ANDROID", Result: "ANDROID"},
		"White space":           {Value: "a b\tc\nd\re\u3000f", Result: "a\\ b\\\tc\\\nd\\\re\\\u3000f"},
		"Syntax":                {Value: `\"/:^~+-!&|<>=()[]{}`, Result: `\\\"\/\:\^\~\+\-\!\&\|\<\>\=\(\)\[\]\{\}`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, escapeLuceneTerm(c.Value))
		})
	}
}

func Test_escapeLuceneBound(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Value  string
		Result string
	}{
		"Plain word":       {Value: "2026-01-01", Result: "2026-01-01"},
		"Open bound":       {Value: "*"},
		"Range word":       {Value: "TO", Result: `\TO`},
		"Closing brackets": {Value: `a b]c}`, Result: `a\u0020b\u005dc\u007d`},
		"Quote":            {Value: `a"\`, Result: `a\u0022\u005c`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, ok := escapeLuceneBound(c.Value)
			assert.Equal(t, c.Result != "", ok)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_escapeLuceneRegexp(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Value  string
		Result string
		OK     bool
	}{
		"Pattern":                     {Value: `a.*|b c`, Result: `a.*|b c`, OK: true},
		"Slash":                       {Value: `a/b`, Result: `a\/b`, OK: true},
		"Escaped slash":               {Value: `a\/b`, Result: `a\/b`, OK: true},
		"Slash after two backslashes": {Value: `a\\/b`, Result: `a\\\/b`, OK: true},
		"Backslash at the end":        {Value: `a\`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, ok := escapeLuceneRegexp(c.Value)
			assert.Equal(t, c.OK, ok)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_lucenePhraseEnd(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Query  string
		Result int
	}{
		"Phrase":               {Query: `"ab" c`, Result: 3},
		"Escaped quote inside": {Query: `"a\"b" c`, Result: 5},
		"No closing quote":     {Query: `"ab`, Result: 3},
		"Backslash at the end": {Query: `"a\`, Result: 3},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, lucenePhraseEnd(c.Query, 0))
		})
	}
}

func Test_luceneRangeEnd(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Query  string
		Result int
	}{
		"Inclusive range":            {Query: `[a TO b] c`, Result: 7},
		"Exclusive range":            {Query: `{a TO b} c`, Result: 7},
		"Bracket in a quoted bound":  {Query: `["a]" TO b] c`, Result: 10},
		"No closing bracket":         {Query: `[a TO`, Result: 5},
		"No closing quote":           {Query: `["a]`, Result: 4},
		"Quote inside a bound":       {Query: `[a"b TO c] "d]"`, Result: 9},
		"Quoted bound after a space": {Query: `[a TO "b]"] c`, Result: 10},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, luceneRangeEnd(c.Query, 0))
		})
	}
}

func Test_luceneRegexpEnd(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Query  string
		Result int
	}{
		"Pattern":               {Query: `/ab/ c`, Result: 4},
		"Escaped slash inside":  {Query: `/a\/b/ c`, Result: 6},
		"Escaped slash closing": {Query: `/a\/ b`, Result: 4},
		"No closing slash":      {Query: `/ab`, Result: 0},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, luceneRegexpEnd(c.Query, 0))
		})
	}
}
