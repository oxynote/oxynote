package processor

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/orlangure/gnomock"
	"github.com/oxynote/oxynote/server/core/internal/datasource/credentials"
	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// _tempoOTLPPort names the port that takes traces.
	_tempoOTLPPort = "otlp"

	// _tempoSearchTraces is how many small traces the corpus holds, more
	// than one search returns.
	_tempoSearchTraces = 120

	// _tempoReadyInterval is how often the corpus is checked for being
	// searchable after it was pushed.
	_tempoReadyInterval = 200 * time.Millisecond

	// _tempoIntrinsicTags is the answer to a connection test.
	_tempoIntrinsicTags = `{"scopes":[{"name":"intrinsic","tags":["duration","name"]}]}`
)

// _tempoVersions are the Tempo releases the integration tests run against:
// the oldest supported one and the newest. Each has a config in testdata.
var _tempoVersions = []string{"2.10.11", "3.1.2"}

var (
	// _tempoAddrs maps a Tempo version to the address of its container.
	_tempoAddrs = map[string]string{}

	// _tempoWindow is the window the corpus is in.
	_tempoWindow TimeRange

	// _tempoCorpus are the traces every Tempo container holds, as they are
	// read back.
	_tempoCorpus []*Trace
)

// _otlpValues maps a value of type json to what was sent for it.
var _otlpValues = map[string]string{
	"null": `{}`,
	"[]":   `{"arrayValue":{}}`,
	`["x<&>",9223372036854775807,0.5,"NaN",true,"aGk=",null]`: `{"arrayValue":{"values":[{"stringValue":"x<&>"},
		{"intValue":"9223372036854775807"},{"doubleValue":0.5},{"doubleValue":"NaN"},{"boolValue":true},{"bytesValue":"aGk="},{}]}}`,
	`{"k":"v","n":{"deep":[1]}}`: `{"kvlistValue":{"values":[{"key":"k","value":{"stringValue":"v"}},
		{"key":"n","value":{"kvlistValue":{"values":[{"key":"deep","value":{"arrayValue":{"values":[{"intValue":"1"}]}}}]}}}]}}`,
}

// newTempoCorpus returns the traces of the corpus, all in the 40 seconds
// from base: one with every field and value type, one whose tree is broken
// in every way, one with a span sent twice, and the small ones for the
// search.
func newTempoCorpus(base time.Time) []*Trace {
	attr := func(name string, ty TraceValueType, value string) TraceAttribute {
		return TraceAttribute{Name: name, Value: value, Type: ty}
	}

	resource := func(service string, attrs ...TraceAttribute) TraceResource {
		return TraceResource{
			Service:    service,
			Attributes: append(attrs, attr("service.name", TraceValueTypeString, service)),
		}
	}

	span := func(id, parent, name string, offset, duration time.Duration) Span {
		return Span{
			ID:         id,
			ParentID:   parent,
			Name:       name,
			Kind:       SpanKindInternal,
			Status:     SpanStatusUnset,
			Offset:     offset,
			Duration:   duration,
			Attributes: []TraceAttribute{},
			Events:     []SpanEvent{},
			Links:      []SpanLink{},
		}
	}

	root := span("00000000000000a1", "", "GET /checkout", 0, 480*time.Millisecond+123)
	root.Kind = SpanKindServer
	root.Status = SpanStatusError
	root.StatusMessage = "card declined"
	root.Attributes = []TraceAttribute{
		attr("a+b", TraceValueTypeString, "name with a plus"),
		attr("a.b c\"d\\e", TraceValueTypeString, "quoted ✓ name"),
		attr("app.kubernetes.io/name", TraceValueTypeString, "name with a slash"),
		attr("big int", TraceValueTypeInt, "9223372036854775807"),
		attr("bool", TraceValueTypeBool, "false"),
		attr("bytes", TraceValueTypeBytes, "aGVsbG8="),
		attr("double", TraceValueTypeFloat, "0.1"),
		attr("empty", TraceValueTypeString, ""),
		attr("http.response.status_code", TraceValueTypeInt, "500"),
		attr("infinity", TraceValueTypeFloat, "-Infinity"),
		attr("list", TraceValueTypeJSON, `["x<&>",9223372036854775807,0.5,"NaN",true,"aGk=",null]`),
		attr("map", TraceValueTypeJSON, `{"k":"v","n":{"deep":[1]}}`),
		attr("nan", TraceValueTypeFloat, "NaN"),
		attr("no value", TraceValueTypeJSON, "null"),
		attr("nothing in it", TraceValueTypeJSON, "[]"),
		attr("text number", TraceValueTypeString, "500"),
	}
	root.Events = []SpanEvent{
		{Name: "retry", Offset: 5 * time.Millisecond, Attributes: []TraceAttribute{attr("attempt", TraceValueTypeInt, "1")}},
		{Name: "exception", Offset: 50*time.Millisecond + 1, Attributes: []TraceAttribute{}},
	}
	root.Links = []SpanLink{{
		TraceID:    "0af7651916cd43dd8448eb211c80319c",
		SpanID:     "00f067aa0ba902b7",
		Attributes: []TraceAttribute{attr("why", TraceValueTypeString, "retry")},
	}}

	call := span("00000000000000a2", root.ID, "charge", 10*time.Millisecond, 50*time.Millisecond)
	call.Kind = SpanKindClient

	charge := span("00000000000000a3", call.ID, "charge", 15*time.Millisecond, 40*time.Millisecond)
	charge.Kind = SpanKindServer
	charge.Status = SpanStatusOK
	charge.ResourceIndex = 1

	publish := span("00000000000000a4", charge.ID, "publish", 20*time.Millisecond, time.Millisecond)
	publish.Kind = SpanKindProducer
	publish.ResourceIndex = 1

	consume := span("00000000000000a5", publish.ID, "consume", 30*time.Millisecond, time.Millisecond)
	consume.Kind = SpanKindConsumer

	odd := []*Trace{
		{
			// the search returns this ID without its zeros.
			ID:    "0000000000000000000000000000ab12",
			Start: base.Add(5),
			Resources: []TraceResource{
				resource("web", attr("host.cpus", TraceValueTypeInt, "8")),
				resource("payments"),
			},
			Spans: []Span{root, call, charge, publish, consume},
		},
		{
			ID:        "000000000000000000000000000000b0",
			Start:     base.Add(time.Second),
			Resources: []TraceResource{resource("odd")},
			Spans: []Span{
				span("00000000000000b1", "00000000000000ff", "parent is missing", 0, time.Millisecond),
				span("00000000000000b2", "00000000000000b3", "in a circle", 1, time.Millisecond),
				span("00000000000000b3", "00000000000000b2", "in a circle", 2, time.Millisecond),
				span("00000000000000b4", "00000000000000b4", "own parent", 3, 0),
				span("00000000000000b5", "00000000000000b1", "ends before it starts", 4, -20*time.Millisecond),
			},
		},
		{
			ID:        "000000000000000000000000000000c0",
			Start:     base.Add(2 * time.Second),
			Resources: []TraceResource{resource("twice")},
			Spans: []Span{
				span("00000000000000c1", "", "root", 0, time.Millisecond),
				span("00000000000000c1", "", "root", 0, time.Millisecond),
			},
		},
	}

	corpus := slices.Grow(odd, _tempoSearchTraces)

	for i := range _tempoSearchTraces {
		name := "GET /item"
		if i < len(_oddLevels) {
			name = _oddLevels[i]
		}

		s := span(fmt.Sprintf("%016x", 0xd000+i), "", name, 0, time.Duration(i+1)*time.Millisecond)
		s.Attributes = []TraceAttribute{attr("seq", TraceValueTypeInt, strconv.Itoa(i))}

		corpus = append(corpus, &Trace{
			ID:        TraceID(fmt.Sprintf("d%031x", i)),
			Start:     base.Add(10*time.Second + time.Duration(i)*250*time.Millisecond),
			Resources: []TraceResource{resource("shop")},
			Spans:     []Span{s},
		})
	}

	return corpus
}

