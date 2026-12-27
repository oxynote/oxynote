package demo

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
)

const (
	// _traceFieldName is the field that holds a span's name.
	_traceFieldName = "name"

	// _traceFieldStatus is the field that holds how a span ended.
	_traceFieldStatus = "status"

	// _traceFieldKind is the field that holds a span's side of a call.
	_traceFieldKind = "kind"

	// _traceFieldDuration is the field that holds a span's length.
	_traceFieldDuration = "duration"

	// _traceFieldService is the field that holds the service of a span.
	_traceFieldService = "resource.service.name"
)

const (
	// _traceScopeSpan starts the field of a span's own attribute.
	_traceScopeSpan = "span."

	// _traceScopeResource starts the field of a resource's attribute.
	_traceScopeResource = "resource."

	// _traceScopeAny starts a field that names no scope. It is looked up on
	// the span first, then on its resource.
	_traceScopeAny = "."
)

// _errUnsupportedTraceQuery is returned when a query uses more of TraceQL
// than the demo answers.
var _errUnsupportedTraceQuery = processor.NewInvalidQueryError(
	`the demo data source supports one { } of conditions joined by &&, on name, status, kind, duration, span.* ` +
		`and resource.*, such as { resource.service.name="deploy-bot" && status=error && duration>1m }`,
)

// _traceField matches a field the demo can filter on.
const _traceField = `(name|status|kind|duration|(?:span|resource)?\.[\w.\-/]+)`

// _traceFieldPattern matches a text that is one field.
var _traceFieldPattern = regexp.MustCompile(`^` + _traceField + `$`)

// _traceConditionPattern matches the field and the operator a condition
// starts with. The operators of two characters come first, so ">=" is not
// read as ">".
var _traceConditionPattern = regexp.MustCompile(`^\s*` + _traceField + `\s*(=~|!~|!=|>=|<=|=|>|<)\s*`)

// _traceIntrinsics are the fields that belong to TraceQL itself, with the
// kind of value each one takes.
var _traceIntrinsics = map[string]traceValueKind{
	_traceFieldName:     _traceValueString,
	_traceFieldStatus:   _traceValueKeyword,
	_traceFieldKind:     _traceValueKeyword,
	_traceFieldDuration: _traceValueDuration,
}

// _traceKeywords are the words status and kind can hold.
var _traceKeywords = map[string][]string{
	_traceFieldStatus: {
		string(processor.SpanStatusUnset),
		string(processor.SpanStatusOK),
		string(processor.SpanStatusError),
	},
	_traceFieldKind: {
		string(processor.SpanKindUnspecified),
		string(processor.SpanKindInternal),
		string(processor.SpanKindServer),
		string(processor.SpanKindClient),
		string(processor.SpanKindProducer),
		string(processor.SpanKindConsumer),
	},
}

// All available traceValueKind constants.
const (
	_traceValueString traceValueKind = iota + 1
	_traceValueInt
	_traceValueDuration
	_traceValueKeyword
)

// traceValueKind is the type of a TraceQL value. Values of two kinds never
// compare.
type traceValueKind int

// traceValue is one value of TraceQL.
type traceValue struct {
	// kind is the value's type.
	kind traceValueKind

	// text holds a string or a keyword.
	text string

	// number holds a whole number, or a duration in nanoseconds.
	number int64
}

// String returns the value as a query writes it.
func (tv traceValue) String() string {
	switch tv.kind {
	case _traceValueString:
		return strconv.Quote(tv.text)
	case _traceValueInt:
		return strconv.FormatInt(tv.number, 10)
	case _traceValueDuration:
		return time.Duration(tv.number).String()
	default:
		return tv.text
	}
}

// traceCondition compares one field of a span with a value.
type traceCondition struct {
	// field is the field as a query writes it, such as span.user.
	field string

	// op is the operator.
	op string

	// value is what the field is compared with.
	value traceValue

	// re is what a regexp operator matches the field against.
	re *regexp.Regexp
}

