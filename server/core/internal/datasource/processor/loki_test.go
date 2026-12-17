package processor

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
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

// _lokiVersions are the Loki releases the integration tests run against:
// the oldest supported one and the newest.
var _lokiVersions = []string{"3.0.1", "3.7.11"}

var (
	// _lokiAddrs maps a Loki version to the address of its container.
	_lokiAddrs = map[string]string{}

	// _logsCorpus is the corpus every log container holds.
	_logsCorpus []corpusLine

	// _logsWindow is the hour the corpus spans.
	_logsWindow TimeRange

	// _oddLevels are levels with characters or words that the query
	// languages read as syntax.
	_oddLevels = []string{
		"prod eu", "<none>", ">=5", `a"b\c`, "a'b", "a\nb", "a#b", "a:b", "(a]", "{a}", "a|b", "a,b", "-5", "/a/", "AND", "or", "TO", "in",
	}
)

// corpusLine is one line of the shared logs corpus.
type corpusLine struct {
	// Seq specifies the line's position, which identifies it.
	Seq int

	// Time specifies when the line was written.
	Time time.Time

	// Service specifies the stream the line belongs to.
	Service string

	// Level specifies the line's level.
	Level string

	// TraceID specifies a high-cardinality value kept out of the index.
	TraceID string

	// Message specifies the line itself.
	Message string
}

// newLogsCorpus returns 6000 lines over the hour from base, with the
// traps that break log paging and decoding: one timestamp holding 300
// lines, groups of four sharing a timestamp, pairs one nanosecond apart,
// multi-line, JSON, unicode, quoted, empty and 20 KiB messages.
func newLogsCorpus(base time.Time) []corpusLine {
	const n = 6000

	r := rand.New(rand.NewPCG(42, 42)) //nolint:gosec // a reproducible corpus, not a secret

	offsets := make([]time.Duration, n)

	for i := range offsets {
		offsets[i] = time.Duration(r.Int64N(int64(time.Hour)))
	}

	slices.Sort(offsets)

	for i := 2000; i < 2300; i++ {
		offsets[i] = 30 * time.Minute
	}

	for g := range 50 {
		b := 100 + g*100
		for i := b; i < b+4; i++ {
			offsets[i] = offsets[b]
		}
	}

	for g := range 20 {
		i := 3025 + g*50
		offsets[i+1] = offsets[i] + time.Nanosecond
	}

	slices.Sort(offsets)

	services := []string{"checkout", "payments", "deploy-bot"}
	lines := make([]corpusLine, n)

	for seq, off := range offsets {
		service := services[r.IntN(len(services))]
		level := corpusLevel(r)

		lines[seq] = corpusLine{
			Seq:     seq,
			Time:    base.Add(off),
			Service: service,
			Level:   level,
			TraceID: fmt.Sprintf("%016x", r.Uint64()),
			Message: corpusMessage(r, service, level, seq),
		}
	}

	for _, seq := range []int{10, 2500, 5990} {
		lines[seq].Message = ""
	}

	lines[4000].Message = strings.Repeat("x", 20480)

	return lines
}

// newOddLevelLines returns one line for each odd level, from base on.
func newOddLevelLines(base time.Time) []corpusLine {
	lines := make([]corpusLine, len(_oddLevels))

	for i, level := range _oddLevels {
		lines[i] = corpusLine{
			Seq:     len(_logsCorpus) + i,
			Time:    base.Add(time.Duration(i) * time.Second),
			Service: "checkout",
			Level:   level,
			Message: "odd " + level + " level",
		}
	}

	return lines
}

// assertOddLevels checks for each odd level that q, a query that names it
// as $v, finds the line of that level and no other.
func assertOddLevels(
	t *testing.T,
	q string,
	quoted func(q string) []variable.String,
	logs func(ctx context.Context, q string, tr TimeRange, page LogsPage) (*LogsResult, error),
) {
	t.Helper()

	tr := TimeRange{
		From: _logsWindow.To,
		To:   _logsWindow.To.Add(time.Hour),
	}

	for _, level := range _oddLevels {
		qq, err := variable.Substitute(map[string]string{"v": level}, quoted, q)
		require.NoError(t, err, level)

		res, err := logs(t.Context(), qq[0], tr, LogsPage{Limit: 10})
		require.NoError(t, err, qq[0])
		require.Len(t, res.Lines, 1, qq[0])
		assert.Equal(t, "odd "+level+" level", res.Lines[0].Line, qq[0])
	}
}

// corpusLevel draws a level: 70% info, 10% debug, 12% warn, 8% error.
func corpusLevel(r *rand.Rand) string {
	switch x := r.IntN(100); {
	case x < 70:
		return "info"
	case x < 80:
		return "debug"
	case x < 92:
		return "warn"
	default:
		return "error"
	}
}

// corpusMessage draws a message. Every one ends with its sequence number,
// because Loki drops a line equal to the one before it in its stream.
func corpusMessage(r *rand.Rand, service, level string, seq int) string {
	suffix := " seq=" + strconv.Itoa(seq)

	switch k := r.IntN(100); {
	case level == "error" && k < 30:
		return "panic: runtime error: invalid memory address or nil pointer dereference\n\n" +
			"goroutine 1 [running]:\nmain.handle()\n\t/app/handler.go:42 +0x1d" + suffix
	case (level == "error" || level == "warn") && k < 60:
		return "upstream timeout after 3000ms calling inventory" + suffix
	case k < 75:
		return `{"msg":"cart updated","items":` + strconv.Itoa(r.IntN(9)+1) + `,"seq":` + strconv.Itoa(seq) + `}`
	case k < 80:
		return "Užsakymas patvirtintas ✅ 注文確認 مرحبا" + suffix
	case k < 83:
		return `path "C:\temp\x" not found` + suffix
	default:
		return service + " handled a request" + suffix
	}
}

