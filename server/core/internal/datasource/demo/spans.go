package demo

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
)

// spanStep is one step of the work a demo service traces.
type spanStep struct {
	// name is the name of the step's span.
	name string

	// kind is the side of a call the step stands for.
	kind processor.SpanKind

	// usual is how long the step usually takes. The steps below it run one
	// after another inside it, so it must be longer than all of them
	// together.
	usual time.Duration

	// attributes are the details every span of the step carries.
	attributes []processor.TraceAttribute

	// steps are the steps below this one, in the order they run.
	steps []spanStep
}

// The root steps of the demo's traces. The last step of each has none
// below it, because it is the one that fails.
var (
	_deployRequestTrace = spanStep{
		name:       "POST /deploys",
		kind:       processor.SpanKindServer,
		usual:      90 * time.Millisecond,
		attributes: httpAttributes("POST"),
		steps: []spanStep{
			{
				name:  "check permissions",
				kind:  processor.SpanKindInternal,
				usual: 4 * time.Millisecond,
			},
			{
				name:       "SELECT environments",
				kind:       processor.SpanKindClient,
				usual:      12 * time.Millisecond,
				attributes: databaseAttributes("SELECT"),
			},
			{
				name:  "send deploy.requested",
				kind:  processor.SpanKindProducer,
				usual: 9 * time.Millisecond,
			},
		},
	}

	_deployTrace = spanStep{
		name:  "process deploy.requested",
		kind:  processor.SpanKindConsumer,
		usual: 5 * time.Minute,
		steps: []spanStep{
			{
				name:  "build image",
				kind:  processor.SpanKindInternal,
				usual: 170 * time.Second,
				steps: []spanStep{
					{
						name:  "install dependencies",
						kind:  processor.SpanKindInternal,
						usual: 50 * time.Second,
					},
					{
						name:  "compile",
						kind:  processor.SpanKindInternal,
						usual: 80 * time.Second,
					},
					{
						name:  "run tests",
						kind:  processor.SpanKindInternal,
						usual: 30 * time.Second,
					},
				},
			},
			{
				name:       "push image",
				kind:       processor.SpanKindClient,
				usual:      35 * time.Second,
				attributes: httpAttributes("PUT"),
			},
			{
				name:  "roll out",
				kind:  processor.SpanKindClient,
				usual: 60 * time.Second,
			},
			{
				name:  "health check",
				kind:  processor.SpanKindClient,
				usual: 25 * time.Second,
			},
		},
	}

	_healthCheckTrace = spanStep{
		name:  "health check",
		kind:  processor.SpanKindInternal,
		usual: 65 * time.Second,
		steps: []spanStep{
			{
				name:  "list instances",
				kind:  processor.SpanKindClient,
				usual: 200 * time.Millisecond,
			},
			{
				name:  "wait for instances",
				kind:  processor.SpanKindInternal,
				usual: 40 * time.Second,
			},
			{
				name:  "GET /healthz",
				kind:  processor.SpanKindClient,
				usual: 20 * time.Second,
			},
		},
	}

	_approvalTrace = spanStep{
		name:       "POST /webhooks/reviews",
		kind:       processor.SpanKindServer,
		usual:      180 * time.Millisecond,
		attributes: httpAttributes("POST"),
		steps: []spanStep{
			{
				name:  "verify signature",
				kind:  processor.SpanKindInternal,
				usual: 2 * time.Millisecond,
			},
			{
				name:       "GET /pulls/{number}",
				kind:       processor.SpanKindClient,
				usual:      95 * time.Millisecond,
				attributes: httpAttributes("GET"),
			},
			{
				name:       "INSERT reviews",
				kind:       processor.SpanKindClient,
				usual:      8 * time.Millisecond,
				attributes: databaseAttributes("INSERT"),
			},
			{
				name:       "POST /messages",
				kind:       processor.SpanKindClient,
				usual:      60 * time.Millisecond,
				attributes: httpAttributes("POST"),
			},
		},
	}

	_mergeTrace = spanStep{
		name:  "merge pull request",
		kind:  processor.SpanKindConsumer,
		usual: 900 * time.Millisecond,
		steps: []spanStep{
			{
				name:       "GET /pulls/{number}/checks",
				kind:       processor.SpanKindClient,
				usual:      140 * time.Millisecond,
				attributes: httpAttributes("GET"),
			},
			{
				name:       "PUT /pulls/{number}/merge",
				kind:       processor.SpanKindClient,
				usual:      620 * time.Millisecond,
				attributes: httpAttributes("PUT"),
			},
			{
				name:       "UPDATE pull_requests",
				kind:       processor.SpanKindClient,
				usual:      11 * time.Millisecond,
				attributes: databaseAttributes("UPDATE"),
			},
		},
	}

	_scanTrace = spanStep{
		name:  "scan commit",
		kind:  processor.SpanKindConsumer,
		usual: 2 * time.Second,
		steps: []spanStep{
			{
				name:       "GET /commits/{sha}",
				kind:       processor.SpanKindClient,
				usual:      210 * time.Millisecond,
				attributes: httpAttributes("GET"),
			},
			{
				name:  "match patterns",
				kind:  processor.SpanKindInternal,
				usual: 1500 * time.Millisecond,
			},
			{
				name:  "check policy",
				kind:  processor.SpanKindInternal,
				usual: 6 * time.Millisecond,
			},
		},
	}

	_calendarTrace = spanStep{
		name:  "process event.created",
		kind:  processor.SpanKindConsumer,
		usual: 240 * time.Millisecond,
		steps: []spanStep{
			{
				name:       "GET /calendars/{id}/events",
				kind:       processor.SpanKindClient,
				usual:      130 * time.Millisecond,
				attributes: httpAttributes("GET"),
			},
			{
				name:  "classify event",
				kind:  processor.SpanKindInternal,
				usual: 45 * time.Millisecond,
			},
			{
				name:       "INSERT events",
				kind:       processor.SpanKindClient,
				usual:      7 * time.Millisecond,
				attributes: databaseAttributes("INSERT"),
			},
		},
	}

	_pizzaTrace = spanStep{
		name:       "POST /orders",
		kind:       processor.SpanKindServer,
		usual:      650 * time.Millisecond,
		attributes: httpAttributes("POST"),
		steps: []spanStep{
			{
				name:       "SELECT menu",
				kind:       processor.SpanKindClient,
				usual:      9 * time.Millisecond,
				attributes: databaseAttributes("SELECT"),
			},
			{
				name:       "POST /payments",
				kind:       processor.SpanKindClient,
				usual:      480 * time.Millisecond,
				attributes: httpAttributes("POST"),
			},
			{
				name:  "send order.placed",
				kind:  processor.SpanKindProducer,
				usual: 10 * time.Millisecond,
			},
		},
	}
)

