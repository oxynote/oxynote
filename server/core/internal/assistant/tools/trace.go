package tools

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/oxynote/oxynote/server/core/internal/datasource"
	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
	"github.com/rs/xid"
)

const (
	// _maxRawSpans caps the spans of a raw trace.
	_maxRawSpans = 100

	// _maxRawTraceSize caps a raw trace, in bytes of JSON. It stays below
	// the size at which a result is moved out of the model's view.
	_maxRawTraceSize = 40_000

	// _maxRawTraceText caps an attribute value or a status message of a raw
	// trace, in characters. A stack trace or an SQL statement can be longer
	// than all the rest.
	_maxRawTraceText = 1000
)

// _errTracesChartType is returned when a chart check is asked of a traces
// data source, whose traces no chart draws.
var _errTracesChartType = errors.New("a traces data source draws no chart; omit chart_type")

// listTraceFields lists the field names the spans of a traces data source
// carry, or the values one field takes.
type listTraceFields struct {
	timeRange

	// DataSourceID names the traces data source.
	DataSourceID xid.ID `json:"data_source_id"`

	// Field, when set, asks for the values of that field instead of the
	// field names.
	Field string `json:"field"`

	// Query narrows the answer to the spans it matches.
	Query string `json:"query"`
}

// Info returns the tool's model-facing description.
func (listTraceFields) Info() Info {
	return Info{
		Name: NameListTraceFields,
		Traits: Traits{
			Group:      GroupDataSources,
			DataSource: true,
		},
		Description: "List the field names the spans of a Tempo data source carry, as a TraceQL query writes them. With field, it lists that field's values instead, such as \"api\" or error. Use it to find what a query should filter on.",
		Properties: map[string]any{
			"data_source_id": map[string]any{
				"type":        "string",
				"description": _dataSourceIDDescription,
			},
			"field": map[string]any{
				"type":        "string",
				"description": "A field, such as resource.service.name or name, whose values to list.",
			},
			"query": map[string]any{
				"type":        "string",
				"description": "A TraceQL query, such as { status=error }, to narrow the answer to the spans it matches where the data source can.",
			},
			"from": _timeRangeProps["from"],
			"to":   _timeRangeProps["to"],
		},
		Required: []string{
			"data_source_id",
		},
	}
}

// Validate checks the arguments are complete.
func (ltf listTraceFields) Validate() error {
	if ltf.DataSourceID.IsNil() {
		return errRequired("data_source_id")
	}

	return nil
}

// Title announces the data source being read, and the field when one was
// named.
func (ltf listTraceFields) Title(inp DescribeInput) string {
	ds, err := inp.FetchDataSource(ltf.DataSourceID)
	if err != nil {
		return ""
	}

	if ltf.Field != "" {
		return fmt.Sprintf("Listing values of field %q in %q", ltf.Field, ds.Name)
	}

	return fmt.Sprintf("Listing fields of %q", ds.Name)
}

// Exec fetches the field names, or the named field's values.
func (ltf listTraceFields) Exec(inp Input) (any, error) {
	tr, err := ltf.resolve()
	if err != nil {
		return nil, err
	}

	runner, err := inp.DataSourceRunner(ltf.DataSourceID)
	if err != nil {
		return nil, err
	}

	qq, err := inp.SubstituteVariables(runner.Type(), ltf.Query)
	if err != nil {
		return nil, err
	}

	traces, err := runner.Traces(inp.Context())
	if err != nil {
		return nil, err
	}

	if ltf.Field != "" {
		res, verr := traces.TraceFieldValues(inp.Context(), ltf.Field, qq[0], tr)
		if verr != nil {
			if processor.IsInvalidQuery(verr) {
				return nil, fmt.Errorf("%w; check the field against list_trace_fields without field", verr)
			}

			return nil, verr
		}

		return res, nil
	}

	res, err := traces.TraceFields(inp.Context(), qq[0], tr)
	if err != nil {
		return nil, err
	}

	return res, nil
}

