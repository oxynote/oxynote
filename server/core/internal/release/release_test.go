package release

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"

	"github.com/blang/semver/v4"
	"github.com/guregu/null/v5"
	"github.com/jarcoal/httpmock"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

const (
	// _testURL is the release API the tests ask.
	_testURL = "https://oxynote.test"

	// _testEndpoint is the latest release endpoint of _testURL, asked by a
	// checker running 0.11.0.
	_testEndpoint = "https://oxynote.test/api/releases/latest?currentVersion=0.11.0"

	// _testNotesURL is the notes URL of the release the tests fetch.
	_testNotesURL = "https://oxynote.io/blog/oxynote-v0-12"
)

// _testOpts are the options of a checker running 0.11.0.
var _testOpts = Options{
	URL:     _testURL,
	Version: "0.11.0",
}

// stubMockHTTP returns a client whose transport answers the latest release
// endpoint with resp, but only a request that carries the headers it
// expects.
func stubMockHTTP(resp httpmock.Responder) (*http.Client, *httpmock.MockTransport) {
	client, mt := testutil.MockHTTP()

	mt.RegisterMatcherResponder(
		http.MethodGet,
		_testEndpoint,
		httpmock.HeaderIs("Accept", "application/json").
			And(httpmock.HeaderIs("User-Agent", "oxynote-core")),
		resp,
	)

	return client, mt
}

func Test_Options_IsEnabled(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Opts   Options
		Result bool
	}{
		"Empty URL": {
			Opts: Options{Version: "0.11.0"},
		},
		"Development build": {
			Opts: Options{URL: _testURL, Version: "dev"},
		},
		"URL and release version": {
			Opts:   _testOpts,
			Result: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Opts.IsEnabled())
		})
	}
}

func Test_NewChecker(t *testing.T) {
	t.Parallel()

	client := &http.Client{}

	c := NewChecker(slog.New(slog.DiscardHandler), client, _testOpts)
	require.NotNil(t, c)
	assert.NotNil(t, c.log)
	assert.Same(t, client, c.client)
	assert.False(t, c.latest.Valid)
	assert.Equal(t, _testOpts, c.opts)
}

func Test_Checker_Start(t *testing.T) {
	t.Parallel()

	client, mt := stubMockHTTP(httpmock.NewStringResponder(http.StatusServiceUnavailable, ""))

	// the context is cancelled up front, so Start runs its first check and
	// returns instead of waiting for the next one.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	NewChecker(slog.New(slog.DiscardHandler), client, _testOpts).Start(ctx)

	assert.Equal(t, 1, mt.GetTotalCallCount())
}

func Test_Checker_Latest(t *testing.T) {
	t.Parallel()

	rel := Release{
		Version:         semver.MustParse("0.12.0"),
		NotesURL:        _testNotesURL,
		UpdateAvailable: true,
	}

	cc := map[string]struct {
		Latest null.Value[Release]
		Result null.Value[Release]
	}{
		"No release known": {},
		"Release known": {
			Latest: null.ValueFrom(rel),
			Result: null.ValueFrom(rel),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			ch := &Checker{latest: c.Latest}

			assert.Equal(t, c.Result, ch.Latest())
		})
	}
}

func Test_Checker_check(t *testing.T) {
	t.Parallel()

	prev := Release{
		Version:  semver.MustParse("0.11.0"),
		NotesURL: "https://oxynote.io/blog/oxynote-v0-11",
	}

	cc := map[string]struct {
		Latest null.Value[Release]
		Resp   httpmock.Responder
		Result null.Value[Release]
		Log    string
	}{
		"Error returned by fetch without a previous release": {
			Resp: httpmock.NewStringResponder(http.StatusServiceUnavailable, ""),
			Log:  `level=WARN msg="cannot check the latest release" error="latest release endpoint returned status 503"`,
		},
		"Error returned by fetch keeps the previous release": {
			Latest: null.ValueFrom(prev),
			Resp:   httpmock.NewErrorResponder(assert.AnError),
			Result: null.ValueFrom(prev),
			Log:    `level=WARN msg="cannot check the latest release"`,
		},
		"Successful check replaces the previous release": {
			Latest: null.ValueFrom(prev),
			Resp: httpmock.NewStringResponder(
				http.StatusOK,
				`{"version":"0.12.0","notesUrl":"`+_testNotesURL+`","updateAvailable":true}`,
			),
			Result: null.ValueFrom(Release{
				Version:         semver.MustParse("0.12.0"),
				NotesURL:        _testNotesURL,
				UpdateAvailable: true,
			}),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, _ := stubMockHTTP(c.Resp)

			var buf bytes.Buffer

			ch := &Checker{
				log:    slog.New(slog.NewTextHandler(&buf, nil)),
				client: client,
				latest: c.Latest,
				opts:   _testOpts,
			}

			ch.check(context.Background())

			assert.Equal(t, c.Result, ch.Latest())

			if c.Log == "" {
				assert.Empty(t, buf.String())
				return
			}

			assert.Contains(t, buf.String(), c.Log)
		})
	}
}

