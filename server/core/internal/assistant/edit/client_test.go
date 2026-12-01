package edit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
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

	hc := &http.Client{}

	cc := map[string]struct {
		HTTPClient *http.Client
		Result     *http.Client
	}{
		"Nil http client falls back to the default client": {
			Result: http.DefaultClient,
		},
		"Given http client is kept": {
			HTTPClient: hc,
			Result:     hc,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client := NewClient(c.HTTPClient, "http://test.com")
			require.NotNil(t, client)
			assert.Same(t, c.Result, client.httpClient)
			assert.Equal(t, "http://test.com", client.baseURL)
		})
	}
}

func Test_Client_Apply(t *testing.T) {
	t.Parallel()

	docID, branchID := xid.New(), xid.New()
	path := "/api/internal/documents/" + docID.String() + "/branches/" + branchID.String() + "/operations"

	type capture struct {
		path   string
		method string
		body   map[string]any
	}

	cc := map[string]struct {
		Ops            []Operation
		Actor          activity.Actor
		System         bool
		BaseURL        string
		CloseEarly     bool
		TruncateBody   bool
		StatusCode     int
		ResponseBody   string
		ExpectedErrors []OpError
		ExpectedPath   string
		// ExpectedActor is the actor the request body carries.
		ExpectedActor string
		Requests      int
		Err           error
	}{
		"Successful batch": {
			Ops: []Operation{
				Append(paragraph()),
				Delete("uid-1"),
			},
			Actor:          activity.UserActor("user-1"),
			ExpectedActor:  `{"kind":"user","userId":"user-1","clientId":null}`,
			StatusCode:     200,
			ResponseBody:   `{"errors": []}`,
			ExpectedErrors: []OpError{},
			ExpectedPath:   path,
			Requests:       1,
		},
		// the mark is what a protected branch accepts a persist on, so
		// it has to reach the wire rather than stay a caller's intent.
		"A system batch is marked as core's own": {
			Ops: []Operation{
				Append(paragraph()),
			},
			Actor:          activity.SystemActor(),
			ExpectedActor:  `{"kind":"system","userId":null,"clientId":null}`,
			System:         true,
			StatusCode:     200,
			ResponseBody:   `{"errors": []}`,
			ExpectedErrors: []OpError{},
			ExpectedPath:   path,
			Requests:       1,
		},
		"An agent batch names its user and client": {
			Ops: []Operation{
				Append(paragraph()),
			},
			Actor:          activity.MCPActor("user-1", "client-1"),
			ExpectedActor:  `{"kind":"mcp","userId":"user-1","clientId":"client-1"}`,
			StatusCode:     200,
			ResponseBody:   `{"errors": []}`,
			ExpectedErrors: []OpError{},
			ExpectedPath:   path,
			Requests:       1,
		},
		"Partial failure surfaces per-op errors": {
			Ops: []Operation{
				Delete("missing"),
				Append(paragraph()),
			},
			StatusCode:   200,
			ResponseBody: `{"errors": [{"index": 0, "message": "block_uid not found: missing"}]}`,
			ExpectedErrors: []OpError{
				{Index: 0, Message: "block_uid not found: missing"},
			},
			ExpectedPath: path,
			Requests:     1,
		},
		"HTTP error becomes a Go error": {
			Ops: []Operation{
				Delete("x"),
			},
			StatusCode:   500,
			ResponseBody: `{"error": "boom"}`,
			Requests:     1,
			Err:          assert.AnError,
		},
		"Empty ops returns empty result without HTTP call": {
			Ops:        nil,
			StatusCode: 0,
			Requests:   0,
		},
		"Invalid base URL fails before the request": {
			Ops:      []Operation{Delete("x")},
			BaseURL:  "://bad",
			Requests: 0,
			Err:      assert.AnError,
		},
		"Unencodable attrs fail at marshal time": {
			Ops: []Operation{
				UpdateAttrs("uid", map[string]any{"bad": make(chan int)}),
			},
			Requests: 0,
			Err:      assert.AnError,
		},
		"Transport failure becomes a Go error": {
			Ops:        []Operation{Delete("x")},
			CloseEarly: true,
			Requests:   0,
			Err:        assert.AnError,
		},
		"Unreadable error body still reports the status": {
			Ops:          []Operation{Delete("x")},
			StatusCode:   500,
			TruncateBody: true,
			Requests:     1,
			Err:          assert.AnError,
		},
		"Malformed success response fails decoding": {
			Ops:          []Operation{Delete("x")},
			StatusCode:   200,
			ResponseBody: `{not json`,
			Requests:     1,
			Err:          assert.AnError,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var (
				captured capture
				requests int
			)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				captured.path = r.URL.Path
				captured.method = r.Method

				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.NoError(t, json.Unmarshal(raw, &captured.body))

				// declare a longer body than is written so the
				// client's error-body read fails mid-stream
				if c.TruncateBody {
					w.Header().Set("Content-Length", "100")
				}

				w.WriteHeader(c.StatusCode)

				_, err = w.Write([]byte(c.ResponseBody))
				assert.NoError(t, err)
			}))
			t.Cleanup(srv.Close)

			baseURL := srv.URL
			if c.BaseURL != "" {
				baseURL = c.BaseURL
			}

			if c.CloseEarly {
				srv.Close()
			}

			client := NewClient(srv.Client(), baseURL)

			res, err := client.Apply(context.Background(), docID, branchID, c.Ops, c.Actor, c.System)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Requests, requests)

			if c.Err != nil {
				return
			}

			assert.Equal(t, c.ExpectedErrors, res.Errors)

			if len(c.Ops) > 0 {
				assert.Equal(t, http.MethodPost, captured.method)
				assert.Equal(t, c.ExpectedPath, captured.path)

				ops, ok := captured.body["operations"].([]any)
				require.True(t, ok, "request body should carry operations array")
				assert.Len(t, ops, len(c.Ops))
				assert.Equal(t, c.System, captured.body["system"])
				assert.NotContains(t, captured.body, "userId")
			}

			if c.ExpectedActor != "" {
				actor, err := json.Marshal(captured.body["actor"])
				require.NoError(t, err)
				assert.JSONEq(t, c.ExpectedActor, string(actor))
			}
		})
	}
}