// queryTraces reads the trace that q names by its ID, or lists the newest
// traces that q matches, as query_data_source answers for a traces data
// source.
func queryTraces(
	inp Input,
	runner datasource.Runner,
	q string,
	vars map[string]string,
	tr processor.TimeRange,
) (any, error) {
	traces, err := runner.Traces(inp.Context())
	if err != nil {
		return nil, err
	}

	// a trace ID is never a valid query, so it cannot be mistaken for one.
	id, err := processor.ParseTraceID(strings.TrimSpace(variable.SubstituteRaw(vars, q)))
	if err == nil {
		trace, terr := traces.Trace(inp.Context(), id)
		if terr != nil {
			if errors.Is(terr, processor.ErrTraceNotFound) {
				return nil, fmt.Errorf("%w; find the IDs it has with a TraceQL query", terr)
			}

			return nil, terr
		}

		return newRawTrace(trace)
	}

	qq, err := variable.Substitute(vars, runner.Type().QueryStrings(), q)
	if err != nil {
		return nil, err
	}

	res, err := traces.SearchTraces(inp.Context(), qq[0], tr)
	if err != nil {
		switch {
		case !processor.IsInvalidQuery(err):
			return nil, err
		case errors.Is(err, processor.ErrResponseTooLarge):
			return nil, fmt.Errorf("%w; narrow the query or the range", err)
		default:
			return nil, fmt.Errorf("%w; check the fields with list_trace_fields, and use a TraceQL query such as { status=error } over at most 7 days, or a trace ID of up to %d hex digits", err, processor.TraceIDLen)
		}
	}

	if !res.HasData() {
		return &processor.QueryResult{
			Status: processor.QueryStatusNoData,
		}, nil
	}

	return newRawTraces(res), nil
}

// rawTraces is a raw answer to a trace search.
type rawTraces struct {
	// Traces are the traces the query matched, newest first.
	Traces []rawTraceSummary `json:"traces"`

	// HasMore is whether more traces matched than the ones shown.
	HasMore bool `json:"has_more"`
}

// rawTraceSummary is one trace of a search.
type rawTraceSummary struct {
	// ID is the trace's ID.
	ID processor.TraceID `json:"id"`

	// Service is the service of the root span.
	Service string `json:"root_service"`

	// Name is the name of the root span.
	Name string `json:"root_name"`

	// Start is when the trace started, in UTC.
	Start time.Time `json:"start"`

	// DurationMs is how long the trace took.
	DurationMs float64 `json:"duration_ms"`
}

// newRawTraces renames the traces of a search for the model.
func newRawTraces(res *processor.TracesResult) rawTraces {
	out := rawTraces{
		Traces:  make([]rawTraceSummary, 0, len(res.Traces)),
		HasMore: res.HasMore,
	}

	for _, t := range res.Traces {
		out.Traces = append(out.Traces, rawTraceSummary{
			ID:         t.ID,
			Service:    t.Service,
			Name:       t.Name,
			Start:      t.Start,
			DurationMs: milliseconds(t.Duration),
		})
	}

	return out
}

// rawTrace is one trace, cut down to the spans that tell the most.
type rawTrace struct {
	// ID is the trace's ID.
	ID processor.TraceID `json:"id"`

	// Start is when the earliest span started, in UTC.
	Start time.Time `json:"start"`

	// Partial is whether the data source itself left spans out.
	Partial bool `json:"partial,omitempty"`

	// TotalSpans is how many spans the data source returned.
	TotalSpans int `json:"total_spans"`

	// Resources are what produced the spans shown.
	Resources []rawResource `json:"resources"`

	// Spans are the spans shown, by start.
	Spans []rawSpan `json:"spans"`
}

// rawResource is what produced a group of spans.
type rawResource struct {
	// Service is the service's name.
	Service string `json:"service"`

	// Attributes are everything known of it, the service name included.
	Attributes map[string]any `json:"attributes,omitempty"`
}

