// Package demologs generates the demo logs and writes them to the stores of
// the demo data sources.
package demologs

import (
	"fmt"
	"math/rand"
	"net/http"
	"slices"
	"time"

	"github.com/oxynote/oxynote/datagen/internal/mockmetrics"
)

const (
	// ServiceAPI writes its message as JSON.
	ServiceAPI = "api"

	// LevelError is the level of a log whose request or job failed.
	LevelError = "error"

	// _tick is the period whose logs are generated together.
	_tick = time.Minute

	// _maxTickLogs defines the most logs a single tick holds.
	_maxTickLogs = 4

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
var _services = []string{
	ServiceAPI,
	_serviceWorker,
	_serviceGateway,
}

// _paths lists the request paths of the api and gateway logs.
var _paths = []string{"/api/orders", "/api/users", "/api/invoices", "/health"}

// _jobs lists the job names of the worker logs.
var _jobs = []string{"send_email", "sync_invoices", "resize_image", "rebuild_index"}

// _envs lists the environments, weighted towards prod.
var _envs = []string{"prod", "prod", "prod", "prod", "staging"}

// _statuses lists the HTTP statuses of each severity that has its own.
var _statuses = map[string][]int{
	LevelError: {
		http.StatusInternalServerError,
		http.StatusServiceUnavailable,
	},
	"warn": {
		http.StatusNotFound,
		http.StatusTooManyRequests,
	},
}

// _okStatuses lists the HTTP statuses of every other severity.
var _okStatuses = []int{http.StatusOK, http.StatusCreated}

// Log is one generated log. Its JSON is what the log stores keep.
type Log struct {
	// Time specifies when the log was written.
	Time time.Time `json:"@timestamp"`

	// Message specifies the log line.
	Message string `json:"message"`

	// Service specifies the service that wrote the log.
	Service string `json:"service"`

	// Env specifies the environment of the service.
	Env string `json:"env"`

	// Host specifies the machine that wrote the log.
	Host string `json:"host"`

	// Level specifies the severity of the log.
	Level string `json:"level"`

	// TraceID specifies the trace of the request or the job, 16 hex digits.
	// The gateway writes none.
	TraceID string `json:"-"`

	// Operation specifies the traced request or job.
	Operation string `json:"-"`

	// Status specifies the HTTP status of the traced request, 0 for a job.
	Status int `json:"-"`

	// Duration specifies how long the traced request or job took. It ended
	// when the log was written.
	Duration time.Duration `json:"-"`
}

// Between returns the logs written in the period, oldest first. to is not
// part of it. The same period always holds the same logs, so stores that
// are filled separately agree on every trace ID.
func Between(from, to time.Time) []Log {
	var logs []Log

	for t := from.Truncate(_tick); t.Before(to); t = t.Add(_tick) {
		for _, l := range newTick(t) {
			if !l.Time.Before(from) && l.Time.Before(to) {
				logs = append(logs, l)
			}
		}
	}

	return logs
}

// newTick generates the logs of the tick that starts at t, oldest first.
func newTick(t time.Time) []Log {
	r := mockmetrics.NewRand(t.Unix())
	logs := make([]Log, 1+r.Intn(_maxTickLogs))

	for i := range logs {
		logs[i] = newLog(r, t.Add(time.Duration(r.Int63n(int64(_tick)))))
	}

	slices.SortFunc(logs, func(a, b Log) int {
		return a.Time.Compare(b.Time)
	})

	return logs
}

// newLog generates one log written at t. The message takes the format of
// the service, so the demo holds JSON, logfmt and plain lines.
func newLog(r *rand.Rand, t time.Time) Log {
	var (
		service  = _services[r.Intn(len(_services))]
		level    = newLevel(r)
		path     = _paths[r.Intn(len(_paths))]
		status   = newStatus(r, level)
		duration = _minDurationMs + r.Intn(_durationSpreadMs)
		traceID  = fmt.Sprintf("%016x", r.Uint64())
	)

	l := Log{
		Time:    t.UTC(),
		Service: service,
		Env:     _envs[r.Intn(len(_envs))],
		Host:    fmt.Sprintf("%s-%d", service, 1+r.Intn(_hostCount)),
		Level:   level,
	}

	switch service {
	case ServiceAPI:
		l.TraceID = traceID
		l.Operation = http.MethodGet + " " + path
		l.Status = status
		l.Duration = time.Duration(duration) * time.Millisecond
		l.Message = fmt.Sprintf(
			`{"level":%q,"msg":"request handled","method":"GET","path":%q,"status":%d,"duration_ms":%d,"trace_id":%q}`,
			level,
			path,
			status,
			duration,
			traceID,
		)
	case _serviceWorker:
		l.TraceID = traceID
		l.Operation = _jobs[r.Intn(len(_jobs))]
		l.Duration = time.Duration(duration) * time.Millisecond
		l.Message = fmt.Sprintf(
			`level=%s msg="job finished" job=%s attempt=%d duration_ms=%d trace_id=%s`,
			level,
			l.Operation,
			1+r.Intn(_maxAttempts),
			duration,
			traceID,
		)
	default:
		l.Message = fmt.Sprintf(
			`10.0.%d.%d "GET %s HTTP/1.1" %d %d`,
			r.Intn(_subnetCount),
			1+r.Intn(_subnetHosts),
			path,
			status,
			_minBytes+r.Intn(_bytesSpread),
		)
	}

	return l
}

// newLevel samples a severity, most logs being info.
func newLevel(r *rand.Rand) string {
	switch v := r.Float64(); {
	case v < _errorShare:
		return LevelError
	case v < _warnShare:
		return "warn"
	case v < _debugShare:
		return "debug"
	default:
		return "info"
	}
}

// newStatus picks an HTTP status that fits the severity.
func newStatus(r *rand.Rand, level string) int {
	statuses, ok := _statuses[level]
	if !ok {
		statuses = _okStatuses
	}

	return statuses[r.Intn(len(statuses))]
}