// startLoki starts a Loki container of the given version holding the
// corpus. Old lines are accepted and kept in the ingesters, which is
// where queries read them from.
func startLoki(version string, corpus []corpusLine) (*gnomock.Container, error) {
	return gnomock.StartCustom(
		"docker.io/grafana/loki:"+version,
		gnomock.DefaultTCP(3100),
		gnomock.WithCommand(
			"-config.file=/etc/loki/local-config.yaml",
			"-validation.reject-old-samples=false",
			"-ingester.max-chunk-age=168h",
			"-querier.query-ingesters-within=0",
		),
		gnomock.WithTimeout(3*time.Minute),
		gnomock.WithHealthCheck(func(ctx context.Context, c *gnomock.Container) error {
			_, err := containerRequest(ctx, http.MethodGet, "http://"+c.DefaultAddress()+"/ready", "", nil)

			return err
		}),
		gnomock.WithInit(func(ctx context.Context, c *gnomock.Container) error {
			return pushLokiCorpus(ctx, c.DefaultAddress(), corpus)
		}),
	)
}

// pushLokiCorpus pushes the corpus into the Loki at addr, one stream per
// service, the level, trace id and sequence number as structured
// metadata.
func pushLokiCorpus(ctx context.Context, addr string, corpus []corpusLine) error {
	type stream struct {
		Stream map[string]string `json:"stream"`
		Values [][]any           `json:"values"`
	}

	streams := map[string]*stream{}

	for _, l := range corpus {
		s, ok := streams[l.Service]
		if !ok {
			s = &stream{Stream: map[string]string{"service_name": l.Service, "env": "prod"}}
			streams[l.Service] = s
		}

		s.Values = append(s.Values, []any{
			strconv.FormatInt(l.Time.UnixNano(), 10),
			l.Message,
			map[string]string{"level": l.Level, "trace_id": l.TraceID, "seq": strconv.Itoa(l.Seq)},
		})
	}

	body := struct {
		Streams []*stream `json:"streams"`
	}{}

	for _, s := range streams {
		body.Streams = append(body.Streams, s)
	}

	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}

	_, err = containerRequest(ctx, http.MethodPost, "http://"+addr+"/loki/api/v1/push", "application/json", raw)

	return err
}

// corpusWhere returns the corpus lines in the window that match.
func corpusWhere(tr TimeRange, match func(corpusLine) bool) map[string]corpusLine {
	out := map[string]corpusLine{}

	for _, l := range _logsCorpus {
		if !l.Time.Before(tr.From) && l.Time.Before(tr.To) && match(l) {
			out[strconv.Itoa(l.Seq)] = l
		}
	}

	return out
}

// assertCorpusLines checks that lines are in the given order and are exactly
// the expected corpus lines, each read once, each with its time, level, message, labels
// and metadata.
func assertCorpusLines(t *testing.T, order LogsOrder, want map[string]corpusLine, lines []LogLine) {
	t.Helper()

	assertLinesOrdered(t, order, lines)

	got := make(map[string]LogLine, len(lines))

	for _, l := range lines {
		got[l.Fields["seq"]] = l
	}

	require.Len(t, lines, len(want), "a line was read twice or missed")
	require.Len(t, got, len(want))

	for seq, w := range want {
		g, ok := got[seq]
		require.True(t, ok, "line %s is missing", seq)

		assert.True(t, w.Time.Equal(g.Time), "line %s time", seq)
		assert.Equal(t, newLogLevel(w.Level), g.Level, "line %s level", seq)
		assert.Equal(t, w.Message, g.Line, "line %s message", seq)
		assert.Equal(t, map[string]string{"service_name": w.Service, "env": "prod"}, g.Labels, "line %s labels", seq)
		assert.Equal(t, w.TraceID, g.Fields["trace_id"], "line %s trace id", seq)
	}
}

func Test_NewLoki(t *testing.T) {
	t.Parallel()

	inp := &InputMock{}

	l := NewLoki(inp)
	require.NotNil(t, l)
	assert.Same(t, inp, l.inp)
}

func Test_Loki_Close(t *testing.T) {
	t.Parallel()

	assert.NoError(t, NewLoki(&InputMock{}).Close())
}