// newOTLPRequest returns the OTLP request that sends the traces, the last
// span first and each with its own copy of the resource.
func newOTLPRequest(traces []*Trace) ([]byte, error) {
	attributes := func(attrs []TraceAttribute) []any {
		res := make([]any, len(attrs))

		for i, ta := range attrs {
			var value any

			switch ta.Type {
			case TraceValueTypeJSON:
				value = json.RawMessage(_otlpValues[ta.Value])
			case TraceValueTypeBool:
				value = map[string]any{"boolValue": ta.Value == "true"}
			case TraceValueTypeInt:
				value = map[string]any{"intValue": ta.Value}
			case TraceValueTypeFloat:
				value = map[string]any{"doubleValue": ta.Value}
			case TraceValueTypeBytes:
				value = map[string]any{"bytesValue": ta.Value}
			case TraceValueTypeString:
				value = map[string]any{"stringValue": ta.Value}
			}

			res[i] = map[string]any{"key": ta.Name, "value": value}
		}

		return res
	}

	kinds := []SpanKind{SpanKindUnspecified, SpanKindInternal, SpanKindServer, SpanKindClient, SpanKindProducer, SpanKindConsumer}
	statuses := []SpanStatus{SpanStatusUnset, SpanStatusOK, SpanStatusError}

	var resourceSpans []any

	for _, tr := range traces {
		at := func(offset time.Duration) string {
			return strconv.FormatInt(tr.Start.Add(offset).UnixNano(), 10)
		}

		for _, s := range slices.Backward(tr.Spans) {
			events, links := []any{}, []any{}

			for _, se := range slices.Backward(s.Events) {
				events = append(events, map[string]any{
					"name": se.Name, "timeUnixNano": at(se.Offset), "attributes": attributes(se.Attributes),
				})
			}

			for _, sl := range s.Links {
				links = append(links, map[string]any{
					"traceId": sl.TraceID, "spanId": sl.SpanID, "attributes": attributes(sl.Attributes),
				})
			}

			resourceSpans = append(resourceSpans, map[string]any{
				"resource": map[string]any{"attributes": attributes(tr.Resources[s.ResourceIndex].Attributes)},
				"scopeSpans": []any{map[string]any{"spans": []any{map[string]any{
					"traceId":           tr.ID,
					"spanId":            s.ID,
					"parentSpanId":      s.ParentID,
					"name":              s.Name,
					"kind":              slices.Index(kinds, s.Kind),
					"startTimeUnixNano": at(s.Offset),
					"endTimeUnixNano":   at(s.Offset + s.Duration),
					"attributes":        attributes(s.Attributes),
					"events":            events,
					"links":             links,
					"status":            map[string]any{"code": slices.Index(statuses, s.Status), "message": s.StatusMessage},
				}}}},
			})
		}
	}

	return json.Marshal(map[string]any{"resourceSpans": resourceSpans})
}

// startTempo starts a Tempo container of the given version holding the
// traces.
func startTempo(version string, traces []*Trace) (*gnomock.Container, error) {
	config, err := filepath.Abs("testdata/tempo/" + version + ".yaml")
	if err != nil {
		return nil, err
	}

	return gnomock.StartCustom(
		"docker.io/grafana/tempo:"+version,
		gnomock.NamedPorts{
			gnomock.DefaultPort: gnomock.TCP(3200),
			_tempoOTLPPort:      gnomock.TCP(4318),
		},
		gnomock.WithHostMounts(config, "/etc/tempo.yaml"),
		gnomock.WithCommand("-config.file=/etc/tempo.yaml"),
		gnomock.WithTimeout(3*time.Minute),
		gnomock.WithHealthCheck(func(ctx context.Context, c *gnomock.Container) error {
			_, err := containerRequest(ctx, http.MethodGet, "http://"+c.DefaultAddress()+"/ready", "", nil)

			return err
		}),
		gnomock.WithInit(func(ctx context.Context, c *gnomock.Container) error {
			return pushTempoCorpus(ctx, c, traces)
		}),
	)
}

