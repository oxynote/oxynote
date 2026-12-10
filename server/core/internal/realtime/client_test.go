package realtime

import (
	"io"
	"net/http"
	"testing"

	"github.com/jarcoal/httpmock"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_NewClient(t *testing.T) {
	t.Parallel()

	httpClient := &http.Client{}

	c := NewClient(httpClient, "http://realtime.test")
	require.NotNil(t, c)
	assert.Equal(t, httpClient, c.httpClient)
	assert.Equal(t, "http://realtime.test", c.baseURL)
}

func Test_Client_ResetConnections(t *testing.T) {
	t.Parallel()

	documentID := xid.New()

	cc := map[string]struct {
		BaseURL     string
		DocumentIDs []xid.ID
		UserIDs     []string
		Resp        httpmock.Responder
		Body        string
		Err         error
	}{
		"Invalid base url": {
			BaseURL: "://",
			Err:     assert.AnError,
		},
		"Error returned by http.Client.Do": {
			BaseURL: "http://realtime.test",
			Resp:    httpmock.NewErrorResponder(assert.AnError),
			Err:     assert.AnError,
		},
		"Unexpected status": {
			BaseURL: "http://realtime.test",
			Resp:    httpmock.NewStringResponder(http.StatusInternalServerError, ""),
			Err:     assert.AnError,
		},
		"Successful reset": {
			BaseURL:     "http://realtime.test",
			DocumentIDs: []xid.ID{documentID},
			UserIDs:     []string{"user-1"},
			Resp:        httpmock.NewStringResponder(http.StatusNoContent, ""),
			Body:        `{"documentIds":["` + documentID.String() + `"],"userIds":["user-1"]}`,
		},
		"Successful reset of documents only": {
			// a nil list goes out as null, and the realtime service
			// reads null as empty.
			BaseURL:     "http://realtime.test",
			DocumentIDs: []xid.ID{documentID},
			Resp:        httpmock.NewStringResponder(http.StatusNoContent, ""),
			Body:        `{"documentIds":["` + documentID.String() + `"],"userIds":null}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, mt := testutil.MockHTTP()

			var (
				body        string
				contentType string
			)

			if c.Resp != nil {
				mt.RegisterResponder(
					http.MethodPost,
					"http://realtime.test/api/internal/connections/reset",
					func(req *http.Request) (*http.Response, error) {
						b, err := io.ReadAll(req.Body)
						require.NoError(t, err)

						body = string(b)
						contentType = req.Header.Get("Content-Type")

						return c.Resp(req)
					},
				)
			}

			err := NewClient(client, c.BaseURL).ResetConnections(t.Context(), c.DocumentIDs, c.UserIDs)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.JSONEq(t, c.Body, body)
			assert.Equal(t, "application/json", contentType)
		})
	}
}
