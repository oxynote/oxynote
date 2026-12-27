package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oxynote/oxynote/server/core/internal/datasource"
	datasourceMock "github.com/oxynote/oxynote/server/core/internal/datasource/_mock"
	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_listTraceFields_Info(t *testing.T) {
	t.Parallel()

	info := listTraceFields{}.Info()

	assert.Equal(t, Traits{DataSource: true, Group: GroupDataSources}, info.Traits)
	assert.Equal(t, NameListTraceFields, info.Name)
	assert.Equal(t, []string{"data_source_id"}, info.Required)
	assert.Contains(t, info.Properties, "field")
	assert.Contains(t, info.Properties, "query")
	assert.Contains(t, info.Properties, "from")
	assert.Contains(t, info.Properties, "to")
}

func Test_listTraceFields_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Tool listTraceFields
		Err  error
	}{
		"Data source id is required": {
			Tool: listTraceFields{Field: "status"},
			Err:  errors.New("data_source_id is required"),
		},
		"Valid arguments": {
			Tool: listTraceFields{DataSourceID: _testDataSourceID},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Tool.Validate())
		})
	}
}

func Test_listTraceFields_Title(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input  DescribeInput
		Tool   listTraceFields
		Result string
	}{
		"Field names": {
			Input:  stubDataSourceInput(nil),
			Tool:   listTraceFields{DataSourceID: _testDataSourceID},
			Result: `Listing fields of "prod"`,
		},
		"Values of one field": {
			Input:  stubDataSourceInput(nil),
			Tool:   listTraceFields{DataSourceID: _testDataSourceID, Field: "span.user"},
			Result: `Listing values of field "span.user" in "prod"`,
		},
		"Data source that cannot be fetched": {
			Input: stubDataSourceInput(assert.AnError),
			Tool:  listTraceFields{DataSourceID: _testDataSourceID},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Tool.Title(c.Input))
		})
	}
}

func Test_listTraceFields_Exec(t *testing.T) {
	t.Parallel()

	rejected := processor.NewInvalidQueryError("unknown identifier")

	client := func() *datasourceMock.Traces {
		return &datasourceMock.Traces{
			TraceFieldsFunc: func(_ context.Context, q string, tr processor.TimeRange) (*processor.TraceFieldsResult, error) {
				if q == "boom" {
					return nil, processor.ConnectionStatusUnreachable.Error()
				}

				assert.Equal(t, time.Hour, tr.To.Sub(tr.From))

				return &processor.TraceFieldsResult{Fields: []string{"name", q}}, nil
			},
			TraceFieldValuesFunc: func(_ context.Context, field, q string, tr processor.TimeRange) (*processor.TraceFieldValuesResult, error) {
				switch field {
				case "boom":
					return nil, processor.ConnectionStatusUnreachable.Error()
				case "service.name":
					return nil, rejected
				}

				assert.Equal(t, time.Hour, tr.To.Sub(tr.From))

				return &processor.TraceFieldValuesResult{Values: []string{field, q}}, nil
			},
		}
	}

	tool := func(field, query string) listTraceFields {
		return listTraceFields{DataSourceID: _testDataSourceID, Field: field, Query: query}
	}

	cc := map[string]dataSourceCase{
		"An inverted range": {
			Type: datasource.TypeTempo,
			Tool: func() listTraceFields {
				tl := tool("status", "")
				tl.timeRange = invertedRange()

				return tl
			}(),
			Err: _errInvertedTimeRange,
		},
		"Error returned by Input.DataSourceRunner": {
			Type:      datasource.TypeTempo,
			Tool:      tool("status", ""),
			RunnerErr: assert.AnError,
			Err:       assert.AnError,
			Calls:     dataSourceCalls{Runner: 1},
		},
		"Error returned by Input.SubstituteVariables": {
			Type:         datasource.TypeTempo,
			Tool:         tool("status", `{ span.region="$region" }`),
			VariablesErr: assert.AnError,
			Err:          assert.AnError,
			Calls:        dataSourceCalls{Runner: 1, Substitute: 1, Type: 1},
		},
		// the runner refuses the wrong type, naming it.
		"A Loki data source is refused": {
			Type:     datasource.TypeLoki,
			Tool:     tool("status", ""),
			NoClient: true,
			Err:      assert.AnError,
			Calls:    dataSourceCalls{Runner: 1, Substitute: 1, Type: 1, Traces: 1},
		},
		"Error returned by Traces.TraceFields": {
			Type:   datasource.TypeTempo,
			Tool:   tool("", "boom"),
			Traces: client(),
			Err:    processor.ConnectionStatusUnreachable.Error(),
			Calls:  dataSourceCalls{Runner: 1, Substitute: 1, Type: 1, Traces: 1, TraceFields: 1},
		},
		"The field names of the spans a query matches": {
			Type:   datasource.TypeTempo,
			Tool:   tool("", `{ span.region="$region" }`),
			Traces: client(),
			Result: &processor.TraceFieldsResult{Fields: []string{"name", `{ span.region="eu-west-1" }`}},
			Calls:  dataSourceCalls{Runner: 1, Substitute: 1, Type: 1, Traces: 1, TraceFields: 1},
		},
		"Error returned by Traces.TraceFieldValues": {
			Type:   datasource.TypeTempo,
			Tool:   tool("boom", ""),
			Traces: client(),
			Err:    processor.ConnectionStatusUnreachable.Error(),
			Calls:  dataSourceCalls{Runner: 1, Substitute: 1, Type: 1, Traces: 1, TraceFieldValues: 1},
		},
		"Field the data source rejected": {
			Type:   datasource.TypeTempo,
			Tool:   tool("service.name", ""),
			Traces: client(),
			Err:    fmt.Errorf("%w; check the field against list_trace_fields without field", rejected),
			Calls:  dataSourceCalls{Runner: 1, Substitute: 1, Type: 1, Traces: 1, TraceFieldValues: 1},
		},
		"The values a field takes in the spans a query matches": {
			Type:   datasource.TypeTempo,
			Tool:   tool("status", `{ span.region="$region" }`),
			Traces: client(),
			Result: &processor.TraceFieldValuesResult{Values: []string{"status", `{ span.region="eu-west-1" }`}},
			Calls:  dataSourceCalls{Runner: 1, Substitute: 1, Type: 1, Traces: 1, TraceFieldValues: 1},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			runDataSourceCase(t, c)
		})
	}
}