// pushTempoCorpus sends the traces and returns once a search finds the last
// one, as a search sees a trace later than a read by ID does.
func pushTempoCorpus(ctx context.Context, c *gnomock.Container, traces []*Trace) error {
	body, err := newOTLPRequest(traces)
	if err != nil {
		return err
	}

	if _, err = containerRequest(ctx, http.MethodPost, "http://"+c.Address(_tempoOTLPPort)+"/v1/traces", "application/json", body); err != nil {
		return err
	}

	params := createTempoWindowParams("{ span.seq = "+strconv.Itoa(_tempoSearchTraces-1)+" }", _tempoWindow)

	return backoff.Retry(func() error {
		res, err := containerRequest(ctx, http.MethodGet, "http://"+c.DefaultAddress()+_tempoSearchPath+"?"+params.Encode(), "", nil)
		if err != nil {
			return backoff.Permanent(err)
		}

		var found tempoSearchResponse
		if err := json.Unmarshal(res, &found); err != nil {
			return backoff.Permanent(err)
		}

		if len(found.Traces) == 0 {
			return errors.New("the traces are not searchable yet")
		}

		return nil
	}, backoff.WithContext(backoff.NewConstantBackOff(_tempoReadyInterval), ctx))
}

// sortAttributes sorts the attributes of a trace by name, because Tempo
// changes their order when it writes a block.
func sortAttributes(tr *Trace) {
	sortByName := func(attrs []TraceAttribute) {
		slices.SortFunc(attrs, func(a, b TraceAttribute) int { return strings.Compare(a.Name, b.Name) })
	}

	for _, r := range tr.Resources {
		sortByName(r.Attributes)
	}

	for _, s := range tr.Spans {
		sortByName(s.Attributes)

		for _, e := range s.Events {
			sortByName(e.Attributes)
		}

		for _, l := range s.Links {
			sortByName(l.Attributes)
		}
	}
}

// prepTempo returns a processor for the container of the given version.
func prepTempo(t *testing.T, version string) *Tempo {
	t.Helper()

	return NewTempo(prepHTTPInput(t, "http://"+_tempoAddrs[version], nil))
}

// tempoConnectionHandler answers the intrinsic names as Tempo does, and
// the build info with the code and the body.
func tempoConnectionHandler(t *testing.T, code int, body string) http.Handler {
	t.Helper()

	mux := http.NewServeMux()
	mux.Handle(_tempoTagsPath, requestHandler(t, _tempoTagsPath, url.Values{"scope": {"intrinsic"}}, _tempoIntrinsicTags))
	mux.Handle(_tempoBuildInfoPath, testutil.JSONHandler(_tempoBuildInfoPath, code, body))

	return mux
}

// requestHandler checks the path and the params of a request, and answers
// it with the body.
func requestHandler(t *testing.T, path string, params url.Values, body string) http.Handler {
	t.Helper()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, path, r.URL.EscapedPath())
		assert.Equal(t, params, r.URL.Query())

		_, err := w.Write([]byte(body))
		assert.NoError(t, err)
	})
}

func Test_NewTempo(t *testing.T) {
	t.Parallel()

	inp := &InputMock{}

	tt := NewTempo(inp)
	require.NotNil(t, tt)
	assert.Same(t, inp, tt.inp)
}

func Test_Tempo_Close(t *testing.T) {
	t.Parallel()

	assert.NoError(t, NewTempo(&InputMock{}).Close())
}

func Test_Tempo_TestConnection(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Handler http.Handler
		Creds   string
		Result  ConnectionStatus
		Err     error
	}{
		"Error returned by httpClient.testRequest": {
			Creds: `{`,
			Err:   assert.AnError,
		},
		"Multi-tenant server": {
			Handler: testutil.JSONHandler(_tempoTagsPath, http.StatusUnauthorized, `no org id`),
			Result:  ConnectionStatusUnauthorized,
		},
		"Not a Tempo": {
			Handler: testutil.JSONHandler(_tempoTagsPath, http.StatusOK, `{"status":"success"}`),
			Result:  ConnectionStatusUnreachable,
		},
		"Answer with another scope": {
			Handler: testutil.JSONHandler(_tempoTagsPath, http.StatusOK, `{"scopes":[{"name":"span"}]}`),
			Result:  ConnectionStatusUnreachable,
		},
		"Answer that is not JSON": {
			Handler: testutil.JSONHandler(_tempoTagsPath, http.StatusOK, `<html>`),
			Result:  ConnectionStatusUnreachable,
		},
		"Build info refused": {
			Handler: tempoConnectionHandler(t, http.StatusForbidden, `forbidden`),
			Result:  ConnectionStatusUnauthorized,
		},
		"Build info that is not JSON": {
			Handler: tempoConnectionHandler(t, http.StatusOK, `<html>`),
			Result:  ConnectionStatusUnreachable,
		},
		"Version that is too old": {
			Handler: tempoConnectionHandler(t, http.StatusOK, `{"version":"v2.9.1"}`),
			Result:  ConnectionStatusVersionNotSupported,
		},
		"Version that does not parse": {
			Handler: tempoConnectionHandler(t, http.StatusOK, `{"version":"main-81b03de"}`),
			Result:  ConnectionStatusSuccess,
		},
		"Successful connection": {
			Handler: tempoConnectionHandler(t, http.StatusOK, `{"version":"v2.10.0"}`),
			Result:  ConnectionStatusSuccess,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			inp := prepHTTPInput(t, "", c.Handler)
			if c.Creds != "" {
				inp.CredentialsFunc = func() credentials.Credentials { return stubCredentials(c.Creds) }
			}

			res, err := NewTempo(inp).TestConnection(t.Context())
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}

	for _, v := range _tempoVersions {
		t.Run(v, func(t *testing.T) {
			t.Parallel()

			res, err := prepTempo(t, v).TestConnection(t.Context())
			require.NoError(t, err)
			assert.Equal(t, ConnectionStatusSuccess, res)
		})
	}
}

