package demo

import (
	"regexp"
	"testing"
	"time"

	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_traceValue_String(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Value  traceValue
		Result string
	}{
		"String":   {Value: traceValue{kind: _traceValueString, text: `say "hi"`}, Result: `"say \"hi\""`},
		"Int":      {Value: traceValue{kind: _traceValueInt, number: 200}, Result: "200"},
		"Duration": {Value: traceValue{kind: _traceValueDuration, number: int64(1500 * time.Millisecond)}, Result: "1.5s"},
		"Keyword":  {Value: traceValue{kind: _traceValueKeyword, text: "error"}, Result: "error"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Value.String())
		})
	}
}

func Test_traceCondition_matches(t *testing.T) {
	text := func(s string) traceValue { return traceValue{kind: _traceValueString, text: s} }
	number := func(n int64) traceValue { return traceValue{kind: _traceValueInt, number: n} }
	ada := regexp.MustCompile("^(?:ada)$")

	cc := map[string]struct {
		Condition traceCondition
		Value     traceValue
		Result    bool
	}{
		"Another kind of value": {
			Condition: traceCondition{op: "!=", value: number(200)},
			Value:     text("ada"),
		},
		"Regexp that matches": {
			Condition: traceCondition{op: "=~", value: text("ada"), re: ada},
			Value:     text("ada"),
			Result:    true,
		},
		"Regexp that does not match": {
			Condition: traceCondition{op: "=~", value: text("ada"), re: ada},
			Value:     text("ken"),
		},
		"Negated regexp that matches": {
			Condition: traceCondition{op: "!~", value: text("ada"), re: ada},
			Value:     text("ada"),
		},
		"Negated regexp that does not match": {
			Condition: traceCondition{op: "!~", value: text("ada"), re: ada},
			Value:     text("ken"),
			Result:    true,
		},
		"Equal": {
			Condition: traceCondition{op: "=", value: text("ada")},
			Value:     text("ada"),
			Result:    true,
		},
		"Equal to another value": {
			Condition: traceCondition{op: "=", value: text("ada")},
			Value:     text("ken"),
		},
		"Not equal": {
			Condition: traceCondition{op: "!=", value: text("ada")},
			Value:     text("ken"),
			Result:    true,
		},
		"Greater": {
			Condition: traceCondition{op: ">", value: number(5)},
			Value:     number(6),
			Result:    true,
		},
		"Greater than itself": {
			Condition: traceCondition{op: ">", value: number(5)},
			Value:     number(5),
		},
		"Greater or equal": {
			Condition: traceCondition{op: ">=", value: number(5)},
			Value:     number(5),
			Result:    true,
		},
		"Less": {
			Condition: traceCondition{op: "<", value: number(5)},
			Value:     number(4),
			Result:    true,
		},
		"Less than itself": {
			Condition: traceCondition{op: "<", value: number(5)},
			Value:     number(5),
		},
		"Less or equal": {
			Condition: traceCondition{op: "<=", value: number(5)},
			Value:     number(5),
			Result:    true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.Result, c.Condition.matches(c.Value))
		})
	}
}

// stubTrace returns a trace of two spans, one of which failed.
func stubTrace() *processor.Trace {
	return processor.NewTrace("ab", false, []processor.TraceResource{{
		Service:    "deploy-bot",
		Attributes: []processor.TraceAttribute{stringAttribute("service.name", "deploy-bot")},
	}}, []processor.Span{
		{
			ID:         "a",
			Name:       "root",
			Kind:       processor.SpanKindServer,
			Status:     processor.SpanStatusUnset,
			Duration:   2 * time.Second,
			Attributes: []processor.TraceAttribute{stringAttribute("user", "ada")},
		},
		{
			ID:         "b",
			Name:       "call",
			Kind:       processor.SpanKindClient,
			Status:     processor.SpanStatusError,
			Offset:     time.Second,
			Duration:   time.Second,
			Attributes: httpAttributes("GET"),
		},
	})
}