func Test_Checker_fetch(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		URL    string
		Resp   httpmock.Responder
		Calls  int
		Result Release
		Err    error
	}{
		"Invalid release API URL": {
			URL:  "://oxynote.test",
			Resp: httpmock.NewStringResponder(http.StatusOK, ""),
			Err:  assert.AnError,
		},
		"Error returned by http.Client.Do": {
			Resp:  httpmock.NewErrorResponder(assert.AnError),
			Calls: 1,
			Err:   assert.AnError,
		},
		"Unexpected status code": {
			Resp:  httpmock.NewStringResponder(http.StatusBadRequest, ""),
			Calls: 1,
			Err:   errors.New("latest release endpoint returned status 400"),
		},
		"Malformed JSON": {
			Resp:  httpmock.NewStringResponder(http.StatusOK, `{"version":`),
			Calls: 1,
			Err:   assert.AnError,
		},
		"Invalid version": {
			Resp:  httpmock.NewStringResponder(http.StatusOK, `{"version":"nightly","notesUrl":"`+_testNotesURL+`"}`),
			Calls: 1,
			Err:   assert.AnError,
		},
		"Notes URL that is not a web page": {
			Resp:  httpmock.NewStringResponder(http.StatusOK, `{"version":"0.12.0","notesUrl":"javascript:alert(1)"}`),
			Calls: 1,
			Err:   errors.New("release notes URL is not a web URL"),
		},
		"Missing notes URL": {
			Resp:  httpmock.NewStringResponder(http.StatusOK, `{"version":"0.12.0"}`),
			Calls: 1,
			Err:   errors.New("release notes URL is not a web URL"),
		},
		"Successful fetch": {
			Resp: httpmock.NewStringResponder(
				http.StatusOK,
				`{"version":"0.12.0","notesUrl":"`+_testNotesURL+`","updateAvailable":true}`,
			),
			Calls: 1,
			Result: Release{
				Version:         semver.MustParse("0.12.0"),
				NotesURL:        _testNotesURL,
				UpdateAvailable: true,
			},
		},
		"Successful fetch with a trailing slash in the URL": {
			URL: _testURL + "/",
			Resp: httpmock.NewStringResponder(
				http.StatusOK,
				`{"version":"0.11.0","notesUrl":"`+_testNotesURL+`","updateAvailable":false}`,
			),
			Calls: 1,
			Result: Release{
				Version:  semver.MustParse("0.11.0"),
				NotesURL: _testNotesURL,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			opts := _testOpts
			if c.URL != "" {
				opts.URL = c.URL
			}

			client, mt := stubMockHTTP(c.Resp)
			ch := &Checker{
				log:    slog.New(slog.DiscardHandler),
				client: client,
				opts:   opts,
			}

			res, err := ch.fetch(context.Background())
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Calls, mt.GetTotalCallCount())

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_IsReleaseVersion(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Version string
		Result  bool
	}{
		"Release":           {Version: "0.11.0", Result: true},
		"Development build": {Version: "dev"},
		"Empty":             {Version: ""},
		"Leading v":         {Version: "v0.11.0"},
		"Pre-release":       {Version: "0.12.0-rc.1"},
		"Build metadata":    {Version: "0.11.0+abc"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, IsReleaseVersion(c.Version))
		})
	}
}