func Test_Loki_TestConnection(t *testing.T) {
	cc := map[string]struct {
		Inp     *InputMock
		Handler http.Handler
		Version string

		// TLS indicates whether the handler is served over TLS, with
		// CACertificate as the credentials' CA, or the server's own
		// certificate when it is empty.
		TLS           bool
		CACertificate string

		// Creds is the credentials JSON the data source is given, in place
		// of a username and password.
		Creds string

		Result ConnectionStatus
		Err    error
	}{
		"Error returned by Loki.client": {
			Inp: &InputMock{
				CredentialsFunc: func() credentials.Credentials { return stubCredentials(`{`) },
			},
			Err: assert.AnError,
		},
		"Invalid CA certificate": {
			Inp: &InputMock{
				URLFunc:         func() string { return "https://loki.test" },
				CredentialsFunc: func() credentials.Credentials { return caCredentials("not a certificate") },
			},
			Result: ConnectionStatusInvalidCACertificate,
		},
		"Unreachable data source": {
			Inp:    &InputMock{URLFunc: func() string { return "http://127.0.0.1:1" }},
			Result: ConnectionStatusUnreachable,
		},
		"Server the CA certificate did not sign": {
			Handler:       testutil.JSONHandler(_lokiBuildInfoPath, http.StatusOK, `{"version":"v3.7.9"}`),
			TLS:           true,
			CACertificate: _testCA,
			Result:        ConnectionStatusUnreachable,
		},
		"Successful connection verified with a CA certificate": {
			Handler: testutil.JSONHandler(_lokiBuildInfoPath, http.StatusOK, `{"version":"v3.7.9"}`),
			TLS:     true,
			Result:  ConnectionStatusSuccess,
		},
		"Unauthorized data source": {
			Handler: testutil.JSONHandler(_lokiBuildInfoPath, http.StatusUnauthorized, `no org id`),
			Result:  ConnectionStatusUnauthorized,
		},
		"Redirecting data source": {
			Handler: http.RedirectHandler("http://example.com/", http.StatusMovedPermanently),
			Result:  ConnectionStatusUnreachable,
		},
		"Forbidden data source": {
			Handler: testutil.JSONHandler(_lokiBuildInfoPath, http.StatusForbidden, `{}`),
			Result:  ConnectionStatusUnauthorized,
		},
		"Rejected token": { //nolint:gosec // static test credentials
			Handler: tokenHandler(testutil.JSONHandler(_lokiBuildInfoPath, http.StatusOK, `{"version":"v3.7.9"}`)),
			Creds:   `{"kind":"token","token":"bad"}`,
			Result:  ConnectionStatusUnauthorized,
		},
		"Successful connection with a token": {
			Handler: tokenHandler(testutil.JSONHandler(_lokiBuildInfoPath, http.StatusOK, `{"version":"v3.7.9"}`)),
			Creds:   `{"kind":"token","token":"` + _testToken + `"}`,
			Result:  ConnectionStatusSuccess,
		},
		"Not a Loki": {
			Handler: testutil.JSONHandler(_lokiBuildInfoPath, http.StatusNotFound, `not found`),
			Result:  ConnectionStatusUnreachable,
		},
		"Build info that is not JSON": {
			Handler: testutil.JSONHandler(_lokiBuildInfoPath, http.StatusOK, `<html>`),
			Result:  ConnectionStatusUnreachable,
		},
		"Unsupported version": {
			Handler: testutil.JSONHandler(_lokiBuildInfoPath, http.StatusOK, `{"version":"2.9.17"}`),
			Result:  ConnectionStatusVersionNotSupported,
		},
		"Unparsed version is accepted": {
			Handler: testutil.JSONHandler(_lokiBuildInfoPath, http.StatusOK, `{"version":"k330-5aa4b92"}`),
			Result:  ConnectionStatusSuccess,
		},
		"Successful connection with credentials": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if u, p, ok := r.BasicAuth(); !ok || u != "user" || p != "pass" {
					w.WriteHeader(http.StatusUnauthorized)

					return
				}

				_, err := w.Write([]byte(`{"version":"v3.7.9"}`))
				assert.NoError(t, err)
			}),
			Result: ConnectionStatusSuccess,
		},
		"Successful connection to the oldest supported Loki": {
			Version: "3.0.1",
			Result:  ConnectionStatusSuccess,
		},
		"Successful connection to the newest Loki": {
			Version: "3.7.11",
			Result:  ConnectionStatusSuccess,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			inp := c.Inp

			switch {
			case inp != nil:
				t.Cleanup(http.DefaultTransport.(*http.Transport).CloseIdleConnections)
			case c.TLS:
				inp = prepTLSInput(t, c.Handler, c.CACertificate)
			default:
				target := ""
				if c.Version != "" {
					target = "http://" + _lokiAddrs[c.Version]
				}

				creds := cmp.Or(c.Creds, `{"kind":"basic","username":"user","password":"pass"}`)

				inp = prepHTTPInput(t, target, c.Handler)
				inp.CredentialsFunc = func() credentials.Credentials { return stubCredentials(creds) }
			}

			l := NewLoki(inp)

			t.Cleanup(func() { assert.NoError(t, l.Close()) })

			cs, err := l.TestConnection(t.Context())
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, cs)
		})
	}
}

