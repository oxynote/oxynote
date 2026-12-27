package demologs

import (
	"cmp"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_NewClient(t *testing.T) {
	t.Parallel()

	client := &http.Client{}

	c := NewClient(client, "http://store:9200/")
	require.NotNil(t, c)

	assert.Same(t, client, c.http)
	assert.Equal(t, "http://store:9200", c.url)
}

func Test_Client_Get(t *testing.T) {
	t.Parallel()

	client, mt := testutil.MockHTTP()
	mt.RegisterResponder(http.MethodGet, "http://store/path", func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})

	res, err := NewClient(client, "http://store").Get(t.Context(), "/path")
	require.NoError(t, err)
	assert.Equal(t, "ok", string(res))
}

func Test_Client_Send(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		URL    string
		Status int
		Body   io.Reader
		DoErr  error
		Result string
		Err    error
	}{
		"Error returned by http.NewRequestWithContext": {
			URL: "http://bad host",
			Err: assert.AnError,
		},
		"Error returned by http.Client.Do": {
			DoErr: assert.AnError,
			Err:   assert.AnError,
		},
		"Error returned by io.ReadAll": {
			Status: http.StatusOK,
			Body:   iotest.ErrReader(assert.AnError),
			Err:    assert.AnError,
		},
		"Not found": {
			Status: http.StatusNotFound,
			Body:   strings.NewReader("x"),
			Err:    ErrNotFound,
		},
		"Unexpected status": {
			Status: http.StatusBadGateway,
			Body:   strings.NewReader("x"),
			Err:    assert.AnError,
		},
		"OK": {
			Status: http.StatusOK,
			Body:   strings.NewReader("ok"),
			Result: "ok",
		},
		"Created": {
			Status: http.StatusCreated,
			Body:   strings.NewReader("ok"),
			Result: "ok",
		},
		"No content": {
			Status: http.StatusNoContent,
			Body:   strings.NewReader(""),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, mt := testutil.MockHTTP()
			mt.RegisterResponder(http.MethodPost, "http://store/path", func(r *http.Request) (*http.Response, error) {
				if c.DoErr != nil {
					return nil, c.DoErr
				}

				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				assert.Equal(t, "body", string(body))
				assert.Equal(t, "text/plain", r.Header.Get("Content-Type"))

				return &http.Response{StatusCode: c.Status, Body: io.NopCloser(c.Body)}, nil
			})

			res, err := NewClient(client, cmp.Or(c.URL, "http://store")).Send(t.Context(), http.MethodPost, "/path", "text/plain", strings.NewReader("body"))
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, string(res))
		})
	}
}
