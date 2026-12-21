// Package demo serves a self-contained Prometheus, Loki and Tempo data
// source: its metrics, log lines and traces are synthesized on demand from
// a fixed seed instead of being read from a running server, so a fresh
// install shows populated charts, logs and traces with nothing else
// deployed.
package demo

import (
	"net/http"

	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

const (
	// Scheme prefixes every URL this package answers for.
	Scheme = "demo://"

	// URL is the only demo data source that exists.
	URL = Scheme + "engineering"
)

// ErrUnknownSource is returned when a demo URL names a source that does
// not exist.
var ErrUnknownSource = errutil.New(
	http.StatusBadRequest,
	"data_source.unknown_demo_source",
	"Unknown demo data source. The only demo data source is %q.",
	URL,
)