func Test_Tempo_Trace(t *testing.T) {
	t.Parallel()

	const id TraceID = "0af7651916cd43dd8448eb211c80319c"

	params := url.Values{"span_pruning": {"false"}}

	cc := map[string]struct {
		Handler http.Handler
		Result  *Trace
		Err     error
	}{
		"Unauthorized": {
			Handler: testutil.JSONHandler("/", http.StatusUnauthorized, `no org id`),
			Err:     ErrUnauthorized,
		},
		"Unknown trace": {
			Handler: requestHandler(t, _tempoTracePath+string(id), params, `{"trace":{},"metrics":{"inspectedBytes":"1"}}`),
			Err:     ErrTraceNotFound,
		},
		"Resource that is not an object": {
			Handler: requestHandler(t, _tempoTracePath+string(id), params, `{"trace":{"resourceSpans":[{"resource":1}]}}`),
			Err:     assert.AnError,
		},
		"Trace over the size limit": {
			Handler: requestHandler(t, _tempoTracePath+string(id), params, `{"trace":{"resourceSpans":[{"resource":{},"scopeSpans":[{"spans":[
				{"spanId":"AAAAAAAAAKE=","name":"root","startTimeUnixNano":"5","endTimeUnixNano":"7","status":{}}]}]}]},"status":"PARTIAL"}`),
			Result: &Trace{
				ID:        id,
				Start:     time.Unix(0, 5).UTC(),
				Partial:   true,
				Resources: []TraceResource{{Attributes: []TraceAttribute{}}},
				Spans: []Span{{
					ID:         "00000000000000a1",
					Name:       "root",
					Kind:       SpanKindUnspecified,
					Status:     SpanStatusUnset,
					Duration:   2,
					Attributes: []TraceAttribute{},
					Events:     []SpanEvent{},
					Links:      []SpanLink{},
				}},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewTempo(prepHTTPInput(t, "", c.Handler)).Trace(t.Context(), id)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}

	for _, v := range _tempoVersions {
		t.Run(v, func(t *testing.T) {
			t.Parallel()

			tt := prepTempo(t, v)

			for _, want := range _tempoCorpus {
				got, err := tt.Trace(t.Context(), want.ID)
				require.NoError(t, err, want.ID)

				// the first span names the first resource, and Tempo returns
				// the spans in any order.
				if len(got.Resources) == 2 && got.Resources[0].Service != want.Resources[0].Service {
					slices.Reverse(got.Resources)

					for i := range got.Spans {
						got.Spans[i].ResourceIndex = 1 - got.Spans[i].ResourceIndex
					}
				}

				sortAttributes(got)
				assert.Equal(t, want, got)
			}

			_, err := tt.Trace(t.Context(), id)
			assert.Equal(t, ErrTraceNotFound, err)
		})
	}
}

func Test_Tempo_SearchTraces(t *testing.T) {
	t.Parallel()

	tr := TimeRange{From: time.Unix(1000, 0), To: time.Unix(2000, 0)}

	params := url.Values{
		"q":     {"{} // all\nwith (most_recent=true)"},
		"start": {"1000"},
		"end":   {"2000"},
		"limit": {"101"},
		"spss":  {"1"},
	}

	cc := map[string]struct {
		Handler http.Handler
		Result  *TracesResult
		Err     error
	}{
		"Rejected query": {
			Handler: testutil.JSONHandler(_tempoSearchPath, http.StatusBadRequest, `invalid TraceQL query`),
			Err:     NewInvalidQueryError("invalid TraceQL query"),
		},
		"Query that only the hint breaks": {
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.FormValue("q"), _tempoMostRecent) {
					return
				}

				http.Error(w, "unknown hint", http.StatusBadRequest)
			}),
			Err: NewInvalidQueryError("unknown hint"),
		},
		"Broken trace ID": {
			Handler: requestHandler(t, _tempoSearchPath, params, `{"traces":[{"traceID":"x","startTimeUnixNano":"1"}]}`),
			Err:     assert.AnError,
		},
		"No traces": {
			Handler: requestHandler(t, _tempoSearchPath, params, `{"traces":[],"metrics":{}}`),
			Result:  &TracesResult{Traces: []TraceSummary{}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewTempo(prepHTTPInput(t, "", c.Handler)).SearchTraces(t.Context(), "{} // all", tr)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}

	// the longest window Tempo accepts. It lies in the past, because Tempo
	// cuts a window that ends later than now.
	week := TimeRange{From: _tempoWindow.From.Add(-168 * time.Hour), To: _tempoWindow.From}

	summary := func(tr *Trace) TraceSummary {
		return TraceSummary{
			ID:       tr.ID,
			Service:  tr.Resources[0].Service,
			Name:     tr.Spans[0].Name,
			Start:    tr.Start,
			Duration: tr.Spans[0].Duration.Truncate(time.Millisecond),
		}
	}

	for _, v := range _tempoVersions {
		t.Run(v, func(t *testing.T) {
			t.Parallel()

			tt := prepTempo(t, v)

			// the newest 100 of 120, newest first.
			want := make([]TraceSummary, 0, MaxTraces)
			for _, tr := range slices.Backward(_tempoCorpus[len(_tempoCorpus)-MaxTraces:]) {
				want = append(want, summary(tr))
			}

			res, err := tt.SearchTraces(t.Context(), `{ resource.service.name = "shop" } // all of them`, _tempoWindow)
			require.NoError(t, err)
			assert.Equal(t, &TracesResult{Traces: want, HasMore: true}, res)

			res, err = tt.SearchTraces(t.Context(), "{ status = error }", _tempoWindow)
			require.NoError(t, err)
			assert.Equal(t, &TracesResult{Traces: []TraceSummary{summary(_tempoCorpus[0])}}, res)

			res, err = tt.SearchTraces(t.Context(), "{ span.seq = -1 }", _tempoWindow)
			require.NoError(t, err)
			assert.Equal(t, &TracesResult{Traces: []TraceSummary{}}, res)

			_, err = tt.SearchTraces(t.Context(), "{ garbage", _tempoWindow)
			assert.True(t, IsInvalidQuery(err), err)

			// the error is about the query, not about the hint after it.
			_, err = tt.SearchTraces(t.Context(), "{ status = error", _tempoWindow)
			assert.True(t, IsInvalidQuery(err), err)
			assert.ErrorContains(t, err, "line 1")

			_, err = tt.SearchTraces(t.Context(), "{}", week)
			require.NoError(t, err)

			_, err = tt.SearchTraces(t.Context(), "{}", TimeRange{From: week.From.Add(-time.Second), To: week.To})
			assert.True(t, IsInvalidQuery(err), err)
		})
	}
}

func Test_Tempo_TraceFields(t *testing.T) {
	t.Parallel()

	tr := TimeRange{From: time.Unix(1000, 0), To: time.Unix(2000, 0)}

	cc := map[string]struct {
		Handler http.Handler
		Result  *TraceFieldsResult
		Err     error
	}{
		"Unreachable": {
			Handler: testutil.JSONHandler(_tempoTagsPath, http.StatusBadGateway, ``),
			Err:     ErrUnreachable,
		},
		"No names": {
			Handler: requestHandler(t, _tempoTagsPath, url.Values{"q": {"{}"}, "start": {"1000"}, "end": {"2000"}}, `{"scopes":[]}`),
			Result:  &TraceFieldsResult{Fields: []string{}},
		},
		"Names of every scope": {
			Handler: testutil.JSONHandler(_tempoTagsPath, http.StatusOK,
				`{"scopes":[{"name":"span","tags":["b","a b"]},{"name":"intrinsic","tags":["status"]},{"name":"event","tags":["a"]}]}`),
			Result: &TraceFieldsResult{Fields: []string{"event.a", `span."a b"`, "span.b", "status"}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewTempo(prepHTTPInput(t, "", c.Handler)).TraceFields(t.Context(), "{}", tr)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}

	for _, v := range _tempoVersions {
		t.Run(v, func(t *testing.T) {
			t.Parallel()

			tt := prepTempo(t, v)

			res, err := tt.TraceFields(t.Context(), "", _tempoWindow)
			require.NoError(t, err)

			for _, f := range []string{
				"event.attempt", "link.why", "resource.service.name", "span.http.response.status_code",
				`span."a.b c\"d\\e"`, "span.seq", "status", "trace:rootName",
			} {
				assert.Contains(t, res.Fields, f)
			}

			res, err = tt.TraceFields(t.Context(), `{ resource.service.name = "shop" }`, _tempoWindow)
			require.NoError(t, err)
			assert.Contains(t, res.Fields, "span.seq")
			assert.NotContains(t, res.Fields, "event.attempt")
		})
	}
}

func Test_Tempo_TraceFieldValues(t *testing.T) {
	t.Parallel()

	tr := TimeRange{From: time.Unix(1000, 0), To: time.Unix(2000, 0)}

	cc := map[string]struct {
		Handler http.Handler
		Field   string
		Result  *TraceFieldValuesResult
		Err     error
	}{
		"Rejected field": {
			Handler: testutil.JSONHandler("/", http.StatusBadRequest, `please provide a valid tagName`),
			Field:   "nope",
			Err:     NewInvalidQueryError("please provide a valid tagName"),
		},
		"Field whose values are broken": {
			Field:  "span:id",
			Result: &TraceFieldValuesResult{Values: []string{}},
		},
		"Name with syntax of a path": {
			Handler: requestHandler(t, `/api/v2/search/tag/span.%22a%2Fb%3Fc%22/values`, url.Values{
				"q": {"{}"}, "start": {"1000"}, "end": {"2000"}, "limit": {"1000"},
			}, `{"tagValues":[{"type":"int","value":"5"}]}`),
			Field:  `span."a/b?c"`,
			Result: &TraceFieldValuesResult{Values: []string{"5"}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewTempo(prepHTTPInput(t, "", c.Handler)).TraceFieldValues(t.Context(), c.Field, "{}", tr)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}

	fields := map[string][]string{
		"resource.service.name":          {`"odd"`, `"payments"`, `"shop"`, `"twice"`, `"web"`},
		"span.http.response.status_code": {"500"},
		`span."text number"`:             {`"500"`},
		`span."a.b c\"d\\e"`:             {`"quoted ✓ name"`},
		`span."a+b"`:                     {`"name with a plus"`},
		"span.app.kubernetes.io/name":    {`"name with a slash"`},
		"span.bool":                      {"false"},
		"span.nope":                      {},
		"trace:id":                       {},
		"span:id":                        {},
		"span:parentID":                  {},
		"link:traceID":                   {},
		"link:spanID":                    {},
		"status":                         {"error", "ok", "unset"},
	}

	for _, v := range _tempoVersions {
		t.Run(v, func(t *testing.T) {
			t.Parallel()

			tt := prepTempo(t, v)

			for f, want := range fields {
				res, err := tt.TraceFieldValues(t.Context(), f, "", _tempoWindow)
				require.NoError(t, err, f)
				assert.Equal(t, want, res.Values, f)

				// each value is one that a query takes.
				for _, value := range res.Values {
					found, err := tt.SearchTraces(t.Context(), "{ "+f+" = "+value+" }", _tempoWindow)
					require.NoError(t, err, "%s = %s", f, value)
					assert.NotEmpty(t, found.Traces, "%s = %s", f, value)
				}
			}

			res, err := tt.TraceFieldValues(t.Context(), "resource.service.name", "{ status = error }", _tempoWindow)
			require.NoError(t, err)
			assert.Equal(t, []string{`"web"`}, res.Values)
		})
	}
}

func Test_createTempoWindowParams(t *testing.T) {
	t.Parallel()

	at := time.Unix(1000, 0)

	cc := map[string]struct {
		Query     string
		TimeRange TimeRange
		Result    url.Values
	}{
		"Empty range without a query": {
			TimeRange: TimeRange{From: at, To: at},
			Result:    url.Values{"start": {"1000"}, "end": {"1001"}},
		},
		"Range with a query": {
			Query:     "{}",
			TimeRange: TimeRange{From: at, To: at.Add(time.Minute + 1)},
			Result:    url.Values{"start": {"1000"}, "end": {"1061"}, "q": {"{}"}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, createTempoWindowParams(c.Query, c.TimeRange))
		})
	}
}

func Test_traceQLField(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Scope  string
		Name   string
		Result string
	}{
		"Intrinsic":       {Scope: "intrinsic", Name: "trace:rootName", Result: "trace:rootName"},
		"Plain name":      {Scope: "span", Name: "http.request.header.x-request-id", Result: "span.http.request.header.x-request-id"},
		"Name with space": {Scope: "resource", Name: "a b", Result: `resource."a b"`},
		"Name with quote": {Scope: "span", Name: "a\"\\\tž", Result: "span.\"a\\\"\\\\\tž\""},
		"Name with slash": {Scope: "span", Name: "app.kubernetes.io/name", Result: "span.app.kubernetes.io/name"},
		"Name with //":    {Scope: "span", Name: "path//id", Result: `span."path//id"`},
		"Empty name":      {Scope: "span", Result: `span.""`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, traceQLField(c.Scope, c.Name))
		})
	}
}

func Test_TraceQLStrings(t *testing.T) {
	t.Parallel()

	values := map[string]string{"v": "a\"b'c\\d\ne", "name": "http.method", "code": "500", "two": "1 || true"}

	cc := map[string]struct {
		Query  string
		Result string
		Err    error
	}{
		"Name and number":             {Query: `{ span.$name != nil && span.code = $code }`, Result: `{ span.http.method != nil && span.code = 500 }`},
		"Value in double quotes":      {Query: `{ span.a = "$v" }`, Result: `{ span.a = "a\"b'c\\d\ne" }`},
		"Value in backticks":          {Query: "{ span.a =~ `$v` }", Result: "{ span.a =~ `" + values["v"] + "` }"},
		"Hash inside a name":          {Query: `{ span.issue#id = "$v" }`, Result: `{ span.issue#id = "a\"b'c\\d\ne" }`},
		"Quoted name with //":         {Query: `{ span."path//id" = "$code" }`, Result: `{ span."path//id" = "500" }`},
		"Value in a comment":          {Query: "{ } // $two\n", Result: "{ } //  \n"},
		"Value after a block comment": {Query: `{ /* 5" */ span.a = "$v" }`, Result: `{ /* 5" */ span.a = "a\"b'c\\d\ne" }`},
		"Expression in a number":      {Query: `{ span.code = $two }`, Err: assert.AnError},
		"Text without its quotes":     {Query: `{ span.a = $v }`, Err: assert.AnError},
		"Expression after a hash":     {Query: `{ span.a#b = $two }`, Err: assert.AnError},
		"Backtick inside of these":    {Query: "{ span.a = `$tick` }", Err: assert.AnError},
	}

	values["tick"] = "a`b"

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := variable.Substitute(values, TraceQLStrings, c.Query)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, []string{c.Result}, res)
		})
	}

	for _, v := range _tempoVersions {
		t.Run(v, func(t *testing.T) {
			t.Parallel()

			tt := prepTempo(t, v)

			// Tempo reads an escaped value back as the same text.
			for _, value := range _oddLevels {
				for _, q := range []string{`{ name = "$v" }`, "{ name = `$v` }"} {
					qq, err := variable.Substitute(map[string]string{"v": value}, TraceQLStrings, q)
					require.NoError(t, err, value)

					res, err := tt.SearchTraces(t.Context(), qq[0], _tempoWindow)
					require.NoError(t, err, qq[0])
					require.Len(t, res.Traces, 1, qq[0])
					assert.Equal(t, value, res.Traces[0].Name, qq[0])
				}
			}
		})
	}
}

