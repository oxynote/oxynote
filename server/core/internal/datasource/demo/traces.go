package demo

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
)

const (
	// _traceIDPrefix fills a line's 16 digit id up to a whole trace ID.
	_traceIDPrefix = "0000000000000000"

	// _traceIDFactor spreads a line's reference over the digits of its
	// trace id.
	_traceIDFactor = 0x9e3779b97f4a7c15

	// _traceIDInverse undoes a multiplication by _traceIDFactor.
	_traceIDInverse = 0xf1de83e19937733d
)

// _fieldValueTraces is how many of the newest traces are read for the
// values of a field.
const _fieldValueTraces = 1000

// lineRef names one line of the demo.
type lineRef struct {
	// source is the index of the source that wrote the line.
	source int

	// tick is the tick the line belongs to.
	tick int64

	// place is the line's position among the source's lines in the tick.
	place int
}

// traceID returns the id of the line's trace. It holds the whole
// reference, so the trace can be built from the id alone. The bits are
// mixed so that it looks like the random id of a real trace.
func (lr lineRef) traceID() string {
	v := uint64(lr.tick)<<16 | uint64(lr.source)<<8 | uint64(lr.place)
	v ^= v >> 32
	v *= _traceIDFactor
	v ^= v >> 32

	return fmt.Sprintf("%016x", v)
}

// parseLineRef returns the reference a trace ID holds. An ID the demo did
// not make can hold any source, tick and place.
func parseLineRef(id processor.TraceID) (lineRef, bool) {
	digits, ok := strings.CutPrefix(string(id), _traceIDPrefix)
	if !ok {
		return lineRef{}, false
	}

	v, err := strconv.ParseUint(digits, 16, 64)
	if err != nil {
		return lineRef{}, false
	}

	v ^= v >> 32
	v *= _traceIDInverse
	v ^= v >> 32

	return lineRef{
		source: int(v >> 8 & 0xff),
		tick:   int64(v >> 16),
		place:  int(v & 0xff),
	}, true
}

// Trace builds the trace of the log line its ID names.
func (c *Client) Trace(_ context.Context, id processor.TraceID) (*processor.Trace, error) {
	now := timeutil.Now()
	oldest := now.Add(-_logsRetention)

	ref, ok := parseLineRef(id)
	if !ok || ref.source >= len(c.logSources) {
		return nil, processor.ErrTraceNotFound
	}

	// an ID the demo did not make can hold a tick too large for a time. It
	// would wrap around, maybe into the retention.
	if ref.tick < tickAt(oldest) || ref.tick > tickAt(now) {
		return nil, processor.ErrTraceNotFound
	}

	source := c.logSources[ref.source]

	lines := source.linesAt(ref.tick)
	if ref.place >= len(lines) {
		return nil, processor.ErrTraceNotFound
	}

	line := lines[ref.place]
	if line.Time.Before(oldest) || line.Time.After(now) {
		return nil, processor.ErrTraceNotFound
	}

	return source.traceOf(line), nil
}

// SearchTraces lists the newest traces a TraceQL query matches, newest
// first. A trace belongs to the window its log line is in, which is the
// one it ended in.
func (c *Client) SearchTraces(ctx context.Context, q string, tr processor.TimeRange) (*processor.TracesResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	tq, err := parseTraceQuery(q)
	if err != nil {
		return nil, err
	}

	sources := slices.DeleteFunc(slices.Clone(c.logSources), func(ls logSource) bool {
		return !tq.canMatch(ls)
	})

	tr = retained(tr)
	end := minTime(tr.To, timeutil.Now().Add(time.Nanosecond))
	traces := []processor.TraceSummary{}

	for tick := tickAt(end.Add(-time.Nanosecond)); tick >= tickAt(tr.From); tick-- {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		for _, ls := range sources {
			for _, l := range ls.linesBetween(tick, tr.From, end) {
				if t := ls.traceOf(l); tq.matches(t) {
					traces = append(traces, summarize(t))
				}
			}
		}

		// a long trace starts well before the tick it ends in. So a trace
		// is only known to be among the newest once the walk is past its
		// start.
		sortNewest(traces)

		if len(traces) > processor.MaxTraces && !traces[processor.MaxTraces].Start.Before(timeAt(tick)) {
			break
		}
	}

	return processor.NewTracesResult(traces), nil
}

// TraceFields lists the names a query of the demo can filter on. Neither the
// query nor the window narrows them.
func (c *Client) TraceFields(context.Context, string, processor.TimeRange) (*processor.TraceFieldsResult, error) {
	names := make(map[string]struct{})

	for name := range _traceIntrinsics {
		names[name] = struct{}{}
	}

	for _, ls := range c.logSources {
		t := ls.traceOf(ls.sampleLine())

		for _, res := range t.Resources {
			for _, a := range res.Attributes {
				names[_traceScopeResource+a.Name] = struct{}{}
			}
		}

		for _, s := range t.Spans {
			for _, a := range s.Attributes {
				names[_traceScopeSpan+a.Name] = struct{}{}
			}
		}
	}

	return &processor.TraceFieldsResult{
		Fields: slices.Sorted(maps.Keys(names)),
	}, nil
}

// TraceFieldValues lists the values a field takes in the newest traces of
// the window. The query does not narrow them. A duration lists none, because
// nearly every span has its own.
func (c *Client) TraceFieldValues(
	ctx context.Context,
	field, _ string,
	tr processor.TimeRange,
) (*processor.TraceFieldValuesResult, error) {
	if !_traceFieldPattern.MatchString(field) {
		return nil, _errUnsupportedTraceQuery
	}

	if field == _traceFieldDuration {
		return &processor.TraceFieldValuesResult{
			Values: []string{},
		}, nil
	}

	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	tr = retained(tr)

	lines, err := c.fetchLines(logQuery{})(ctx, tr.From, tr.To, _fieldValueTraces, processor.LogsOrderDesc)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{})

	for _, l := range lines {
		ref, ok := parseLineRef(traceIDOf(l))
		if !ok {
			// NOCOV: every demo line carries an id the demo made.
			continue
		}

		t := c.logSources[ref.source].traceOf(l)

		for _, s := range t.Spans {
			if v, ok := spanValue(t, s, field); ok {
				seen[v.String()] = struct{}{}
			}
		}
	}

	values := slices.AppendSeq([]string{}, maps.Keys(seen))
	slices.SortFunc(values, strutil.CompareNatural)

	return &processor.TraceFieldValuesResult{
		Values: values,
	}, nil
}

// traceIDOf returns the ID of the trace a demo line belongs to.
func traceIDOf(l processor.LogLine) processor.TraceID {
	return processor.TraceID(_traceIDPrefix + l.Fields[_logFieldTraceID])
}

// summarize returns the trace as a search lists it. The root of a demo
// trace starts first and ends last.
func summarize(t *processor.Trace) processor.TraceSummary {
	root := t.Spans[0]

	return processor.TraceSummary{
		ID:       t.ID,
		Service:  t.Resources[root.ResourceIndex].Service,
		Name:     root.Name,
		Start:    t.Start,
		Duration: root.Duration,
	}
}

// sortNewest sorts the traces by when they started, newest first.
func sortNewest(traces []processor.TraceSummary) {
	slices.SortFunc(traces, func(a, b processor.TraceSummary) int {
		return b.Start.Compare(a.Start)
	})
}
