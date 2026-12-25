package datasource

import (
	"bytes"
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	datasourceCore "github.com/oxynote/oxynote/server/core/internal/datasource"
	datasourceMock "github.com/oxynote/oxynote/server/core/internal/datasource/_mock"
	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// _testTracesQuery is the trace query the traces targets carry;
	// stubVariables resolves its variable to up.
	_testTracesQuery = `{ name = "$metric" }`

	// _testTraceID is the ID of the trace the client answers with.
	_testTraceID = "0af7651916cd43dd8448eb211c80319c"
)

// _testTracesTarget is a traces request carrying a query and a window.
var _testTracesTarget = "http://test.com/?" + url.Values{
	"q":    {_testTracesQuery},
	"from": {"2024-01-01T00:00:00Z"},
	"to":   {"2024-01-02T00:00:00Z"},
}.Encode()

// stubTraceClients returns the clients a runner hands out, whose trace
// client answers every read with a fixed result, or with err when it is
// set.
func stubTraceClients(err error) *clientMocks {
	start := time.Date(2024, 1, 1, 12, 58, 14, 670388731, time.UTC)

	return &clientMocks{traces: &datasourceMock.Traces{
		TraceFunc: func(_ context.Context, id processor.TraceID) (*processor.Trace, error) {
			if err != nil {
				return nil, err
			}

			return &processor.Trace{
				ID:        id,
				Start:     start,
				Resources: []processor.TraceResource{{Service: "api", Attributes: []processor.TraceAttribute{}}},
				Spans: []processor.Span{{
					ID:       "00f067aa0ba902b7",
					Name:     "GET /",
					Kind:     processor.SpanKindServer,
					Status:   processor.SpanStatusError,
					Duration: 1500,
					Attributes: []processor.TraceAttribute{
						{Name: "http.response.status_code", Value: "500", Type: processor.TraceValueTypeInt},
					},
					Events: []processor.SpanEvent{{Name: "retry", Offset: 7, Attributes: []processor.TraceAttribute{}}},
					Links:  []processor.SpanLink{{TraceID: id, SpanID: "a", Attributes: []processor.TraceAttribute{}}},
				}},
			}, nil
		},
		SearchTracesFunc: func(context.Context, string, processor.TimeRange) (*processor.TracesResult, error) {
			if err != nil {
				return nil, err
			}

			return &processor.TracesResult{Traces: []processor.TraceSummary{{
				ID:       _testTraceID,
				Service:  "api",
				Name:     "GET /",
				Start:    start,
				Duration: time.Millisecond,
			}}}, nil
		},
		TraceFieldsFunc: func(context.Context, string, processor.TimeRange) (*processor.TraceFieldsResult, error) {
			if err != nil {
				return nil, err
			}

			return &processor.TraceFieldsResult{Fields: []string{"span.http.route", "status"}}, nil
		},
		TraceFieldValuesFunc: func(context.Context, string, string, processor.TimeRange) (*processor.TraceFieldValuesResult, error) {
			if err != nil {
				return nil, err
			}

			return &processor.TraceFieldValuesResult{Values: []string{`"/"`}}, nil
		},
	}}
}

