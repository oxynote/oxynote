// Package release asks the release API for the latest Oxynote release and
// whether the running version is older.
package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/blang/semver/v4"
	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
)

const (
	// _latestPath is the path of the latest release endpoint, relative to
	// the release API URL.
	_latestPath = "/api/releases/latest"

	// _userAgent identifies core to the servers it asks.
	_userAgent = "oxynote-core"

	// _requestTimeout bounds one outbound request.
	_requestTimeout = 10 * time.Second

	// _checkInterval specifies how often the latest release is checked.
	_checkInterval = 3 * time.Hour
)

// Release describes a published Oxynote release.
type Release struct {
	// Version specifies the version of the release.
	Version semver.Version `json:"version"`

	// NotesURL specifies where the notes of the release are published.
	NotesURL string `json:"notesUrl"`

	// UpdateAvailable indicates whether the release is newer than the
	// running version.
	UpdateAvailable bool `json:"updateAvailable"`
}

// Options configures a Checker.
type Options struct {
	// URL specifies the base URL of the release API, such as
	// https://oxynote.io. Empty turns the check off.
	URL string

	// Version specifies the running version. Every check sends it, so the
	// API can tell whether a newer release is out. A version that is not
	// a release turns the check off.
	Version string
}

// IsEnabled reports whether the latest release is checked.
func (o Options) IsEnabled() bool {
	return o.URL != "" && IsReleaseVersion(o.Version)
}

// Checker keeps the latest release, checked periodically.
type Checker struct {
	log    *slog.Logger
	client *http.Client

	mu     sync.RWMutex
	latest null.Value[Release]

	opts Options
}

// NewChecker creates a fresh instance of Checker.
func NewChecker(log *slog.Logger, client *http.Client, opts Options) *Checker {
	return &Checker{
		log:    log.With("component", "release-checker"),
		client: client,
		opts:   opts,
	}
}

// Start checks the latest release at once and then every _checkInterval
// until ctx is cancelled. It blocks, so the caller owns the goroutine it
// runs on.
func (c *Checker) Start(ctx context.Context) {
	c.log.Info("starting")
	defer c.log.Info("stopped")

	timeutil.NewPeriodicExec(
		_checkInterval,
		0,
		c.check,
		logutil.RecoveryValue(c.log, logutil.NewRecoveryPlan("recovered from a panic while checking the latest release")),
		true,
	).Start(ctx)
}

// Latest returns the latest release, null while none is known.
func (c *Checker) Latest() null.Value[Release] {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.latest
}

// check fetches the latest release and keeps it. A failed check keeps the
// release found before.
func (c *Checker) check(ctx context.Context) {
	rel, err := c.fetch(ctx)
	if err != nil {
		// an install without internet access never reaches the release
		// API, so a failure is expected and nothing a human must act on.
		c.log.Warn("cannot check the latest release", slog.String("error", err.Error()))

		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.latest = null.ValueFrom(rel)
}

// fetch asks the release API for the latest release.
func (c *Checker) fetch(ctx context.Context) (Release, error) {
	endpoint, err := url.JoinPath(c.opts.URL, _latestPath)
	if err != nil {
		return Release{}, fmt.Errorf("building the release API URL: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, _requestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(
		reqCtx,
		http.MethodGet,
		endpoint+"?"+url.Values{"currentVersion": {c.opts.Version}}.Encode(),
		http.NoBody,
	)
	if err != nil {
		// NOCOV: the method is a constant and the URL was parsed above.
		return Release{}, fmt.Errorf("creating the request: %w", err)
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", _userAgent)

	resp, err := c.client.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("requesting the latest release: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // error provides no meaningful info

	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("latest release endpoint returned status %d", resp.StatusCode)
	}

	var rel Release

	if err = json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return Release{}, fmt.Errorf("decoding the latest release: %w", err)
	}

	// the notes URL becomes a link in the app, so anything but a web page
	// is refused.
	notesURL, err := url.Parse(rel.NotesURL)
	if err != nil || (notesURL.Scheme != "https" && notesURL.Scheme != "http") {
		return Release{}, errors.New("release notes URL is not a web URL")
	}

	return rel, nil
}

// IsReleaseVersion reports whether version names a published release,
// such as 0.11.0.
func IsReleaseVersion(version string) bool {
	v, err := semver.Parse(version)

	return err == nil && len(v.Pre) == 0 && len(v.Build) == 0
}
