package processor

import (
	"context"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
)

const (
	// _tempoBuildInfoPath reports the server's version.
	_tempoBuildInfoPath = "/api/status/buildinfo"

	// _tempoTracePath returns a trace by its ID.
	_tempoTracePath = "/api/v2/traces/"

	// _tempoSearchPath returns the traces a query matches.
	_tempoSearchPath = "/api/search"

	// _tempoTagsPath lists the attribute names of a window, by scope.
	_tempoTagsPath = "/api/v2/search/tags"

	// _tempoTagPath leads to the values of one attribute.
	_tempoTagPath = "/api/v2/search/tag/"

	// _tempoIntrinsicScope holds the names that belong to TraceQL itself.
	_tempoIntrinsicScope = "intrinsic"

	// _tempoMostRecent makes a search return the newest traces. Without it
	// Tempo returns the first ones it finds.
	_tempoMostRecent = "with (most_recent=true)"

	// _tempoPartial is the status of a trace over the size limit.
	_tempoPartial = "PARTIAL"

	// _tempoNoRoot is the root service of a trace whose root is missing.
	_tempoNoRoot = "<root span not yet received>"

	// _tempoTypeString is the type of a value that a query writes in quotes.
	_tempoTypeString = "string"

	// _tempoTypeKeyword is the type of a word of TraceQL, such as error.
	_tempoTypeKeyword = "keyword"
)

// _tempoIDFields are the intrinsics whose values Tempo returns as broken
// text.
var _tempoIDFields = []string{
	"trace:id",
	"span:id",
	"span:parentID",
	"link:traceID",
	"link:spanID",
}

// _tempoMinVersion is the oldest Tempo release supported, as major and
// minor. Older ones write a quoted attribute name differently.
var _tempoMinVersion = []int{2, 10}

// _traceQLNamePattern matches an attribute name that needs no quotes.
var _traceQLNamePattern = regexp.MustCompile(`^[\w.\-/]+$`)

// _traceQLNameEscaper escapes an attribute name for its quotes. TraceQL
// knows no other escapes there.
var _traceQLNameEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// Tempo represents a Grafana Tempo data source processor.
type Tempo struct {
	httpClient
}

// NewTempo creates a new Tempo data source processor.
func NewTempo(inp Input) *Tempo {
	return &Tempo{
		httpClient{
			inp: inp,
		},
	}
}

// Close closes the idle connections of the data source's own transport.
func (t *Tempo) Close() error {
	t.transport.close()

	return nil
}

// TestConnection tests the connection by listing the intrinsic names, which
// reads no traces, and then by reading the version. The build info alone
// would pass on a Tempo that then refuses every query for a missing tenant.
//
// A version that does not parse is accepted: a hosted Tempo may report its
// own build name rather than a release number.
func (t *Tempo) TestConnection(ctx context.Context) (ConnectionStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	body, cs, err := t.testRequest(ctx, _tempoTagsPath, url.Values{"scope": {_tempoIntrinsicScope}})
	if err != nil || cs != ConnectionStatusSuccess {
		return cs, err
	}

	var res tempoTagsResponse

	// a 200 without the scope comes from something other than Tempo.
	if json.Unmarshal(body, &res) != nil || len(res.Scopes) != 1 || res.Scopes[0].Name != _tempoIntrinsicScope {
		return ConnectionStatusUnreachable, nil
	}

	body, cs, err = t.testRequest(ctx, _tempoBuildInfoPath, nil)
	if err != nil || cs != ConnectionStatusSuccess {
		return cs, err
	}

	var info struct {
		// Version specifies the server's release, such as v2.10.11.
		Version string `json:"version"`
	}

	if json.Unmarshal(body, &info) != nil {
		return ConnectionStatusUnreachable, nil
	}

	var major, minor int

	_, err = fmt.Sscanf(strings.TrimPrefix(info.Version, "v"), "%d.%d", &major, &minor)
	if err == nil && slices.Compare([]int{major, minor}, _tempoMinVersion) < 0 {
		return ConnectionStatusVersionNotSupported, nil
	}

	return ConnectionStatusSuccess, nil
}