func Test_queryTraces(t *testing.T) {
	t.Parallel()

	const (
		id      = processor.TraceID("0af7651916cd43dd8448eb211c80319c")
		unknown = processor.TraceID("00000000000000000000000000000abc")
		down    = processor.TraceID("00000000000000000000000000000def")
	)

	rejected := processor.NewInvalidQueryError("unknown identifier")
	to := time.Date(2026, 3, 14, 15, 9, 0, 0, time.UTC)
	tr := processor.TimeRange{From: to.Add(-time.Hour), To: to}

	traces := &datasourceMock.Traces{
		TraceFunc: func(_ context.Context, got processor.TraceID) (*processor.Trace, error) {
			switch got {
			case unknown:
				return nil, processor.ErrTraceNotFound
			case down:
				return nil, processor.ConnectionStatusUnreachable.Error()
			default:
				return &processor.Trace{ID: got}, nil
			}
		},
		SearchTracesFunc: func(_ context.Context, q string, got processor.TimeRange) (*processor.TracesResult, error) {
			assert.Equal(t, tr, got)

			switch q {
			case "{ boom }":
				return nil, rejected
			case "{ huge }":
				return nil, processor.ErrResponseTooLarge
			case "{ down }":
				return nil, processor.ConnectionStatusUnreachable.Error()
			case "{ none }":
				return &processor.TracesResult{}, nil
			default:
				return &processor.TracesResult{Traces: []processor.TraceSummary{{ID: id, Name: q}}}, nil
			}
		},
	}

	found := &rawTrace{ID: id, Resources: []rawResource{}, Spans: []rawSpan{}}

	cc := map[string]struct {
		NoClient bool
		Query    string
		Result   any
		Err      error
	}{
		"Error returned by Runner.Traces": {
			NoClient: true,
			Query:    "{}",
			Err:      assert.AnError,
		},
		"ID the source does not have": {
			Query: "abc",
			Err:   fmt.Errorf("%w; find the IDs it has with a TraceQL query", processor.ErrTraceNotFound),
		},
		"Error returned by Traces.Trace": {
			Query: "def",
			Err:   processor.ConnectionStatusUnreachable.Error(),
		},
		"ID of a trace": {
			Query:  " " + strings.ToUpper(string(id)) + "\n",
			Result: found,
		},
		// a value that starts with a digit is no name of TraceQL, so the ID
		// is written in as it is.
		"ID in a variable": {
			Query:  "$trace_id",
			Result: found,
		},
		"Value the query cannot hold": {
			Query: "{ span.user = $v }",
			Err:   assert.AnError,
		},
		"Error returned by Traces.SearchTraces": {
			Query: "{ down }",
			Err:   processor.ConnectionStatusUnreachable.Error(),
		},
		"Search that answered too much": {
			Query: "{ huge }",
			Err:   fmt.Errorf("%w; narrow the query or the range", processor.ErrResponseTooLarge),
		},
		"Query the data source rejected": {
			Query: "{ boom }",
			Err:   fmt.Errorf("%w; check the fields with list_trace_fields, and use a TraceQL query such as { status=error } over at most 7 days, or a trace ID of up to 32 hex digits", rejected),
		},
		"A query that matches no trace is no-data": {
			Query:  "{ none }",
			Result: &processor.QueryResult{Status: processor.QueryStatusNoData},
		},
		"The newest traces": {
			Query:  `{ span.user = "$v" }`,
			Result: rawTraces{Traces: []rawTraceSummary{{ID: id, Name: `{ span.user = "a b" }`}}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			runner := &datasourceMock.Runner{
				TypeFunc: func() datasource.Type { return datasource.TypeTempo },
				TracesFunc: func(context.Context) (datasource.Traces, error) {
					if c.NoClient {
						return nil, assert.AnError
					}

					return traces, nil
				},
			}

			vars := map[string]string{"v": "a b", "trace_id": string(id)}

			got, err := queryTraces(&InputMock{ContextFunc: t.Context}, runner, c.Query, vars, tr)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}

func Test_newRawTraces(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 3, 14, 15, 9, 0, 0, time.UTC)

	assert.Equal(t, rawTraces{
		Traces: []rawTraceSummary{{
			ID:         "ab",
			Service:    "api",
			Name:       "GET /",
			Start:      start,
			DurationMs: 1.5,
		}},
		HasMore: true,
	}, newRawTraces(&processor.TracesResult{
		Traces: []processor.TraceSummary{{
			ID:       "ab",
			Service:  "api",
			Name:     "GET /",
			Start:    start,
			Duration: 1500 * time.Microsecond,
		}},
		HasMore: true,
	}))
}

func Test_newRawTrace(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 3, 14, 15, 9, 0, 0, time.UTC)

	// attributes returns n attributes of about a kilobyte each.
	attributes := func(n int) []processor.TraceAttribute {
		out := make([]processor.TraceAttribute, 0, n)

		for i := range n {
			out = append(out, processor.TraceAttribute{Name: strconv.Itoa(i), Value: strings.Repeat("x", _maxRawTraceText)})
		}

		return out
	}

	// failing are 150 failed spans below one root that starts last.
	failing := make([]processor.Span, 0, 151)

	for i := range 150 {
		failing = append(failing, processor.Span{
			ID:       strconv.Itoa(1000 + i),
			ParentID: "root",
			Status:   processor.SpanStatusError,
		})
	}

	failing = append(failing, processor.Span{ID: "root", Offset: time.Second})

	cc := map[string]struct {
		Resources []processor.TraceResource
		Spans     []processor.Span

		// First and Last are the IDs of the first and the last of the
		// Shown spans.
		Shown int
		First string
		Last  string

		// Services are the services of the resources shown.
		Services []string

		// Omitted is how many of the spans lost their details.
		Omitted int
	}{
		"A trace without spans": {
			Services: []string{},
		},
		"Root of more failed spans than are shown": {
			Resources: []processor.TraceResource{{Service: "api"}},
			Spans:     failing,
			Shown:     _maxRawSpans,
			First:     "1000",
			Last:      "root",
			Services:  []string{"api"},
		},
		"Only the resources of the spans shown": {
			Resources: []processor.TraceResource{{Service: "unused"}, {Service: "db"}, {Service: "api"}},
			Spans: []processor.Span{
				{ID: "a", ResourceIndex: 2},
				{ID: "b", ParentID: "a", ResourceIndex: 1, Offset: 1},
				{ID: "c", ParentID: "a", ResourceIndex: 2, Offset: 2},
			},
			Shown:    3,
			First:    "a",
			Last:     "c",
			Services: []string{"api", "db"},
		},
		"Root that is too large on its own": {
			Resources: []processor.TraceResource{{Service: "api"}},
			Spans: []processor.Span{
				{ID: "a", Attributes: attributes(45)},
				{ID: "b", ParentID: "a", Offset: 1},
			},
			Shown:    2,
			First:    "a",
			Last:     "b",
			Services: []string{"api"},
			Omitted:  1,
		},
		"Large spans after the size is used up": {
			Resources: []processor.TraceResource{{Service: "api"}},
			Spans: []processor.Span{
				{ID: "a", Attributes: attributes(10)},
				{ID: "b", Attributes: attributes(10), Offset: 1},
				{ID: "c", Attributes: attributes(10), Offset: 2},
				{ID: "d", Attributes: attributes(10), Offset: 3},
				{ID: "e", Attributes: attributes(10), Offset: 4},
			},
			Shown:    5,
			First:    "a",
			Last:     "e",
			Services: []string{"api"},
			Omitted:  2,
		},
		// a resource counts once, and the one that does not fit takes its
		// spans along but not the ones after them.
		"Large resources": {
			Resources: []processor.TraceResource{
				{Service: "small"},
				{Service: "one", Attributes: attributes(18)},
				{Service: "two", Attributes: attributes(18)},
				{Service: "three", Attributes: attributes(18)},
			},
			Spans: []processor.Span{
				{ID: "a"},
				{ID: "b", ResourceIndex: 1, Offset: 1},
				{ID: "c", ResourceIndex: 1, Offset: 2},
				{ID: "d", ResourceIndex: 2, Offset: 3},
				{ID: "e", ResourceIndex: 3, Offset: 4},
				{ID: "f", ResourceIndex: 3, Offset: 5},
				{ID: "g", Offset: 6},
			},
			Shown:    5,
			First:    "a",
			Last:     "g",
			Services: []string{"small", "one", "two"},
		},
		// measuring the resource again for every span would take seconds.
		"Many spans of a resource that does not fit": {
			Resources: []processor.TraceResource{{Service: "api", Attributes: attributes(400)}},
			Spans:     make([]processor.Span, 50_000),
			Services:  []string{},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := newRawTrace(&processor.Trace{
				ID:        "ab",
				Start:     start,
				Partial:   true,
				Resources: c.Resources,
				Spans:     c.Spans,
			})
			require.NoError(t, err)

			assert.Equal(t, processor.TraceID("ab"), res.ID)
			assert.Equal(t, start, res.Start)
			assert.True(t, res.Partial)
			assert.Equal(t, len(c.Spans), res.TotalSpans)
			require.Len(t, res.Spans, c.Shown)

			services := make([]string, 0, len(res.Resources))

			for _, r := range res.Resources {
				services = append(services, r.Service)
			}

			assert.Equal(t, c.Services, services)

			omitted := 0

			for _, s := range res.Spans {
				i := slices.IndexFunc(c.Spans, func(o processor.Span) bool { return o.ID == s.ID })
				assert.Equal(t, c.Resources[c.Spans[i].ResourceIndex].Service, res.Resources[s.Resource].Service)

				if s.DetailsOmitted {
					omitted++
				}
			}

			assert.Equal(t, c.Omitted, omitted)

			if c.Shown > 0 {
				assert.Equal(t, c.First, res.Spans[0].ID)
				assert.Equal(t, c.Last, res.Spans[c.Shown-1].ID)
			}

			data, err := json.Marshal(res)
			require.NoError(t, err)
			assert.LessOrEqual(t, len(data), _maxRawTraceSize)
		})
	}
}

