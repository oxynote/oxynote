package tempodemo

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/oxynote/oxynote/datagen/internal/demologs"
)

// The span kinds of OTLP.
const (
	_kindInternal = 1
	_kindServer   = 2
	_kindClient   = 3
	_kindConsumer = 5
)

// _statusError is the status code OTLP gives a failed span.
const _statusError = 2

// _firstStepShare is how much of the work the first step takes. The second
// one takes the rest.
const _firstStepShare = 0.2

// _requestSteps are the steps of a request.
var _requestSteps = [2]step{
	{
		name: "check session",
		kind: _kindInternal,
	},
	{
		name: "SELECT",
		kind: _kindClient,
		attributes: []attribute{
			stringAttribute("db.system.name", "postgresql"),
			stringAttribute("db.operation.name", "SELECT"),
		},
	},
}

// _jobSteps are the steps of a job.
var _jobSteps = [2]step{
	{
		name: "load input",
		kind: _kindClient,
	},
	{
		name: "run",
		kind: _kindInternal,
	},
}

// step is a part of the work a trace shows.
type step struct {
	// name is the operation of the step.
	name string

	// kind is the span kind of the step.
	kind int

	// attributes are the details of the step.
	attributes []attribute
}

// exportRequest is an OTLP request that writes spans.
type exportRequest struct {
	// ResourceSpans specifies the spans, grouped by resource.
	ResourceSpans []resourceSpans `json:"resourceSpans"`
}

// resourceSpans holds the spans of one resource.
type resourceSpans struct {
	// Resource specifies what produced the spans.
	Resource resource `json:"resource"`

	// ScopeSpans specifies the spans, grouped by library.
	ScopeSpans []scopeSpans `json:"scopeSpans"`
}

// resource is what produced the spans.
type resource struct {
	// Attributes specifies the details of the resource.
	Attributes []attribute `json:"attributes"`
}

// scopeSpans holds the spans of one library.
type scopeSpans struct {
	// Spans specifies the spans.
	Spans []span `json:"spans"`
}

// span is one operation of a trace.
type span struct {
	// TraceID specifies the trace, 32 hex digits.
	TraceID string `json:"traceId"`

	// SpanID specifies the span, 16 hex digits.
	SpanID string `json:"spanId"`

	// ParentSpanID specifies the span above, empty for the root.
	ParentSpanID string `json:"parentSpanId,omitempty"`

	// Name specifies the operation.
	Name string `json:"name"`

	// Kind specifies the side of a call, one of the _kind constants.
	Kind int `json:"kind"`

	// Start specifies the start in Unix nanoseconds, as text.
	Start string `json:"startTimeUnixNano"`

	// End specifies the end in Unix nanoseconds, as text.
	End string `json:"endTimeUnixNano"`

	// Attributes specifies the details of the span.
	Attributes []attribute `json:"attributes,omitempty"`

	// Status specifies how the span ended.
	Status status `json:"status"`
}

// status tells how a span ended. The zero value is unset, which is how OTLP
// marks a span without a failure.
type status struct {
	// Code specifies the outcome, _statusError for a failure.
	Code int `json:"code,omitempty"`

	// Message specifies what went wrong.
	Message string `json:"message,omitempty"`
}

// attribute is one detail of a resource or a span.
type attribute struct {
	// Key specifies the name.
	Key string `json:"key"`

	// Value specifies the value.
	Value value `json:"value"`
}

// value is the value of an attribute, in the field of its type.
type value struct {
	// String specifies a text.
	String string `json:"stringValue,omitempty"`

	// Int specifies a whole number, as text.
	Int string `json:"intValue,omitempty"`
}

// stringAttribute returns an attribute that holds text.
func stringAttribute(key, v string) attribute {
	return attribute{
		Key: key,
		Value: value{
			String: v,
		},
	}
}

// intAttribute returns an attribute that holds a whole number.
func intAttribute(key string, v int) attribute {
	return attribute{
		Key: key,
		Value: value{
			Int: strconv.Itoa(v),
		},
	}
}

// newTrace returns the trace of the request or the job the log is about. The
// log is written as it ends, and says whether it failed.
func newTrace(l demologs.Log) resourceSpans {
	root := step{
		name: l.Operation,
		kind: _kindConsumer,
	}
	steps := _jobSteps

	if l.Service == demologs.ServiceAPI {
		root.kind = _kindServer
		root.attributes = []attribute{
			stringAttribute("http.request.method", http.MethodGet),
			stringAttribute("url.path", strings.TrimPrefix(l.Operation, http.MethodGet+" ")),
			intAttribute("http.response.status_code", l.Status),
		}
		steps = _requestSteps
	}

	start := l.Time.Add(-l.Duration)
	next := start.Add(time.Duration(_firstStepShare * float64(l.Duration)))

	spans := []span{
		newSpan(l.TraceID, root, start, l.Time),
		newSpan(l.TraceID, steps[0], start, next),
		newSpan(l.TraceID, steps[1], next, l.Time),
	}

	for i := range spans {
		spans[i].SpanID = fmt.Sprintf("%016x", i+1)

		if i > 0 {
			spans[i].ParentSpanID = spans[0].SpanID
		}
	}

	if l.Level == demologs.LevelError {
		failed := status{
			Code:    _statusError,
			Message: l.Operation + " failed",
		}
		spans[0].Status = failed
		spans[len(spans)-1].Status = failed
	}

	return resourceSpans{
		Resource: resource{
			Attributes: []attribute{
				stringAttribute("service.name", l.Service),
				stringAttribute("deployment.environment.name", l.Env),
				stringAttribute("host.name", l.Host),
			},
		},
		ScopeSpans: []scopeSpans{{
			Spans: spans,
		}},
	}
}

// newSpan returns the span of a step, without the IDs that place it in the
// trace.
func newSpan(traceID string, st step, start, end time.Time) span {
	return span{
		// OTLP takes 32 digits. Tempo also finds the trace by the 16 of the
		// log.
		TraceID:    fmt.Sprintf("%032s", traceID),
		Name:       st.name,
		Kind:       st.kind,
		Start:      strconv.FormatInt(start.UnixNano(), 10),
		End:        strconv.FormatInt(end.UnixNano(), 10),
		Attributes: st.attributes,
	}
}