// Trace reads the trace with the given ID.
func (t *Tempo) Trace(ctx context.Context, id TraceID) (*Trace, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	// a server can be set to fold similar spans into one.
	params := url.Values{"span_pruning": {"false"}}

	res, err := t.fetchJSON[tempoTraceResponse](ctx, _tempoTracePath+string(id), params, nil)
	if err != nil {
		return nil, err
	}

	if len(res.Trace.ResourceSpans) == 0 {
		return nil, ErrTraceNotFound
	}

	return res.trace(id)
}

// SearchTraces lists the newest traces a TraceQL query matches in the
// window, newest first.
func (t *Tempo) SearchTraces(ctx context.Context, q string, tr TimeRange) (*TracesResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	// the hint goes on its own line, because a // comment at the end of the
	// query would hide it.
	params := createTempoWindowParams(q+"\n"+_tempoMostRecent, tr)
	params.Set("limit", strconv.Itoa(MaxTraces+1))

	// spss is how many spans each trace lists. None are read, but 0 means
	// the default of 3.
	params.Set("spss", "1")

	res, err := t.fetchJSON[tempoSearchResponse](ctx, _tempoSearchPath, params, nil)
	if IsInvalidQuery(err) {
		// the error of an unfinished query points at the hint, so ask for
		// the one that points at the query itself.
		params.Set("q", q)

		if _, qerr := t.fetchJSON[tempoSearchResponse](ctx, _tempoSearchPath, params, nil); IsInvalidQuery(qerr) {
			err = qerr
		}
	}

	if err != nil {
		return nil, err
	}

	traces := make([]TraceSummary, len(res.Traces))

	for i, tt := range res.Traces {
		traces[i], err = tt.summary()
		if err != nil {
			return nil, err
		}
	}

	return NewTracesResult(traces), nil
}

// TraceFields lists the attribute names and intrinsics of the window. A
// query narrows the attributes to the spans it matches. Tempo ignores a
// query it cannot use, such as one with several { }.
func (t *Tempo) TraceFields(ctx context.Context, q string, tr TimeRange) (*TraceFieldsResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	res, err := t.fetchJSON[tempoTagsResponse](ctx, _tempoTagsPath, createTempoWindowParams(q, tr), nil)
	if err != nil {
		return nil, err
	}

	fields := []string{}

	for _, s := range res.Scopes {
		for _, tag := range s.Tags {
			fields = append(fields, traceQLField(s.Name, tag))
		}
	}

	slices.Sort(fields)

	return &TraceFieldsResult{
		Fields: fields,
	}, nil
}

// TraceFieldValues lists the values one field takes in the window. A query
// narrows them to the spans it matches. Tempo ignores a query it cannot
// use, such as one with several { }.
func (t *Tempo) TraceFieldValues(ctx context.Context, field, q string, tr TimeRange) (*TraceFieldValuesResult, error) {
	if slices.Contains(_tempoIDFields, field) {
		return &TraceFieldValuesResult{
			Values: []string{},
		}, nil
	}

	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	params := createTempoWindowParams(q, tr)
	params.Set("limit", strconv.Itoa(_maxTraceFieldValues))

	res, err := t.fetchJSON[tempoTagValuesResponse](ctx, _tempoTagPath+url.PathEscape(field)+"/values", params, nil)
	if err != nil {
		return nil, err
	}

	return &TraceFieldValuesResult{
		Values: res.values(),
	}, nil
}

// tempoTagsResponse is the answer that lists attribute names.
type tempoTagsResponse struct {
	// Scopes specifies the names of each scope.
	Scopes []struct {
		// Name specifies the scope, such as span.
		Name string `json:"name"`

		// Tags specifies the names, without the scope.
		Tags []string `json:"tags"`
	} `json:"scopes"`
}

// tempoTagValuesResponse is the answer that lists the values of a field.
type tempoTagValuesResponse struct {
	// TagValues specifies the values.
	TagValues []struct {
		// Type specifies the TraceQL type of the value.
		Type string `json:"type"`

		// Value specifies the value as text.
		Value string `json:"value"`
	} `json:"tagValues"`
}

// values returns the values as a query writes them, sorted. A field with
// keywords, such as status, can also hold numbers that a query refuses, so
// it keeps only the keywords.
func (tvr tempoTagValuesResponse) values() []string {
	keywords, others := []string{}, []string{}

	for _, tv := range tvr.TagValues {
		switch tv.Type {
		case _tempoTypeKeyword:
			keywords = append(keywords, tv.Value)
		case _tempoTypeString:
			others = append(others, strconv.Quote(tv.Value))
		default:
			others = append(others, tv.Value)
		}
	}

	values := others
	if len(keywords) > 0 {
		values = keywords
	}

	slices.SortFunc(values, strutil.CompareNatural)

	return values
}

