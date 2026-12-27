package processor

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
)

const (
	// _maxDataPoints defines the default maximum number of data points for interval calculations.
	_maxDataPoints = 100

	// _minInterval is the smallest step interval used for queries.
	_minInterval = 15 * time.Second

	// _maxInterval is the largest step interval used for queries.
	_maxInterval = 24 * time.Hour

	// _hoursPerDay is used when formatting durations as days.
	_hoursPerDay = 24

	// _fromKey names the range start in query params and macro variables.
	_fromKey = "from"

	// _timeColumn is the canonical name of the time column produced by
	// the $__time-family macros and expected in SQL chart results.
	_timeColumn = "time"

	// _maxVolumeBuckets is the most buckets a log volume splits its range
	// into.
	_maxVolumeBuckets = 100
)

// _volumeSteps are the steps a log volume counts on, shortest first. Each
// is at most 3.5 times the one before it. So the shortest step that leaves
// at most _maxVolumeBuckets buckets still leaves at least 20, for any range
// of 20 seconds or more.
var _volumeSteps = []time.Duration{
	time.Second,
	2 * time.Second,
	5 * time.Second,
	10 * time.Second,
	15 * time.Second,
	30 * time.Second,
	time.Minute,
	2 * time.Minute,
	5 * time.Minute,
	10 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
	time.Hour,
	2 * time.Hour,
	6 * time.Hour,
	12 * time.Hour,
	24 * time.Hour,
	2 * 24 * time.Hour,
	7 * 24 * time.Hour,
	14 * 24 * time.Hour,
	30 * 24 * time.Hour,
	90 * 24 * time.Hour,
	180 * 24 * time.Hour,
	365 * 24 * time.Hour,
}

// _isoMillisFormat is ISO 8601/RFC 3339 with millisecond precision.
const _isoMillisFormat = "2006-01-02T15:04:05.000Z07:00"

// _timeFormatReplacer converts date format tokens (YYYY, MM, DD, etc.) to Go time layout tokens.
// Longer tokens must appear before shorter ones to ensure correct matching.
var _timeFormatReplacer = strings.NewReplacer(
	"YYYY", "2006",
	"YY", "06",
	"MMMM", "January",
	"MMM", "Jan",
	"MM", "01",
	"M", "1",
	"DD", "02",
	"D", "2",
	"dddd", "Monday",
	"ddd", "Mon",
	"HH", "15",
	"hh", "03",
	"h", "3",
	"mm", "04",
	"m", "4",
	"ss", "05",
	"s", "5",
	"SSS", ".000",
	"A", "PM",
	"a", "pm",
	"ZZ", "-0700",
)

// TimeRange represents a time range with a start and end time.
type TimeRange struct {
	// From is the start time of the range.
	From time.Time `json:"from"`

	// To is the end time of the range.
	To time.Time `json:"to"`
}

// ParseTimeRange parses a TimeRange from URL values.
func ParseTimeRange(
	fromOptional bool,
	v url.Values,
) (*TimeRange, error) {
	from, err := time.Parse(time.RFC3339, v.Get(_fromKey))
	if err != nil {
		if !fromOptional || v.Get(_fromKey) != "" {
			return nil, errutil.New(http.StatusBadRequest, "from.invalid", "from parameter must be a valid RFC3339 timestamp")
		}

		from = time.Time{}
	}

	to := timeutil.Now()
	rawTo := v.Get("to")

	if rawTo != "" {
		to, err = time.Parse(time.RFC3339, rawTo)
		if err != nil {
			return nil, errutil.New(http.StatusBadRequest, "to.invalid", "to parameter must be a valid RFC3339 timestamp")
		}
	}

	if !from.IsZero() && from.After(to) {
		return nil, errutil.New(
			http.StatusBadRequest,
			"from.after_to",
			"from parameter must not be after the to parameter",
		)
	}

	return &TimeRange{
		From: from,
		To:   to,
	}, nil
}

// QueryStep calculates the step duration for range queries based on the
// time range. calculateInterval already floors at _minInterval, so no
// extra clamp is needed here.
func (tr TimeRange) QueryStep() time.Duration {
	return tr.calculateInterval()
}

