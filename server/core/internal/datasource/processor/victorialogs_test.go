package processor

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/guregu/null/v5"
	"github.com/orlangure/gnomock"
	"github.com/oxynote/oxynote/server/core/internal/datasource/credentials"
	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// _victoriaLogsDefaultMsg is what VictoriaLogs stores as the message of
	// a log that has none.
	_victoriaLogsDefaultMsg = "missing _msg field; see https://docs.victoriametrics.com/victorialogs/keyconcepts/#message-field"

	// _victoriaLogsReadyInterval is how often the corpus is checked for
	// being readable after it was pushed.
	_victoriaLogsReadyInterval = 200 * time.Millisecond
)

// _victoriaLogsVersions are the VictoriaLogs image tags the integration
// tests run against: the oldest supported release and the newest.
var _victoriaLogsVersions = []string{"v1.40.0", "v1.55.0"}

// _victoriaLogsAddrs maps a VictoriaLogs version to the address of its
// container.
var _victoriaLogsAddrs = map[string]string{}

// _victoriaLogsLevelMessages maps messages to the level read from them. The
// containers hold each one as a log without a level field.
var _victoriaLogsLevelMessages = map[string]string{
	"order placed": "",

	// logfmt.
	`level=error msg="charge failed"`:          "error",
	`ts=1 lvl="warn" msg=x`:                    "warn",
	`severity=info level=error`:                "error",
	`level= severity=warn`:                     "warn",
	`level=error msg="retry level=debug now"`:  "error",
	`msg="retry level=debug now" level=error`:  "error",
	`level=error msg="say \"hi level=debug"`:   "error",
	`msg="not closed level=error`:              "error",
	`level=verbose ERROR`:                      "verbose",
	`msg=ok error=<nil>`:                       "",
	`msg=ok trace_id=abc`:                      "",
	`2026/12/19 10:00:00 ERROR failed code=12`: "ERROR",

	// JSON.
	`{"msg":"charge failed","level":"error"}`: "error",
	`{"severity":"info","level":"error"}`:     "error",
	`{"level":"","severity":"warn"}`:          "warn",
	`{"level":null,"severity":"warn"}`:        "warn",
	`{"level":9,"msg":"x"}`:                   "9",
	`{"level":20,"msg":"x"}`:                  "debug",
	`{"severity":20,"msg":"x"}`:               "20",
	`{"error":null,"msg":"request ok"}`:       "",
	`{"msg":"ERROR level=error now"}`:         "",
	`{"level":"ERROR"`:                        "",

	// words.
	"ERROR disk full":             "ERROR",
	"WARNING: low disk":           "WARNING",
	"[warn] retry after ERROR":    "warn",
	"[Warning] low disk":          "Warning",
	"fatal: not a git repository": "fatal",
	"CRITICAL alert: disk":        "CRITICAL",
	"an error happened":           "",
	"GET /alert 200":              "",
	"stderr: 5 lines":             "",
	"ERROR_CODE 5":                "",
}

// startVictoriaLogs starts a VictoriaLogs container of the given version
// holding the corpus. It returns once every corpus line can be read.
func startVictoriaLogs(version string, corpus []corpusLine) (*gnomock.Container, error) {
	return gnomock.StartCustom(
		"docker.io/victoriametrics/victoria-logs:"+version,
		gnomock.DefaultTCP(9428),
		gnomock.WithTimeout(3*time.Minute),
		gnomock.WithHealthCheck(func(ctx context.Context, c *gnomock.Container) error {
			_, err := containerRequest(ctx, http.MethodGet, "http://"+c.DefaultAddress()+"/health", "", nil)

			return err
		}),
		gnomock.WithInit(func(ctx context.Context, c *gnomock.Container) error {
			return pushVictoriaLogsCorpus(ctx, c.DefaultAddress(), corpus)
		}),
	)
}

// pushVictoriaLogsCorpus pushes the corpus into the VictoriaLogs at addr,
// one stream per service, the level, trace id and sequence number as
// plain fields. The messages of _victoriaLogsLevelMessages go a minute before
// the corpus. It returns once a count matches every log.
func pushVictoriaLogsCorpus(ctx context.Context, addr string, corpus []corpusLine) error {
	var body bytes.Buffer

	enc := json.NewEncoder(&body)

	for _, l := range corpus {
		row := map[string]string{
			"time":         l.Time.Format(time.RFC3339Nano),
			"msg":          l.Message,
			"service_name": l.Service,
			"env":          "prod",
			"level":        l.Level,
			"trace_id":     l.TraceID,
			"seq":          strconv.Itoa(l.Seq),
		}

		if err := enc.Encode(row); err != nil {
			return err
		}
	}

	for msg := range _victoriaLogsLevelMessages {
		row := map[string]string{
			"time":         _logsWindow.From.Add(-time.Minute).Format(time.RFC3339Nano),
			"msg":          msg,
			"service_name": "levels",
		}

		if err := enc.Encode(row); err != nil {
			return err
		}
	}

	target := "http://" + addr + "/insert/jsonline?_stream_fields=service_name,env&_time_field=time&_msg_field=msg"
	// a form content type would make VictoriaLogs read the logs as form
	// values.
	if _, err := containerRequest(ctx, http.MethodPost, target, "application/stream+json", body.Bytes()); err != nil {
		return err
	}

	params := url.Values{
		"query": {"* | stats count() n"},
		"start": {_logsWindow.From.Add(-time.Hour).Format(time.RFC3339Nano)},
		"end":   {_logsWindow.To.Add(time.Hour).Format(time.RFC3339Nano)},
	}
	want := fmt.Sprintf(`{"n":"%d"}`, len(corpus)+len(_victoriaLogsLevelMessages))

	// the pushed logs become readable once VictoriaLogs flushes them,
	// which takes about a second.
	return backoff.Retry(func() error {
		res, err := containerRequest(ctx, http.MethodGet, "http://"+addr+_victoriaLogsQueryPath+"?"+params.Encode(), "", nil)
		if err != nil {
			return backoff.Permanent(err)
		}

		if got := strings.TrimSpace(string(res)); got != want {
			return fmt.Errorf("victorialogs counts %s, want %s", got, want)
		}

		return nil
	}, backoff.WithContext(backoff.NewConstantBackOff(_victoriaLogsReadyInterval), ctx))
}

// victoriaLogsCorpusWhere returns the corpus lines in the window that
// match, as VictoriaLogs returns them: an empty message is the default
// one.
func victoriaLogsCorpusWhere(tr TimeRange, match func(corpusLine) bool) map[string]corpusLine {
	lines := corpusWhere(tr, match)

	for seq, l := range lines {
		if l.Message == "" {
			l.Message = _victoriaLogsDefaultMsg
			lines[seq] = l
		}
	}

	return lines
}

// prepVictoriaLogs returns a processor reading the container of the given
// version.
func prepVictoriaLogs(t *testing.T, version string) *VictoriaLogs {
	t.Helper()

	return NewVictoriaLogs(slog.New(slog.DiscardHandler), prepHTTPInput(t, "http://"+_victoriaLogsAddrs[version], nil))
}

func Test_NewVictoriaLogs(t *testing.T) {
	t.Parallel()

	inp := &InputMock{}

	log := slog.New(slog.DiscardHandler)

	vl := NewVictoriaLogs(log, inp)
	require.NotNil(t, vl)
	assert.Same(t, log, vl.log)
	assert.Same(t, inp, vl.inp)
}

func Test_VictoriaLogs_Close(t *testing.T) {
	t.Parallel()

	assert.NoError(t, NewVictoriaLogs(slog.New(slog.DiscardHandler), &InputMock{}).Close())
}