func Test_Client_Flush(t *testing.T) {
	t.Parallel()

	docID, branchID := xid.New(), xid.New()
	path := "/api/internal/documents/" + docID.String() + "/branches/" + branchID.String() + "/flush"

	cc := map[string]struct {
		BaseURL      string
		CloseEarly   bool
		StatusCode   int
		Body         string
		TruncateBody bool
		Requests     int
		Err          error
	}{
		"Invalid base URL": {
			BaseURL:  "://bad",
			Requests: 0,
			Err:      assert.AnError,
		},
		"Transport error": {
			CloseEarly: true,
			Requests:   0,
			Err:        assert.AnError,
		},
		"Non-204 status surfaces the body": {
			StatusCode: http.StatusInternalServerError,
			Body:       `{"error":"pending changes could not be stored"}`,
			Requests:   1,
			Err:        assert.AnError,
		},
		"Unreadable error body": {
			StatusCode:   http.StatusInternalServerError,
			TruncateBody: true,
			Requests:     1,
			Err:          assert.AnError,
		},
		"Successful flush": {
			StatusCode: http.StatusNoContent,
			Requests:   1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var (
				gotPath, gotMethod string
				requests           int
			)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				gotPath, gotMethod = r.URL.Path, r.Method

				// declare a longer body than is written, so the client's
				// read of the error body fails.
				if c.TruncateBody {
					w.Header().Set("Content-Length", "100")
				}

				w.WriteHeader(c.StatusCode)
				_, err := w.Write([]byte(c.Body))
				assert.NoError(t, err)
			}))
			defer srv.Close()

			base := srv.URL
			if c.BaseURL != "" {
				base = c.BaseURL
			}

			if c.CloseEarly {
				srv.Close()
			}

			err := NewClient(srv.Client(), base).Flush(context.Background(), docID, branchID)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Requests, requests)

			if c.StatusCode == 0 {
				return
			}

			assert.Equal(t, path, gotPath)
			assert.Equal(t, http.MethodPost, gotMethod)

			if c.Body != "" {
				assert.Contains(t, err.Error(), c.Body)
			}
		})
	}
}