func Test_Loki_Logs(t *testing.T) {
	lastQuarter := TimeRange{
		From: _logsWindow.To.Add(-15 * time.Minute),
		To:   _logsWindow.To,
	}

	streamsBody := func(flags string) string {
		return `{"status":"success","data":{"resultType":"streams",` + flags + `"result":[` +
			`{"stream":{"service_name":"b"},"values":[["2000","second",{"structuredMetadata":{"level":"warn"}}]]},` +
			`{"stream":{"service_name":"a"},"values":[["3000","third",{}],["1000","first",{"parsed":{"detected_level":"error"}}]]}]}}`
	}

	cc := map[string]struct {
		Handler   http.Handler
		Query     string
		Range     TimeRange
		Page      LogsPage
		Match     func(corpusLine) bool
		WalkLimit int
		Result    *LogsResult
		Err       error
	}{
		"Error returned by Loki": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusBadRequest, `parse error at line 1, col 12: syntax error`),
			Range:   _logsWindow,
			Page:    LogsPage{Limit: 10},
			Err:     NewInvalidQueryError("parse error at line 1, col 12: syntax error"),
		},
		"Merged streams come back newest first": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusOK, streamsBody(`"encodingFlags":["categorize-labels"],`)),
			Range:   TimeRange{From: time.Unix(0, 0), To: time.Unix(0, 4000)},
			Page:    LogsPage{Limit: 10},
			Result: &LogsResult{
				Status: QueryStatusOK,
				Lines: []LogLine{
					{Time: time.Unix(0, 3000).UTC(), Level: LogLevelUnknown, Line: "third", Labels: map[string]string{"service_name": "a"}, Fields: map[string]string{}},
					{Time: time.Unix(0, 2000).UTC(), Level: LogLevelWarning, Line: "second", Labels: map[string]string{"service_name": "b"}, Fields: map[string]string{"level": "warn"}},
					{Time: time.Unix(0, 1000).UTC(), Level: LogLevelError, Line: "first", Labels: map[string]string{"service_name": "a"}, Fields: map[string]string{}, Parsed: map[string]string{"detected_level": "error"}},
				},
				PreviousCursor: null.ValueFrom(newCursor(time.Unix(0, 3001), time.Nanosecond)),
			},
		},
		"Merged streams come back oldest first when asc": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusOK, streamsBody(`"encodingFlags":["categorize-labels"],`)),
			Range:   TimeRange{From: time.Unix(0, 0), To: time.Unix(0, 4000)},
			Page:    LogsPage{Limit: 10, Order: LogsOrderAsc},
			Result: &LogsResult{
				Status: QueryStatusOK,
				Lines: []LogLine{
					{Time: time.Unix(0, 1000).UTC(), Level: LogLevelError, Line: "first", Labels: map[string]string{"service_name": "a"}, Fields: map[string]string{}, Parsed: map[string]string{"detected_level": "error"}},
					{Time: time.Unix(0, 2000).UTC(), Level: LogLevelWarning, Line: "second", Labels: map[string]string{"service_name": "b"}, Fields: map[string]string{"level": "warn"}},
					{Time: time.Unix(0, 3000).UTC(), Level: LogLevelUnknown, Line: "third", Labels: map[string]string{"service_name": "a"}, Fields: map[string]string{}},
				},
				PreviousCursor: null.ValueFrom(newCursor(time.Unix(0, 1000), time.Nanosecond)),
			},
		},
		"Label filter": {
			Query:     `{service_name="checkout"}`,
			Range:     _logsWindow,
			Match:     func(l corpusLine) bool { return l.Service == "checkout" },
			WalkLimit: _maxLogsLimit,
		},
		"Level filter": {
			Query:     `{env="prod"} | level="error"`,
			Range:     _logsWindow,
			Match:     func(l corpusLine) bool { return l.Level == "error" },
			WalkLimit: _maxLogsLimit,
		},
		"Text match": {
			Query:     `{env="prod"} |= "timeout"`,
			Range:     _logsWindow,
			Match:     func(l corpusLine) bool { return strings.Contains(l.Message, "timeout") },
			WalkLimit: _maxLogsLimit,
		},
		"Last fifteen minutes": {
			Query:     `{env="prod"}`,
			Range:     lastQuarter,
			Match:     func(corpusLine) bool { return true },
			WalkLimit: _maxLogsLimit,
		},
		"First page of a hundred": {
			Query: `{env="prod"}`,
			Range: _logsWindow,
			Page:  LogsPage{Limit: 100},
			Match: func(corpusLine) bool { return true },
		},
		"Walk at limit 7": {
			Query:     `{env="prod"}`,
			Range:     _logsWindow,
			Match:     func(corpusLine) bool { return true },
			WalkLimit: 7,
		},
		"Walk at limit 100": {
			Query:     `{env="prod"}`,
			Range:     _logsWindow,
			Match:     func(corpusLine) bool { return true },
			WalkLimit: 100,
		},
		"First page of a hundred asc": {
			Query: `{env="prod"}`,
			Range: _logsWindow,
			Page:  LogsPage{Limit: 100, Order: LogsOrderAsc},
			Match: func(corpusLine) bool { return true },
		},
		"Asc walk at limit 7": {
			Query:     `{env="prod"}`,
			Range:     _logsWindow,
			Page:      LogsPage{Order: LogsOrderAsc},
			Match:     func(corpusLine) bool { return true },
			WalkLimit: 7,
		},
		"Asc walk at limit 100": {
			Query:     `{env="prod"}`,
			Range:     _logsWindow,
			Page:      LogsPage{Order: LogsOrderAsc},
			Match:     func(corpusLine) bool { return true },
			WalkLimit: 100,
		},
		"Asc walk with a label filter": {
			Query:     `{service_name="checkout"}`,
			Range:     _logsWindow,
			Page:      LogsPage{Order: LogsOrderAsc},
			Match:     func(l corpusLine) bool { return l.Service == "checkout" },
			WalkLimit: _maxLogsLimit,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Handler != nil {
				res, err := NewLoki(prepHTTPInput(t, "", c.Handler)).Logs(t.Context(), c.Query, c.Range, c.Page)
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

			for _, v := range _lokiVersions {
				t.Run(v, func(t *testing.T) {
					t.Parallel()

					l := NewLoki(prepHTTPInput(t, "http://"+_lokiAddrs[v], nil))
					want := corpusWhere(c.Range, c.Match)

					if c.WalkLimit == 0 {
						res, err := l.Logs(t.Context(), c.Query, c.Range, c.Page)
						require.NoError(t, err)
						require.NotEmpty(t, res.Lines)

						asc := c.Page.Order == LogsOrderAsc
						last := res.Lines[len(res.Lines)-1].Time
						assertCorpusLines(t, c.Page.Order, corpusWhere(c.Range, func(cl corpusLine) bool {
							if asc {
								return !cl.Time.After(last)
							}

							return !cl.Time.Before(last)
						}), res.Lines)
						assert.True(t, res.NextCursor.Valid)

						return
					}

					page := LogsPage{Limit: c.WalkLimit, Order: c.Page.Order}
					lines, last := walkLogs(t, l.fetchLines(c.Query), c.Range, page, time.Nanosecond)
					assertCorpusLines(t, c.Page.Order, want, lines)

					back := walkLogsBack(t, l.fetchLines(c.Query), c.Range, c.Page.Order, c.WalkLimit, last, time.Nanosecond)
					assertCorpusLines(t, oppositeLogsOrder(c.Page.Order), want, back)
				})
			}
		})
	}
}