// rawSpan is one span of a raw trace.
type rawSpan struct {
	// ID is the span's ID.
	ID string `json:"id"`

	// ParentID is the span that started this one, absent for a root.
	ParentID string `json:"parent_id,omitempty"`

	// Resource is the position in the trace's resources of what produced
	// the span.
	Resource int `json:"resource"`

	// Name is the operation.
	Name string `json:"name"`

	// Kind is the side of a call the span stands for.
	Kind processor.SpanKind `json:"kind"`

	// Status is how the operation ended.
	Status processor.SpanStatus `json:"status"`

	// StatusMessage is the reason for the status.
	StatusMessage string `json:"status_message,omitempty"`

	// OffsetMs is when the span started, counted from the trace's start.
	OffsetMs float64 `json:"trace_offset_ms"`

	// DurationMs is how long the span took.
	DurationMs float64 `json:"duration_ms"`

	// Attributes are the details of the operation.
	Attributes map[string]any `json:"attributes,omitempty"`

	// Events are what happened during the span.
	Events []rawSpanEvent `json:"events,omitempty"`

	// Links are the related spans that are not the parent.
	Links []rawSpanLink `json:"links,omitempty"`

	// DetailsOmitted is whether the attributes, events and links were left
	// out, because the trace is too large with them.
	DetailsOmitted bool `json:"details_omitted,omitempty"`
}

// rawSpanEvent is something that happened during a span.
type rawSpanEvent struct {
	// Name is what happened.
	Name string `json:"name"`

	// OffsetMs is when it happened, counted from the trace's start.
	OffsetMs float64 `json:"trace_offset_ms"`

	// Attributes are the details of the event.
	Attributes map[string]any `json:"attributes,omitempty"`
}

// rawSpanLink points at a related span.
type rawSpanLink struct {
	// TraceID is the trace of the related span.
	TraceID processor.TraceID `json:"trace_id"`

	// SpanID is the related span.
	SpanID string `json:"span_id"`

	// Attributes are the details of the link.
	Attributes map[string]any `json:"attributes,omitempty"`
}

// newRawTrace cuts a trace down to _maxRawSpans spans and _maxRawTraceSize
// bytes, and lists only the resources of the spans it keeps. A span too
// large to fit loses its details, and is left out when it still does not
// fit.
func newRawTrace(t *processor.Trace) (*rawTrace, error) {
	out := &rawTrace{
		ID:         t.ID,
		Start:      t.Start,
		Partial:    t.Partial,
		TotalSpans: len(t.Spans),
		Resources:  []rawResource{},
		Spans:      []rawSpan{},
	}

	size, err := jsonSize(out)
	if err != nil {
		// NOCOV: an empty trace always encodes.
		return nil, err
	}

	// a trace can have many spans of one large resource, so each resource is
	// measured only once.
	resources := make([]rawResource, len(t.Resources))
	sizes := make([]int, len(t.Resources))

	for i, r := range t.Resources {
		resources[i] = rawResource{
			Service:    r.Service,
			Attributes: rawAttributes(r.Attributes),
		}

		sizes[i], err = jsonSize(resources[i])
		if err != nil {
			// NOCOV: texts and finite numbers always encode.
			return nil, err
		}
	}

	positions := make(map[int]int)

	for _, s := range rankSpans(t.Spans) {
		if len(out.Spans) == _maxRawSpans {
			break
		}

		resourceSize := 0

		position, ok := positions[s.ResourceIndex]
		if !ok {
			position = len(out.Resources)
			resourceSize = sizes[s.ResourceIndex]
		}

		whole := newRawSpan(s, position)
		versions := []rawSpan{
			whole,
			whole.withoutDetails(),
		}

		for _, span := range versions {
			n, err := jsonSize(span)
			if err != nil {
				// NOCOV: texts and finite numbers always encode.
				return nil, err
			}

			if size+n+resourceSize > _maxRawTraceSize {
				continue
			}

			if !ok {
				positions[s.ResourceIndex] = position
				out.Resources = append(out.Resources, resources[s.ResourceIndex])
			}

			out.Spans = append(out.Spans, span)
			size += n + resourceSize

			break
		}
	}

	slices.SortFunc(out.Spans, func(a, b rawSpan) int {
		return cmp.Or(cmp.Compare(a.OffsetMs, b.OffsetMs), cmp.Compare(a.ID, b.ID))
	})

	return out, nil
}