func Test_traceQuery_matches(t *testing.T) {
	cc := map[string]struct {
		Query  string
		Result bool
	}{
		"No conditions": {
			Query:  `{}`,
			Result: true,
		},
		"One span meets every condition": {
			Query:  `{ status = error && kind = client && duration < 2s && span.http.response.status_code >= 200 }`,
			Result: true,
		},
		"Two spans meet one condition each": {
			Query: `{ status = error && span.user = "ada" }`,
		},
		"Missing attribute is not unequal": {
			Query: `{ span.nope != "ada" }`,
		},
		"Regexp of a part of the value": {
			Query: `{ name =~ "roo" }`,
		},
		"Regexp of the whole value": {
			Query:  `{ name =~ "ro.*" }`,
			Result: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tq, err := parseTraceQuery(c.Query)
			require.NoError(t, err)

			assert.Equal(t, c.Result, tq.matches(stubTrace()))
		})
	}
}

func Test_traceQuery_canMatch(t *testing.T) {
	info := logSource{service: "deploy-bot", level: processor.LogLevelInfo}
	failing := logSource{service: "deploy-bot", level: processor.LogLevelError}

	cc := map[string]struct {
		Query  string
		Source logSource
		Result bool
	}{
		"Other conditions":             {Query: `{ name = "x" }`, Source: info, Result: true},
		"Its service":                  {Query: `{ resource.service.name = "deploy-bot" }`, Source: info, Result: true},
		"Another service":              {Query: `{ resource.service.name = "calendar" }`, Source: info},
		"Error on a source that fails": {Query: `{ status = error }`, Source: failing, Result: true},
		"Error on one that does not":   {Query: `{ status = error }`, Source: info},
		"No error on one that does not": {
			Query:  `{ status != error }`,
			Source: info,
			Result: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tq, err := parseTraceQuery(c.Query)
			require.NoError(t, err)

			assert.Equal(t, c.Result, tq.canMatch(c.Source))
		})
	}
}

func Test_spanValue(t *testing.T) {
	trace := stubTrace()

	cc := map[string]struct {
		Field string
		Value traceValue
		OK    bool
	}{
		"Name":     {Field: "name", Value: traceValue{kind: _traceValueString, text: "root"}, OK: true},
		"Status":   {Field: "status", Value: traceValue{kind: _traceValueKeyword, text: "unset"}, OK: true},
		"Kind":     {Field: "kind", Value: traceValue{kind: _traceValueKeyword, text: "server"}, OK: true},
		"Duration": {Field: "duration", Value: traceValue{kind: _traceValueDuration, number: 2e9}, OK: true},
		"Attribute of the span": {
			Field: "span.user",
			Value: traceValue{kind: _traceValueString, text: "ada"},
			OK:    true,
		},
		"Attribute of the resource": {
			Field: "resource.service.name",
			Value: traceValue{kind: _traceValueString, text: "deploy-bot"},
			OK:    true,
		},
		"Attribute of either, on the span": {
			Field: ".user",
			Value: traceValue{kind: _traceValueString, text: "ada"},
			OK:    true,
		},
		"Attribute of either, on the resource": {
			Field: ".service.name",
			Value: traceValue{kind: _traceValueString, text: "deploy-bot"},
			OK:    true,
		},
		"Attribute in the other scope": {Field: "span.service.name"},
		"Field without a scope":        {Field: "user"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			v, ok := spanValue(trace, trace.Spans[0], c.Field)
			assert.Equal(t, c.OK, ok)
			assert.Equal(t, c.Value, v)
		})
	}
}

func Test_attributeValue(t *testing.T) {
	t.Parallel()

	attrs := httpAttributes("GET")

	v, ok := attributeValue(attrs, "http.request.method")
	assert.True(t, ok)
	assert.Equal(t, traceValue{kind: _traceValueString, text: "GET"}, v)

	v, ok = attributeValue(attrs, "http.response.status_code")
	assert.True(t, ok)
	assert.Equal(t, traceValue{kind: _traceValueInt, number: 200}, v)

	_, ok = attributeValue(attrs, "nope")
	assert.False(t, ok)
}

