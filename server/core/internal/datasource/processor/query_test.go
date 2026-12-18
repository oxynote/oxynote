package processor

import (
	"cmp"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
)

func Test_ChartType_UnmarshalText(t *testing.T) {
	cc := map[string]struct {
		Text   string
		Result ChartType
		Err    error
	}{
		"Line chart":         {Text: "line_chart", Result: ChartTypeLine},
		"Bar chart":          {Text: "bar_chart", Result: ChartTypeBar},
		"Gauge chart":        {Text: "gauge_chart", Result: ChartTypeGauge},
		"Empty chart type":   {Text: "", Err: assert.AnError},
		"Unknown chart type": {Text: "bogus", Err: assert.AnError},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var ct ChartType

			err := ct.UnmarshalText([]byte(c.Text))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, ct)
		})
	}
}

func Test_ChartType_IsValid(t *testing.T) {
	cc := map[string]struct {
		ChartType ChartType
		Result    bool
	}{
		"Line chart": {
			ChartType: ChartTypeLine,
			Result:    true,
		},
		"Bar chart": {
			ChartType: ChartTypeBar,
			Result:    true,
		},
		"Gauge chart": {
			ChartType: ChartTypeGauge,
			Result:    true,
		},
		"Empty chart type": {
			ChartType: ChartType(""),
		},
		"Unknown chart type": {
			ChartType: ChartType("bogus"),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.ChartType.IsValid())
		})
	}
}

func Test_ChartType_Validate(t *testing.T) {
	cc := map[string]struct {
		ChartType ChartType
		Err       error
	}{
		"Line chart":         {ChartType: ChartTypeLine},
		"Bar chart":          {ChartType: ChartTypeBar},
		"Gauge chart":        {ChartType: ChartTypeGauge},
		"Empty chart type":   {Err: ErrInvalidChartType},
		"Unknown chart type": {ChartType: ChartType("bogus"), Err: ErrInvalidChartType},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.ChartType.Validate())
		})
	}
}

func Test_QueryResult_HasData(t *testing.T) {
	t.Parallel()

	withPoints := []QueryResultSeries{
		{Labels: map[string]string{"instance": "web-1"}, Metrics: [][2]any{{1700000000, 1.0}}},
	}

	cc := map[string]struct {
		Result   *QueryResult
		Expected bool
	}{
		"A series carrying a point": {
			Result:   &QueryResult{Status: QueryStatusOK, Data: withPoints},
			Expected: true,
		},
		"One empty series beside a full one": {
			Result: &QueryResult{
				Status: QueryStatusOK,
				Data:   append([]QueryResultSeries{{Labels: map[string]string{}}}, withPoints...),
			},
			Expected: true,
		},
		"A series carrying no points": {
			Result: &QueryResult{
				Status: QueryStatusOK,
				Data:   []QueryResultSeries{{Labels: map[string]string{}}},
			},
		},
		"No series at all": {
			Result: &QueryResult{Status: QueryStatusOK},
		},
		"Points under a status that is not ok": {
			Result: &QueryResult{Status: QueryStatusChartAndDataMismatch, Data: withPoints},
		},
		"No data at all": {
			Result: &QueryResult{Status: QueryStatusNoData},
		},
		"No result at all": {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Expected, c.Result.HasData())
		})
	}
}

func Test_isValidValue(t *testing.T) {
	cc := map[string]struct {
		Value  float64
		Result bool
	}{
		"Valid value": {
			Value:  42.5,
			Result: true,
		},
		"NaN value": {
			Value: math.NaN(),
		},
		"Positive infinity": {
			Value: math.Inf(1),
		},
		"Negative infinity": {
			Value: math.Inf(-1),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, isValidValue(c.Value))
		})
	}
}

func Test_NewInvalidQueryError(t *testing.T) {
	t.Parallel()

	assert.Equal(
		t,
		invalidQueryError{err: errutil.New(http.StatusBadRequest, "query.error", "boom")},
		NewInvalidQueryError("boom"),
	)
}

func Test_wordAround(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Query string
		At    int
		From  int
		To    int
	}{
		"Whole text":       {Query: "ab", At: 1, From: 0, To: 2},
		"Inside of a text": {Query: "a bcd e", At: 3, From: 2, To: 5},
		"No word":          {Query: "a  b", At: 2, From: 2, To: 2},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			from, to := wordAround(c.Query, c.At, func(i int) bool { return c.Query[i] != ' ' })
			assert.Equal(t, c.From, from)
			assert.Equal(t, c.To, to)
		})
	}
}