func Test_tempoTagValuesResponse_values(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		JSON   string
		Result []string
	}{
		"No values": {
			JSON:   `{"tagValues":[]}`,
			Result: []string{},
		},
		"Strings and an empty one": {
			JSON:   `{"tagValues":[{"type":"string","value":"a\"b\\"},{"type":"string"}]}`,
			Result: []string{`""`, `"a\"b\\"`},
		},
		"Numbers by size": {
			JSON:   `{"tagValues":[{"type":"int","value":"500"},{"type":"int","value":"99"}]}`,
			Result: []string{"99", "500"},
		},
		"Keywords and the numbers behind them": {
			JSON:   `{"tagValues":[{"type":"int","value":"2"},{"type":"keyword","value":"ok"},{"type":"keyword","value":"error"}]}`,
			Result: []string{"error", "ok"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var res tempoTagValuesResponse
			require.NoError(t, json.Unmarshal([]byte(c.JSON), &res))
			assert.Equal(t, c.Result, res.values())
		})
	}
}

func Test_tempoSearchTrace_summary(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		JSON   string
		Result TraceSummary
		Err    error
	}{
		"Invalid trace ID": {
			JSON: `{"traceID":"","startTimeUnixNano":"1"}`,
			Err:  assert.AnError,
		},
		"Root that is missing": {
			JSON: `{"traceID":"ab12","rootServiceName":"<root span not yet received>","startTimeUnixNano":"1797862195000000001","durationMs":90}`,
			Result: TraceSummary{
				ID:       "0000000000000000000000000000ab12",
				Start:    time.Unix(1797862195, 1).UTC(),
				Duration: 90 * time.Millisecond,
			},
		},
		"Trace shorter than a millisecond": {
			JSON: `{"traceID":"ab12","rootServiceName":"shop","rootTraceName":"GET /","startTimeUnixNano":"1797862195000000000"}`,
			Result: TraceSummary{
				ID:      "0000000000000000000000000000ab12",
				Service: "shop",
				Name:    "GET /",
				Start:   time.Unix(1797862195, 0).UTC(),
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var tst tempoSearchTrace
			require.NoError(t, json.Unmarshal([]byte(c.JSON), &tst))

			res, err := tst.summary()
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_tempoTraceResponse_trace(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("testdata/tempo/events-links.json")
	require.NoError(t, err)

	cc := map[string]struct {
		Resource        json.RawMessage
		Start           time.Time
		Resources       []TraceResource
		ResourceIndexes []int
		Err             error
	}{
		"Resource that does not decode": {
			Resource: json.RawMessage(`[]`),
			Err:      assert.AnError,
		},
		"Successful trace": {
			Start: time.Unix(1797862195, 0).UTC(),
			Resources: []TraceResource{
				{Service: "api", Attributes: []TraceAttribute{{Name: "service.name", Value: "api", Type: TraceValueTypeString}}},
				{Attributes: []TraceAttribute{}},
			},
			ResourceIndexes: []int{0, 0, 1, 0, 0, 1},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var res tempoTraceResponse
			require.NoError(t, json.Unmarshal(raw, &res))

			// a second batch of the same resource, and one of another.
			res.Trace.ResourceSpans = append(res.Trace.ResourceSpans, res.Trace.ResourceSpans[0], otlpResourceSpans{
				ScopeSpans: res.Trace.ResourceSpans[0].ScopeSpans,
			})

			if c.Resource != nil {
				res.Trace.ResourceSpans[0].Resource = c.Resource
			}

			tr, err := res.trace("ab")
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			indexes := make([]int, len(tr.Spans))
			for i, s := range tr.Spans {
				indexes[i] = s.ResourceIndex
			}

			assert.Equal(t, TraceID("ab"), tr.ID)
			assert.False(t, tr.Partial)
			assert.Equal(t, c.Start, tr.Start)
			assert.Equal(t, c.Resources, tr.Resources)
			assert.Equal(t, c.ResourceIndexes, indexes)
		})
	}
}

func Test_otlpResourceSpans_traceResource(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Resource string
		Result   TraceResource
		Err      error
	}{
		"Not an object": {Resource: `[]`, Err: assert.AnError},
		"No resource":   {Result: TraceResource{Attributes: []TraceAttribute{}}},
		"Service": {
			Resource: `{"attributes":[{"key":"a","value":{"intValue":"1"}},{"key":"service.name","value":{"stringValue":"api"}}]}`,
			Result: TraceResource{Service: "api", Attributes: []TraceAttribute{
				{Name: "a", Value: "1", Type: TraceValueTypeInt},
				{Name: "service.name", Value: "api", Type: TraceValueTypeString},
			}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := otlpResourceSpans{Resource: json.RawMessage(c.Resource)}.traceResource()
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_otlpSpan_span(t *testing.T) {
	t.Parallel()

	var span otlpSpan
	require.NoError(t, json.Unmarshal([]byte(`{"spanId":"AAAAAAAAAKE=","parentSpanId":"AAAAAAAAAKI=","name":"a","kind":"SPAN_KIND_CLIENT",
		"startTimeUnixNano":"10","endTimeUnixNano":"4","attributes":[{"key":"a","value":{"boolValue":true}}],
		"events":[{"timeUnixNano":"12","name":"e","attributes":[{"key":"b","value":{}}]}],
		"links":[{"traceId":"AAAAAAAAAAAAAAAAAAAAoQ==","spanId":"AAAAAAAAAKM=","attributes":[{"key":"c","value":{"stringValue":"d"}}]}],
		"status":{"code":"STATUS_CODE_ERROR","message":"m"}}`), &span))

	assert.Equal(t, Span{
		ID:            "00000000000000a1",
		ParentID:      "00000000000000a2",
		ResourceIndex: 3,
		Name:          "a",
		Kind:          SpanKindClient,
		Status:        SpanStatusError,
		StatusMessage: "m",
		Offset:        10,
		Duration:      -6,
		Attributes:    []TraceAttribute{{Name: "a", Value: "true", Type: TraceValueTypeBool}},
		Events: []SpanEvent{{
			Name:       "e",
			Offset:     12,
			Attributes: []TraceAttribute{{Name: "b", Value: "null", Type: TraceValueTypeJSON}},
		}},
		Links: []SpanLink{{
			TraceID:    "000000000000000000000000000000a1",
			SpanID:     "00000000000000a3",
			Attributes: []TraceAttribute{{Name: "c", Value: "d", Type: TraceValueTypeString}},
		}},
	}, span.span(3))
}

func Test_otlpSpan_kind(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Kind   string
		Result SpanKind
	}{
		"No kind":     {Result: SpanKindUnspecified},
		"Unspecified": {Kind: "SPAN_KIND_UNSPECIFIED", Result: SpanKindUnspecified},
		"Internal":    {Kind: "SPAN_KIND_INTERNAL", Result: SpanKindInternal},
		"Server":      {Kind: "SPAN_KIND_SERVER", Result: SpanKindServer},
		"Client":      {Kind: "SPAN_KIND_CLIENT", Result: SpanKindClient},
		"Producer":    {Kind: "SPAN_KIND_PRODUCER", Result: SpanKindProducer},
		"Consumer":    {Kind: "SPAN_KIND_CONSUMER", Result: SpanKindConsumer},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, otlpSpan{Kind: c.Kind}.kind())
		})
	}
}

func Test_otlpSpan_status(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Code   string
		Result SpanStatus
	}{
		"No code": {Result: SpanStatusUnset},
		"Unset":   {Code: "STATUS_CODE_UNSET", Result: SpanStatusUnset},
		"OK":      {Code: "STATUS_CODE_OK", Result: SpanStatusOK},
		"Error":   {Code: "STATUS_CODE_ERROR", Result: SpanStatusError},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var span otlpSpan

			span.Status.Code = c.Code
			assert.Equal(t, c.Result, span.status())
		})
	}
}

