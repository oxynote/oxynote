package osdemo

import (
	"cmp"
	"io"
	"net/http"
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

	assert.Equal(t, &Store{client: demologs.NewClient(client, "http://opensearch:9200")}, NewStore(client, "http://opensearch:9200"))
}

func Test_Store_IsEmpty(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		CountStatus  int
		CountBody    string
		CreateStatus int
		Created      bool
		Result       bool
		Err          error
	}{
		"Error returned by Client.Get": {
			CountStatus: http.StatusBadRequest,
			Err:         assert.AnError,
		},
		"Error returned by the index creation": {
			CountStatus:  http.StatusNotFound,
			CreateStatus: http.StatusBadRequest,
			Created:      true,
			Err:          assert.AnError,
		},
		"Error returned by json.Unmarshal": {
			CountBody: "x",
			Err:       assert.AnError,
		},
		"Missing index": {
			CountStatus: http.StatusNotFound,
			Created:     true,
			Result:      true,
		},
		"Empty index": {
			CountBody: `{"count":0}`,
			Result:    true,
		},
		"Populated index": {
			CountBody: `{"count":5}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			created := false

			client, mt := testutil.MockHTTP()
			mt.RegisterResponder(http.MethodGet, "http://opensearch"+_countPath, func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: cmp.Or(c.CountStatus, http.StatusOK),
					Body:       io.NopCloser(strings.NewReader(c.CountBody)),
				}, nil
			})
			mt.RegisterResponder(http.MethodPut, "http://opensearch"+_indexPath, func(r *http.Request) (*http.Response, error) {
				created = true

				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				assert.JSONEq(t, _mapping, string(body))
				assert.Equal(t, []string{_jsonContentType}, r.Header["Content-Type"])

				return &http.Response{StatusCode: cmp.Or(c.CreateStatus, http.StatusOK), Body: http.NoBody}, nil
			})

			res, err := NewStore(client, "http://opensearch").IsEmpty(t.Context())
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, res)
			assert.Equal(t, c.Created, created)
		})
	}
}

func Test_Store_Ingest(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Status int
		Body   string
		Err    error
	}{
		"Error returned by Client.Send": {
			Status: http.StatusBadRequest,
			Err:    assert.AnError,
		},
		"Error returned by json.Unmarshal": {
			Status: http.StatusOK,
			Body:   "x",
			Err:    assert.AnError,
		},
		"Failed logs": {
			Status: http.StatusOK,
			Body:   `{"errors":true}`,
			Err:    assert.AnError,
		},
		"Successful ingest": {
			Status: http.StatusOK,
			Body:   `{"errors":false}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, mt := testutil.MockHTTP()
			mt.RegisterResponder(http.MethodPost, "http://opensearch"+_bulkPath, func(r *http.Request) (*http.Response, error) {
				assert.Equal(t, _bulkContentType, r.Header.Get("Content-Type"))

				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)

				lines := strings.Split(strings.TrimSpace(string(body)), "\n")
				require.Len(t, lines, 4)
				assert.Equal(t, string(_bulkAction), lines[0]+"\n")
				assert.JSONEq(t, `{"@timestamp":"2026-01-01T00:00:00.000000001Z","message":"<a>","service":"api","env":"prod","host":"api-1","level":"error"}`, lines[1])
				assert.Contains(t, lines[1], `"<a>"`)
				assert.Equal(t, string(_bulkAction), lines[2]+"\n")

				return &http.Response{StatusCode: c.Status, Body: io.NopCloser(strings.NewReader(c.Body))}, nil
			})

			err := NewStore(client, "http://opensearch").Ingest(t.Context(), []demologs.Log{
				{
					Time:    time.Date(2026, 1, 1, 0, 0, 0, 1, time.UTC),
					Message: "<a>",
					Service: "api",
					Env:     "prod",
					Host:    "api-1",
					Level:   "error",
				},
				{Message: "b"},
			})
			testutil.AssertEqualError(t, c.Err, err)
		})
	}
}