func Test_rankSpans(t *testing.T) {
	t.Parallel()

	ids := func(spans []processor.Span) []string {
		out := make([]string, 0, len(spans))

		for _, s := range spans {
			out = append(out, s.ID)
		}

		return out
	}

	assert.Equal(t, []string{"root", "failed", "long", "long too", "short"}, ids(rankSpans([]processor.Span{
		{ID: "short", ParentID: "root", Duration: 1},
		{ID: "long", ParentID: "root", Duration: 3},
		{ID: "failed", ParentID: "root", Duration: 2, Status: processor.SpanStatusError},
		{ID: "root", Status: processor.SpanStatusError},
		{ID: "long too", ParentID: "root", Duration: 3},
	})))

	// only half of what is shown goes to failed spans. The others compete
	// on their length.
	spans := slices.Repeat([]processor.Span{{ID: "failed", ParentID: "root", Status: processor.SpanStatusError}}, _maxRawSpans/2+2)
	spans[0] = processor.Span{ID: "long", ParentID: "root", Duration: 1}

	assert.Equal(t, _maxRawSpans/2, slices.Index(ids(rankSpans(spans)), "long"))
}

func Test_newRawSpan(t *testing.T) {
	t.Parallel()

	attrs := []processor.TraceAttribute{{Name: "code", Value: "500", Type: processor.TraceValueTypeInt}}
	want := map[string]any{"code": json.RawMessage("500")}

	assert.Equal(t, rawSpan{
		ID:            "a",
		ParentID:      "b",
		Resource:      2,
		Name:          "GET /",
		Kind:          processor.SpanKindServer,
		Status:        processor.SpanStatusError,
		StatusMessage: strings.Repeat("x", _maxRawTraceText) + "…",
		OffsetMs:      2,
		DurationMs:    0.5,
		Attributes:    want,
		Events:        []rawSpanEvent{{Name: "exception", OffsetMs: 2.5, Attributes: want}},
		Links:         []rawSpanLink{{TraceID: "cd", SpanID: "e", Attributes: want}},
	}, newRawSpan(processor.Span{
		ID:            "a",
		ParentID:      "b",
		ResourceIndex: 3,
		Name:          "GET /",
		Kind:          processor.SpanKindServer,
		Status:        processor.SpanStatusError,
		StatusMessage: strings.Repeat("x", _maxRawTraceText+1),
		Offset:        2 * time.Millisecond,
		Duration:      500 * time.Microsecond,
		Attributes:    attrs,
		Events:        []processor.SpanEvent{{Name: "exception", Offset: 2500 * time.Microsecond, Attributes: attrs}},
		Links:         []processor.SpanLink{{TraceID: "cd", SpanID: "e", Attributes: attrs}},
	}, 2))
}