func Test_Client_CheckDocuments(t *testing.T) {
	t.Parallel()

	doc := document.RootBlock{
		Type:    document.BlockNodeDoc,
		Content: []document.Block{{Type: document.BlockNodeParagraph}},
	}

	cc := map[string]struct {
		BaseURL      string
		Docs         []document.RootBlock
		CloseEarly   bool
		StatusCode   int
		Body         string
		TruncateBody bool
		Requests     int
		Err          error
	}{
		"Unmarshalable document": {
			Docs: []document.RootBlock{{
				Type:    document.BlockNodeDoc,
				Content: []document.Block{{Attrs: document.Attributes{"x": func() {}}}},
			}},
			Requests: 0,
			Err:      assert.AnError,
		},
		"Invalid base URL": {
			BaseURL:  "://bad",
			Docs:     []document.RootBlock{doc},
			Requests: 0,
			Err:      assert.AnError,
		},
		"Transport error": {
			Docs:       []document.RootBlock{doc},
			CloseEarly: true,
			Requests:   0,
			Err:        assert.AnError,
		},
		"Non-200 status surfaces the body": {
			Docs:       []document.RootBlock{doc},
			StatusCode: http.StatusBadRequest,
			Body:       `{"error":"documents array is required"}`,
			Requests:   1,
			Err:        assert.AnError,
		},
		"Unreadable error body": {
			Docs:         []document.RootBlock{doc},
			StatusCode:   http.StatusInternalServerError,
			TruncateBody: true,
			Requests:     1,
			Err:          assert.AnError,
		},
		"Undecodable response": {
			Docs:       []document.RootBlock{doc},
			StatusCode: http.StatusOK,
			Body:       "not json",
			Requests:   1,
			Err:        assert.AnError,
		},
		"Document the schema refuses": {
			Docs:       []document.RootBlock{doc, doc},
			StatusCode: http.StatusOK,
			Body:       `{"errors":[{"index":1,"message":"Unknown node type: table"}]}`,
			Requests:   1,
			Err:        errors.New("document 1 does not fit the schema: Unknown node type: table"),
		},
		"Every document fits": {
			Docs:       []document.RootBlock{doc},
			StatusCode: http.StatusOK,
			Body:       `{"errors":[]}`,
			Requests:   1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var (
				gotPath, gotMethod string
				gotBody            []byte
				requests           int
			)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				gotPath, gotMethod = r.URL.Path, r.Method

				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)

				gotBody = body

				// declare a longer body than is written, so the client's
				// read of the error body fails.
				if c.TruncateBody {
					w.Header().Set("Content-Length", "100")
				}

				w.WriteHeader(c.StatusCode)
				_, err = w.Write([]byte(c.Body))
				assert.NoError(t, err)
			}))
			defer srv.Close()

			base := srv.URL
			if c.BaseURL != "" {
				base = c.BaseURL
			}

			if c.CloseEarly {
				srv.Close()
			}

			err := NewClient(srv.Client(), base).CheckDocuments(context.Background(), c.Docs)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Requests, requests)

			if requests == 0 {
				return
			}

			assert.Equal(t, "/api/internal/content/check", gotPath)
			assert.Equal(t, http.MethodPost, gotMethod)

			want, err := json.Marshal(map[string]any{"documents": c.Docs})
			require.NoError(t, err)
			assert.JSONEq(t, string(want), string(gotBody))
		})
	}
}

func Test_Client_post(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		BaseURL      string
		Body         []byte
		CloseEarly   bool
		StatusCode   int
		ResponseBody string
		TruncateBody bool
		ContentType  string
		Requests     int
		Err          error
	}{
		"Invalid base URL": {
			BaseURL:  "://bad",
			Requests: 0,
			Err:      assert.AnError,
		},
		"Transport error": {
			CloseEarly: true,
			Requests:   0,
			Err:        assert.AnError,
		},
		"Other status shows the response body": {
			StatusCode:   http.StatusBadRequest,
			ResponseBody: "bad request",
			Requests:     1,
			Err:          errors.New("node /api/x: status 400: bad request"),
		},
		"Unreadable error body": {
			StatusCode:   http.StatusInternalServerError,
			TruncateBody: true,
			Requests:     1,
			Err:          assert.AnError,
		},
		"JSON body": {
			Body:         []byte(`{"a":1}`),
			StatusCode:   http.StatusOK,
			ResponseBody: "ok",
			ContentType:  "application/json",
			Requests:     1,
		},
		"No body": {
			StatusCode:   http.StatusOK,
			ResponseBody: "ok",
			Requests:     1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var (
				gotPath, gotMethod, gotType string
				gotBody                     []byte
				requests                    int
			)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				gotPath, gotMethod, gotType = r.URL.Path, r.Method, r.Header.Get("Content-Type")

				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)

				gotBody = body

				// declare a longer body than is written, so the client's
				// read of the error body fails.
				if c.TruncateBody {
					w.Header().Set("Content-Length", "100")
				}

				w.WriteHeader(c.StatusCode)
				_, err = w.Write([]byte(c.ResponseBody))
				assert.NoError(t, err)
			}))
			defer srv.Close()

			base := srv.URL
			if c.BaseURL != "" {
				base = c.BaseURL
			}

			if c.CloseEarly {
				srv.Close()
			}

			resp, err := NewClient(srv.Client(), base).post(context.Background(), "/api/x", c.Body, http.StatusOK)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Requests, requests)

			if err != nil {
				return
			}

			defer resp.Body.Close() //nolint:errcheck // error provides no meaningful info

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			assert.Equal(t, c.ResponseBody, string(body))
			assert.Equal(t, "/api/x", gotPath)
			assert.Equal(t, http.MethodPost, gotMethod)
			assert.Equal(t, c.ContentType, gotType)
			assert.Equal(t, string(c.Body), string(gotBody))
		})
	}
}

func Test_branchPath(t *testing.T) {
	t.Parallel()

	docID, branchID := xid.New(), xid.New()

	assert.Equal(t,
		"/api/internal/documents/"+docID.String()+"/branches/"+branchID.String()+"/flush",
		branchPath(docID, branchID, "flush"),
	)
}
