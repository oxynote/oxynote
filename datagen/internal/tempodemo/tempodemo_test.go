package tempodemo

import (
	"cmp"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oxynote/oxynote/datagen/internal/demologs"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_NewStore(t *testing.T) {
	t.Parallel()

	client := &http.Client{}

	assert.Equal(t, &Store{
		queries: demologs.NewClient(client, "http://tempo:3200"),
		otlp:    demologs.NewClient(client, "http://tempo:4318"),
	}, NewStore(client, "http://tempo:3200", "http://tempo:4318"))
}

func Test_Store_IsEmpty(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		ReadyStatus  int
		SearchStatus int
		SearchBody   string
		Result       bool
		Err          error
	}{
		"Tempo that still starts": {
			ReadyStatus: http.StatusServiceUnavailable,
			Err:         assert.AnError,
		},
		"Error returned by the search": {
			SearchStatus: http.StatusBadRequest,
			Err:          assert.AnError,
		},
		"Error returned by json.Unmarshal": {
			SearchBody: "x",
			Err:        assert.AnError,
		},
		"Empty store": {
			SearchBody: `{"traces":[]}`,
			Result:     true,
		},
		"Populated store": {
			SearchBody: `{"traces":[{"traceID":"ab"}]}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, mt := testutil.MockHTTP()
			mt.RegisterResponder(http.MethodGet, "http://tempo"+_readyPath, func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: cmp.Or(c.ReadyStatus, http.StatusOK), Body: http.NoBody}, nil
			})
			mt.RegisterResponder(http.MethodGet, "http://tempo"+_searchPath, func(r *http.Request) (*http.Response, error) {
				assert.Equal(t, http.StatusOK, cmp.Or(c.ReadyStatus, http.StatusOK))
				assert.Equal(t, "{}", r.FormValue("q"))
				assert.Equal(t, "1", r.FormValue("limit"))

				start, err := strconv.ParseInt(r.FormValue("start"), 10, 64)
				require.NoError(t, err)

				end, err := strconv.ParseInt(r.FormValue("end"), 10, 64)
				require.NoError(t, err)

				assert.WithinDuration(t, time.Now(), time.Unix(end, 0), time.Minute)
				assert.Equal(t, int64(_searchWindow.Seconds()), end-start)

				return &http.Response{
					StatusCode: cmp.Or(c.SearchStatus, http.StatusOK),
					Body:       io.NopCloser(strings.NewReader(c.SearchBody)),
				}, nil
			})

			res, err := NewStore(client, "http://tempo", "http://otlp").IsEmpty(t.Context())
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Store_Ingest(t *testing.T) {
	t.Parallel()

	request := demologs.Log{
		Time:      time.Unix(1000, 0),
		Service:   demologs.ServiceAPI,
		Env:       "prod",
		Host:      "api-1",
		Level:     demologs.LevelError,
		TraceID:   "00000000000000ab",
		Operation: "GET /health",
		Status:    503,
		Duration:  100 * time.Millisecond,
	}

	cc := map[string]struct {
		Status int
		Logs   []demologs.Log
		Result string
		Err    error
	}{
		"Error returned by Client.Send": {
			Status: http.StatusBadRequest,
			Result: `{"resourceSpans": []}`,
			Err:    assert.AnError,
		},
		"Logs without a trace": {
			Status: http.StatusOK,
			Logs:   []demologs.Log{{}},
			Result: `{"resourceSpans": []}`,
		},
		"Only the logs with a trace": {
			Status: http.StatusOK,
			Logs:   []demologs.Log{{}, request},
			Result: `{"resourceSpans": [{
				"resource": {"attributes": [
					{"key": "service.name", "value": {"stringValue": "api"}},
					{"key": "deployment.environment.name", "value": {"stringValue": "prod"}},
					{"key": "host.name", "value": {"stringValue": "api-1"}}
				]},
				"scopeSpans": [{"spans": [
					{
						"traceId": "000000000000000000000000000000ab",
						"spanId": "0000000000000001",
						"name": "GET /health",
						"kind": 2,
						"startTimeUnixNano": "999900000000",
						"endTimeUnixNano": "1000000000000",
						"attributes": [
							{"key": "http.request.method", "value": {"stringValue": "GET"}},
							{"key": "url.path", "value": {"stringValue": "/health"}},
							{"key": "http.response.status_code", "value": {"intValue": "503"}}
						],
						"status": {"code": 2, "message": "GET /health failed"}
					},
					{
						"traceId": "000000000000000000000000000000ab",
						"spanId": "0000000000000002",
						"parentSpanId": "0000000000000001",
						"name": "check session",
						"kind": 1,
						"startTimeUnixNano": "999900000000",
						"endTimeUnixNano": "999920000000",
						"status": {}
					},
					{
						"traceId": "000000000000000000000000000000ab",
						"spanId": "0000000000000003",
						"parentSpanId": "0000000000000001",
						"name": "SELECT",
						"kind": 3,
						"startTimeUnixNano": "999920000000",
						"endTimeUnixNano": "1000000000000",
						"attributes": [
							{"key": "db.system.name", "value": {"stringValue": "postgresql"}},
							{"key": "db.operation.name", "value": {"stringValue": "SELECT"}}
						],
						"status": {"code": 2, "message": "GET /health failed"}
					}
				]}]
			}]}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, mt := testutil.MockHTTP()
			mt.RegisterResponder(http.MethodPost, "http://otlp"+_ingestPath, func(r *http.Request) (*http.Response, error) {
				assert.Equal(t, []string{"application/json"}, r.Header["Content-Type"])

				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				assert.JSONEq(t, c.Result, string(body))

				return &http.Response{StatusCode: c.Status, Body: http.NoBody}, nil
			})

			err := NewStore(client, "http://tempo", "http://otlp").Ingest(t.Context(), c.Logs)
			testutil.AssertEqualError(t, c.Err, err)
		})
	}
}