func Test_VictoriaLogs_TestConnection(t *testing.T) {
	buildinfo := `{"status":"success","data":{"version":"v1.40.0"}}`

	cc := map[string]struct {
		Inp     *InputMock
		Handler http.Handler
		Version string

		// TLS indicates whether the handler is served over TLS, with the
		// server's own certificate as the credentials' CA.
		TLS bool

		// Creds is the credentials JSON the data source is given, in place
		// of a username and password.
		Creds string

		Result ConnectionStatus
		Err    error
	}{
		"Error returned by httpClient.authClient": {
			Inp: &InputMock{
				CredentialsFunc: func() credentials.Credentials { return stubCredentials(`{`) },
			},
			Err: assert.AnError,
		},
		"Invalid CA certificate": {
			Inp: &InputMock{
				URLFunc:         func() string { return "https://victorialogs.test" },
				CredentialsFunc: func() credentials.Credentials { return caCredentials("not a certificate") },
			},
			Result: ConnectionStatusInvalidCACertificate,
		},
		"Unreachable data source": {
			Inp:    &InputMock{URLFunc: func() string { return "http://127.0.0.1:1" }},
			Result: ConnectionStatusUnreachable,
		},
		"Successful connection verified with a CA certificate": {
			Handler: testutil.JSONHandler(_victoriaLogsBuildinfoPath, http.StatusOK, buildinfo),
			TLS:     true,
			Result:  ConnectionStatusSuccess,
		},
		"Unauthorized data source": {
			Handler: testutil.JSONHandler(_victoriaLogsBuildinfoPath, http.StatusUnauthorized, `Unauthorized`),
			Result:  ConnectionStatusUnauthorized,
		},
		"Forbidden data source": {
			Handler: testutil.JSONHandler(_victoriaLogsBuildinfoPath, http.StatusForbidden, `{}`),
			Result:  ConnectionStatusUnauthorized,
		},
		"Redirecting data source": {
			Handler: http.RedirectHandler("http://example.com/", http.StatusMovedPermanently),
			Result:  ConnectionStatusUnreachable,
		},
		"Rejected token": { //nolint:gosec // static test credentials
			Handler: tokenHandler(testutil.JSONHandler(_victoriaLogsBuildinfoPath, http.StatusOK, buildinfo)),
			Creds:   `{"kind":"token","token":"bad"}`,
			Result:  ConnectionStatusUnauthorized,
		},
		"Successful connection with a token": {
			Handler: tokenHandler(testutil.JSONHandler(_victoriaLogsBuildinfoPath, http.StatusOK, buildinfo)),
			Creds:   `{"kind":"token","token":"` + _testToken + `"}`,
			Result:  ConnectionStatusSuccess,
		},
		"Successful connection with credentials": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if u, p, ok := r.BasicAuth(); !ok || u != "user" || p != "pass" {
					w.WriteHeader(http.StatusUnauthorized)

					return
				}

				_, err := w.Write([]byte(buildinfo))
				assert.NoError(t, err)
			}),
			Result: ConnectionStatusSuccess,
		},
		"Server that has no such endpoint": {
			Handler: testutil.JSONHandler("/elsewhere", http.StatusOK, buildinfo),
			Result:  ConnectionStatusUnreachable,
		},
		"Answer that is not JSON": {
			Handler: testutil.JSONHandler(_victoriaLogsBuildinfoPath, http.StatusOK, `<html>`),
			Result:  ConnectionStatusUnreachable,
		},
		"Answer without a version": {
			Handler: testutil.JSONHandler(_victoriaLogsBuildinfoPath, http.StatusOK, `{"status":"success"}`),
			Result:  ConnectionStatusUnreachable,
		},
		"Successful connection to the oldest supported VictoriaLogs": {
			Version: _victoriaLogsVersions[0],
			Result:  ConnectionStatusSuccess,
		},
		"Successful connection to the newest VictoriaLogs": {
			Version: _victoriaLogsVersions[1],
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
				inp = prepTLSInput(t, c.Handler, "")
			default:
				target := ""
				if c.Version != "" {
					target = "http://" + _victoriaLogsAddrs[c.Version]
				}

				creds := cmp.Or(c.Creds, `{"kind":"basic","username":"user","password":"pass"}`)

				inp = prepHTTPInput(t, target, c.Handler)
				inp.CredentialsFunc = func() credentials.Credentials { return stubCredentials(creds) }
			}

			vl := NewVictoriaLogs(slog.New(slog.DiscardHandler), inp)

			t.Cleanup(func() { assert.NoError(t, vl.Close()) })

			cs, err := vl.TestConnection(t.Context())
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, cs)
		})
	}
}

func Test_VictoriaLogs_Logs(t *testing.T) {
	lastQuarter := TimeRange{
		From: _logsWindow.To.Add(-15 * time.Minute),
		To:   _logsWindow.To,
	}

	rows := `{"_time":"1970-01-01T00:00:00.000002Z","_stream":"{service_name=\"b\"}","_msg":"second","service_name":"b","severity":"WARN"}` + "\n" +
		`{"_time":"1970-01-01T00:00:00.000003Z","_stream":"{service_name=\"a\"}","_stream_id":"x","_msg":"third","service_name":"a"}` + "\n" +
		`{"_time":"1970-01-01T00:00:00.000001Z","_stream":"{service_name=\"a\"}","_msg":"first","service_name":"a","level":"error"}` + "\n"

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
		"Error returned by httpClient.fetchRaw": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusBadRequest,
				`cannot parse query [foo |]: unexpected pipe ""`),
			Range: _logsWindow,
			Page:  LogsPage{Limit: 10},
			Err:   NewInvalidQueryError(`cannot parse query [foo |]: unexpected pipe ""`),
		},
		"Rows come back newest first": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusOK, rows),
			Range:   TimeRange{From: time.Unix(0, 0), To: time.Unix(0, 4000)},
			Page:    LogsPage{Limit: 10},
			Result: &LogsResult{
				Status: QueryStatusOK,
				Lines: []LogLine{
					{Time: time.Unix(0, 3000).UTC(), Level: LogLevelUnknown, Line: "third", Labels: map[string]string{"service_name": "a"}, Fields: map[string]string{}},
					{Time: time.Unix(0, 2000).UTC(), Level: LogLevelWarning, Line: "second", Labels: map[string]string{"service_name": "b"}, Fields: map[string]string{"severity": "WARN"}},
					{Time: time.Unix(0, 1000).UTC(), Level: LogLevelError, Line: "first", Labels: map[string]string{"service_name": "a"}, Fields: map[string]string{"level": "error"}},
				},
				PreviousCursor: null.ValueFrom(newCursor(time.Unix(0, 3001), time.Nanosecond)),
			},
		},
		"Row without a time": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusOK, `{"n":"3"}`+"\n"),
			Query:   "* | stats count() n",
			Range:   _logsWindow,
			Page:    LogsPage{Limit: 10},
			Err:     ErrVictoriaLogsNoTime,
		},
		"Stream filter": {
			Query:     `_stream:{service_name="checkout"}`,
			Range:     _logsWindow,
			Match:     func(l corpusLine) bool { return l.Service == "checkout" },
			WalkLimit: _maxLogsLimit,
		},
		"Level filter": {
			Query:     `level:="error"`,
			Range:     _logsWindow,
			Match:     func(l corpusLine) bool { return l.Level == "error" },
			WalkLimit: _maxLogsLimit,
		},
		"Text match": {
			Query:     `timeout`,
			Range:     _logsWindow,
			Match:     func(l corpusLine) bool { return strings.Contains(l.Message, "timeout") },
			WalkLimit: _maxLogsLimit,
		},
		"Last fifteen minutes": {
			Range:     lastQuarter,
			Match:     func(corpusLine) bool { return true },
			WalkLimit: _maxLogsLimit,
		},
		"Relative time filter": {
			Query:     "_time:15m",
			Range:     _logsWindow,
			Match:     func(l corpusLine) bool { return !l.Time.Before(lastQuarter.From) },
			WalkLimit: 100,
		},
		"First page of a hundred": {
			Range: _logsWindow,
			Page:  LogsPage{Limit: 100},
			Match: func(corpusLine) bool { return true },
		},
		"Walk at limit 7": {
			Range:     _logsWindow,
			Match:     func(corpusLine) bool { return true },
			WalkLimit: 7,
		},
		"Walk at limit 100": {
			Range:     _logsWindow,
			Match:     func(corpusLine) bool { return true },
			WalkLimit: 100,
		},
		"First page of a hundred asc": {
			Range: _logsWindow,
			Page:  LogsPage{Limit: 100, Order: LogsOrderAsc},
			Match: func(corpusLine) bool { return true },
		},
		"Asc walk at limit 7": {
			Range:     _logsWindow,
			Page:      LogsPage{Order: LogsOrderAsc},
			Match:     func(corpusLine) bool { return true },
			WalkLimit: 7,
		},
		"Asc walk at limit 100": {
			Range:     _logsWindow,
			Page:      LogsPage{Order: LogsOrderAsc},
			Match:     func(corpusLine) bool { return true },
			WalkLimit: 100,
		},
		"Asc walk with a stream filter": {
			Query:     `_stream:{service_name="checkout"}`,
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
				res, err := NewVictoriaLogs(slog.New(slog.DiscardHandler), prepHTTPInput(t, "", c.Handler)).Logs(t.Context(), c.Query, c.Range, c.Page)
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

			for _, v := range _victoriaLogsVersions {
				t.Run(v, func(t *testing.T) {
					t.Parallel()

					vl := prepVictoriaLogs(t, v)
					want := victoriaLogsCorpusWhere(c.Range, c.Match)

					if c.WalkLimit == 0 {
						res, err := vl.Logs(t.Context(), c.Query, c.Range, c.Page)
						require.NoError(t, err)
						require.NotEmpty(t, res.Lines)

						asc := c.Page.Order == LogsOrderAsc
						last := res.Lines[len(res.Lines)-1].Time
						assertCorpusLines(t, c.Page.Order, victoriaLogsCorpusWhere(c.Range, func(cl corpusLine) bool {
							if asc {
								return !cl.Time.After(last)
							}

							return !cl.Time.Before(last)
						}), res.Lines)
						assert.True(t, res.NextCursor.Valid)

						return
					}

					page := LogsPage{Limit: c.WalkLimit, Order: c.Page.Order}
					lines, last := walkLogs(t, vl.fetchLines(c.Query, c.Range.To), c.Range, page, time.Nanosecond)
					assertCorpusLines(t, c.Page.Order, want, lines)

					back := walkLogsBack(t, vl.fetchLines(c.Query, c.Range.To), c.Range, c.Page.Order, c.WalkLimit, last, time.Nanosecond)
					assertCorpusLines(t, oppositeLogsOrder(c.Page.Order), want, back)
				})
			}
		})
	}
}