// tempoSearchResponse is the answer to a search.
type tempoSearchResponse struct {
	// Traces specifies the traces found.
	Traces []tempoSearchTrace `json:"traces"`
}

// tempoSearchTrace is one trace a search found.
type tempoSearchTrace struct {
	// TraceID specifies the ID in hex, without its leading zeros.
	TraceID string `json:"traceID"` //nolint:tagliatelle // tempo field name

	// RootServiceName specifies the service of the root span.
	RootServiceName string `json:"rootServiceName"`

	// RootTraceName specifies the name of the root span.
	RootTraceName string `json:"rootTraceName"`

	// StartTimeUnixNano specifies when the trace started.
	StartTimeUnixNano int64 `json:"startTimeUnixNano,string"`

	// DurationMs specifies how long the trace took.
	DurationMs int64 `json:"durationMs"`
}

// summary returns the trace as a search result.
func (tst tempoSearchTrace) summary() (TraceSummary, error) {
	id, err := ParseTraceID(tst.TraceID)
	if err != nil {
		return TraceSummary{}, fmt.Errorf("decoding trace id %q: %w", tst.TraceID, err)
	}

	service := tst.RootServiceName
	if service == _tempoNoRoot {
		service = ""
	}

	return TraceSummary{
		ID:       id,
		Service:  service,
		Name:     tst.RootTraceName,
		Start:    time.Unix(0, tst.StartTimeUnixNano).UTC(),
		Duration: time.Duration(tst.DurationMs) * time.Millisecond,
	}, nil
}

// tempoTraceResponse is the answer that holds one trace.
type tempoTraceResponse struct {
	// Trace specifies the trace, empty when Tempo has none.
	Trace struct {
		// ResourceSpans specifies the spans by what produced them.
		ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
	} `json:"trace"`

	// Status specifies whether the trace is complete.
	Status string `json:"status"`
}

// trace returns the trace. Tempo repeats a resource for every batch of
// spans it received, so equal ones become one.
func (ttr tempoTraceResponse) trace(id TraceID) (*Trace, error) {
	resources := []TraceResource{}
	spans := []Span{}
	indexes := make(map[string]int)

	for _, rs := range ttr.Trace.ResourceSpans {
		index, ok := indexes[string(rs.Resource)]
		if !ok {
			res, err := rs.traceResource()
			if err != nil {
				return nil, err
			}

			index = len(resources)
			resources = append(resources, res)
			indexes[string(rs.Resource)] = index
		}

		for _, ss := range rs.ScopeSpans {
			for _, s := range ss.Spans {
				spans = append(spans, s.span(index))
			}
		}
	}

	return NewTrace(id, ttr.Status == _tempoPartial, resources, spans), nil
}

// otlpResourceSpans is the spans of one resource in OTLP JSON.
type otlpResourceSpans struct {
	// Resource specifies the resource as sent, so equal ones are found
	// without decoding each.
	Resource json.RawMessage `json:"resource"`

	// ScopeSpans specifies the spans by the library that made them.
	ScopeSpans []struct {
		// Spans specifies the spans.
		Spans []otlpSpan `json:"spans"`
	} `json:"scopeSpans"`
}

// traceResource decodes the resource.
func (ors otlpResourceSpans) traceResource() (TraceResource, error) {
	var res struct {
		// Attributes specifies the details of the resource.
		Attributes []otlpAttribute `json:"attributes"`
	}

	if len(ors.Resource) > 0 {
		if err := json.Unmarshal(ors.Resource, &res); err != nil {
			return TraceResource{}, fmt.Errorf("decoding resource: %w", err)
		}
	}

	tr := TraceResource{
		Attributes: traceAttributes(res.Attributes),
	}

	for _, ta := range tr.Attributes {
		if ta.Name == _serviceNameAttribute {
			tr.Service = ta.Value
		}
	}

	return tr, nil
}