func Test_bareWord(t *testing.T) {
	t.Parallel()

	part := bareWord("up > a_$v:b - 1", 7)
	assert.Equal(t, 5, part.From)
	assert.Equal(t, 11, part.To)
	assert.True(t, part.Whole)
	assert.Equal(t, "one word or number", part.Needs)

	cc := map[string]struct {
		// Query is "up > $v" when empty.
		Query  string
		Value  string
		Result string
		Err    error
	}{
		"Name":                          {Value: "job:http_requests:rate5m", Result: "up > job:http_requests:rate5m"},
		"Name with a dot":               {Value: "http.requests", Result: "up > http.requests"},
		"Name with a letter like é":     {Query: "é_$v", Value: "ü", Result: "é_ü"},
		"Number":                        {Value: "1_000", Result: "up > 1_000"},
		"Negative number":               {Value: "-1.5", Result: "up > -1.5"},
		"Exponent":                      {Value: "1.5e-5", Result: "up > 1.5e-5"},
		"Hexadecimal":                   {Value: "0x1e", Result: "up > 0x1e"},
		"Infinity":                      {Value: "+Inf", Result: "up > +Inf"},
		"Duration":                      {Value: "1h30m", Result: "up > 1h30m"},
		"Duration with a Greek letter":  {Value: "5µs", Result: "up > 5µs"},
		"Duration and step":             {Query: "up[$v]", Value: "1h:5m", Result: "up[1h:5m]"},
		"Size":                          {Value: "10KB", Result: "up > 10KB"},
		"Macro":                         {Query: "up[$v:1m]", Value: "$__range", Result: "up[$__range:1m]"},
		"Spaces around the value":       {Value: " 5\n", Result: "up > 5"},
		"Part of a name":                {Query: "up_$v:rate5m", Value: "5xx", Result: "up_5xx:rate5m"},
		"Part of a number":              {Query: "up > 0.$v", Value: "5", Result: "up > 0.5"},
		"Unknown macro":                 {Query: "a / $v", Value: "$__intervalor", Err: assert.AnError},
		"Braced macro after it":         {Query: "up[$v:${__interval}]", Value: "5m", Result: "up[5m:${__interval}]"},
		"Step left out":                 {Query: "up[$v:]", Value: "5m", Result: "up[5m:]"},
		"Two references":                {Query: "up_$v$v", Value: "5", Result: "up_55"},
		"Empty":                         {Err: assert.AnError},
		"Two words":                     {Value: "prod eu", Err: assert.AnError},
		"Second operand":                {Value: "0 or secret", Err: assert.AnError},
		"Number that ends in a keyword": {Value: "5or", Err: assert.AnError},
		"Size that ends in a keyword":   {Value: "5KBor", Err: assert.AnError},
		"Keyword after a number":        {Query: "up > 5$v", Value: "or", Err: assert.AnError},
		"Subtraction":                   {Value: "up-secret", Err: assert.AnError},
		"Subtraction of a number":       {Value: "1-2", Err: assert.AnError},
		"Subtraction from a hex number": {Value: "0xe-5", Err: assert.AnError},
		"Negated name":                  {Value: "-secret", Err: assert.AnError},
		"Sign after a name":             {Query: "up_$v", Value: "-1", Err: assert.AnError},
		"Sign after a number":           {Query: "up > 5$v", Value: "+1", Err: assert.AnError},
		"Sign of an exponent in a name": {Query: "up_$v", Value: "1e-5", Err: assert.AnError},
		"Sign before a name":            {Query: "$v:rate5m", Value: "-inf", Err: assert.AnError},
		"Open exponent":                 {Query: "up > $v-5", Value: "100e", Err: assert.AnError},
		"Open exponent after a number":  {Query: "up > 1$v-5", Value: "e", Err: assert.AnError},
		"Open exponent of a hex number": {Query: "up > $v-5", Value: "0x1p", Err: assert.AnError},
		"Modifier of a comparison":      {Value: "Bool", Err: assert.AnError},
		"Comment":                       {Value: "5#", Err: assert.AnError},
		"Matcher":                       {Value: `job="api"`, Err: assert.AnError},
		"Closed bracket":                {Value: "up)", Err: assert.AnError},
		"List":                          {Value: "job,instance", Err: assert.AnError},
		"Pipe":                          {Value: "5|json", Err: assert.AnError},
		"Quote":                         {Value: `"`, Err: assert.AnError},
		"Reference":                     {Value: "$v", Err: assert.AnError},
		"Second line":                   {Value: "5\n6", Err: assert.AnError},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			quoted := func(q string) []variable.String {
				return []variable.String{bareWord(q, strings.Index(q, "$v"))}
			}

			res, err := variable.Substitute(map[string]string{"v": c.Value}, quoted, cmp.Or(c.Query, "up > $v"))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, []string{c.Result}, res)
		})
	}
}