func Test_VictoriaLogs_LogsVolume(t *testing.T) {
	// a range from 60 to 80 seconds counts in one-second buckets.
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
		Levels  map[string]float64
		Result  *QueryResult
		Err     error
	}{
		"Error returned by VictoriaLogs.fetchHits": {
			Handler: testutil.JSONHandler(_victoriaLogsHitsPath, http.StatusOK, `{"hits":{}}`),
			Range:   _logsWindow,
			Err:     assert.AnError,
		},
		"No logs": {
			Handler: testutil.JSONHandler(_victoriaLogsHitsPath, http.StatusOK, `{"hits":[]}`),
			Range:   window,
			Result: &QueryResult{
				Status: QueryStatusNoData,
				Data: []QueryResultSeries{
					{Labels: map[string]string{}, Metrics: seconds(nil)},
				},
			},
		},
		"Groups merge by their first level field": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				params := r.URL.Query()
				assert.Equal(t, _victoriaLogsLevelFields, params["field"])
				assert.Equal(t, "1s", params.Get("step"))
				assert.Equal(t, "1970-01-01T00:01:00Z", params.Get("start"))
				assert.Equal(t, "1970-01-01T00:01:20Z", params.Get("end"))
				assert.Equal(t, "1970-01-01T00:01:20Z", params.Get("time"))

				_, err := w.Write([]byte(`{"hits":[` +
					`{"fields":{"level":"","severity":"WARN"},"timestamps":["1970-01-01T00:01:06Z"],"values":[2]},` +
					`{"fields":{"level":"warning","severity":"ERROR"},"timestamps":["1970-01-01T00:01:06Z","1970-01-01T00:01:10Z"],"values":[3,1]},` +
					`{"fields":{"level":""},"timestamps":["1970-01-01T00:01:10Z","1970-01-01T00:01:11Z"],"values":[4]}]}`))
				assert.NoError(t, err)
			}),
			Range: window,
			Result: &QueryResult{
				Status: QueryStatusOK,
				Data: []QueryResultSeries{
					{Labels: map[string]string{"level": "unknown"}, Metrics: seconds(map[int64]float64{70: 4})},
					{Labels: map[string]string{"level": "warning"}, Metrics: seconds(map[int64]float64{66: 5, 70: 1})},
				},
			},
		},
		"Volume of the corpus": {
			Range: _logsWindow,
			Levels: func() map[string]float64 {
				want := map[string]float64{}

				for _, l := range corpusWhere(_logsWindow, func(corpusLine) bool { return true }) {
					want[string(newLogLevel(l.Level))]++
				}

				return want
			}(),
		},
		"Volume of logs with the level stored or in the message": {
			Range: TimeRange{From: _logsWindow.From.Add(-30 * time.Minute), To: _logsWindow.To},
			Levels: func() map[string]float64 {
				want := map[string]float64{}

				for _, l := range corpusWhere(_logsWindow, func(corpusLine) bool { return true }) {
					want[string(newLogLevel(l.Level))]++
				}

				for _, lvl := range _victoriaLogsLevelMessages {
					want[string(newLogLevel(lvl))]++
				}

				return want
			}(),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Handler != nil {
				res, err := NewVictoriaLogs(slog.New(slog.DiscardHandler), prepHTTPInput(t, "", c.Handler)).LogsVolume(t.Context(), "", c.Range)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				assert.Equal(t, c.Result, res)

				return
			}

			for _, v := range _victoriaLogsVersions {
				t.Run(v, func(t *testing.T) {
					t.Parallel()

					res, err := prepVictoriaLogs(t, v).LogsVolume(t.Context(), "", c.Range)
					require.NoError(t, err)

					got := map[string]float64{}

					for _, s := range res.Data {
						for _, p := range s.Metrics {
							got[s.Labels["level"]] += p[1].(float64)
						}
					}

					assert.Equal(t, c.Levels, got)
				})
			}
		})
	}
}

