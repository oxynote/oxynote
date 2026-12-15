package processor

import (
	"math"
	"net/http"
	"testing"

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

func Test_tokenBounds(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Query string
		At    int
		More  string
		From  int
		To    int
	}{
		"Reference on its own":     {Query: "a $b c", At: 2, From: 2, To: 4},
		"Reference in a word":      {Query: "(a_$b$c)", At: 3, From: 1, To: 7},
		"Byte that ends the token": {Query: "a:$b:c", At: 2, From: 2, To: 4},
		"Byte of more":             {Query: "a:$b:c", At: 2, More: ":", From: 0, To: 6},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			from, to := tokenBounds(c.Query, c.At, c.More)
			assert.Equal(t, c.From, from)
			assert.Equal(t, c.To, to)
		})
	}
}

func Test_isNumberValue(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Value  string
		Result bool
	}{
		"Integer":         {Value: "5", Result: true},
		"Negative number": {Value: "-1.5", Result: true},
		"Leading dot":     {Value: ".5", Result: true},
		"Exponent":        {Value: "1e-5", Result: true},
		"Duration":        {Value: "1h30m", Result: true},
		"Size":            {Value: "10KB", Result: true},
		"Name":            {Value: "prod"},
		"Status class":    {Value: "5xx"},
		"Negative name":   {Value: "-prod"},
		"Expression":      {Value: "1-2"},
		"Two words":       {Value: "5 m"},
		"Minus":           {Value: "-"},
		"Empty":           {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, isNumberValue(c.Value))
		})
	}
}

func Test_isRangeValue(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Value  string
		Result bool
	}{
		"Duration":             {Value: "5m", Result: true},
		"Duration and step":    {Value: "1h:5m", Result: true},
		"Duration and no step": {Value: "1h:", Result: true},
		"Placeholder":          {Value: "$__range:5m", Result: true},
		"Preset":               {Value: "last_24_hours"},
		"Two words as a step":  {Value: "1h:a b"},
		"Empty":                {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, isRangeValue(c.Value))
		})
	}
}
