package tempodemo

import (
	"testing"
	"time"

	"github.com/oxynote/oxynote/datagen/internal/demologs"
	"github.com/stretchr/testify/assert"
)

func Test_stringAttribute(t *testing.T) {
	t.Parallel()

	assert.Equal(t, attribute{Key: "a", Value: value{String: "b"}}, stringAttribute("a", "b"))
}

func Test_intAttribute(t *testing.T) {
	t.Parallel()

	assert.Equal(t, attribute{Key: "a", Value: value{Int: "500"}}, intAttribute("a", 500))
}

func Test_newTrace(t *testing.T) {
	t.Parallel()

	const (
		traceID = "000000000000000000000000000000ab"
		start   = "999900000000"
		next    = "999920000000"
		end     = "1000000000000"
	)

	// the log is written after 100 ms of work.
	log := demologs.Log{
		Time:      time.Unix(1000, 0),
		Env:       "prod",
		TraceID:   "00000000000000ab",
		Duration:  100 * time.Millisecond,
		Operation: "send_email",
	}

	resourceOf := func(service string) resource {
		return resource{Attributes: []attribute{
			stringAttribute("service.name", service),
			stringAttribute("deployment.environment.name", "prod"),
			stringAttribute("host.name", service+"-1"),
		}}
	}

	cc := map[string]struct {
		Service   string
		Level     string
		Operation string
		Status    int
		Spans     []span
	}{
		"Failed request": {
			Service:   demologs.ServiceAPI,
			Level:     demologs.LevelError,
			Operation: "GET /api/users",
			Status:    503,
			Spans: []span{
				{
					TraceID: traceID,
					SpanID:  "0000000000000001",
					Name:    "GET /api/users",
					Kind:    _kindServer,
					Start:   start,
					End:     end,
					Attributes: []attribute{
						stringAttribute("http.request.method", "GET"),
						stringAttribute("url.path", "/api/users"),
						intAttribute("http.response.status_code", 503),
					},
					Status: status{Code: _statusError, Message: "GET /api/users failed"},
				},
				{
					TraceID:      traceID,
					SpanID:       "0000000000000002",
					ParentSpanID: "0000000000000001",
					Name:         "check session",
					Kind:         _kindInternal,
					Start:        start,
					End:          next,
				},
				{
					TraceID:      traceID,
					SpanID:       "0000000000000003",
					ParentSpanID: "0000000000000001",
					Name:         "SELECT",
					Kind:         _kindClient,
					Start:        next,
					End:          end,
					Attributes:   _requestSteps[1].attributes,
					Status:       status{Code: _statusError, Message: "GET /api/users failed"},
				},
			},
		},
		"Failed job": {
			Service:   "worker",
			Level:     demologs.LevelError,
			Operation: "send_email",
			Spans: []span{
				{
					TraceID: traceID,
					SpanID:  "0000000000000001",
					Name:    "send_email",
					Kind:    _kindConsumer,
					Start:   start,
					End:     end,
					Status:  status{Code: _statusError, Message: "send_email failed"},
				},
				{
					TraceID:      traceID,
					SpanID:       "0000000000000002",
					ParentSpanID: "0000000000000001",
					Name:         "load input",
					Kind:         _kindClient,
					Start:        start,
					End:          next,
				},
				{
					TraceID:      traceID,
					SpanID:       "0000000000000003",
					ParentSpanID: "0000000000000001",
					Name:         "run",
					Kind:         _kindInternal,
					Start:        next,
					End:          end,
					Status:       status{Code: _statusError, Message: "send_email failed"},
				},
			},
		},
		"Successful job": {
			Service:   "worker",
			Level:     "warn",
			Operation: "send_email",
			Spans: []span{
				{
					TraceID: traceID,
					SpanID:  "0000000000000001",
					Name:    "send_email",
					Kind:    _kindConsumer,
					Start:   start,
					End:     end,
				},
				{
					TraceID:      traceID,
					SpanID:       "0000000000000002",
					ParentSpanID: "0000000000000001",
					Name:         "load input",
					Kind:         _kindClient,
					Start:        start,
					End:          next,
				},
				{
					TraceID:      traceID,
					SpanID:       "0000000000000003",
					ParentSpanID: "0000000000000001",
					Name:         "run",
					Kind:         _kindInternal,
					Start:        next,
					End:          end,
				},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			l := log
			l.Service = c.Service
			l.Host = c.Service + "-1"
			l.Level = c.Level
			l.Operation = c.Operation
			l.Status = c.Status

			assert.Equal(t, resourceSpans{
				Resource:   resourceOf(c.Service),
				ScopeSpans: []scopeSpans{{Spans: c.Spans}},
			}, newTrace(l))
		})
	}
}

func Test_newSpan(t *testing.T) {
	t.Parallel()

	attrs := []attribute{stringAttribute("a", "b")}

	assert.Equal(t, span{
		TraceID:    "0000000000000000123456789abcdef0",
		Name:       "run",
		Kind:       _kindInternal,
		Start:      "1000000000",
		End:        "2000000001",
		Attributes: attrs,
	}, newSpan("123456789abcdef0", step{name: "run", kind: _kindInternal, attributes: attrs}, time.Unix(1, 0), time.Unix(2, 1)))
}