func Test_VictoriaLogs_fetchHits(t *testing.T) {
	params := url.Values{"query": {"error # comment"}, "step": {"1s"}}

	// hits answers the count by stored level and the one with the level pipes.
	hits := func(stored, detected http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "1s", r.URL.Query().Get("step"))

			switch r.URL.Query().Get("query") {
			case "error # comment":
				stored.ServeHTTP(w, r)
			case "error # comment\n" + _victoriaLogsLevelPipes:
				detected.ServeHTTP(w, r)
			default:
				assert.Fail(t, "unexpected query")
			}
		})
	}

	answer := func(status int, body string) http.Handler {
		return testutil.JSONHandler(_victoriaLogsHitsPath, status, body)
	}

	unused := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		assert.Fail(t, "unexpected count with the level pipes")
	})

	unleveled := answer(http.StatusOK, `{"hits":[{"fields":{"level":"info"},"values":[1]},{"fields":{"level":""},"values":[2]}]}`)

	cc := map[string]struct {
		Handler http.Handler
		Result  []map[string]string
		Logged  bool
		Err     error
	}{
		"Error returned by httpClient.fetchJSON": {
			Handler: hits(answer(http.StatusBadRequest, "bad query"), unused),
			Err:     NewInvalidQueryError("bad query"),
		},
		"Every log has a stored level": {
			Handler: hits(answer(http.StatusOK, `{"hits":[{"fields":{"severity":"warn"},"values":[1]}]}`), unused),
			Result:  []map[string]string{{"severity": "warn"}},
		},
		"Reading the messages fails": {
			Handler: hits(unleveled, answer(http.StatusBadRequest, "too long")),
			Result:  []map[string]string{{"level": "info"}, {"level": ""}},
			Logged:  true,
		},
		"Reading the messages is too slow": {
			Handler: hits(unleveled, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				<-r.Context().Done()
			})),
			Result: []map[string]string{{"level": "info"}, {"level": ""}},
			Logged: true,
		},
		"Levels read from the messages": {
			Handler: hits(unleveled, answer(http.StatusOK, `{"hits":[{"fields":{"level":"info"},"values":[3]}]}`)),
			Result:  []map[string]string{{"level": "info"}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer

			vl := NewVictoriaLogs(slog.New(slog.NewTextHandler(&logs, nil)), prepHTTPInput(t, "", c.Handler))

			ctx, cancel := context.WithTimeout(t.Context(), _queryTimeout)
			defer cancel()

			res, err := vl.fetchHits(ctx, params)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Logged, logs.Len() > 0)
			assert.NoError(t, ctx.Err())

			if err != nil {
				return
			}

			fields := make([]map[string]string, 0, len(res.Hits))

			for _, h := range res.Hits {
				fields = append(fields, h.Fields)
			}

			assert.Equal(t, c.Result, fields)
		})
	}
}

func Test_VictoriaLogs_LogFields(t *testing.T) {
	cc := map[string]struct {
		Handler http.Handler
		Query   string
		Result  *LogFieldsResult
		Err     error
	}{
		"Error returned by httpClient.fetchJSON for the stream field names": {
			Handler: testutil.JSONHandler(_victoriaLogsStreamFieldNamesPath, http.StatusBadRequest, `bad`),
			Err:     NewInvalidQueryError("bad"),
		},
		"Error returned by httpClient.fetchJSON for the field names": {
			Handler: testutil.JSONHandler(_victoriaLogsStreamFieldNamesPath, http.StatusOK, `{"values":[]}`),
			Err:     assert.AnError,
		},
		"Stream fields then other fields": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "error", r.URL.Query().Get("query"))

				body := `{"values":[{"value":"_msg","hits":3},{"value":"_stream","hits":3},{"value":"_stream_id","hits":3},` +
					`{"value":"_time","hits":3},{"value":"trace_id","hits":2},{"value":"service","hits":3},{"value":"env","hits":3},{"value":"level","hits":1}]}`
				if r.URL.Path == _victoriaLogsStreamFieldNamesPath {
					body = `{"values":[{"value":"service","hits":3},{"value":"env","hits":3}]}`
				}

				_, err := w.Write([]byte(body))
				assert.NoError(t, err)
			}),
			Query: "error",
			Result: &LogFieldsResult{Fields: []LogField{
				{Name: "env", Kind: LogFieldKindLabel},
				{Name: "service", Kind: LogFieldKindLabel},
				{Name: "level", Kind: LogFieldKindField},
				{Name: "trace_id", Kind: LogFieldKindField},
			}},
		},
		"Fields of the corpus": {
			Query: "timeout",
			Result: &LogFieldsResult{Fields: []LogField{
				{Name: "env", Kind: LogFieldKindLabel},
				{Name: "service_name", Kind: LogFieldKindLabel},
				{Name: "level", Kind: LogFieldKindField},
				{Name: "seq", Kind: LogFieldKindField},
				{Name: "trace_id", Kind: LogFieldKindField},
			}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Handler != nil {
				res, err := NewVictoriaLogs(slog.New(slog.DiscardHandler), prepHTTPInput(t, "", c.Handler)).LogFields(t.Context(), c.Query, _logsWindow)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				assert.Equal(t, c.Result, res)

				return
			}

			for _, v := range _victoriaLogsVersions {
				t.Run(v, func(t *testing.T) {
					t.Parallel()

					res, err := prepVictoriaLogs(t, v).LogFields(t.Context(), c.Query, _logsWindow)
					require.NoError(t, err)
					assert.Equal(t, c.Result, res)
				})
			}
		})
	}
}

func Test_VictoriaLogs_LogFieldValues(t *testing.T) {
	counted := func(match func(corpusLine) bool, value func(corpusLine) string) map[string]int64 {
		out := map[string]int64{}

		for _, l := range corpusWhere(_logsWindow, match) {
			out[value(l)]++
		}

		return out
	}

	cc := map[string]struct {
		Handler http.Handler
		Field   string
		Query   string
		Result  *LogFieldValuesResult
		Len     int
		Counts  map[string]int64
		Err     error
	}{
		"Error returned by httpClient.fetchJSON": {
			Handler: testutil.JSONHandler(_victoriaLogsFieldValuesPath, http.StatusBadRequest, `bad`),
			Field:   "env",
			Err:     NewInvalidQueryError("bad"),
		},
		"Counted values": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				params := r.URL.Query()
				assert.Equal(t, "env", params.Get("field"))
				assert.Equal(t, "1000", params.Get("limit"))
				assert.Equal(t, _victoriaLogsMatchAll, params.Get("query"))

				_, err := w.Write([]byte(`{"values":[{"value":"prod","hits":5},{"value":"dev","hits":2}]}`))
				assert.NoError(t, err)
			}),
			Field: "env",
			Result: &LogFieldValuesResult{Values: []LogFieldValue{
				{Value: "prod", Count: null.IntFrom(5)},
				{Value: "dev", Count: null.IntFrom(2)},
			}},
		},
		"Logs without the field are left out": {
			Handler: testutil.JSONHandler(_victoriaLogsFieldValuesPath, http.StatusOK, `{"values":[{"value":"","hits":7},{"value":"prod","hits":5}]}`),
			Field:   "env",
			Result:  &LogFieldValuesResult{Values: []LogFieldValue{{Value: "prod", Count: null.IntFrom(5)}}},
		},
		"Values of a cut listing are not counted": {
			Handler: testutil.JSONHandler(_victoriaLogsFieldValuesPath, http.StatusOK, `{"values":[{"value":"prod","hits":0}]}`),
			Field:   "env",
			Result:  &LogFieldValuesResult{Values: []LogFieldValue{{Value: "prod", Count: null.Int{}}}},
		},
		"Values are capped": {
			Handler: testutil.JSONHandler(_victoriaLogsFieldValuesPath, http.StatusOK,
				`{"values":[`+strings.Repeat(`{"value":"v","hits":1},`, _maxLogFieldValues)+`{"value":"v","hits":1}]}`),
			Field: "env",
			Len:   _maxLogFieldValues,
		},
		"Service names of the corpus": {
			Field:  "service_name",
			Counts: counted(func(corpusLine) bool { return true }, func(l corpusLine) string { return l.Service }),
		},
		"Levels of the corpus": {
			Field: "level",
			Query: "timeout",
			Counts: counted(
				func(l corpusLine) bool { return strings.Contains(l.Message, "timeout") },
				func(l corpusLine) string { return l.Level },
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Handler != nil {
				res, err := NewVictoriaLogs(slog.New(slog.DiscardHandler), prepHTTPInput(t, "", c.Handler)).
					LogFieldValues(t.Context(), c.Field, c.Query, _logsWindow)
				testutil.AssertEqualError(t, c.Err, err)

				if err != nil {
					return
				}

				if c.Len > 0 {
					assert.Len(t, res.Values, c.Len)

					return
				}

				assert.Equal(t, c.Result, res)

				return
			}

			for _, v := range _victoriaLogsVersions {
				t.Run(v, func(t *testing.T) {
					t.Parallel()

					res, err := prepVictoriaLogs(t, v).LogFieldValues(t.Context(), c.Field, c.Query, _logsWindow)
					require.NoError(t, err)

					got := map[string]int64{}

					for _, val := range res.Values {
						got[val.Value] = val.Count.Int64
					}

					assert.Equal(t, c.Counts, got)
				})
			}
		})
	}
}