func Test_Loki_fetchLines(t *testing.T) {
	cc := map[string]struct {
		Handler   http.Handler
		Limit     int
		Order     LogsOrder
		Direction string
		Result    []LogLine
		Err       error
	}{
		"Error returned by Loki.get": {
			Handler:   testutil.JSONHandler(_lokiQueryRangePath, http.StatusBadRequest, `bad`),
			Direction: "backward",
			Err:       NewInvalidQueryError("bad"),
		},
		"Metric query": {
			Handler:   testutil.JSONHandler(_lokiQueryRangePath, http.StatusOK, `{"data":{"resultType":"matrix","result":[]}}`),
			Direction: "backward",
			Err:       NewInvalidQueryError("a logs block needs a log query; a metric query such as rate() belongs in a metrics block"),
		},
		"Encoding flag dropped": {
			Handler:   testutil.JSONHandler(_lokiQueryRangePath, http.StatusOK, `{"data":{"resultType":"streams","result":[]}}`),
			Direction: "backward",
			Err:       ConnectionStatusVersionNotSupported.Error(),
		},
		"Streams that do not decode": {
			Handler:   testutil.JSONHandler(_lokiQueryRangePath, http.StatusOK, `{"data":{"resultType":"streams","encodingFlags":["categorize-labels"],"result":{}}}`),
			Direction: "backward",
			Err:       assert.AnError,
		},
		"Lines past the limit are dropped": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusOK, `{"data":{"resultType":"streams","encodingFlags":["categorize-labels"],"result":[`+
				`{"stream":{},"values":[["2","b"],["1","a"]]}]}}`),
			Limit:     1,
			Order:     LogsOrderDesc,
			Direction: "backward",
			Result: []LogLine{
				{Time: time.Unix(0, 2).UTC(), Level: LogLevelUnknown, Line: "b", Labels: map[string]string{}, Fields: map[string]string{}},
			},
		},
		"Lines past the limit are dropped asc": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusOK, `{"data":{"resultType":"streams","encodingFlags":["categorize-labels"],"result":[`+
				`{"stream":{"s":"b"},"values":[["2","b"]]},{"stream":{"s":"a"},"values":[["1","a"],["3","c"]]}]}}`),
			Limit:     2,
			Order:     LogsOrderAsc,
			Direction: "forward",
			Result: []LogLine{
				{Time: time.Unix(0, 1).UTC(), Level: LogLevelUnknown, Line: "a", Labels: map[string]string{"s": "a"}, Fields: map[string]string{}},
				{Time: time.Unix(0, 2).UTC(), Level: LogLevelUnknown, Line: "b", Labels: map[string]string{"s": "b"}, Fields: map[string]string{}},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var (
				query  http.Header
				params url.Values
			)

			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query = r.Header.Clone()
				params = r.URL.Query()
				c.Handler.ServeHTTP(w, r)
			})

			fetch := NewLoki(prepHTTPInput(t, "", h)).fetchLines(`{a="b"}`)

			lines, err := fetch(t.Context(), time.Unix(0, 0), time.Unix(0, 10), c.Limit, c.Order)

			assert.Equal(t, _lokiCategorizeLabels, query.Get(_lokiEncodingFlagsHeader))
			assert.Equal(t, c.Direction, params.Get("direction"))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, lines)
		})
	}
}