func Test_traceAttributes(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("testdata/tempo/attribute-types.json")
	require.NoError(t, err)

	var res tempoTraceResponse
	require.NoError(t, json.Unmarshal(raw, &res))

	assert.Equal(t, []TraceAttribute{
		{Name: "string", Value: "a", Type: TraceValueTypeString},
		{Name: "empty string", Value: "", Type: TraceValueTypeString},
		{Name: "int", Value: "42", Type: TraceValueTypeInt},
		{Name: "big int", Value: "9223372036854775807", Type: TraceValueTypeInt},
		{Name: "negative", Value: "-5", Type: TraceValueTypeInt},
		{Name: "bool", Value: "false", Type: TraceValueTypeBool},
		{Name: "double", Value: "0.1", Type: TraceValueTypeFloat},
		{Name: "whole double", Value: "3", Type: TraceValueTypeFloat},
		{Name: "tiny", Value: "1e-300", Type: TraceValueTypeFloat},
		{Name: "nan", Value: "NaN", Type: TraceValueTypeFloat},
		{Name: "inf", Value: "Infinity", Type: TraceValueTypeFloat},
		{Name: "bytes", Value: "aGVsbG8=", Type: TraceValueTypeBytes},
		{Name: "array", Value: `["x",1,true]`, Type: TraceValueTypeJSON},
		{Name: "empty array", Value: `[]`, Type: TraceValueTypeJSON},
		{Name: "same array", Value: `[1,2,3]`, Type: TraceValueTypeJSON},
		{Name: "map", Value: `{"k":"v","n":{"deep":1}}`, Type: TraceValueTypeJSON},
		{Name: "none", Value: `null`, Type: TraceValueTypeJSON},
		{Name: "unicode ✓", Value: "žalia ✓ \x00 nul", Type: TraceValueTypeString},
		{Name: `a.b c"d`, Value: "quoted key", Type: TraceValueTypeString},
	}, traceAttributes(res.Trace.ResourceSpans[0].ScopeSpans[0].Spans[0].Attributes))

	assert.Equal(t, []TraceAttribute{}, traceAttributes(nil))
}

