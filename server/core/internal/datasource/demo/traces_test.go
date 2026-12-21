package demo

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_lineRef_traceID(t *testing.T) {
	t.Parallel()

	ref := lineRef{source: 2, tick: _logTick, place: 1}
	id := ref.traceID()

	assert.Regexp(t, "^[0-9a-f]{16}$", id)

	for _, other := range []lineRef{
		{source: 3, tick: _logTick, place: 1},
		{source: 2, tick: _logTick + 1, place: 1},
		{source: 2, tick: _logTick, place: 2},
	} {
		assert.NotEqual(t, id, other.traceID())
	}
}

func Test_parseLineRef(t *testing.T) {
	t.Parallel()

	ref := lineRef{source: 24, tick: _logTick, place: 255}

	cc := map[string]struct {
		ID     processor.TraceID
		Result lineRef
		OK     bool
	}{
		"ID longer than the demo makes": {
			ID: "0af7651916cd43dd8448eb211c80319c",
		},
		"ID that is not hex": {
			ID: "0000000000000000not-a-trace-id-x",
		},
		"ID of a line": {
			ID:     processor.TraceID(_traceIDPrefix + ref.traceID()),
			Result: ref,
			OK:     true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, ok := parseLineRef(c.ID)
			assert.Equal(t, c.OK, ok)
			assert.Equal(t, c.Result, res)
		})
	}
}

// traceIDFor returns the ID of a trace for the given reference.
func traceIDFor(ref lineRef) processor.TraceID {
	return processor.TraceID(_traceIDPrefix + ref.traceID())
}

// firstLine returns the source's first line in the ticks from the given
// one on.
func firstLine(t *testing.T, ls logSource, tick int64) processor.LogLine {
	t.Helper()

	for range 24 * 60 {
		if lines := ls.linesAt(tick); len(lines) > 0 {
			return lines[0]
		}

		tick++
	}

	require.Fail(t, "the source wrote nothing in a day")

	return processor.LogLine{}
}

