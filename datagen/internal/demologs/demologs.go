// Package demologs generates the demo logs that the log stores are filled
// with.
package demologs

import (
	"fmt"
	"math/rand"
	"net/http"
	"time"
)

const (
	// MaxTickLogs defines the most logs a single tick holds.
	MaxTickLogs = 4

	// _serviceAPI writes its message as JSON.
	_serviceAPI = "api"

	// _serviceWorker writes its message as logfmt.
	_serviceWorker = "worker"

	// _serviceGateway writes its message as a plain access log.
	_serviceGateway = "gateway"

	// _errorShare, _warnShare and _debugShare are cumulative shares of the
	// logs. The rest are info.
	_errorShare = 0.06
	_warnShare  = 0.18
	_debugShare = 0.25

	// _hostCount defines how many hosts each service runs on.
	_hostCount = 3

	// _maxAttempts defines the most attempts a worker job reports.
	_maxAttempts = 3

	// _minDurationMs and _durationSpreadMs shape how long a request or a
	// job takes.
	_minDurationMs    = 5
	_durationSpreadMs = 400

	// _subnetCount and _subnetHosts shape the client addresses.
	_subnetCount = 4
	_subnetHosts = 254

	// _minBytes and _bytesSpread shape the size of a gateway response.
	_minBytes    = 200
	_bytesSpread = 4000
)

// _services lists the services that write logs.
var _services = []string{_serviceAPI, _serviceWorker, _serviceGateway}

// _paths lists the request paths of the api and gateway logs.
var _paths = []string{"/api/orders", "/api/users", "/api/invoices", "/health"}

// _jobs lists the job names of the worker logs.
var _jobs = []string{"send_email", "sync_invoices", "resize_image", "rebuild_index"}

// _envs lists the environments, weighted towards prod.
var _envs = []string{"prod", "prod", "prod", "prod", "staging"}

// _statuses lists the HTTP statuses of each severity that has its own.
var _statuses = map[string][]int{
	"error": {http.StatusInternalServerError, http.StatusServiceUnavailable},
	"warn":  {http.StatusNotFound, http.StatusTooManyRequests},
}

// _okStatuses lists the HTTP statuses of every other severity.
var _okStatuses = []int{http.StatusOK, http.StatusCreated}

// Log is one generated log.
type Log struct {
	// Time specifies when the log was written.
	Time time.Time

	// Message specifies the log line.
	Message string

	// Service specifies the service that wrote the log.
	Service string

	// Env specifies the environment of the service.
	Env string

	// Host specifies the machine that wrote the log.
	Host string

	// Level specifies the severity of the log.
	Level string
}

// Generator generates demo logs.
type Generator struct {
	// r is the random source used for all log generation.
	r *rand.Rand
}

// NewGenerator creates a fresh instance of Generator.
func NewGenerator(r *rand.Rand) *Generator {
	return &Generator{r: r}
}

// NewTick generates the logs of one tick, spread over the span before t.
func (g *Generator) NewTick(t time.Time, span time.Duration) []Log {
	logs := make([]Log, 1+g.r.Intn(MaxTickLogs))

	for i := range logs {
		at := t.Add(-time.Duration(g.r.Int63n(int64(span))))
		logs[i] = g.newLog(at)
	}

	return logs
}

// newLog generates one log written at t.
func (g *Generator) newLog(t time.Time) Log {
	service := _services[g.r.Intn(len(_services))]
	level := g.newLevel()

	return Log{
		Time:    t.UTC(),
		Message: g.newMessage(service, level),
		Service: service,
		Env:     _envs[g.r.Intn(len(_envs))],
		Host:    fmt.Sprintf("%s-%d", service, 1+g.r.Intn(_hostCount)),
		Level:   level,
	}
}

// newLevel samples a severity, most logs being info.
func (g *Generator) newLevel() string {
	switch v := g.r.Float64(); {
	case v < _errorShare:
		return "error"
	case v < _warnShare:
		return "warn"
	case v < _debugShare:
		return "debug"
	default:
		return "info"
	}
}

// newMessage writes the log line in the format of the service, so the
// demo holds JSON, logfmt and plain lines.
func (g *Generator) newMessage(service, level string) string {
	var (
		path     = _paths[g.r.Intn(len(_paths))]
		job      = _jobs[g.r.Intn(len(_jobs))]
		status   = g.newStatus(level)
		duration = _minDurationMs + g.r.Intn(_durationSpreadMs)
		traceID  = fmt.Sprintf("%016x", g.r.Uint64())
	)

	switch service {
	case _serviceAPI:
		return fmt.Sprintf(
			`{"level":%q,"msg":"request handled","method":"GET","path":%q,"status":%d,"duration_ms":%d,"trace_id":%q}`,
			level,
			path,
			status,
			duration,
			traceID,
		)
	case _serviceWorker:
		return fmt.Sprintf(
			`level=%s msg="job finished" job=%s attempt=%d duration_ms=%d trace_id=%s`,
			level,
			job,
			1+g.r.Intn(_maxAttempts),
			duration,
			traceID,
		)
	default:
		return fmt.Sprintf(
			`10.0.%d.%d "GET %s HTTP/1.1" %d %d`,
			g.r.Intn(_subnetCount),
			1+g.r.Intn(_subnetHosts),
			path,
			status,
			_minBytes+g.r.Intn(_bytesSpread),
		)
	}
}

// newStatus picks an HTTP status that fits the severity.
func (g *Generator) newStatus(level string) int {
	statuses, ok := _statuses[level]
	if !ok {
		statuses = _okStatuses
	}

	return statuses[g.r.Intn(len(statuses))]
}