// VolumeStep returns the step a log volume of the range counts on: the
// shortest of _volumeSteps that leaves at most _maxVolumeBuckets buckets,
// or the longest one. A range that does not start on a step boundary
// touches one bucket more than it fills, so the step fits the range into
// one bucket fewer. A range shorter than 20 seconds gets one bucket per
// second, which is fewer than 20.
func (tr TimeRange) VolumeStep() time.Duration {
	span := tr.To.Sub(tr.From)

	for _, step := range _volumeSteps {
		if step*(_maxVolumeBuckets-1) >= span {
			return step
		}
	}

	return _volumeSteps[len(_volumeSteps)-1]
}

// VolumeBuckets returns the buckets of the volume step that hold the
// range. The first and last bucket are whole, so they can reach past it.
func (tr TimeRange) VolumeBuckets() VolumeBuckets {
	step := tr.VolumeStep()
	seconds := int64(step.Seconds())

	return VolumeBuckets{
		Step:  step,
		First: tr.From.Unix() / seconds * seconds,
		Last:  tr.To.Add(-time.Nanosecond).Unix() / seconds * seconds,
	}
}

// Normalize adjusts the From and To times to align with the specified step duration.
func (tr TimeRange) Normalize() TimeRange {
	return tr.AlignTo(tr.QueryStep())
}

// AlignTo rounds From down and To up to a multiple of d, so ranges a few
// seconds apart within one interval of d become the same range. A zero
// time is left as it is.
func (tr TimeRange) AlignTo(d time.Duration) TimeRange {
	from := tr.From
	to := tr.To

	seconds := int64(d.Seconds())

	if !from.IsZero() {
		from = time.Unix((from.Unix()/seconds)*seconds, 0).UTC()
	}

	if !to.IsZero() {
		// Unix drops the fraction of a second, which would round To down.
		sec := to.Unix()
		if to.Nanosecond() > 0 {
			sec++
		}

		to = time.Unix(((sec + seconds - 1) / seconds * seconds), 0).UTC()
	}

	return TimeRange{
		From: from,
		To:   to,
	}
}

// WholeSeconds rounds From down and To up to whole seconds. When that makes
// the range a second longer or more, From is rounded up instead, because a
// source can refuse a range over its limit.
func (tr TimeRange) WholeSeconds() TimeRange {
	res := tr.AlignTo(time.Second)

	if res.To.Sub(res.From) >= tr.To.Sub(tr.From)+time.Second {
		res.From = res.From.Add(time.Second)
	}

	return res
}

// calculateInterval calculates the appropriate step interval based on the time range
// and maximum number of data points.
func (tr TimeRange) calculateInterval() time.Duration {
	duration := tr.To.Sub(tr.From)
	if duration <= 0 {
		return _minInterval
	}

	interval := duration / time.Duration(_maxDataPoints)

	return roundInterval(interval)
}

// VolumeBuckets are the whole buckets a log volume counts over a range.
type VolumeBuckets struct {
	// Step specifies the width of each bucket.
	Step time.Duration

	// First specifies the start of the first bucket, in unix seconds.
	First int64

	// Last specifies the start of the last bucket, in unix seconds.
	Last int64
}

// StepSeconds returns the width of each bucket in seconds.
func (vb VolumeBuckets) StepSeconds() int64 {
	return int64(vb.Step.Seconds())
}

// Range returns the range from the start of the first bucket to the end of
// the last.
func (vb VolumeBuckets) Range() TimeRange {
	return TimeRange{
		From: time.Unix(vb.First, 0).UTC(),
		To:   time.Unix(vb.Last+vb.StepSeconds(), 0).UTC(),
	}
}

// toGoTimeFormat converts a date format string (e.g., "YYYY-MM-DD") to a Go time layout string.
func toGoTimeFormat(f string) string {
	return _timeFormatReplacer.Replace(f)
}

// formatInterval formats a duration as an interval string.
func formatInterval(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < _hoursPerDay*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/_hoursPerDay))
	}
}

// roundInterval rounds the given duration to an interval value
// that makes sense for Prometheus queries.
func roundInterval(d time.Duration) time.Duration {
	intervals := []time.Duration{
		15 * time.Second,
		30 * time.Second,
		time.Minute,
		2 * time.Minute,
		5 * time.Minute,
		10 * time.Minute,
		15 * time.Minute,
		30 * time.Minute,
		time.Hour,
		2 * time.Hour,
		6 * time.Hour,
		12 * time.Hour,
		24 * time.Hour,
	}

	for _, interval := range intervals {
		if d <= interval {
			return interval
		}
	}

	return _maxInterval
}