// appendSpans appends the span of the step and those of the steps below
// it, drawing what varies from r. The step's own span comes first and the
// span of its last step last.
func (st spanStep) appendSpans(
	spans []processor.Span,
	r *rand.Rand,
	parentID string,
	start, duration time.Duration,
) []processor.Span {
	id := fmt.Sprintf("%016x", r.Uint64())

	spans = append(spans, processor.Span{
		ID:         id,
		ParentID:   parentID,
		Name:       st.name,
		Kind:       st.kind,
		Status:     processor.SpanStatusUnset,
		Offset:     start,
		Duration:   duration,
		Attributes: append([]processor.TraceAttribute{}, st.attributes...),
		Events:     []processor.SpanEvent{},
		Links:      []processor.SpanLink{},
	})

	scale := float64(duration) / float64(st.usual)

	// the first step starts a little after its parent, so the root is always
	// the first span of a trace.
	next := start + duration/100

	for _, child := range st.steps {
		took := time.Duration(float64(child.usual) * scale * (0.7 + 0.3*r.Float64()))
		spans = child.appendSpans(spans, r, id, next, took)
		next += took
	}

	return spans
}

// fails reports whether the source's lines tell of failed work.
func (ls logSource) fails() bool {
	return ls.level == processor.LogLevelError || ls.level == processor.LogLevelCritical
}

// traceOf returns the trace of the work one of the source's lines tells
// of. It ends when the line was written.
func (ls logSource) traceOf(l processor.LogLine) *processor.Trace {
	// the lines of one tick share a random stream, so each trace draws from
	// one of its own.
	r := rand.New(rand.NewPCG(uint64(ls.index), uint64(l.Time.UnixNano()))) //nolint:gosec // demo data wants a cheap reproducible source, not a cryptographic one

	duration := time.Duration(float64(ls.trace.usual) * (0.5 + r.Float64()))

	// a deploy's line ends with the time it took.
	if took, err := time.ParseDuration(l.Line[strings.LastIndexByte(l.Line, ' ')+1:]); err == nil {
		duration = took
	}

	spans := ls.trace.appendSpans(nil, r, "", time.Duration(l.Time.UnixNano())-duration, duration)
	root, last := &spans[0], &spans[len(spans)-1]

	for _, name := range slices.Sorted(maps.Keys(l.Fields)) {
		if name != _logFieldTraceID && name != _logFieldLevel {
			root.Attributes = append(root.Attributes, stringAttribute(name, l.Fields[name]))
		}
	}

	if ls.fails() {
		root.Status = processor.SpanStatusError
		last.Status = processor.SpanStatusError
		last.StatusMessage = l.Line
		last.Events = append(last.Events, processor.SpanEvent{
			Name:       "exception",
			Offset:     last.Offset + last.Duration,
			Attributes: []processor.TraceAttribute{stringAttribute("exception.message", l.Line)},
		})
	}

	return processor.NewTrace(traceIDOf(l), false, []processor.TraceResource{
		{
			Service: ls.service,
			Attributes: []processor.TraceAttribute{
				stringAttribute("deployment.environment.name", _logEnv),
				stringAttribute("service.name", ls.service),
			},
		},
	}, spans)
}

// httpAttributes returns the attributes of a successful HTTP call.
func httpAttributes(method string) []processor.TraceAttribute {
	return []processor.TraceAttribute{
		stringAttribute("http.request.method", method),
		{
			Name:  "http.response.status_code",
			Value: "200",
			Type:  processor.TraceValueTypeInt,
		},
	}
}

// databaseAttributes returns the attributes of a database query.
func databaseAttributes(operation string) []processor.TraceAttribute {
	return []processor.TraceAttribute{
		stringAttribute("db.operation.name", operation),
		stringAttribute("db.system.name", "postgresql"),
	}
}

// stringAttribute returns an attribute that holds text.
func stringAttribute(name, value string) processor.TraceAttribute {
	return processor.TraceAttribute{
		Name:  name,
		Value: value,
		Type:  processor.TraceValueTypeString,
	}
}
