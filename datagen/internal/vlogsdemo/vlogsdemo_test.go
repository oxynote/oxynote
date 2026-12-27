package vlogsdemo

import (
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

	assert.Equal(t, &Store{client: demologs.NewClient(client, "http://victorialogs:9428")}, NewStore(client, "http://victorialogs:9428"))
}

func Test_Store_IsEmpty(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Status int
		Body   string
		Result bool
		Err    error
	}{
		"Error returned by Client.Send": {
			Status: http.StatusBadRequest,
			Err:    assert.AnError,
		},
		"Empty store": {
			Status: http.StatusOK,
			Body:   "\n",
			Result: true,
		},
		"Populated store": {
			Status: http.StatusOK,
			Body:   `{"_msg":"x"}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, mt := testutil.MockHTTP()
			mt.RegisterResponder(http.MethodPost, "http://victorialogs"+_queryPath, func(r *http.Request) (*http.Response, error) {
				assert.Equal(t, _queryContentType, r.Header.Get("Content-Type"))
				assert.Equal(t, "*", r.FormValue("query"))
				assert.Equal(t, "1", r.FormValue("limit"))

				return &http.Response{StatusCode: c.Status, Body: io.NopCloser(strings.NewReader(c.Body))}, nil
			})

			res, err := NewStore(client, "http://victorialogs").IsEmpty(t.Context())
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Store_Ingest(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Status int
		Err    error
	}{
		"Error returned by Client.Send": {
			Status: http.StatusBadRequest,
			Err:    assert.AnError,
		},
		"Successful ingest": {
			Status: http.StatusNoContent,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, mt := testutil.MockHTTP()
			mt.RegisterResponder(http.MethodPost, "http://victorialogs"+_ingestPath, func(r *http.Request) (*http.Response, error) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)

				lines := strings.Split(strings.TrimSpace(string(body)), "\n")
				require.Len(t, lines, 2)
				assert.JSONEq(t, `{"@timestamp":"2026-01-01T00:00:00.000000001Z","message":"<a>","service":"api","env":"prod","host":"api-1","level":"error"}`, lines[0])
				assert.Contains(t, lines[0], `"<a>"`)

				return &http.Response{StatusCode: c.Status, Body: http.NoBody}, nil
			})

			err := NewStore(client, "http://victorialogs").Ingest(t.Context(), []demologs.Log{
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
