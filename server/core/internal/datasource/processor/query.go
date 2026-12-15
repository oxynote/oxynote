package processor

import (
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strings"

	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

// ErrInvalidChartType is returned when a chart type is not one the
// processors draw.
var ErrInvalidChartType = errutil.New(http.StatusBadRequest, "chart_type.invalid", "Invalid chart type. Must be one of: line, bar, gauge.")

// _numberPattern matches a number, which can have an exponent or the unit of
// a size, and a duration of one or more units.
var _numberPattern = regexp.MustCompile(
	`(?i)^-?(?:0x[0-9a-f]+` +
		`|(?:\d+\.?\d*|\.\d+)(?:e[+\-]?\d+)?(?:[kmgtpe]i?b?|b)?` +
		`|(?:(?:\d+\.?\d*|\.\d+)(?:ns|us|ms|[smhdwyi]))+)$`,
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

// tokenBounds returns the offsets of the token around the reference at
// q[at]: the word bytes, references and bytes of more that touch it.
func tokenBounds(q string, at int, more string) (int, int) {
	inToken := func(c byte) bool {
		return isWordByte(c) || c == '$' || strings.IndexByte(more, c) >= 0
	}

	from, to := at, at
	for from > 0 && inToken(q[from-1]) {
		from--
	}

	for to < len(q) && inToken(q[to]) {
		to++
	}

	return from, to
}

// isNumberValue reports whether v is a number, a size or a duration, such as
// 1.5, 10KB or 1h30m.
func isNumberValue(v string) bool {
	return _numberPattern.MatchString(v)
}

// isRangeValue reports whether v can stand between the square brackets of a
// query: a duration and an optional step after a colon. A placeholder such
// as $__interval counts as a duration.
func isRangeValue(v string) bool {
	duration, step, _ := strings.Cut(v, ":")

	valid := func(s string) bool {
		return strings.HasPrefix(s, _macroPrefix) || isNumberValue(s)
	}

	return valid(duration) && (step == "" || valid(step))
}