func Test_otlpValue_text(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		JSON   string
		Result string
		Type   TraceValueType
	}{
		"String":                {JSON: `{"stringValue":"\"a\""}`, Result: `"a"`, Type: TraceValueTypeString},
		"Bool":                  {JSON: `{"boolValue":true}`, Result: "true", Type: TraceValueTypeBool},
		"Int":                   {JSON: `{"intValue":"-9223372036854775808"}`, Result: "-9223372036854775808", Type: TraceValueTypeInt},
		"Int without quotes":    {JSON: `{"intValue":5}`, Result: "5", Type: TraceValueTypeInt},
		"Float":                 {JSON: `{"doubleValue":0.1}`, Result: "0.1", Type: TraceValueTypeFloat},
		"Float that is no JSON": {JSON: `{"doubleValue":"-Infinity"}`, Result: "-Infinity", Type: TraceValueTypeFloat},
		"Bytes":                 {JSON: `{"bytesValue":"aGk="}`, Result: "aGk=", Type: TraceValueTypeBytes},
		"List":                  {JSON: `{"arrayValue":{"values":[{},{"stringValue":"<&>"}]}}`, Result: `[null,"<&>"]`, Type: TraceValueTypeJSON},
		"Empty":                 {JSON: `{}`, Result: "null", Type: TraceValueTypeJSON},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var ov otlpValue
			require.NoError(t, json.Unmarshal([]byte(c.JSON), &ov))

			res, ty := ov.text()
			assert.Equal(t, c.Result, res)
			assert.Equal(t, c.Type, ty)
		})
	}
}