func Test_VictoriaLogs_fetchLines(t *testing.T) {
	tiny := TimeRange{From: time.Unix(0, 0), To: time.Unix(0, 10)}

	split := uniqueTimeCorpusLine(t)
	splitQuery := fmt.Sprintf(`seq:="%d" | copy level as copied | math seq * 2 as double | format "t-<trace_id>" as trace_id`, split.Seq)

	checkSplit := func(t *testing.T, lines []LogLine) {
		t.Helper()

		assert.True(t, lines[0].StoredFieldsOnly)
		assert.Equal(t, map[string]string{"level": split.Level, "seq": strconv.Itoa(split.Seq)}, lines[0].Fields)
		assert.Equal(t, map[string]string{
			"copied":   split.Level,
			"double":   strconv.Itoa(split.Seq * 2),
			"trace_id": "t-" + split.TraceID,
		}, lines[0].Parsed)
	}

	cc := map[string]struct {
		Handler http.Handler
		Version string
		Query   string
		Range   TimeRange
		Limit   int
		Order   LogsOrder
		Params  url.Values
		Count   int
		Check   func(t *testing.T, lines []LogLine)
		Result  []LogLine
		Err     error
	}{
		"Error returned by VictoriaLogs.fetchRows": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusBadRequest, `bad`),
			Range:   tiny,
			Limit:   1,
			Err:     NewInvalidQueryError("bad"),
		},
		"Row that does not decode": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusOK, `{"_msg":1}`),
			Range:   tiny,
			Limit:   1,
			Err:     assert.AnError,
		},
		"Row whose line does not parse": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusOK, `{"_time":"yesterday"}`),
			Range:   tiny,
			Limit:   1,
			Err:     NewInvalidQueryError(`the query returned a _time that is not a time: "yesterday"`),
		},
		"Desc read asks for the newest logs with the limit arg": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusOK,
				"\n"+`{"_time":"1970-01-01T00:00:00.000000001Z","_msg":"a"}`+"\n\n"+`{"_time":"1970-01-01T00:00:00.000000002Z","_msg":"b"}`+"\n"),
			Query: "error",
			Range: tiny,
			Limit: 2,
			Order: LogsOrderDesc,
			Params: url.Values{
				"query": {"error"},
				"start": {"1970-01-01T00:00:00Z"},
				"end":   {"1970-01-01T00:00:00.00000001Z"},
				"time":  {"1970-01-01T00:00:00.00000001Z"},
				"limit": {"2"},
			},
			Result: []LogLine{
				{Time: time.Unix(0, 2).UTC(), Level: LogLevelUnknown, Line: "b", Labels: map[string]string{}, Fields: map[string]string{}},
				{Time: time.Unix(0, 1).UTC(), Level: LogLevelUnknown, Line: "a", Labels: map[string]string{}, Fields: map[string]string{}},
			},
		},
		"Asc read sorts with a pipe on its own line": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusOK,
				`{"_time":"1970-01-01T00:00:00.000000002Z","_msg":"b"}`+"\n"+`{"_time":"1970-01-01T00:00:00.000000001Z","_msg":"a"}`),
			Range: tiny,
			Limit: 2,
			Order: LogsOrderAsc,
			Params: url.Values{
				"query": {"*\n| sort by (_time asc) limit 2"},
				"start": {"1970-01-01T00:00:00Z"},
				"end":   {"1970-01-01T00:00:00.00000001Z"},
				"time":  {"1970-01-01T00:00:00.00000001Z"},
			},
			Result: []LogLine{
				{Time: time.Unix(0, 1).UTC(), Level: LogLevelUnknown, Line: "a", Labels: map[string]string{}, Fields: map[string]string{}},
				{Time: time.Unix(0, 2).UTC(), Level: LogLevelUnknown, Line: "b", Labels: map[string]string{}, Fields: map[string]string{}},
			},
		},
		"Stats rows of the corpus have no time": {
			Version: _victoriaLogsVersions[0],
			Query:   "* | stats count() n",
			Range:   _logsWindow,
			Limit:   10,
			Err:     ErrVictoriaLogsNoTime,
		},
		"Fields the query made are told apart on the oldest VictoriaLogs": {
			Version: _victoriaLogsVersions[0],
			Query:   splitQuery,
			Range:   _logsWindow,
			Limit:   10,
			Count:   1,
			Check:   checkSplit,
		},
		"Fields the query made are told apart on the newest VictoriaLogs": {
			Version: _victoriaLogsVersions[1],
			Query:   splitQuery,
			Range:   _logsWindow,
			Limit:   10,
			Count:   1,
			Check:   checkSplit,
		},
		"Comment at the end of an asc query on the oldest VictoriaLogs": {
			Version: _victoriaLogsVersions[0],
			Query:   "timeout # slow calls",
			Range:   _logsWindow,
			Limit:   1,
			Order:   LogsOrderAsc,
			Count:   1,
		},
		"Comment at the end of an asc query on the newest VictoriaLogs": {
			Version: _victoriaLogsVersions[1],
			Query:   "timeout # slow calls",
			Range:   _logsWindow,
			Limit:   1,
			Order:   LogsOrderAsc,
			Count:   1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var params url.Values

			target := ""
			if c.Version != "" {
				target = "http://" + _victoriaLogsAddrs[c.Version]
			}

			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				params = r.URL.Query()
				c.Handler.ServeHTTP(w, r)
			})

			lines, err := NewVictoriaLogs(slog.New(slog.DiscardHandler), prepHTTPInput(t, target, h)).
				fetchLines(c.Query, c.Range.To)(t.Context(), c.Range.From, c.Range.To, c.Limit, c.Order)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			if c.Version != "" {
				require.Len(t, lines, c.Count)

				if c.Check != nil {
					c.Check(t, lines)
				}

				return
			}

			assert.Equal(t, c.Params, params)
			assert.Equal(t, c.Result, lines)
		})
	}
}