func Test_parseTraceQuery(t *testing.T) {
	user := traceCondition{field: "span.user", op: "=", value: traceValue{kind: _traceValueString, text: "ada"}}

	cc := map[string]struct {
		Query  string
		Result traceQuery
		Err    error
	}{
		"Empty query":             {Query: ``, Err: _errUnsupportedTraceQuery},
		"Single brace":            {Query: `{`, Err: _errUnsupportedTraceQuery},
		"No opening brace":        {Query: `(status = error }`, Err: _errUnsupportedTraceQuery},
		"No closing brace":        {Query: `{ span.count > 10`, Err: _errUnsupportedTraceQuery},
		"Query with a pipeline":   {Query: `{} | count() > 2`, Err: _errUnsupportedTraceQuery},
		"Two groups of spans":     {Query: `{ span.user="ada" } && { span.user="ada" }`, Err: _errUnsupportedTraceQuery},
		"Conditions joined by or": {Query: `{ span.user="ada" || span.user="ken" }`, Err: _errUnsupportedTraceQuery},
		"Nothing after the and":   {Query: `{ span.user="ada" && }`, Err: _errUnsupportedTraceQuery},
		"Broken condition":        {Query: `{ span.user="ada" && user="ada" }`, Err: _errUnsupportedTraceQuery},
		"No conditions":           {Query: " { }\n"},
		"One condition":           {Query: `{span.user="ada"}`, Result: traceQuery{user}},
		"Query with comments": {
			Query:  "{ /* who */ span.user=\"ada\" } // all\n",
			Result: traceQuery{user},
		},
		"Brace inside a text": {
			Query: `{ name = "} && {" }`,
			Result: traceQuery{
				{field: "name", op: "=", value: traceValue{kind: _traceValueString, text: "} && {"}},
			},
		},
		"Several conditions": {
			Query: "{ status=error&&span.user = `ada`\n&& duration >= 1.5s }",
			Result: traceQuery{
				{field: "status", op: "=", value: traceValue{kind: _traceValueKeyword, text: "error"}},
				user,
				{field: "duration", op: ">=", value: traceValue{kind: _traceValueDuration, number: 15e8}},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := parseTraceQuery(c.Query)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_stripTraceComments(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Query  string
		Result string
		Err    error
	}{
		"Unterminated string":   {Query: `{ name = "a }`, Err: assert.AnError},
		"No comments":           {Query: `{ name = "a" }`, Result: `{ name = "a" }`},
		"Line comment":          {Query: "{ } // all\n", Result: "{ }  "},
		"Line comment at end":   {Query: "{ } // all", Result: "{ }  "},
		"Block comment":         {Query: "{ /* a\nb */ }", Result: "{   }"},
		"Unterminated block":    {Query: "{ } /* all", Result: "{ }  "},
		"Comment inside quotes": {Query: "{ name = \"//a\" && name = `/*b` }", Result: "{ name = \"//a\" && name = `/*b` }"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := stripTraceComments(c.Query)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_parseTraceCondition(t *testing.T) {
	cc := map[string]struct {
		Condition string
		Result    traceCondition
		Rest      string
		Err       error
	}{
		"Field without a scope": {
			Condition: `user = "ada"`,
			Err:       _errUnsupportedTraceQuery,
		},
		"Text that does not end": {
			Condition: `span.user = "ada`,
			Err:       processor.NewInvalidQueryError("unterminated string"),
		},
		"Status in quotes": {
			Condition: `status = "error"`,
			Err:       _errUnsupportedTraceQuery,
		},
		"Regexp that does not compile": {
			Condition: `name =~ "("`,
			Err:       processor.NewInvalidQueryError("error parsing regexp: missing closing ): `^(?:()$`"),
		},
		"Regexp": {
			Condition: `name !~ "POST .*" && kind = server`,
			Result: traceCondition{
				field: "name",
				op:    "!~",
				value: traceValue{kind: _traceValueString, text: "POST .*"},
				re:    regexp.MustCompile("^(?:POST .*)$"),
			},
			Rest: "&& kind = server",
		},
		"Duration": {
			Condition: `duration <= 5s`,
			Result: traceCondition{
				field: "duration",
				op:    "<=",
				value: traceValue{kind: _traceValueDuration, number: 5e9},
			},
		},
		"Number": {
			Condition: `.http.response.status_code>=500`,
			Result: traceCondition{
				field: ".http.response.status_code",
				op:    ">=",
				value: traceValue{kind: _traceValueInt, number: 500},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, rest, err := parseTraceCondition(c.Condition)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
			assert.Equal(t, c.Rest, rest)
		})
	}
}

func Test_traceCondition_valid(t *testing.T) {
	keyword := func(s string) traceValue { return traceValue{kind: _traceValueKeyword, text: s} }

	cc := map[string]struct {
		Condition traceCondition
		Result    bool
	}{
		"Name with a number":          {Condition: traceCondition{field: "name", op: "=", value: traceValue{kind: _traceValueInt}}},
		"Name with a text":            {Condition: traceCondition{field: "name", op: "=~", value: traceValue{kind: _traceValueString}}, Result: true},
		"Status with its word":        {Condition: traceCondition{field: "status", op: "!=", value: keyword("ok")}, Result: true},
		"Status with a word of kind":  {Condition: traceCondition{field: "status", op: "=", value: keyword("server")}},
		"Order of words":              {Condition: traceCondition{field: "status", op: ">", value: keyword("ok")}},
		"Attribute with a word":       {Condition: traceCondition{field: "span.user", op: "=", value: keyword("true")}},
		"Attribute with a number":     {Condition: traceCondition{field: "span.count", op: ">", value: traceValue{kind: _traceValueInt}}, Result: true},
		"Negated regexp of a number":  {Condition: traceCondition{field: "span.count", op: "!~", value: traceValue{kind: _traceValueInt}}},
		"Regexp of a number":          {Condition: traceCondition{field: "span.count", op: "=~", value: traceValue{kind: _traceValueInt}}},
		"Duration with a duration":    {Condition: traceCondition{field: "duration", op: "<", value: traceValue{kind: _traceValueDuration}}, Result: true},
		"Duration with a bare number": {Condition: traceCondition{field: "duration", op: "<", value: traceValue{kind: _traceValueInt}}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.Result, c.Condition.valid())
		})
	}
}

func Test_readTraceValue(t *testing.T) {
	cc := map[string]struct {
		Text   string
		Result traceValue
		Rest   string
		Err    error
	}{
		"Text that does not end": {
			Text: `"ada`,
			Err:  processor.NewInvalidQueryError("unterminated string"),
		},
		"Text in quotes": {
			Text:   `"a \"b\" }" && x`,
			Result: traceValue{kind: _traceValueString, text: `a "b" }`},
			Rest:   " && x",
		},
		"Text in backticks": {
			Text:   "`a\\b`",
			Result: traceValue{kind: _traceValueString, text: `a\b`},
		},
		"Number": {
			Text:   "-5&&x",
			Result: traceValue{kind: _traceValueInt, number: -5},
			Rest:   "&&x",
		},
		"Duration": {
			Text:   "1h30m",
			Result: traceValue{kind: _traceValueDuration, number: int64(90 * time.Minute)},
		},
		"Word": {
			Text:   "error || x",
			Result: traceValue{kind: _traceValueKeyword, text: "error"},
			Rest:   " || x",
		},
		"Nothing": {
			Result: traceValue{kind: _traceValueKeyword},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, rest, err := readTraceValue(c.Text)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
			assert.Equal(t, c.Rest, rest)
		})
	}
}