// rankSpans returns the spans, the ones that tell the most first: the
// roots, then the first failed ones up to half of what is shown, then the
// longest.
func rankSpans(spans []processor.Span) []processor.Span {
	var roots, failed, others []processor.Span

	for _, s := range spans {
		switch {
		case s.ParentID == "":
			roots = append(roots, s)
		case s.Status == processor.SpanStatusError && len(failed) < _maxRawSpans/2:
			failed = append(failed, s)
		default:
			others = append(others, s)
		}
	}

	slices.SortStableFunc(others, func(a, b processor.Span) int {
		return cmp.Compare(b.Duration, a.Duration)
	})

	return slices.Concat(roots, failed, others)
}

// newRawSpan renames a span for the model. resource is the position of its
// resource among the ones shown.
func newRawSpan(s processor.Span, resource int) rawSpan {
	out := rawSpan{
		ID:            s.ID,
		ParentID:      s.ParentID,
		Resource:      resource,
		Name:          s.Name,
		Kind:          s.Kind,
		Status:        s.Status,
		StatusMessage: strutil.Ellipsize(s.StatusMessage, _maxRawTraceText),
		OffsetMs:      milliseconds(s.Offset),
		DurationMs:    milliseconds(s.Duration),
		Attributes:    rawAttributes(s.Attributes),
	}

	for _, e := range s.Events {
		out.Events = append(out.Events, rawSpanEvent{
			Name:       e.Name,
			OffsetMs:   milliseconds(e.Offset),
			Attributes: rawAttributes(e.Attributes),
		})
	}

	for _, l := range s.Links {
		out.Links = append(out.Links, rawSpanLink{
			TraceID:    l.TraceID,
			SpanID:     l.SpanID,
			Attributes: rawAttributes(l.Attributes),
		})
	}

	return out
}

// withoutDetails returns the span without its attributes, events and links.
func (rs rawSpan) withoutDetails() rawSpan {
	rs.Attributes = nil
	rs.Events = nil
	rs.Links = nil
	rs.DetailsOmitted = true

	return rs
}

// rawAttributes returns the attributes as a map.
func rawAttributes(attrs []processor.TraceAttribute) map[string]any {
	out := make(map[string]any, len(attrs))

	for _, a := range attrs {
		out[a.Name] = rawValue(a)
	}

	return out
}

// rawValue returns the attribute's value. Numbers and booleans stay bare,
// because a TraceQL query tells 500 from "500". A text is cut to
// _maxRawTraceText.
func rawValue(a processor.TraceAttribute) any {
	switch a.Type {
	case processor.TraceValueTypeInt, processor.TraceValueTypeFloat, processor.TraceValueTypeBool:
		// a float can be NaN or infinite, which JSON has no number for.
		if json.Valid([]byte(a.Value)) {
			return json.RawMessage(a.Value)
		}
	case processor.TraceValueTypeString, processor.TraceValueTypeBytes, processor.TraceValueTypeJSON:
	}

	return strutil.Ellipsize(a.Value, _maxRawTraceText)
}

// milliseconds returns the duration in milliseconds.
func milliseconds(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}

// jsonSize returns the length of v as JSON, with the comma that separates it
// from the next one in a list.
func jsonSize(v any) (int, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return 0, fmt.Errorf("measuring a trace: %w", err)
	}

	return len(data) + 1, nil
}
