package processor

import (
	"cmp"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

const (
	// MaxTraces caps the traces one search returns.
	MaxTraces = 100

	// TraceIDLen is the length of a trace ID, in hex digits.
	TraceIDLen = 32

	// _maxTraceFieldValues caps the values returned for one field.
	_maxTraceFieldValues = 1000

	// _serviceNameAttribute names the resource attribute that holds the
	// service.
	_serviceNameAttribute = "service.name"
)

var (
	// ErrInvalidTraceID is returned when a trace ID is not 1 to TraceIDLen
	// hex digits.
	ErrInvalidTraceID = errutil.New(http.StatusBadRequest, "trace_id.invalid", fmt.Sprintf("invalid trace ID, must be 1 to %d hex digits", TraceIDLen))

	// ErrTraceNotFound is returned when the data source holds no trace with
	// the ID.
	ErrTraceNotFound = errutil.New(http.StatusNotFound, "trace.not_found", "the data source has no trace with this ID")
)

// _traceIDPattern matches a trace ID as a person or a source writes it.
var _traceIDPattern = regexp.MustCompile(fmt.Sprintf(`^[0-9a-fA-F]{1,%d}$`, TraceIDLen))

// All available SpanKind constants.
const (
	SpanKindUnspecified SpanKind = "unspecified"
	SpanKindInternal    SpanKind = "internal"
	SpanKindServer      SpanKind = "server"
	SpanKindClient      SpanKind = "client"
	SpanKindProducer    SpanKind = "producer"
	SpanKindConsumer    SpanKind = "consumer"
)

// SpanKind is the side of a call a span stands for.
type SpanKind string

// All available SpanStatus constants.
const (
	SpanStatusUnset SpanStatus = "unset"
	SpanStatusOK    SpanStatus = "ok"
	SpanStatusError SpanStatus = "error"
)

// SpanStatus tells how the work of a span ended.
type SpanStatus string

const (
	// TraceValueTypeString is plain text.
	TraceValueTypeString TraceValueType = "string"

	// TraceValueTypeInt is a whole number of up to 64 bits.
	TraceValueTypeInt TraceValueType = "int"

	// TraceValueTypeFloat is a number, or NaN, Infinity or -Infinity.
	TraceValueTypeFloat TraceValueType = "float"

	// TraceValueTypeBool is true or false.
	TraceValueTypeBool TraceValueType = "bool"

	// TraceValueTypeBytes is binary data in base64.
	TraceValueTypeBytes TraceValueType = "bytes"

	// TraceValueTypeJSON is a list or a map as JSON, or null for an empty
	// value.
	TraceValueTypeJSON TraceValueType = "json"
)

// TraceValueType tells how to read the text of an attribute's value.
type TraceValueType string

// TraceID is a trace's ID, 32 lowercase hex digits.
type TraceID string

// ParseTraceID reads a trace ID. A short one gets the leading zeros that
// some sources leave out.
func ParseTraceID(s string) (TraceID, error) {
	if !_traceIDPattern.MatchString(s) {
		return "", ErrInvalidTraceID
	}

	return TraceID(strings.Repeat("0", TraceIDLen-len(s)) + strings.ToLower(s)), nil
}

// Trace is one trace.
type Trace struct {
	// ID specifies the trace's ID.
	ID TraceID `json:"id"`

	// Start specifies when the earliest span started.
	Start time.Time `json:"start"`

	// Partial indicates whether the trace is over the source's size limit,
	// so spans may be missing.
	Partial bool `json:"partial"`

	// Resources specifies what produced the spans, each listed once.
	Resources []TraceResource `json:"resources"`

	// Spans specifies the spans by start, then by ID. An ID may repeat. A
	// parent may be missing, and parents may form a loop.
	Spans []Span `json:"spans"`
}

// NewTrace creates a trace of spans whose offsets, and those of their
// events, count from the Unix epoch.
func NewTrace(id TraceID, partial bool, resources []TraceResource, spans []Span) *Trace {
	slices.SortStableFunc(spans, func(a, b Span) int {
		return cmp.Or(cmp.Compare(a.Offset, b.Offset), strings.Compare(a.ID, b.ID))
	})

	var start time.Duration
	if len(spans) > 0 {
		start = spans[0].Offset
	}

	for i := range spans {
		spans[i].Offset -= start

		for j := range spans[i].Events {
			spans[i].Events[j].Offset -= start
		}

		slices.SortStableFunc(spans[i].Events, func(a, b SpanEvent) int {
			return cmp.Compare(a.Offset, b.Offset)
		})
	}

	return &Trace{
		ID:        id,
		Start:     time.Unix(0, int64(start)).UTC(),
		Partial:   partial,
		Resources: resources,
		Spans:     spans,
	}
}

// HasData reports whether the trace holds any span.
func (tr *Trace) HasData() bool {
	return tr != nil && len(tr.Spans) > 0
}

// TraceResource is what produced a group of spans, such as one process.
type TraceResource struct {
	// Service specifies the service's name, empty when the source has none.
	Service string `json:"service"`

	// Attributes specifies everything known of the resource, the service
	// name included.
	Attributes []TraceAttribute `json:"attributes"`
}

// Span is one operation of a trace.
type Span struct {
	// ID specifies the span's ID.
	ID string `json:"id"`

	// ParentID specifies the span that started this one, empty for a root.
	ParentID string `json:"parentId"`

	// ResourceIndex specifies the position in Trace.Resources of what
	// produced the span.
	ResourceIndex int `json:"resourceIndex"`

	// Name specifies the operation.
	Name string `json:"name"`

	// Kind specifies the side of a call the span stands for.
	Kind SpanKind `json:"kind"`

	// Status specifies how the operation ended.
	Status SpanStatus `json:"status"`

	// StatusMessage specifies the reason for the status.
	StatusMessage string `json:"statusMessage"`

	// Offset specifies the nanoseconds from Trace.Start to the start.
	Offset time.Duration `json:"offset"`

	// Duration specifies the length in nanoseconds. It is negative when the
	// source says that the span ended before it started.
	Duration time.Duration `json:"duration"`

	// Attributes specifies the details of the operation.
	Attributes []TraceAttribute `json:"attributes"`

	// Events specifies what happened during the span, oldest first.
	Events []SpanEvent `json:"events"`

	// Links specifies the related spans that are not the parent.
	Links []SpanLink `json:"links"`
}

// SpanEvent is something that happened at one moment of a span.
type SpanEvent struct {
	// Name specifies what happened.
	Name string `json:"name"`

	// Offset specifies the nanoseconds from Trace.Start to the event.
	Offset time.Duration `json:"offset"`

	// Attributes specifies the details of the event.
	Attributes []TraceAttribute `json:"attributes"`
}

// SpanLink points at a related span, often one of another trace.
type SpanLink struct {
	// TraceID specifies the trace of the related span.
	TraceID TraceID `json:"traceId"`

	// SpanID specifies the related span.
	SpanID string `json:"spanId"`

	// Attributes specifies the details of the link.
	Attributes []TraceAttribute `json:"attributes"`
}

// TraceAttribute is one named value.
type TraceAttribute struct {
	// Name specifies the attribute's name.
	Name string `json:"name"`

	// Value specifies the value as text, because a browser cannot hold
	// every 64-bit number.
	Value string `json:"value"`

	// Type specifies how to read the value.
	Type TraceValueType `json:"type"`
}

// TracesResult is what a search found.
type TracesResult struct {
	// Traces specifies the traces, newest first.
	Traces []TraceSummary `json:"traces"`

	// HasMore indicates whether more traces matched.
	HasMore bool `json:"hasMore"`
}

// NewTracesResult creates the result of a search that found the given
// traces, newest first. It keeps the first MaxTraces, so a search looks for
// at least one more.
func NewTracesResult(traces []TraceSummary) *TracesResult {
	return &TracesResult{
		Traces:  traces[:min(len(traces), MaxTraces)],
		HasMore: len(traces) > MaxTraces,
	}
}

// HasData reports whether the search found any trace.
func (tr *TracesResult) HasData() bool {
	return tr != nil && len(tr.Traces) > 0
}

// TraceSummary is one trace as a search lists it.
type TraceSummary struct {
	// ID specifies the trace's ID.
	ID TraceID `json:"id"`

	// Service specifies the service of the root span, empty when the source
	// does not know it.
	Service string `json:"service"`

	// Name specifies the name of the root span, empty when the source does
	// not know it.
	Name string `json:"name"`

	// Start specifies when the trace started.
	Start time.Time `json:"start"`

	// Duration specifies the length of the trace in nanoseconds.
	Duration time.Duration `json:"duration"`
}

// TraceFieldsResult is the names a query can filter on.
type TraceFieldsResult struct {
	// Fields specifies the names as a query writes them.
	Fields []string `json:"fields"`
}

// HasData reports whether the result holds any field.
func (tfr *TraceFieldsResult) HasData() bool {
	return tfr != nil && len(tfr.Fields) > 0
}

// TraceFieldValuesResult is the values one field takes.
type TraceFieldValuesResult struct {
	// Values specifies the values as a query writes them, a string in its
	// quotes.
	Values []string `json:"values"`
}

// HasData reports whether the result holds any value.
func (tvr *TraceFieldValuesResult) HasData() bool {
	return tvr != nil && len(tvr.Values) > 0
}