// matches reports whether the condition holds for the field's value.
func (tc traceCondition) matches(v traceValue) bool {
	if v.kind != tc.value.kind {
		return false
	}

	order := cmp.Or(cmp.Compare(v.number, tc.value.number), strings.Compare(v.text, tc.value.text))

	switch tc.op {
	case "=~":
		return tc.re.MatchString(v.text)
	case "!~":
		return !tc.re.MatchString(v.text)
	case "=":
		return order == 0
	case "!=":
		return order != 0
	case ">":
		return order > 0
	case ">=":
		return order >= 0
	case "<":
		return order < 0
	default:
		return order <= 0
	}
}

// traceQuery is a TraceQL query of the subset the demo answers. It matches
// a trace when one of its spans meets every condition.
type traceQuery []traceCondition

// matches reports whether the query matches the trace.
func (tq traceQuery) matches(t *processor.Trace) bool {
	return slices.ContainsFunc(t.Spans, func(s processor.Span) bool {
		for _, tc := range tq {
			if v, ok := spanValue(t, s, tc.field); !ok || !tc.matches(v) {
				return false
			}
		}

		return true
	})
}

// canMatch reports whether any trace of the source can match. All of them
// share a service, and only a source that fails has spans with an error.
func (tq traceQuery) canMatch(ls logSource) bool {
	for _, tc := range tq {
		switch tc.field {
		case _traceFieldService:
			service := traceValue{
				kind: _traceValueString,
				text: ls.service,
			}
			if !tc.matches(service) {
				return false
			}
		case _traceFieldStatus:
			unset := traceValue{
				kind: _traceValueKeyword,
				text: string(processor.SpanStatusUnset),
			}
			if !ls.fails() && !tc.matches(unset) {
				return false
			}
		}
	}

	return true
}

// spanValue returns the value a field has on a span of the trace, and
// whether it has one.
func spanValue(t *processor.Trace, s processor.Span, field string) (traceValue, bool) {
	switch field {
	case _traceFieldName:
		return traceValue{
			kind: _traceValueString,
			text: s.Name,
		}, true
	case _traceFieldStatus:
		return traceValue{
			kind: _traceValueKeyword,
			text: string(s.Status),
		}, true
	case _traceFieldKind:
		return traceValue{
			kind: _traceValueKeyword,
			text: string(s.Kind),
		}, true
	case _traceFieldDuration:
		return traceValue{
			kind:   _traceValueDuration,
			number: int64(s.Duration),
		}, true
	}

	resource := t.Resources[s.ResourceIndex].Attributes

	if name, ok := strings.CutPrefix(field, _traceScopeSpan); ok {
		return attributeValue(s.Attributes, name)
	}

	if name, ok := strings.CutPrefix(field, _traceScopeResource); ok {
		return attributeValue(resource, name)
	}

	name, ok := strings.CutPrefix(field, _traceScopeAny)
	if !ok {
		return traceValue{}, false
	}

	if v, ok := attributeValue(s.Attributes, name); ok {
		return v, true
	}

	return attributeValue(resource, name)
}

// attributeValue returns the value of the named attribute, and whether the
// list holds it.
func attributeValue(attrs []processor.TraceAttribute, name string) (traceValue, bool) {
	for _, a := range attrs {
		if a.Name != name {
			continue
		}

		if a.Type != processor.TraceValueTypeInt {
			return traceValue{
				kind: _traceValueString,
				text: a.Value,
			}, true
		}

		n, err := strconv.ParseInt(a.Value, 10, 64)

		return traceValue{
			kind:   _traceValueInt,
			number: n,
		}, err == nil
	}

	return traceValue{}, false
}