func Test_VictoriaLogs_fetchStoredRows(t *testing.T) {
	const (
		id = "0a1b"
		at = "1970-01-01T00:00:00.000000001Z"
	)

	page := victoriaLogsRow{"_stream_id": id, "_time": at, "host": "a"}
	stored := `{"_stream_id":"` + id + `","_time":"` + at + `","host":"a"}`

	notCalled := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		assert.Fail(t, "stored logs were looked up")
	})

	cc := map[string]struct {
		Rows    []victoriaLogsRow
		Handler http.Handler
		Result  map[victoriaLogsRowKey]victoriaLogsRow
		Logged  string
	}{
		"Page over the cap": {
			Rows:    slices.Repeat([]victoriaLogsRow{page}, _maxLogsLimit+2),
			Handler: notCalled,
		},
		"Error returned by VictoriaLogs.fetchRows": {
			Rows:    []victoriaLogsRow{page},
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusBadRequest, `bad`),
			Logged:  "cannot read stored logs",
		},
		"Row without a stream ID": {
			Rows:    []victoriaLogsRow{{"_time": at, "host": "a"}},
			Handler: notCalled,
			Result:  map[victoriaLogsRowKey]victoriaLogsRow{},
		},
		"Two stored copies": {
			Rows:    []victoriaLogsRow{page},
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusOK, stored+"\n"+stored),
			Result:  map[victoriaLogsRowKey]victoriaLogsRow{},
		},
		"One stored copy": {
			Rows:    []victoriaLogsRow{page},
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusOK, stored),
			Result: map[victoriaLogsRowKey]victoriaLogsRow{
				{streamID: id, time: time.Unix(0, 1).UTC()}: page,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			res := NewVictoriaLogs(slog.New(slog.NewTextHandler(&buf, nil)), prepHTTPInput(t, "", c.Handler)).
				fetchStoredRows(t.Context(), c.Rows)

			if c.Logged == "" {
				assert.Empty(t, buf.String())
			} else {
				assert.Contains(t, buf.String(), c.Logged)
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_VictoriaLogs_fetchRows(t *testing.T) {
	cc := map[string]struct {
		Handler http.Handler
		Result  []victoriaLogsRow
		Err     error
	}{
		"Error returned by httpClient.fetch": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusBadRequest, `bad`),
			Err:     NewInvalidQueryError("bad"),
		},
		"Row that does not decode": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusOK, `{"_msg":1}`),
			Err:     assert.AnError,
		},
		"Rows with blank lines between them": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusOK, "\n"+`{"a":"1"}`+"\n\n"+`{"b":"2"}`+"\n"),
			Result:  []victoriaLogsRow{{"a": "1"}, {"b": "2"}},
		},
		"Empty answer": {
			Handler: testutil.JSONHandler(_victoriaLogsQueryPath, http.StatusOK, ``),
		},
		"Params go in a POST body": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.NoError(t, r.ParseForm())
				assert.Equal(t, "error", r.PostForm.Get("query"))

				_, err := w.Write([]byte(`{"a":"1"}`))
				assert.NoError(t, err)
			}),
			Result: []victoriaLogsRow{{"a": "1"}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewVictoriaLogs(slog.New(slog.DiscardHandler), prepHTTPInput(t, "", c.Handler)).
				fetchRows(t.Context(), http.MethodPost, url.Values{"query": {"error"}})
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_newVictoriaLogsLookups(t *testing.T) {
	t.Parallel()

	row := func(id string, ns int64) victoriaLogsRow {
		return victoriaLogsRow{"_stream_id": id, "_time": time.Unix(0, ns).UTC().Format(time.RFC3339Nano)}
	}

	// rows without a valid key are left out
	assert.Empty(t, newVictoriaLogsLookups([]victoriaLogsRow{
		{"_time": "1970-01-01T00:00:00Z"},
		{"_stream_id": "a b", "_time": "1970-01-01T00:00:00Z"},
		{"_stream_id": "ab", "_time": "yesterday"},
	}))

	// the window spans every row and ends after the newest one
	lookups := newVictoriaLogsLookups([]victoriaLogsRow{row("ab", 5), row("cd", 2)})
	require.Len(t, lookups, 1)
	assert.Equal(t, "(_stream_id:ab _time:1970-01-01T00:00:00.000000005Z) or (_stream_id:cd _time:1970-01-01T00:00:00.000000002Z)", lookups[0].query)
	assert.Equal(t, TimeRange{From: time.Unix(0, 2).UTC(), To: time.Unix(0, 6).UTC()}, lookups[0].tr)

	// rows sharing a key get one term, and a time keeps all nine digits
	lookups = newVictoriaLogsLookups([]victoriaLogsRow{row("ab", int64(time.Second)), row("ab", int64(time.Second))})
	require.Len(t, lookups, 1)
	assert.Equal(t, "(_stream_id:ab _time:1970-01-01T00:00:01.000000000Z)", lookups[0].query)

	// many rows split into queries under the cap
	many := make([]victoriaLogsRow, 1000)
	for i := range many {
		many[i] = row(strings.Repeat("f", 48), int64(i))
	}

	lookups = newVictoriaLogsLookups(many)
	require.Greater(t, len(lookups), 1)

	terms := 0

	for _, l := range lookups {
		assert.LessOrEqual(t, len(l.query), _victoriaLogsMaxLookupLen)

		terms += strings.Count(l.query, "_stream_id:")
	}

	assert.Equal(t, len(many), terms)
}

func Test_victoriaLogsHitsResponse_missesLevel(t *testing.T) {
	cc := map[string]struct {
		Hits   string
		Result bool
	}{
		"No logs":                 {Hits: `[]`},
		"Every log has a level":   {Hits: `[{"fields":{"level":"info"}},{"fields":{"level":"","severity":"warn"}}]`},
		"Some logs have no level": {Hits: `[{"fields":{"level":"info"}},{"fields":{"level":"","severity":""}}]`, Result: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var res victoriaLogsHitsResponse

			require.NoError(t, json.Unmarshal([]byte(`{"hits":`+c.Hits+`}`), &res))
			assert.Equal(t, c.Result, res.missesLevel())
		})
	}
}

func Test_victoriaLogsListResponse_names(t *testing.T) {
	t.Parallel()

	vlr := victoriaLogsListResponse{Values: []victoriaLogsValue{{Value: "b", Hits: 1}, {Value: "a"}}}

	assert.Equal(t, []string{"b", "a"}, vlr.names())
	assert.Equal(t, []string{}, victoriaLogsListResponse{}.names())
}

func Test_victoriaLogsRow_key(t *testing.T) {
	cc := map[string]struct {
		Row    victoriaLogsRow
		Result victoriaLogsRowKey
		OK     bool
	}{
		"Row without a stream ID":   {Row: victoriaLogsRow{"_time": "1970-01-01T00:00:00Z"}},
		"Stream ID that is not hex": {Row: victoriaLogsRow{"_stream_id": "x) or *", "_time": "1970-01-01T00:00:00Z"}},
		"Time that does not parse":  {Row: victoriaLogsRow{"_stream_id": "ab", "_time": "yesterday"}},
		"Valid key": {
			Row:    victoriaLogsRow{"_stream_id": "ab", "_time": "1970-01-01T00:00:00.000000001Z"},
			Result: victoriaLogsRowKey{streamID: "ab", time: time.Unix(0, 1).UTC()},
			OK:     true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			key, ok := c.Row.key()

			assert.Equal(t, c.OK, ok)
			assert.Equal(t, c.Result, key)
		})
	}
}

func Test_victoriaLogsRow_splitLine(t *testing.T) {
	cc := map[string]struct {
		Fields map[string]string
		Stored victoriaLogsRow
		Result LogLine
	}{
		"Fields the query made or changed": {
			Fields: map[string]string{"host": "a", "made": "m", "changed": "new"},
			Stored: victoriaLogsRow{"host": "a", "changed": "old"},
			Result: LogLine{
				Fields:           map[string]string{"host": "a"},
				Parsed:           map[string]string{"made": "m", "changed": "new"},
				StoredFieldsOnly: true,
			},
		},
		"Only stored fields": {
			Fields: map[string]string{"host": "a"},
			Stored: victoriaLogsRow{"host": "a"},
			Result: LogLine{
				Fields:           map[string]string{"host": "a"},
				StoredFieldsOnly: true,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			line := LogLine{Fields: c.Fields}
			c.Stored.splitLine(&line)

			assert.Equal(t, c.Result, line)
		})
	}
}