func Test_Client_Trace(t *testing.T) {
	now := timeutil.Now()
	source := _client.logSources[0]
	line := firstLine(t, source, tickAt(_logDay.From))

	// this many ticks later, the clock of a time.Duration has gone round
	// once and is back at the same day.
	wrapped := firstLine(t, source, tickAt(_logDay.From)+int64(math.MaxUint64/uint64(_tick))+1)
	require.True(t, wrapped.Time.After(_logDay.From) && wrapped.Time.Before(_logDay.To))

	cc := map[string]struct {
		ID     processor.TraceID
		Check  func(t *testing.T)
		Result *processor.Trace
		Err    error
	}{
		"ID the demo did not make": {
			ID:  "0af7651916cd43dd8448eb211c80319c",
			Err: processor.ErrTraceNotFound,
		},
		"Random short ID": {
			ID:  _traceIDPrefix + "8448eb211c80319c",
			Err: processor.ErrTraceNotFound,
		},
		"Source that does not exist": {
			ID:  traceIDFor(lineRef{source: len(_client.logSources), tick: tickAt(_logDay.From)}),
			Err: processor.ErrTraceNotFound,
		},
		"Tick too large for a time": {
			ID:  traceIDOf(wrapped),
			Err: processor.ErrTraceNotFound,
		},
		"Tick past the retention": {
			ID:  traceIDOf(firstLine(t, source, tickAt(_logExpired.From))),
			Err: processor.ErrTraceNotFound,
		},
		"Tick in the future": {
			ID:  traceIDOf(firstLine(t, source, tickAt(now.Add(time.Hour)))),
			Err: processor.ErrTraceNotFound,
		},
		"Place no line has": {
			ID:  traceIDFor(lineRef{tick: tickAt(line.Time), place: len(source.linesAt(tickAt(line.Time)))}),
			Err: processor.ErrTraceNotFound,
		},
		"Trace of a line": {
			ID:     traceIDOf(line),
			Result: source.traceOf(line),
		},
		"Every line of a day has its own trace": {
			Check: func(t *testing.T) {
				lines := readAllLogs(t, `{env="production"}`, _logDay, processor.LogsOrderDesc)
				require.NotEmpty(t, lines)

				seen := make(map[processor.TraceID]bool)

				for _, l := range lines {
					id, err := processor.ParseTraceID(l.Fields[_logFieldTraceID])
					require.NoError(t, err)
					require.False(t, seen[id], "two lines share the trace %s", id)

					seen[id] = true

					tr, err := _client.Trace(t.Context(), id)
					require.NoError(t, err)

					root := tr.Spans[0]
					failed := l.Level == processor.LogLevelError || l.Level == processor.LogLevelCritical

					require.Equal(t, id, tr.ID)
					require.Equal(t, l.Labels[_logLabelService], tr.Resources[0].Service)
					require.Equal(t, l.Time, tr.Start.Add(root.Duration))
					require.Equal(t, failed, root.Status == processor.SpanStatusError)
				}
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Check != nil {
				c.Check(t)
				return
			}

			res, err := _client.Trace(t.Context(), c.ID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Client_SearchTraces(t *testing.T) {
	// the window starts and ends in the middle of a tick.
	hour := processor.TimeRange{
		From: _logDay.From.Add(10*time.Hour + _tick/2),
		To:   _logDay.From.Add(11*time.Hour + _tick/2),
	}

	// matching returns every trace of the window a query matches, newest
	// first, read from the lines themselves.
	matching := func(q string, tr processor.TimeRange) []processor.TraceSummary {
		tq, err := parseTraceQuery(q)
		require.NoError(t, err)

		res := []processor.TraceSummary{}

		for _, l := range readAllLogs(t, `{env="production"}`, tr, processor.LogsOrderDesc) {
			trace, err := _client.Trace(t.Context(), traceIDOf(l))
			require.NoError(t, err)

			if tq.matches(trace) {
				res = append(res, summarize(trace))
			}
		}

		sortNewest(res)

		return res
	}

	cc := map[string]struct {
		Check     func(t *testing.T)
		Query     string
		Range     processor.TimeRange
		HasMore   bool
		Cancelled bool
		Err       error
	}{
		"Query the demo does not answer": {
			Query: `{} | count() > 2`,
			Range: hour,
			Err:   _errUnsupportedTraceQuery,
		},
		"Cancelled context": {
			Cancelled: true,
			Query:     `{}`,
			Range:     hour,
			Err:       context.Canceled,
		},
		"No match": {
			Query: `{ span.user = "nobody" }`,
			Range: hour,
		},
		"Service that does not exist": {
			Query: `{ resource.service.name = "billing" }`,
			Range: hour,
		},
		"All matches of a window": {
			Query: `{ resource.service.name = "deploy-bot" && status = error }`,
			Range: hour,
		},
		"Every trace of a short window": {
			Query: `{}`,
			Range: processor.TimeRange{From: hour.From, To: hour.From.Add(2 * _tick)},
		},
		"More matches than one search returns": {
			Query:   `{}`,
			Range:   hour,
			HasMore: true,
		},
		"Long traces of a day": {
			Query:   `{ resource.service.name = "deploy-bot" }`,
			Range:   _logDay,
			HasMore: true,
		},
		"Window past the retention": {
			Query: `{}`,
			Range: _logExpired,
		},
		"Nothing past now": {
			Check: func(t *testing.T) {
				now := timeutil.Now()
				tr := processor.TimeRange{From: now.Add(-time.Hour), To: now.Add(time.Hour)}

				res, err := _client.SearchTraces(t.Context(), `{}`, tr)
				require.NoError(t, err)
				require.NotEmpty(t, res.Traces)

				for _, trace := range res.Traces {
					assert.False(t, trace.Start.Add(trace.Duration).After(timeutil.Now()))
				}
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Check != nil {
				c.Check(t)
				return
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.Cancelled {
				cancel()
			}

			res, err := _client.SearchTraces(ctx, c.Query, c.Range)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				assert.Nil(t, res)
				return
			}

			want := matching(c.Query, c.Range)

			assert.Equal(t, c.HasMore, len(want) > processor.MaxTraces)
			assert.Equal(t, processor.NewTracesResult(want), res)
		})
	}
}

func Test_Client_TraceFields(t *testing.T) {
	t.Parallel()

	res, err := _client.TraceFields(t.Context(), "", _logDay)
	require.NoError(t, err)

	assert.Equal(t, &processor.TraceFieldsResult{Fields: []string{
		"duration",
		"kind",
		"name",
		"resource.deployment.environment.name",
		"resource.service.name",
		"span.confidence",
		"span.count",
		"span.db.operation.name",
		"span.db.system.name",
		"span.duration",
		"span.excuse",
		"span.http.request.method",
		"span.http.response.status_code",
		"span.outcome",
		"span.pizza_count",
		"span.pr",
		"span.reviewer_state",
		"span.severity",
		"span.sha",
		"span.type",
		"span.user",
		"status",
	}}, res)
}

func Test_Client_TraceFieldValues(t *testing.T) {
	cc := map[string]struct {
		Field     string
		Range     processor.TimeRange
		Values    []string
		Cancelled bool
		Err       error
	}{
		"Cancelled context": {
			Cancelled: true,
			Field:     "status",
			Range:     _logDay,
			Err:       context.Canceled,
		},
		"Keyword": {
			Field:  "status",
			Range:  _logDay,
			Values: []string{"error", "unset"},
		},
		"Text": {
			Field:  "resource.service.name",
			Range:  _logDay,
			Values: []string{`"calendar"`, `"deploy-bot"`, `"pizza-bot"`, `"pr-bot"`, `"secret-scanner"`},
		},
		"Number": {
			Field:  "span.http.response.status_code",
			Range:  _logDay,
			Values: []string{"200"},
		},
		"Attribute of a step below the root": {
			Field:  "span.db.system.name",
			Range:  _logDay,
			Values: []string{`"postgresql"`},
		},
		"Duration": {
			Field:  "duration",
			Range:  _logDay,
			Values: []string{},
		},
		"Field without a scope": {
			Field: "service.name",
			Range: _logDay,
			Err:   _errUnsupportedTraceQuery,
		},
		"Field no span has": {
			Field:  "span.nope",
			Range:  _logDay,
			Values: []string{},
		},
		"Window past the retention": {
			Field:  "status",
			Range:  _logExpired,
			Values: []string{},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.Cancelled {
				cancel()
			}

			res, err := _client.TraceFieldValues(ctx, c.Field, "", c.Range)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				assert.Nil(t, res)
				return
			}

			assert.Equal(t, &processor.TraceFieldValuesResult{Values: c.Values}, res)
		})
	}
}

func Test_traceIDOf(t *testing.T) {
	t.Parallel()

	l := processor.LogLine{Fields: map[string]string{_logFieldTraceID: "8448eb211c80319c"}}

	assert.Equal(t, processor.TraceID("00000000000000008448eb211c80319c"), traceIDOf(l))
}

func Test_summarize(t *testing.T) {
	t.Parallel()

	source := _client.logSources[0]
	line := source.sampleLine()
	trace := source.traceOf(line)

	assert.Equal(t, processor.TraceSummary{
		ID:       traceIDOf(line),
		Service:  "deploy-bot",
		Name:     "POST /deploys",
		Start:    trace.Start,
		Duration: trace.Spans[0].Duration,
	}, summarize(trace))
}

func Benchmark_Client_SearchTraces(b *testing.B) {
	week := processor.TimeRange{From: timeutil.Now().Add(-_logsRetention), To: timeutil.Now()}

	for name, q := range map[string]string{
		"everything": `{}`,
		"no match":   `{ span.user = "nobody" }`,
	} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if _, err := _client.SearchTraces(b.Context(), q, week); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func Test_sortNewest(t *testing.T) {
	t.Parallel()

	older := processor.TraceSummary{Start: timeAt(1)}
	newer := processor.TraceSummary{Start: timeAt(2)}
	traces := []processor.TraceSummary{older, newer}

	sortNewest(traces)
	assert.Equal(t, []processor.TraceSummary{newer, older}, traces)
}