func Test_Loki_LogsVolume(t *testing.T) {
	// a range from 60 to 80 seconds counts in one-second buckets
	window := TimeRange{From: time.Unix(60, 0), To: time.Unix(80, 0)}

	// seconds lists the buckets of window, with the given counts and zero
	// elsewhere.
	seconds := func(counts map[int64]float64) [][2]any {
		points := make([][2]any, 0, 20)

		for sec := int64(60); sec < 80; sec++ {
			points = append(points, [2]any{sec, counts[sec]})
		}

		return points
	}

	cc := map[string]struct {
		Handler http.Handler
		Range   TimeRange
		Result  *QueryResult
		Err     error
	}{
		"Error returned by Loki": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusBadRequest, `bad`),
			Range:   _logsWindow,
			Err:     NewInvalidQueryError("bad"),
		},
		"Query that failed to execute": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusUnprocessableEntity, `too many series`),
			Range:   _logsWindow,
			Err:     NewInvalidQueryError("too many series"),
		},
		"Unauthorized data source": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusUnauthorized, `no org id`),
			Range:   _logsWindow,
			Err:     ConnectionStatusUnauthorized.Error(),
		},
		"Forbidden data source": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusForbidden, `{}`),
			Range:   _logsWindow,
			Err:     ConnectionStatusUnauthorized.Error(),
		},
		"Rate limited data source": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusTooManyRequests, `{"message":"too many requests"}`),
			Range:   _logsWindow,
			Err:     ErrRateLimited,
		},
		"Data source that is down": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusServiceUnavailable, `<html>upstream down</html>`),
			Range:   _logsWindow,
			Err:     ConnectionStatusUnreachable.Error(),
		},
		"Result that does not decode": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusOK, `{"data":{"resultType":"matrix","result":{}}}`),
			Range:   _logsWindow,
			Err:     assert.AnError,
		},
		"No lines": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusOK, `{"data":{"resultType":"matrix","result":[]}}`),
			Range:   window,
			Result: &QueryResult{
				Status: QueryStatusNoData,
				Data: []QueryResultSeries{
					{Labels: map[string]string{}, Metrics: seconds(nil)},
				},
			},
		},
		"Points become bucket starts and levels merge": {
			Handler: testutil.JSONHandler(_lokiQueryRangePath, http.StatusOK, `{"data":{"resultType":"matrix","result":[`+
				`{"metric":{"detected_level":"warn"},"values":[[66,"2"]]},`+
				`{"metric":{"level":"WARNING"},"values":[[66,"3"],[71,"1"]]},`+
				`{"metric":{},"values":[[71,"4"]]}]}}`),
			Range: window,
			Result: &QueryResult{
				Status: QueryStatusOK,
				Data: []QueryResultSeries{
					{Labels: map[string]string{"level": "unknown"}, Metrics: seconds(map[int64]float64{70: 4})},
					{Labels: map[string]string{"level": "warning"}, Metrics: seconds(map[int64]float64{65: 5, 70: 1})},
				},
			},
		},
		"Volume of the corpus": {
			Range: _logsWindow,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Handler != nil {
				res, err := NewLoki(prepHTTPInput(t, "", c.Handler)).LogsVolume(t.Context(), `{a="b"}`, c.Range)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				assert.Equal(t, c.Result, res)

				return
			}

			want := map[string]float64{}

			for _, l := range corpusWhere(c.Range, func(corpusLine) bool { return true }) {
				want[string(newLogLevel(l.Level))]++
			}

			for _, v := range _lokiVersions {
				t.Run(v, func(t *testing.T) {
					t.Parallel()

					res, err := NewLoki(prepHTTPInput(t, "http://"+_lokiAddrs[v], nil)).
						LogsVolume(t.Context(), `{env="prod"}`, c.Range)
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

func Test_Loki_LogFields(t *testing.T) {
	labels := []LogField{
		{Name: "env", Kind: LogFieldKindLabel},
		{Name: "service_name", Kind: LogFieldKindLabel},
	}

	cc := map[string]struct {
		Handler http.Handler
		Query   string
		Result  *LogFieldsResult
		Contain map[string][]LogField
		Err     error
	}{
		"Error returned by the labels request": {
			Handler: testutil.JSONHandler(_lokiLabelsPath, http.StatusBadRequest, `bad`),
			Err:     NewInvalidQueryError("bad"),
		},
		"Error returned by the detected fields request": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == _lokiLabelsPath {
					_, err := w.Write([]byte(`{"data":["env"]}`))
					assert.NoError(t, err)

					return
				}

				w.WriteHeader(http.StatusBadRequest)
			}),
			Query: `{a="b"}`,
			Err:   assert.AnError,
		},
		"Labels only without a query": {
			Handler: testutil.JSONHandler(_lokiLabelsPath, http.StatusOK, `{"data":["service_name","env"]}`),
			Result: &LogFieldsResult{Fields: []LogField{
				{Name: "env", Kind: LogFieldKindLabel},
				{Name: "service_name", Kind: LogFieldKindLabel},
			}},
		},
		"Labels then detected fields": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := `{"fields":[{"label":"trace_id"},{"label":"env"},{"label":"detected_level"}]}`
				query := `{a="b"} |= "x"`

				if r.URL.Path == _lokiLabelsPath {
					body = `{"data":["env"]}`
					query = `{a="b"}`
				}

				assert.Equal(t, query, r.URL.Query().Get("query"))

				_, err := w.Write([]byte(body))
				assert.NoError(t, err)
			}),
			Query: `{a="b"} |= "x"`,
			Result: &LogFieldsResult{Fields: []LogField{
				{Name: "env", Kind: LogFieldKindLabel},
				{Name: "detected_level", Kind: LogFieldKindField},
				{Name: "trace_id", Kind: LogFieldKindField},
			}},
		},
		// structured metadata appears in detected fields from Loki 3.2.
		"Fields of the corpus": {
			Query: `{env="prod"} |= "timeout"`,
			Contain: map[string][]LogField{
				"3.0.1": labels,
				"3.7.11": append(slices.Clone(labels),
					LogField{Name: "level", Kind: LogFieldKindField},
					LogField{Name: "trace_id", Kind: LogFieldKindField},
				),
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Handler != nil {
				res, err := NewLoki(prepHTTPInput(t, "", c.Handler)).LogFields(t.Context(), c.Query, _logsWindow)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				assert.Equal(t, c.Result, res)

				return
			}

			for _, v := range _lokiVersions {
				t.Run(v, func(t *testing.T) {
					t.Parallel()

					res, err := NewLoki(prepHTTPInput(t, "http://"+_lokiAddrs[v], nil)).
						LogFields(t.Context(), c.Query, _logsWindow)
					require.NoError(t, err)
					assert.Subset(t, res.Fields, c.Contain[v])
				})
			}
		})
	}
}