func Test_rawSpan_withoutDetails(t *testing.T) {
	t.Parallel()

	assert.Equal(t, rawSpan{ID: "a", StatusMessage: "failed", DetailsOmitted: true}, rawSpan{
		ID:            "a",
		StatusMessage: "failed",
		Attributes:    map[string]any{"code": "500"},
		Events:        []rawSpanEvent{{Name: "exception"}},
		Links:         []rawSpanLink{{SpanID: "e"}},
	}.withoutDetails())
}

func Test_rawAttributes(t *testing.T) {
	t.Parallel()

	assert.Equal(t, map[string]any{"user": "ada", "code": json.RawMessage("500")}, rawAttributes([]processor.TraceAttribute{
		{Name: "user", Value: "ada", Type: processor.TraceValueTypeString},
		{Name: "code", Value: "500", Type: processor.TraceValueTypeInt},
	}))
}

func Test_rawValue(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Type   processor.TraceValueType
		Value  string
		Result any
	}{
		"Text that looks like a number": {
			Type:   processor.TraceValueTypeString,
			Value:  "4005",
			Result: "4005",
		},
		"Long text": {
			Type:   processor.TraceValueTypeString,
			Value:  strings.Repeat("x", 2*_maxRawTraceText),
			Result: strings.Repeat("x", _maxRawTraceText) + "…",
		},
		"Whole number": {
			Type:   processor.TraceValueTypeInt,
			Value:  "9223372036854775807",
			Result: json.RawMessage("9223372036854775807"),
		},
		"Number": {
			Type:   processor.TraceValueTypeFloat,
			Value:  "1.5e+300",
			Result: json.RawMessage("1.5e+300"),
		},
		"Not a number": {
			Type:   processor.TraceValueTypeFloat,
			Value:  "NaN",
			Result: "NaN",
		},
		"Boolean": {
			Type:   processor.TraceValueTypeBool,
			Value:  "true",
			Result: json.RawMessage("true"),
		},
		"List": {
			Type:   processor.TraceValueTypeJSON,
			Value:  `["a"]`,
			Result: `["a"]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, rawValue(processor.TraceAttribute{Type: c.Type, Value: c.Value}))
		})
	}
}

func Test_milliseconds(t *testing.T) {
	t.Parallel()

	assert.InDelta(t, 1500.25, milliseconds(1500*time.Millisecond+250*time.Microsecond), 0)
}

func Test_jsonSize(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Value  any
		Result int
		Err    error
	}{
		"Value that does not encode": {Value: func() {}, Err: assert.AnError},
		"Successful size":            {Value: map[string]int{"a": 1}, Result: len(`{"a":1},`)},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := jsonSize(c.Value)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}