// commonTracesCases returns the cases every traces handler shares, each
// failing before the request reaches the trace client. params are the URL
// parameters the handler needs next to the data source's ID.
func commonTracesCases(target string, params map[string]string) map[string]readCase {
	refused := stubTraceClients(nil)
	refused.err = processor.ErrUnreachable

	return map[string]readCase{
		"Not authenticated": {
			OmitSession: true,
			Target:      target,
			Params:      params,
			Checks: checks(
				hasResp(http.StatusUnauthorized, `{"code":"account.not_authenticated","message":"not authenticated"}`),
				wasDBFetchDataSourceCalled(0),
				wasRunnersRunnerCalled(0),
				wasExecutorTracesCalled(0),
			),
		},
		"Missing data source id": {
			OmitID: true,
			Target: target,
			Params: params,
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasDBFetchDataSourceCalled(0),
				wasRunnersRunnerCalled(0),
				wasExecutorTracesCalled(0),
			),
		},
		"Error returned by db.FetchDataSource": {
			DB:     stubDB(nil, assert.AnError),
			Target: target,
			Params: params,
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasDBFetchDataSourceCalled(1),
				wasVariableManagerFetchTreeCalled(0),
				wasRunnersRunnerCalled(0),
				wasExecutorTracesCalled(0),
			),
		},
		"Error returned by VariableManager.FetchTree": {
			DB:        stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Variables: stubVariables(assert.AnError),
			Target:    target,
			Params:    params,
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasVariableManagerFetchTreeCalled(1),
				wasRunnersRunnerCalled(0),
				wasExecutorTracesCalled(0),
			),
		},
		"Error returned by Runner.Traces": {
			DB:        stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Clients:   refused,
			Variables: stubVariables(nil),
			Target:    target,
			Params:    params,
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"data_source.unreachable","message":"The data source is unreachable."}`),
				wasRunnersRunnerCalled(1),
				wasExecutorTracesCalled(1),
			),
		},
	}
}

// invalidWindowCase is the case of a request whose window does not parse.
func invalidWindowCase(params map[string]string) readCase {
	return readCase{
		DB:     stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
		Target: "http://test.com/?q=x&from=yesterday",
		Params: params,
		Checks: checks(
			hasResp(http.StatusBadRequest, `{"code":"from.invalid","message":"from parameter must be a valid RFC3339 timestamp"}`),
			wasExecutorTracesCalled(0),
		),
	}
}

func Test_Handler_FetchDataSourceTraces(t *testing.T) {
	t.Parallel()

	wasTracesSearchTracesCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, exec *runnerMock, _ *VariableManagerMock, _ *httptest.ResponseRecorder, _ *bytes.Buffer) {
			ff := exec.traces.SearchTracesCalls()
			require.Len(t, ff, count)

			for _, f := range ff {
				assert.Equal(t, `{ name = "up" }`, f.Q)
				assert.Equal(t, _testParsedTimeRange, f.Tr)
			}
		}
	}

	cc := map[string]readCase{
		"Missing query": {
			DB:     stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Target: "http://test.com/?from=2024-01-01T00:00:00Z&to=2024-01-02T00:00:00Z",
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"query.required","message":"Query parameter is required."}`),
				wasExecutorTracesCalled(0),
			),
		},
		"Invalid window": invalidWindowCase(nil),
		"Error returned by Traces.SearchTraces": {
			DB:        stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Clients:   stubTraceClients(processor.NewInvalidQueryError("parse error at line 1")),
			Variables: stubVariables(nil),
			Target:    _testTracesTarget,
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"query.error","message":"parse error at line 1"}`),
				wasTracesSearchTracesCalled(1),
			),
		},
		"Successful search": {
			DB:        stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Clients:   stubTraceClients(nil),
			Variables: stubVariables(nil),
			Target:    _testTracesTarget,
			Checks: checks(
				hasResp(http.StatusOK, `{
					"traces": [{
						"id": "0af7651916cd43dd8448eb211c80319c",
						"service": "api",
						"name": "GET /",
						"start": "2024-01-01T12:58:14.670388731Z",
						"duration": 1000000
					}],
					"hasMore": false
				}`),
				wasDBFetchDataSourceCalled(1),
				wasExecutorTracesCalled(1),
				wasTracesSearchTracesCalled(1),
			),
		},
	}

	maps.Copy(cc, commonTracesCases(_testTracesTarget, nil))
	runReadCases(t, cc, (*Handler).FetchDataSourceTraces)
}

func Test_Handler_FetchDataSourceTrace(t *testing.T) {
	t.Parallel()

	wasTracesTraceCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, exec *runnerMock, _ *VariableManagerMock, _ *httptest.ResponseRecorder, _ *bytes.Buffer) {
			ff := exec.traces.TraceCalls()
			require.Len(t, ff, count)

			for _, f := range ff {
				assert.Equal(t, processor.TraceID(_testTraceID), f.ID)
			}
		}
	}

	// a variable whose value starts with a digit. chi hands the $ over as it
	// stands in an encoded path.
	params := map[string]string{"traceId": "%24metric"}
	target := "http://test.com/%24metric?var-metric=0AF7651916CD43DD8448EB211C80319C"

	cc := map[string]readCase{
		"Missing trace id": {
			Target: target,
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasExecutorTracesCalled(0),
			),
		},
		"Invalid trace id": {
			DB:        stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Variables: stubVariables(nil),
			Target:    "http://test.com/%24metric",
			Params:    params,
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"trace_id.invalid","message":"`+processor.ErrInvalidTraceID.Error()+`"}`),
				wasDBFetchDataSourceCalled(1),
				wasExecutorTracesCalled(0),
			),
		},
		"Error returned by Traces.Trace": {
			DB:      stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Clients: stubTraceClients(processor.ErrTraceNotFound),
			Target:  "http://test.com/",
			Params:  map[string]string{"traceId": _testTraceID},
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"trace.not_found","message":"`+processor.ErrTraceNotFound.Error()+`"}`),
				wasVariableManagerFetchTreeCalled(0),
				wasTracesTraceCalled(1),
			),
		},
		"Successful trace": {
			DB:        stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Clients:   stubTraceClients(nil),
			Variables: stubVariables(nil),
			Target:    target,
			Params:    params,
			Checks: checks(
				hasResp(http.StatusOK, `{
					"id": "0af7651916cd43dd8448eb211c80319c",
					"start": "2024-01-01T12:58:14.670388731Z",
					"partial": false,
					"resources": [{"service": "api", "attributes": []}],
					"spans": [{
						"id": "00f067aa0ba902b7",
						"parentId": "",
						"resourceIndex": 0,
						"name": "GET /",
						"kind": "server",
						"status": "error",
						"statusMessage": "",
						"offset": 0,
						"duration": 1500,
						"attributes": [{"name": "http.response.status_code", "value": "500", "type": "int"}],
						"events": [{"name": "retry", "offset": 7, "attributes": []}],
						"links": [{"traceId": "0af7651916cd43dd8448eb211c80319c", "spanId": "a", "attributes": []}]
					}]
				}`),
				wasDBFetchDataSourceCalled(1),
				wasExecutorTracesCalled(1),
				wasTracesTraceCalled(1),
			),
		},
	}

	maps.Copy(cc, commonTracesCases(target, params))
	runReadCases(t, cc, (*Handler).FetchDataSourceTrace)
}

func Test_Handler_FetchDataSourceTraceFields(t *testing.T) {
	t.Parallel()

	wasTracesTraceFieldsCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, exec *runnerMock, _ *VariableManagerMock, _ *httptest.ResponseRecorder, _ *bytes.Buffer) {
			ff := exec.traces.TraceFieldsCalls()
			require.Len(t, ff, count)

			for _, f := range ff {
				assert.Equal(t, `{ name = "up" }`, f.Q)
				assert.Equal(t, _testParsedTimeRange, f.Tr)
			}
		}
	}

	cc := map[string]readCase{
		"Invalid window": invalidWindowCase(nil),
		"Error returned by Traces.TraceFields": {
			DB:        stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Clients:   stubTraceClients(assert.AnError),
			Variables: stubVariables(nil),
			Target:    _testTracesTarget,
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasTracesTraceFieldsCalled(1),
			),
		},
		"Successful fields": {
			DB:        stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Clients:   stubTraceClients(nil),
			Variables: stubVariables(nil),
			Target:    _testTracesTarget,
			Checks: checks(
				hasResp(http.StatusOK, `{"fields":["span.http.route","status"]}`),
				wasDBFetchDataSourceCalled(1),
				wasExecutorTracesCalled(1),
				wasTracesTraceFieldsCalled(1),
			),
		},
	}

	maps.Copy(cc, commonTracesCases(_testTracesTarget, nil))
	runReadCases(t, cc, (*Handler).FetchDataSourceTraceFields)
}

func Test_Handler_FetchDataSourceTraceFieldValues(t *testing.T) {
	t.Parallel()

	wasTracesTraceFieldValuesCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, exec *runnerMock, _ *VariableManagerMock, _ *httptest.ResponseRecorder, _ *bytes.Buffer) {
			ff := exec.traces.TraceFieldValuesCalls()
			require.Len(t, ff, count)

			for _, f := range ff {
				assert.Equal(t, `span."a/b c"`, f.Field)
				assert.Equal(t, `{ name = "up" }`, f.Q)
				assert.Equal(t, _testParsedTimeRange, f.Tr)
			}
		}
	}

	// chi hands the field over as it stands in an encoded path.
	params := map[string]string{"field": "span.%22a%2Fb%20c%22"}
	target := strings.Replace(_testTracesTarget, "/?", "/span.%22a%2Fb%20c%22/values?", 1)

	cc := map[string]readCase{
		"Missing field": {
			Target: target,
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasDBFetchDataSourceCalled(0),
			),
		},
		"Invalid window": invalidWindowCase(params),
		"Error returned by Traces.TraceFieldValues": {
			DB:        stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Clients:   stubTraceClients(assert.AnError),
			Variables: stubVariables(nil),
			Target:    target,
			Params:    params,
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasTracesTraceFieldValuesCalled(1),
			),
		},
		"Successful values": {
			DB:        stubDB(stubDataSource(datasourceCore.TypeTempo), nil),
			Clients:   stubTraceClients(nil),
			Variables: stubVariables(nil),
			Target:    target,
			Params:    params,
			Checks: checks(
				hasResp(http.StatusOK, `{"values":["\"/\""]}`),
				wasDBFetchDataSourceCalled(1),
				wasExecutorTracesCalled(1),
				wasTracesTraceFieldValuesCalled(1),
			),
		},
	}

	maps.Copy(cc, commonTracesCases(target, params))
	runReadCases(t, cc, (*Handler).FetchDataSourceTraceFieldValues)
}