func Test_Loki_LogFieldValues(t *testing.T) {
	cc := map[string]struct {
		Handler  http.Handler
		Field    string
		Query    string
		Result   *LogFieldValuesResult
		Contains map[string][]string
		Err      error
	}{
		"Error returned by the label values request": {
			Handler: testutil.JSONHandler("/loki/api/v1/label/env/values", http.StatusBadRequest, `bad`),
			Field:   "env",
			Err:     NewInvalidQueryError("bad"),
		},
		"Error returned by the detected field values request": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/loki/api/v1/label/") {
					_, err := w.Write([]byte(`{"data":[]}`))
					assert.NoError(t, err)

					return
				}

				w.WriteHeader(http.StatusBadRequest)
			}),
			Field: "trace_id",
			Query: `{a="b"}`,
			Err:   assert.AnError,
		},
		"Label values": {
			Handler: testutil.JSONHandler("/loki/api/v1/label/env/values", http.StatusOK, `{"data":["prod"]}`),
			Field:   "env",
			Result:  &LogFieldValuesResult{Values: []LogFieldValue{{Value: "prod", Count: null.Int{}}}},
		},
		"No values without a query": {
			Handler: testutil.JSONHandler("/loki/api/v1/label/trace_id/values", http.StatusOK, `{"data":[]}`),
			Field:   "trace_id",
			Result:  &LogFieldValuesResult{Values: []LogFieldValue{}},
		},
		"Detected values when the field is not a label": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := `{"values":["abc"]}`
				query := `{a="b"} | json`

				if strings.HasPrefix(r.URL.Path, "/loki/api/v1/label/") {
					body = `{"data":[]}`
					query = `{a="b"}`
				}

				assert.Equal(t, query, r.URL.Query().Get("query"))

				_, err := w.Write([]byte(body))
				assert.NoError(t, err)
			}),
			Field:  "trace_id",
			Query:  `{a="b"} | json`,
			Result: &LogFieldValuesResult{Values: []LogFieldValue{{Value: "abc", Count: null.Int{}}}},
		},
		"Loki without detected field values": {
			Handler: testutil.JSONHandler("/loki/api/v1/label/trace_id/values", http.StatusOK, `{"data":[]}`),
			Field:   "trace_id",
			Query:   `{a="b"}`,
			Result:  &LogFieldValuesResult{Values: []LogFieldValue{}},
		},
		"Values are capped": {
			Handler: testutil.JSONHandler("/loki/api/v1/label/env/values", http.StatusOK,
				`{"data":["`+strings.Repeat(`v","`, _maxLogFieldValues)+`v"]}`),
			Field: "env",
		},
		"Service names of the corpus": {
			Field: "service_name",
			Result: &LogFieldValuesResult{Values: []LogFieldValue{
				{Value: "checkout"},
				{Value: "deploy-bot"},
				{Value: "payments"},
			}},
		},
		// detected field values exist from Loki 3.3.
		"Levels of the corpus": {
			Field: "level",
			Query: `{env="prod"} |= "seq="`,
			Contains: map[string][]string{
				"3.0.1":  {},
				"3.7.11": {"debug", "error", "info", "warn"},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Handler != nil {
				res, err := NewLoki(prepHTTPInput(t, "", c.Handler)).
					LogFieldValues(t.Context(), c.Field, c.Query, _logsWindow)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				if c.Result == nil {
					assert.Len(t, res.Values, _maxLogFieldValues)

					return
				}

				assert.Equal(t, c.Result, res)

				return
			}

			for _, v := range _lokiVersions {
				t.Run(v, func(t *testing.T) {
					t.Parallel()

					res, err := NewLoki(prepHTTPInput(t, "http://"+_lokiAddrs[v], nil)).
						LogFieldValues(t.Context(), c.Field, c.Query, _logsWindow)
					require.NoError(t, err)

					if c.Result != nil {
						assert.Equal(t, c.Result, res)

						return
					}

					values := make([]string, 0, len(res.Values))

					for _, fv := range res.Values {
						values = append(values, fv.Value)
					}

					assert.ElementsMatch(t, c.Contains[v], values)
				})
			}
		})
	}
}

func Test_lokiEntry_UnmarshalJSON(t *testing.T) {
	cc := map[string]struct {
		JSON   string
		Result lokiEntry
		Err    error
	}{
		"Not an array":            {JSON: `{}`, Err: assert.AnError},
		"Too few parts":           {JSON: `["1"]`, Err: assert.AnError},
		"Time that is a number":   {JSON: `[1, "a"]`, Err: assert.AnError},
		"Time that is not an int": {JSON: `["soon", "a"]`, Err: assert.AnError},
		"Line that is a number":   {JSON: `["1", 2]`, Err: assert.AnError},
		"Metadata that is not an object": {
			JSON: `["1", "a", []]`,
			Err:  assert.AnError,
		},
		"Time and line only": {
			JSON:   `["1793019494670388731", "a"]`,
			Result: lokiEntry{ns: 1793019494670388731, line: "a", metadata: map[string]string{}},
		},
		"Structured metadata and parsed keys apart": {
			JSON: `["1", "a", {"structuredMetadata":{"k":"meta","m":"1"},"parsed":{"k":"parsed","p":"2"}}]`,
			Result: lokiEntry{
				ns:       1,
				line:     "a",
				metadata: map[string]string{"k": "meta", "m": "1"},
				parsed:   map[string]string{"k": "parsed", "p": "2"},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var le lokiEntry

			err := json.Unmarshal([]byte(c.JSON), &le)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, le)
		})
	}
}