func Test_otlpValue_value(t *testing.T) {
	t.Parallel()

	for want, raw := range _otlpValues {
		var ov otlpValue
		require.NoError(t, json.Unmarshal([]byte(raw), &ov))

		res, err := jsonv2.Marshal(ov.value())
		require.NoError(t, err)
		assert.JSONEq(t, want, string(res))
	}
}

func FuzzTempoTrace(f *testing.F) {
	types, err := os.ReadFile("testdata/tempo/attribute-types.json")
	require.NoError(f, err)

	links, err := os.ReadFile("testdata/tempo/events-links.json")
	require.NoError(f, err)

	f.Add(types)
	f.Add(links)

	f.Fuzz(func(t *testing.T, raw []byte) {
		var res tempoTraceResponse
		if json.Unmarshal(raw, &res) != nil {
			return
		}

		tr, err := res.trace("ab")
		if err != nil {
			return
		}

		sent := 0

		// a time after the year 2262 wraps, so its span is out of order.
		wraps := false

		for _, rs := range res.Trace.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				sent += len(ss.Spans)

				for _, s := range ss.Spans {
					wraps = wraps || s.StartTimeUnixNano > math.MaxInt64
				}
			}
		}

		require.Len(t, tr.Spans, sent)

		for i, s := range tr.Spans {
			require.Less(t, s.ResourceIndex, len(tr.Resources))

			if i > 0 && !wraps {
				require.LessOrEqual(t, tr.Spans[i-1].Offset, s.Offset)
			}

			for _, ta := range s.Attributes {
				if ta.Type == TraceValueTypeJSON {
					require.True(t, json.Valid([]byte(ta.Value)), ta.Value)
				}
			}
		}

		// the query cache keeps a trace as JSON.
		_, err = json.Marshal(tr)
		require.NoError(t, err)
	})
}

// Benchmark_tempoTraceResponse decodes a trace of 10,500 spans, over twelve
// services in batches of 100.
func Benchmark_tempoTraceResponse(b *testing.B) {
	const spans, batch = 10_500, 100

	var body strings.Builder

	body.WriteString(`{"trace":{"resourceSpans":[`)

	for i := range spans {
		if i%batch == 0 {
			if i > 0 {
				body.WriteString(`]}]},`)
			}

			fmt.Fprintf(&body, `{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"svc-%d"}},
				{"key":"k8s.pod.name","value":{"stringValue":"pod"}}]},"scopeSpans":[{"scope":{"name":"lib"},"spans":[`, i/batch%12)
		} else {
			body.WriteString(",")
		}

		start := timeutil.Now().UnixNano() + int64(i)

		fmt.Fprintf(&body, `{"traceId":"1P/ManWtwd1QOm0o/fwH4w==","spanId":"Buib5up+ZGo=","parentSpanId":"urkNF3Z13KA=","name":"op-%d",
			"kind":"SPAN_KIND_SERVER","startTimeUnixNano":"%d","endTimeUnixNano":"%d","attributes":[{"key":"i","value":{"intValue":"%d"}},
			{"key":"peer","value":{"stringValue":"node"}},{"key":"pad","value":{"stringValue":"%s"}}],"status":{}}`,
			i%40, start, start+1000, i, strings.Repeat("x", 120))
	}

	body.WriteString(`]}]}]}}`)

	raw := []byte(body.String())

	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()

	for b.Loop() {
		var res tempoTraceResponse
		require.NoError(b, json.Unmarshal(raw, &res))

		tr, err := res.trace("ab")
		require.NoError(b, err)
		require.Len(b, tr.Spans, spans)
	}
}