func Test_victoriaLogsRow_logLine(t *testing.T) {
	cc := map[string]struct {
		Row    victoriaLogsRow
		Result LogLine
		Err    error
	}{
		"Time that does not parse": {
			Row: victoriaLogsRow{"_time": "yesterday"},
			Err: NewInvalidQueryError(`the query returned a _time that is not a time: "yesterday"`),
		},
		"Stream that does not parse": {
			Row: victoriaLogsRow{"_time": "1970-01-01T00:00:00Z", "_stream": "service=a"},
			Err: NewInvalidQueryError(`victorialogs stream "service=a" does not start with {`),
		},
		"Row without a time": {
			Row: victoriaLogsRow{"n": "3"},
			Err: ErrVictoriaLogsNoTime,
		},
		"Stream fields are labels and the rest are fields": {
			Row: victoriaLogsRow{
				"_time":      "2026-11-18T10:00:00.000000001+02:00",
				"_msg":       _victoriaLogsDefaultMsg,
				"_stream":    `{service="a",env="prod"}`,
				"_stream_id": "x",
				"service":    "a",
				"env":        "prod",
				"lvl":        "debug",
				"trace_id":   "t",
			},
			Result: LogLine{
				Time:   time.Date(2026, 11, 18, 8, 0, 0, 1, time.UTC),
				Level:  LogLevelDebug,
				Line:   _victoriaLogsDefaultMsg,
				Labels: map[string]string{"service": "a", "env": "prod"},
				Fields: map[string]string{"lvl": "debug", "trace_id": "t"},
			},
		},
		"Level field order holds across stream fields and fields": {
			Row: victoriaLogsRow{
				"_time":   "1970-01-01T00:00:00Z",
				"_stream": `{severity="INFO"}`,
				"level":   "error",
			},
			Result: LogLine{
				Time:   time.Unix(0, 0).UTC(),
				Level:  LogLevelError,
				Labels: map[string]string{"severity": "INFO"},
				Fields: map[string]string{"level": "error"},
			},
		},
		"Level read from the message when no level field is stored": {
			Row: victoriaLogsRow{"_time": "1970-01-01T00:00:00Z", "_msg": `level=error msg="charge failed"`},
			Result: LogLine{
				Time:   time.Unix(0, 0).UTC(),
				Level:  LogLevelError,
				Line:   `level=error msg="charge failed"`,
				Labels: map[string]string{},
				Fields: map[string]string{},
			},
		},
		"Level field wins over the message": {
			Row: victoriaLogsRow{"_time": "1970-01-01T00:00:00Z", "_msg": "ERROR disk full", "level": "info"},
			Result: LogLine{
				Time:   time.Unix(0, 0).UTC(),
				Level:  LogLevelInfo,
				Line:   "ERROR disk full",
				Labels: map[string]string{},
				Fields: map[string]string{"level": "info"},
			},
		},
		"OpenTelemetry severity number": {
			Row: victoriaLogsRow{"_time": "1970-01-01T00:00:00Z", "severity": "17"},
			Result: LogLine{
				Time:   time.Unix(0, 0).UTC(),
				Level:  LogLevelError,
				Labels: map[string]string{},
				Fields: map[string]string{"severity": "17"},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := c.Row.logLine()
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_parseVictoriaLogsStream(t *testing.T) {
	cc := map[string]struct {
		Raw    string
		Result map[string]string
		Err    error
	}{
		"Empty":                  {Raw: "", Result: map[string]string{}},
		"No fields":              {Raw: "{}", Result: map[string]string{}},
		"Missing brace":          {Raw: `a="b"}`, Err: assert.AnError},
		"Field without a name":   {Raw: `{="b"}`, Err: assert.AnError},
		"Field without a value":  {Raw: `{a}`, Err: assert.AnError},
		"Value that is unquoted": {Raw: `{a=b}`, Err: assert.AnError},
		"Unclosed stream":        {Raw: `{a="b"`, Err: assert.AnError},
		"Text after a value":     {Raw: `{a="b"c}`, Err: assert.AnError},
		"Fields with dots quotes commas and braces": {
			Raw: `{k8s.pod="a.b \"q\", x",env="}{",empty=""}`,
			Result: map[string]string{
				"k8s.pod": `a.b "q", x`,
				"env":     "}{",
				"empty":   "",
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := parseVictoriaLogsStream(c.Raw)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_parseVictoriaLogsLevel(t *testing.T) {
	cc := map[string]struct {
		Labels map[string]string
		Fields map[string]string
		Result string
	}{
		"None":                   {Fields: map[string]string{"msg": "x"}},
		"Empty level is skipped": {Fields: map[string]string{"level": "", "severity": "WARN"}, Result: "WARN"},
		"Order is level detected_level lvl loglevel severity": {
			Fields: map[string]string{"severity": "e", "loglevel": "d", "lvl": "c", "detected_level": "b"},
			Result: "b",
		},
		"Level comes first": {
			Fields: map[string]string{"level": "a", "detected_level": "b"},
			Result: "a",
		},
		"Loglevel before severity": {
			Fields: map[string]string{"loglevel": "d", "severity": "e"},
			Result: "d",
		},
		"Lvl before loglevel": {
			Fields: map[string]string{"lvl": "c", "loglevel": "d"},
			Result: "c",
		},
		"Order holds across maps": {
			Labels: map[string]string{"severity": "e"},
			Fields: map[string]string{"level": "a"},
			Result: "a",
		},
		"Pino number": {
			Fields: map[string]string{"level": "20"},
			Result: "debug",
		},
		"OpenTelemetry severity number": {
			Fields: map[string]string{"severity": "20"},
			Result: "20",
		},
		"Earlier map wins for the same field": {
			Labels: map[string]string{"level": "a"},
			Fields: map[string]string{"level": "b"},
			Result: "a",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, parseVictoriaLogsLevel(c.Labels, c.Fields))
		})
	}
}

func Test_parseVictoriaLogsMessageLevel(t *testing.T) {
	for msg, lvl := range _victoriaLogsLevelMessages {
		t.Run(msg, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, lvl, parseVictoriaLogsMessageLevel(msg))
		})
	}
}

func Test_isVictoriaLogsInternal(t *testing.T) {
	cc := map[string]struct {
		Name   string
		Result bool
	}{
		"Time":      {Name: "_time", Result: true},
		"Message":   {Name: "_msg", Result: true},
		"Stream":    {Name: "_stream", Result: true},
		"Stream ID": {Name: "_stream_id", Result: true},
		"Other":     {Name: "_other"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, isVictoriaLogsInternal(c.Name))
		})
	}
}

func Test_createVictoriaLogsWindowParams(t *testing.T) {
	tr := TimeRange{
		From: time.Date(2026, 11, 18, 12, 0, 0, 0, time.FixedZone("x", 3600)),
		To:   time.Date(2026, 11, 18, 11, 0, 0, 5, time.UTC),
	}

	cc := map[string]struct {
		Query  string
		Result url.Values
	}{
		"Empty query matches everything": {
			Result: url.Values{
				"query": {"*"},
				"start": {"2026-11-18T11:00:00Z"},
				"end":   {"2026-11-18T11:00:00.000000005Z"},
			},
		},
		"Query": {
			Query: "error",
			Result: url.Values{
				"query": {"error"},
				"start": {"2026-11-18T11:00:00Z"},
				"end":   {"2026-11-18T11:00:00.000000005Z"},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, createVictoriaLogsWindowParams(c.Query, tr))
		})
	}
}

// uniqueTimeCorpusLine returns a corpus line with a level that no other
// line of its stream shares a time with, so its stored copy is the only one.
func uniqueTimeCorpusLine(t *testing.T) corpusLine {
	t.Helper()

	type streamTime struct {
		service string
		at      time.Time
	}

	counts := map[streamTime]int{}

	for _, l := range _logsCorpus {
		counts[streamTime{l.Service, l.Time}]++
	}

	for _, l := range _logsCorpus {
		if l.Level != "" && counts[streamTime{l.Service, l.Time}] == 1 {
			return l
		}
	}

	t.Fatal("the corpus has no line with a time of its own")

	return corpusLine{}
}

func Test_LogsQLStrings(t *testing.T) {
	t.Parallel()

	values := map[string]string{
		"v":     "a\"b'c\\d\ne",
		"w":     "prod",
		"two":   "prod eu",
		"num":   "5",
		"minus": "-",
		"empty": "",
		"o":     "o",
		"r":     "r",
	}

	cc := map[string]struct {
		Query  string
		Result string
		Err    error
	}{
		"Word outside a string":      {Query: `a:$w x`, Result: `a:prod x`},
		"Two words outside a string": {Query: `a:$two x`, Err: assert.AnError},
		"Word inside a token":        {Query: `a:api-$w/x* b`, Result: `a:api-prod/x* b`},
		"Two values in a word":       {Query: `a:$w$num`, Result: `a:prod5`},
		"Two values that join words": {Query: `a $o$r b`, Err: assert.AnError},
		"Values around a colon":      {Query: `a:$w:$num`, Result: `a:prod:5`},
		"Filter in a list":           {Query: `a:in(b:$w | fields a)`, Result: `a:in(b:prod | fields a)`},
		"Comment after a value":      {Query: "a:$w # $two\nb", Result: "a:prod #  \nb"},
		"Operator in a string":       {Query: `"[a:" $w:b`, Result: `"[a:" prod:b`},
		"Pipe in a string":           {Query: `"| math " a-$w`, Result: `"| math " a-prod`},
		"Arithmetic":                 {Query: `* | math a/$num-$num as b`, Result: `* | math a/5-5 as b`},
		"Value in double quotes":     {Query: `a:"$v"`, Result: `a:"a\"b'c\\d\ne"`},
		"Value in single quotes":     {Query: `a:'$v'`, Result: `a:'a"b\'c\\d\ne'`},
		"Value in backticks":         {Query: "a:`$v`", Result: "a:`" + values["v"] + "`"},
		"Number in quotes":           {Query: `a:>"$num"`, Result: `a:>"5"`},
		"Minus in quotes":            {Query: `a:="$minus"`, Result: `a:="-"`},
		"Minus for a number":         {Query: `a:>= "$minus"`, Err: assert.AnError},
		"Minus in a range":           {Query: "a:range(1, `$minus`)", Err: assert.AnError},
		"Minus before no value":      {Query: `a:>"-$empty"`, Err: assert.AnError},
		"Minus before a value":       {Query: `a:>"-$num"`, Result: `a:>"-5"`},
		"No value for a number":      {Query: `a:>"$empty"`, Result: `a:>""`},
		"Longest query":              {Query: "$w" + strings.Repeat(" ", _victoriaLogsMaxQueryLen-2), Result: "prod" + strings.Repeat(" ", _victoriaLogsMaxQueryLen-2)},
		"Query that is too long":     {Query: "$w" + strings.Repeat(" ", _victoriaLogsMaxQueryLen-1), Err: assert.AnError},
		"Long query with a string":   {Query: `"$w"` + strings.Repeat(" ", _victoriaLogsMaxQueryLen), Err: assert.AnError},
		"Long query with no value":   {Query: "$x" + strings.Repeat(" ", _victoriaLogsMaxQueryLen), Result: "$x" + strings.Repeat(" ", _victoriaLogsMaxQueryLen)},
		"Quote in a comment":         {Query: "error # don't\n| filter a:\"$v\"", Result: "error # don't\n| filter a:\"a\\\"b'c\\\\d\\ne\""},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := variable.Substitute(values, LogsQLStrings, c.Query)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, []string{c.Result}, res)
		})
	}

	for _, v := range _victoriaLogsVersions {
		t.Run(v, func(t *testing.T) {
			t.Parallel()

			for _, q := range []string{`level:="$v"`, `level:='$v'`, `level:in("$v")`} {
				assertOddLevels(t, q, LogsQLStrings, prepVictoriaLogs(t, v).Logs)
			}

			for q, value := range map[string]string{
				`_time:<$v`:      "now-30m",
				`level:$v`:       "err*",
				`level:re("$v")`: "err.*",
			} {
				qq, err := variable.Substitute(map[string]string{"v": value}, LogsQLStrings, q)
				require.NoError(t, err)

				res, err := prepVictoriaLogs(t, v).Logs(t.Context(), qq[0], _logsWindow, LogsPage{Limit: 1})
				require.NoError(t, err, qq[0])
				assert.NotEmpty(t, res.Lines, qq[0])
			}
		})
	}
}

