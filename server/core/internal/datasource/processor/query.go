package processor

import (
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

// ErrInvalidChartType is returned when a chart type is not one the
// processors draw.
var ErrInvalidChartType = errutil.New(http.StatusBadRequest, "chart_type.invalid", fmt.Sprintf("invalid chart type, must be %s, %s or %s", ChartTypeLine, ChartTypeBar, ChartTypeGauge))

// _quantity is the pattern of a number with units, such as 1h30m or 10KB,
// or of a macro that stands for one. Units that LogQL and MetricsQL do not
// know are left out, as they read 5or as "5 or". A lone e is left out too,
// or a sign that follows it would become its exponent.
const _quantity = `(?:(?:[0-9.]+(?:[nu\x{b5}\x{3bc}m]s|[smhdwyi]|[kmgtp]i?b?|ei|ei?b|b))+|[0-9.]+|\$__[a-z_]+)`

// _bareWordPattern matches a name, a number, or a quantity with an optional
// step after it.
var _bareWordPattern = regexp.MustCompile(
	`(?i)^(?:[\p{L}_:][\p{L}0-9_:.]*|[+\-]?(?:inf|0x[0-9a-f]+|[0-9._]+(?:e[+\-]?[0-9]+)?)|[+\-]?` +
		_quantity + `(?::` + _quantity + `?)?)$`,
)

// ChartType represents the type of chart visualization.
type ChartType string

const (
	// ChartTypeLine represents a line chart visualization.
	ChartTypeLine ChartType = "line_chart"

	// ChartTypeBar represents a bar chart visualization.
	ChartTypeBar ChartType = "bar_chart"

	// ChartTypeGauge represents a gauge chart visualization.
	ChartTypeGauge ChartType = "gauge_chart"
)

// IsValid checks if the chart type is valid.
func (ct ChartType) IsValid() bool {
	switch ct {
	case ChartTypeLine, ChartTypeBar, ChartTypeGauge:
		return true
	default:
		return false
	}
}

// Validate reports whether the chart type is one the processors draw;
// the empty one is not.
func (ct ChartType) Validate() error {
	if !ct.IsValid() {
		return ErrInvalidChartType
	}

	return nil
}

// UnmarshalText parses a chart type, refusing anything but the known
// kinds so a bad value is reported where it is decoded.
func (ct *ChartType) UnmarshalText(text []byte) error {
	v := ChartType(text)
	if !v.IsValid() {
		return fmt.Errorf("chart type must be one of %s, %s, %s, got %q", ChartTypeLine, ChartTypeBar, ChartTypeGauge, text)
	}

	*ct = v

	return nil
}

// QueryStatus represents the status of a query result.
type QueryStatus string

const (
	// QueryStatusOK indicates a successful query with valid data.
	QueryStatusOK QueryStatus = "ok"

	// QueryStatusNoData indicates the query returned no data.
	QueryStatusNoData QueryStatus = "no-data"

	// QueryStatusTypeNotSelected indicates no chart type was specified.
	QueryStatusTypeNotSelected QueryStatus = "type-not-selected"

	// QueryStatusChartAndDataMismatch indicates the data cannot be rendered as the requested chart type.
	QueryStatusChartAndDataMismatch QueryStatus = "chart-and-data-mismatch"

	// QueryStatusInvalid indicates the query result contains only invalid numeric values.
	QueryStatusInvalid QueryStatus = "invalid"
)

// QueryResultSeries represents a single series in the query result.
type QueryResultSeries struct {
	// Labels contains the labels of the associated metrics.
	Labels map[string]string `json:"labels"`

	// Metrics contains [unix_timestamp_seconds, value] pairs.
	Metrics [][2]any `json:"metrics"`
}

// QueryResult represents the unified response format for data source queries.
type QueryResult struct {
	// Status indicates the result status.
	Status QueryStatus `json:"status"`

	// Data contains the series data.
	Data []QueryResultSeries `json:"data,omitempty"`

	// Step specifies the seconds between the points of a range query.
	// It is zero when the source has no fixed step.
	Step int64 `json:"step,omitempty"`
}

// HasData reports whether the result carries at least one usable point.
// A nil result, a non-OK status and a set of series that are all empty
// all read as no data, so a caller asking whether a query answered has
// one thing to check.
func (qr *QueryResult) HasData() bool {
	if qr == nil || qr.Status != QueryStatusOK {
		return false
	}

	for _, series := range qr.Data {
		if len(series.Metrics) > 0 {
			return true
		}
	}

	return false
}

// invalidQueryError is returned when the data source rejected the query.
// It wraps a status error, so the HTTP layer still answers 400 with the
// message.
type invalidQueryError struct {
	err error
}

// NewInvalidQueryError creates a new error indicating an invalid query with the provided message.
func NewInvalidQueryError(msg string) error {
	return invalidQueryError{err: errutil.New(http.StatusBadRequest, "query.error", "%s", msg)}
}

// Error returns the message the data source rejected the query with.
func (e invalidQueryError) Error() string {
	return e.err.Error()
}

// Unwrap returns the status error.
func (e invalidQueryError) Unwrap() error {
	return e.err
}

// isValidValue returns true if the float64 value is a valid numeric value (not NaN or Inf).
func isValidValue(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// wordAround returns the offsets of the word around q[at]. inWord reports
// whether the character at an offset of q belongs to a word.
func wordAround(q string, at int, inWord func(i int) bool) (int, int) {
	from, to := at, at
	for from > 0 && inWord(from-1) {
		from--
	}

	for to < len(q) && inWord(to) {
		to++
	}

	return from, to
}

// bareWord returns the part for the word around the reference at the given
// offset of a PromQL, MetricsQL or LogQL query, outside of quotes. Text there
// is syntax, so the word has to stay a single word or number.
func bareWord(q string, at int) variable.String {
	from, to := wordAround(q, at, func(i int) bool {
		// the $ of a braced macro starts something new.
		return isWordByte(q[i]) || q[i] >= utf8.RuneSelf || q[i] == '.' || q[i] == ':' ||
			(q[i] == '$' && !strings.HasPrefix(q[i:], _bracedMacroPrefix))
	})

	return variable.String{
		From:  from,
		To:    to,
		Whole: true,
		Escape: func(v string) (string, bool) {
			v = strings.TrimSpace(v)

			// bool after a comparison is a modifier.
			if strings.EqualFold(v, "bool") || !_bareWordPattern.MatchString(v) {
				return "", false
			}

			// MetricsQL reads $__intervalor as "$__interval or".
			for _, macro := range _prometheusMacroPattern.FindAllString(v, -1) {
				if _, ok := (TimeRange{}).prometheusMacro(macro[len(_macroPrefix):]); !ok {
					return "", false
				}
			}

			return v, true
		},
		Needs: "one word or number",
	}
}