// otlpSpan is one span in OTLP JSON, with its IDs in base64.
type otlpSpan struct {
	// SpanID specifies the span's ID.
	SpanID []byte `json:"spanId"`

	// ParentSpanID specifies the parent's ID, empty for a root.
	ParentSpanID []byte `json:"parentSpanId"`

	// Name specifies the operation.
	Name string `json:"name"`

	// Kind specifies the OTLP name of the kind.
	Kind string `json:"kind"`

	// StartTimeUnixNano specifies when the span started.
	StartTimeUnixNano uint64 `json:"startTimeUnixNano,string"`

	// EndTimeUnixNano specifies when the span ended.
	EndTimeUnixNano uint64 `json:"endTimeUnixNano,string"`

	// Attributes specifies the details of the operation.
	Attributes []otlpAttribute `json:"attributes"`

	// Events specifies what happened during the span.
	Events []otlpEvent `json:"events"`

	// Links specifies the related spans.
	Links []otlpLink `json:"links"`

	// Status specifies how the operation ended.
	Status struct {
		// Code specifies the OTLP name of the status.
		Code string `json:"code"`

		// Message specifies the reason for the status.
		Message string `json:"message"`
	} `json:"status"`
}

// span returns the span, its offsets counting from the Unix epoch.
func (os otlpSpan) span(resourceIndex int) Span {
	s := Span{
		ID:            hex.EncodeToString(os.SpanID),
		ParentID:      hex.EncodeToString(os.ParentSpanID),
		ResourceIndex: resourceIndex,
		Name:          os.Name,
		Kind:          os.kind(),
		Status:        os.status(),
		StatusMessage: os.Status.Message,
		Offset:        time.Duration(os.StartTimeUnixNano),
		Duration:      time.Duration(os.EndTimeUnixNano - os.StartTimeUnixNano),
		Attributes:    traceAttributes(os.Attributes),
		Events:        make([]SpanEvent, len(os.Events)),
		Links:         make([]SpanLink, len(os.Links)),
	}

	for i, oe := range os.Events {
		s.Events[i] = SpanEvent{
			Name:       oe.Name,
			Offset:     time.Duration(oe.TimeUnixNano),
			Attributes: traceAttributes(oe.Attributes),
		}
	}

	for i, ol := range os.Links {
		s.Links[i] = SpanLink{
			TraceID:    TraceID(hex.EncodeToString(ol.TraceID)),
			SpanID:     hex.EncodeToString(ol.SpanID),
			Attributes: traceAttributes(ol.Attributes),
		}
	}

	return s
}

// kind returns the kind the OTLP name means.
func (os otlpSpan) kind() SpanKind {
	switch os.Kind {
	case "SPAN_KIND_INTERNAL":
		return SpanKindInternal
	case "SPAN_KIND_SERVER":
		return SpanKindServer
	case "SPAN_KIND_CLIENT":
		return SpanKindClient
	case "SPAN_KIND_PRODUCER":
		return SpanKindProducer
	case "SPAN_KIND_CONSUMER":
		return SpanKindConsumer
	default:
		return SpanKindUnspecified
	}
}

// status returns the status the OTLP name means.
func (os otlpSpan) status() SpanStatus {
	switch os.Status.Code {
	case "STATUS_CODE_OK":
		return SpanStatusOK
	case "STATUS_CODE_ERROR":
		return SpanStatusError
	default:
		return SpanStatusUnset
	}
}

// otlpEvent is one event of a span in OTLP JSON.
type otlpEvent struct {
	// TimeUnixNano specifies when the event happened.
	TimeUnixNano uint64 `json:"timeUnixNano,string"`

	// Name specifies what happened.
	Name string `json:"name"`

	// Attributes specifies the details of the event.
	Attributes []otlpAttribute `json:"attributes"`
}

// otlpLink is one link of a span in OTLP JSON.
type otlpLink struct {
	// TraceID specifies the trace of the related span.
	TraceID []byte `json:"traceId"`

	// SpanID specifies the related span.
	SpanID []byte `json:"spanId"`

	// Attributes specifies the details of the link.
	Attributes []otlpAttribute `json:"attributes"`
}

// otlpAttribute is one named value in OTLP JSON.
type otlpAttribute struct {
	// Key specifies the attribute's name.
	Key string `json:"key"`

	// Value specifies the attribute's value.
	Value otlpValue `json:"value"`
}