func Test_logsQLWord(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Value  string
		Before string
		After  string
		Result string
		OK     bool
	}{
		"Word":                         {Value: "prod", Before: "level:", After: " x", Result: "prod", OK: true},
		"Word with signs":              {Value: "api-1/x+y.z", Before: "a ", Result: "api-1/x+y.z", OK: true},
		"Letters of other alphabets":   {Value: "šū", Result: "šū", OK: true},
		"Two words":                    {Value: "prod eu", Before: "level:"},
		"Quote":                        {Value: `a"`, Before: "level:"},
		"Pipe":                         {Value: "a|b", Before: "level:"},
		"Logical word":                 {Value: "OR", Before: "a ", After: " b"},
		"Logical word after a colon":   {Value: "not", Before: "state:", After: " b"},
		"Logical word for a field":     {Value: "OR", Before: "state:=", Result: "OR", OK: true},
		"Address for a field":          {Value: "10.0.0.1:80", Before: "addr:=", Result: "10.0.0.1:80", OK: true},
		"Address in a URL":             {Value: "a:80", Before: "url:http://", After: "/x", Result: "a:80", OK: true},
		"Time in a range":              {Value: "2026-01-01T10:00:00Z", Before: "_time:[now-1d, ", After: "]", Result: "2026-01-01T10:00:00Z", OK: true},
		"Filter on its own":            {Value: "level:error", Before: "a "},
		"Filter in a list":             {Value: "level:error", Before: "a:in(", After: " | fields a)"},
		"Colon at the end":             {Value: "a:", Before: "level:"},
		"Minus on its own":             {Value: "-a", Before: "b "},
		"Minus after a colon":          {Value: "-5", Before: "n:"},
		"Negative number":              {Value: "-5", Before: "n:>", Result: "-5", OK: true},
		"Negative number in a range":   {Value: "-5", Before: "n:range(", After: ", 5)", Result: "-5", OK: true},
		"Any value":                    {Value: "*", Before: "level:", Result: "*", OK: true},
		"Prefix":                       {Value: "err*", Before: "level:", Result: "err*", OK: true},
		"Substring":                    {Value: "*rr*", Before: "level:", Result: "*rr*", OK: true},
		"Suffix":                       {Value: "*or", Before: "level:"},
		"Star inside a word":           {Value: "a*b", Before: "level:"},
		"Prefix before more text":      {Value: "err*", Before: "level:", After: "-x"},
		"Substring after more text":    {Value: "*rr*", Before: "level:x-"},
		"Word before a group":          {Value: "error", Before: "level:", After: " (b)", Result: "error", OK: true},
		"Function before a group":      {Value: "I", Before: "level:", After: " (b)"},
		"Function with more text":      {Value: "in-progress", Before: "level:", After: " (b)"},
		"Long function before a group": {Value: "ipv4_range", Before: "a ", After: "\n(b)"},
		"Time in an open range":        {Value: "2026-01-01T10:00:00Z", Before: "_time:(now-1d, ", After: "]", Result: "2026-01-01T10:00:00Z", OK: true},
		"Filter in a group":            {Value: "level:error", Before: "a_time:(", After: ")"},
		"Word of a field before one":   {Value: "i", Before: "level:=", After: " (b)", Result: "i", OK: true},
		"Name of a function":           {Value: "count", Before: "* | stats ", After: "() x", Result: "count", OK: true},
		"Name in a math pipe":          {Value: "bytes", Before: "* | math a / ", After: " as b", Result: "bytes", OK: true},
		"Number in a math pipe":        {Value: "-1.5", Before: "* | math a / ", After: " as b", Result: "-1.5", OK: true},
		"Operator in a math pipe":      {Value: "1-n", Before: "* | math a / ", After: " as b"},
		"Operator after a math pipe":   {Value: "api-1", Before: "* | math a / b as c | filter ", Result: "api-1", OK: true},
		"Empty for a field":            {Before: "level:", After: " x", Result: `""`, OK: true},
		"Empty after a logical word":   {Before: "a AND not ", After: " x", Result: `""`, OK: true},
		"Empty on its own":             {Before: "level:error ", OK: true},
		"Empty inside a word":          {Before: "a-", After: "-b", OK: true},
		"Empty before a minus":         {Before: "a ", After: "-b"},
		"Empty for a field and a sign": {Before: "a:", After: "-b"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, ok := logsQLWord(c.Value, c.Before, c.After)
			assert.Equal(t, c.OK, ok)

			if ok {
				assert.Equal(t, c.Result, res)
			}
		})
	}
}