func Test_lokiEntry_logLine(t *testing.T) {
	cc := map[string]struct {
		Entry  lokiEntry
		Stream map[string]string
		Result LogLine
	}{
		"Detected level in metadata wins": {
			Entry:  lokiEntry{ns: 5, line: "a", metadata: map[string]string{"detected_level": "error", "level": "info"}},
			Stream: map[string]string{"level": "debug"},
			Result: LogLine{
				Time:   time.Unix(0, 5).UTC(),
				Level:  LogLevelError,
				Line:   "a",
				Labels: map[string]string{"level": "debug"},
				Fields: map[string]string{"detected_level": "error", "level": "info"},
			},
		},
		"Parsed level wins over metadata": {
			Entry: lokiEntry{
				ns:       5,
				line:     "level=warn",
				metadata: map[string]string{"level": "info"},
				parsed:   map[string]string{"level": "warn"},
			},
			Stream: nil,
			Result: LogLine{
				Time:   time.Unix(0, 5).UTC(),
				Level:  LogLevelWarning,
				Line:   "level=warn",
				Labels: map[string]string{},
				Fields: map[string]string{"level": "info"},
				Parsed: map[string]string{"level": "warn"},
			},
		},
		"Level from the stream labels": {
			Entry:  lokiEntry{ns: 5, line: "a", metadata: map[string]string{}},
			Stream: map[string]string{"level": "WARN"},
			Result: LogLine{
				Time:   time.Unix(0, 5).UTC(),
				Level:  LogLevelWarning,
				Line:   "a",
				Labels: map[string]string{"level": "WARN"},
				Fields: map[string]string{},
			},
		},
		"No level at all": {
			Entry:  lokiEntry{ns: 5, line: "a", metadata: map[string]string{}},
			Stream: nil,
			Result: LogLine{
				Time:   time.Unix(0, 5).UTC(),
				Level:  LogLevelUnknown,
				Line:   "a",
				Labels: map[string]string{},
				Fields: map[string]string{},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Entry.logLine(c.Stream))
		})
	}
}

func Test_LokiStreamSelector(t *testing.T) {
	cc := map[string]struct {
		Query  string
		Result string
	}{
		"Selector and pipeline":        {Query: ` {a="b"} |= "x"`, Result: `{a="b"}`},
		"Brace inside a quoted value":  {Query: `{a="}"} | json`, Result: `{a="}"}`},
		"Escaped quote inside a value": {Query: `{a="\"}"}`, Result: `{a="\"}"}`},
		"Brace inside a raw string":    {Query: "{a=`}`}", Result: "{a=`}`}"},
		"Never closed":                 {Query: `{a="b"`, Result: ""},
		"Metric query":                 {Query: `rate({a="b"}[1m])`, Result: ""},
		"Empty query":                  {Query: ``, Result: ""},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, LokiStreamSelector(c.Query))
		})
	}
}

func Test_createLokiWindowParams(t *testing.T) {
	tr := TimeRange{From: time.Unix(0, 1), To: time.Unix(0, 2)}

	cc := map[string]struct {
		Query  string
		Result map[string][]string
	}{
		"Without a query": {
			Result: map[string][]string{"start": {"1"}, "end": {"2"}},
		},
		"With a query": {
			Query:  `{a="b"}`,
			Result: map[string][]string{"start": {"1"}, "end": {"2"}, "query": {`{a="b"}`}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, map[string][]string(createLokiWindowParams(c.Query, tr)))
		})
	}
}

func Test_LogQLStrings(t *testing.T) {
	t.Parallel()

	values := map[string]string{"v": "a\"b'c\\d\ne", "label": "app", "dur": "5m", "two": "app or b"}

	cc := map[string]struct {
		Query  string
		Result string
		Err    error
	}{
		"Name and duration":           {Query: `sum by ($label) (rate({$label="x"}[$dur]))`, Result: `sum by (app) (rate({app="x"}[5m]))`},
		"Value in double quotes":      {Query: `{a="$v"} |= "$v"`, Result: `{a="a\"b'c\\d\ne"} |= "a\"b'c\\d\ne"`},
		"Value in backticks":          {Query: "{a=\"x\"} |~ `$v`", Result: "{a=\"x\"} |~ `" + values["v"] + "`"},
		"Value in a comment":          {Query: "{a=\"x\"} # \"$two\n|= \"$v\"", Result: "{a=\"x\"} # \" \n|= \"a\\\"b'c\\\\d\\ne\""},
		"Value after slash comments":  {Query: "{/* #1 */ a=\"$v\"} // 5\" rack\n | b=$dur", Result: "{/* #1 */ a=\"a\\\"b'c\\\\d\\ne\"} // 5\" rack\n | b=5m"},
		"Two words after a comment":   {Query: "{a=\"x\"} // 5\" rack\n | b=$two", Err: assert.AnError},
		"Two words without quotes":    {Query: `{a="x"} | b=$two`, Err: assert.AnError},
		"Single quotes are no string": {Query: `{a="x"} | b='$v'`, Err: assert.AnError},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := variable.Substitute(values, LogQLStrings, c.Query)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, []string{c.Result}, res)
		})
	}

	for _, v := range _lokiVersions {
		t.Run(v, func(t *testing.T) {
			t.Parallel()

			l := NewLoki(prepHTTPInput(t, "http://"+_lokiAddrs[v], nil))

			// Loki 3.0 keeps the JSON escapes of structured metadata, so the
			// level is searched for in the line.
			for _, q := range []string{`{env="prod"} |= "odd $v level"`, "{env=\"prod\"} |= `odd $v level`"} {
				assertOddLevels(t, q, LogQLStrings, l.Logs)
			}
		})
	}
}