// otlpValue is a value in OTLP JSON. One field is set, or none when the
// value is empty.
type otlpValue struct {
	// StringValue specifies a text.
	StringValue *string `json:"stringValue"`

	// BoolValue specifies true or false.
	BoolValue *bool `json:"boolValue"`

	// IntValue specifies a whole number, sent in quotes.
	IntValue json.Number `json:"intValue"`

	// DoubleValue specifies a number, or "NaN" and the infinities in quotes.
	DoubleValue json.RawMessage `json:"doubleValue"`

	// BytesValue specifies binary data in base64.
	BytesValue *string `json:"bytesValue"`

	// ArrayValue specifies a list.
	ArrayValue *struct {
		// Values specifies the elements.
		Values []otlpValue `json:"values"`
	} `json:"arrayValue"`

	// KvlistValue specifies a map.
	KvlistValue *struct {
		// Values specifies the entries.
		Values []otlpAttribute `json:"values"`
	} `json:"kvlistValue"`
}

// text returns the value as text and how to read it.
func (ov otlpValue) text() (string, TraceValueType) {
	switch {
	case ov.StringValue != nil:
		return *ov.StringValue, TraceValueTypeString
	case ov.BoolValue != nil:
		return strconv.FormatBool(*ov.BoolValue), TraceValueTypeBool
	case ov.IntValue != "":
		return ov.IntValue.String(), TraceValueTypeInt
	case ov.DoubleValue != nil:
		return strings.Trim(string(ov.DoubleValue), `"`), TraceValueTypeFloat
	case ov.BytesValue != nil:
		return *ov.BytesValue, TraceValueTypeBytes
	}

	// v1 of the package would escape <, > and &.
	enc, err := jsonv2.Marshal(ov.value(), jsonv2.Deterministic(true))
	if err != nil {
		// NOCOV: a value decoded from JSON always encodes back.
		return "null", TraceValueTypeJSON
	}

	return string(enc), TraceValueTypeJSON
}

// value returns the value as one that encodes to its JSON.
func (ov otlpValue) value() any {
	switch {
	case ov.StringValue != nil:
		return *ov.StringValue
	case ov.BoolValue != nil:
		return *ov.BoolValue
	case ov.IntValue != "":
		return ov.IntValue
	case ov.DoubleValue != nil:
		return ov.DoubleValue
	case ov.BytesValue != nil:
		return *ov.BytesValue
	case ov.ArrayValue != nil:
		list := make([]any, len(ov.ArrayValue.Values))
		for i, v := range ov.ArrayValue.Values {
			list[i] = v.value()
		}

		return list
	case ov.KvlistValue != nil:
		entries := make(map[string]any, len(ov.KvlistValue.Values))
		for _, oa := range ov.KvlistValue.Values {
			entries[oa.Key] = oa.Value.value()
		}

		return entries
	default:
		return nil
	}
}

// traceAttributes returns the attributes with their values as text.
func traceAttributes(attrs []otlpAttribute) []TraceAttribute {
	res := make([]TraceAttribute, len(attrs))

	for i, oa := range attrs {
		res[i].Name = oa.Key
		res[i].Value, res[i].Type = oa.Value.text()
	}

	return res
}

// createTempoWindowParams returns the params that scope a request to the
// window and to q. Tempo counts in whole seconds and refuses an empty
// window.
func createTempoWindowParams(q string, tr TimeRange) url.Values {
	tr = tr.WholeSeconds()
	startSec := tr.From.Unix()

	params := url.Values{
		_startParam: {strconv.FormatInt(startSec, 10)},
		_endParam:   {strconv.FormatInt(max(tr.To.Unix(), startSec+1), 10)},
	}

	if q != "" {
		params.Set("q", q)
	}

	return params
}

// traceQLField returns a field's name as a query writes it: with its scope
// in front, except for an intrinsic, which has none.
func traceQLField(scope, name string) string {
	switch {
	case scope == _tempoIntrinsicScope:
		return name
	// TraceQLStrings takes a // without quotes for a comment.
	case _traceQLNamePattern.MatchString(name) && !strings.Contains(name, "//"):
		return scope + "." + name
	default:
		return scope + `."` + _traceQLNameEscaper.Replace(name) + `"`
	}
}

// TraceQLStrings returns the parts of q, a TraceQL query, that a value is
// escaped for. A string is in double quotes or backticks, and a comment
// starts with // or /*. A # can be part of a name.
func TraceQLStrings(q string) []variable.String {
	return variable.EscapedStrings(q, `"`, []string{
		"//",
		"/*",
	}, bareWord)
}