// parseTraceQuery parses a query of the subset the demo answers.
func parseTraceQuery(q string) (traceQuery, error) {
	q, err := stripTraceComments(q)
	if err != nil {
		return nil, err
	}

	q = strings.TrimSpace(q)
	if len(q) < 2 || q[0] != '{' || q[len(q)-1] != '}' {
		return nil, _errUnsupportedTraceQuery
	}

	q = strings.TrimSpace(q[1 : len(q)-1])
	if q == "" {
		return nil, nil
	}

	var tq traceQuery

	for {
		tc, rest, err := parseTraceCondition(q)
		if err != nil {
			return nil, err
		}

		tq = append(tq, tc)

		if rest == "" {
			return tq, nil
		}

		var ok bool

		q, ok = strings.CutPrefix(rest, "&&")
		if !ok {
			return nil, _errUnsupportedTraceQuery
		}
	}
}

// stripTraceComments replaces each // and /* */ comment of a query with a
// space, as Tempo reads them. A comment inside quotes is text.
func stripTraceComments(q string) (string, error) {
	var b strings.Builder

	for q != "" {
		switch {
		case q[0] == '"' || q[0] == '`':
			_, rest, err := readString(q)
			if err != nil {
				return "", err
			}

			b.WriteString(q[:len(q)-len(rest)])
			q = rest
		case strings.HasPrefix(q, "//"):
			_, q, _ = strings.Cut(q, "\n")

			b.WriteByte(' ')
		case strings.HasPrefix(q, "/*"):
			_, q, _ = strings.Cut(q[2:], "*/")

			b.WriteByte(' ')
		default:
			b.WriteByte(q[0])
			q = q[1:]
		}
	}

	return b.String(), nil
}

// parseTraceCondition parses the condition s starts with and returns it and
// what follows it.
func parseTraceCondition(s string) (traceCondition, string, error) {
	m := _traceConditionPattern.FindStringSubmatch(s)
	if m == nil {
		return traceCondition{}, "", _errUnsupportedTraceQuery
	}

	tc := traceCondition{
		field: m[1],
		op:    m[2],
	}

	value, rest, err := readTraceValue(s[len(m[0]):])
	if err != nil {
		return traceCondition{}, "", err
	}

	tc.value = value

	if !tc.valid() {
		return traceCondition{}, "", _errUnsupportedTraceQuery
	}

	if tc.op == "=~" || tc.op == "!~" {
		// TraceQL matches the whole value, not a part of it.
		tc.re, err = regexp.Compile("^(?:" + value.text + ")$")
		if err != nil {
			return traceCondition{}, "", processor.NewInvalidQueryError(err.Error())
		}
	}

	return tc, trimSpace(rest), nil
}

// valid reports whether the field takes the value and the value takes the
// operator.
func (tc traceCondition) valid() bool {
	kind, ok := _traceIntrinsics[tc.field]
	if ok && kind != tc.value.kind {
		return false
	}

	switch tc.value.kind {
	case _traceValueString:
		return true
	case _traceValueKeyword:
		return (tc.op == "=" || tc.op == "!=") && slices.Contains(_traceKeywords[tc.field], tc.value.text)
	default:
		return tc.op != "=~" && tc.op != "!~"
	}
}

// readTraceValue reads the value s starts with, and returns it and what
// follows it.
func readTraceValue(s string) (traceValue, string, error) {
	if strings.HasPrefix(s, `"`) || strings.HasPrefix(s, "`") {
		text, rest, err := readString(s)

		return traceValue{
			kind: _traceValueString,
			text: text,
		}, rest, err
	}

	word, rest := s, ""
	if end := strings.IndexAny(s, " \t\r\n&|"); end >= 0 {
		word, rest = s[:end], s[end:]
	}

	if n, err := strconv.ParseInt(word, 10, 64); err == nil {
		return traceValue{
			kind:   _traceValueInt,
			number: n,
		}, rest, nil
	}

	if d, err := time.ParseDuration(word); err == nil {
		return traceValue{
			kind:   _traceValueDuration,
			number: int64(d),
		}, rest, nil
	}

	return traceValue{
		kind: _traceValueKeyword,
		text: word,
	}, rest, nil
}
