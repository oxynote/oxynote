package demo

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_spanStep(t *testing.T) {
	t.Parallel()

	var check func(t *testing.T, st spanStep)

	check = func(t *testing.T, st spanStep) {
		t.Helper()

		var below time.Duration

		for _, child := range st.steps {
			check(t, child)

			below += child.usual
		}

		// the first step starts a hundredth into its parent.
		assert.LessOrEqual(t, below+st.usual/100, st.usual, "the steps of %q outlast it", st.name)
	}

	for _, ls := range _client.logSources {
		check(t, ls.trace)
		require.NotEmpty(t, ls.trace.steps, "%s/%s", ls.service, ls.bucket)
		assert.Empty(t, ls.trace.steps[len(ls.trace.steps)-1].steps, "the step that fails has steps in %q", ls.trace.name)
	}
}

func Test_spanStep_appendSpans(t *testing.T) {
	t.Parallel()

	step := spanStep{
		name:       "root",
		kind:       processor.SpanKindServer,
		usual:      100 * time.Millisecond,
		attributes: httpAttributes("GET"),
		steps: []spanStep{
			{name: "first", kind: processor.SpanKindInternal, usual: 40 * time.Millisecond, steps: []spanStep{
				{name: "below", kind: processor.SpanKindClient, usual: 30 * time.Millisecond},
			}},
			{name: "second", kind: processor.SpanKindClient, usual: 50 * time.Millisecond},
		},
	}

	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a fixed seed keeps the test reproducible

	spans := step.appendSpans(nil, r, "parent", time.Hour, time.Second)
	require.Len(t, spans, 4)

	root, first, below, second := spans[0], spans[1], spans[2], spans[3]

	assert.Equal(t, processor.Span{
		ID:         root.ID,
		ParentID:   "parent",
		Name:       "root",
		Kind:       processor.SpanKindServer,
		Status:     processor.SpanStatusUnset,
		Offset:     time.Hour,
		Duration:   time.Second,
		Attributes: httpAttributes("GET"),
		Events:     []processor.SpanEvent{},
		Links:      []processor.SpanLink{},
	}, root)

	assert.Equal(t, []processor.TraceAttribute{}, first.Attributes, "a step without details has an empty list")
	assert.Equal(t, []string{"first", "below", "second"}, []string{first.Name, below.Name, second.Name})
	assert.Equal(t, []string{root.ID, first.ID, root.ID}, []string{first.ParentID, below.ParentID, second.ParentID})
	assert.Equal(t, root.Offset+10*time.Millisecond, first.Offset)
	assert.Equal(t, first.Offset+first.Duration, second.Offset)
	assert.LessOrEqual(t, below.Offset+below.Duration, first.Offset+first.Duration)
	assert.LessOrEqual(t, second.Offset+second.Duration, root.Offset+root.Duration)

	// the root takes ten times its usual time, so its steps do too.
	assert.InDelta(t, 340*time.Millisecond, first.Duration, float64(60*time.Millisecond))
}

func Test_logSource_fails(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Level  processor.LogLevel
		Result bool
	}{
		"Debug":    {Level: processor.LogLevelDebug},
		"Info":     {Level: processor.LogLevelInfo},
		"Warning":  {Level: processor.LogLevelWarning},
		"Error":    {Level: processor.LogLevelError, Result: true},
		"Critical": {Level: processor.LogLevelCritical, Result: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, logSource{level: c.Level}.fails())
		})
	}
}

func Test_logSource_traceOf(t *testing.T) {
	t.Parallel()

	source := stubLogSource(1)
	source.index = 7

	line := source.newLine(source.streamAt(_logTick), lineRef{source: 7, tick: _logTick}, timeAt(_logTick))

	trace := source.traceOf(line)
	root := trace.Spans[0]

	assert.Equal(t, trace, source.traceOf(line), "a line has the same trace every time")
	assert.Equal(t, traceIDOf(line), trace.ID)
	assert.False(t, trace.Partial)
	assert.Equal(t, line.Time, trace.Start.Add(root.Duration))
	assert.InDelta(t, _deployTrace.usual, root.Duration, float64(_deployTrace.usual/2), "a trace is about as long as usual")
	assert.Equal(t, []processor.TraceResource{{
		Service: "deploy-bot",
		Attributes: []processor.TraceAttribute{
			stringAttribute("deployment.environment.name", "production"),
			stringAttribute("service.name", "deploy-bot"),
		},
	}}, trace.Resources)
	assert.Equal(t, []processor.TraceAttribute{
		stringAttribute("outcome", "attempted"),
		stringAttribute("sha", "3f9a1c2"),
		stringAttribute("user", line.Fields[_logFieldUser]),
	}, root.Attributes)

	for _, s := range trace.Spans {
		assert.Equal(t, processor.SpanStatusUnset, s.Status)
		assert.Empty(t, s.Events)
		assert.GreaterOrEqual(t, s.Offset, time.Duration(0))
		assert.LessOrEqual(t, s.Offset+s.Duration, root.Duration)
	}

	// the lines of one tick do not share their spans.
	other := line
	other.Time = line.Time.Add(time.Nanosecond)
	assert.NotEqual(t, root.ID, source.traceOf(other).Spans[0].ID)

	// a line that says how long the work took is right about it.
	for prefix, want := range map[string]string{
		"deploy finished":    "process deploy.requested",
		"deploy rolled back": "health check",
	} {
		var checked int

		for _, ls := range _client.logSources {
			l := ls.sampleLine()
			if !strings.HasPrefix(l.Line, prefix) {
				continue
			}

			checked++

			stated, err := time.ParseDuration(l.Line[strings.LastIndex(l.Line, " ")+1:])
			require.NoError(t, err)

			root := ls.traceOf(l).Spans[0]
			assert.Equal(t, want, root.Name)
			assert.Equal(t, stated, root.Duration)
		}

		assert.Equal(t, 1, checked, "sources that write %q", prefix)
	}

	// a line that tells of a failure has the reason on the step that failed.
	source.level = processor.LogLevelError

	var failed []processor.Span

	for _, s := range source.traceOf(line).Spans {
		if s.Status == processor.SpanStatusError {
			failed = append(failed, s)
		}
	}

	require.Len(t, failed, 2)
	assert.Equal(t, "process deploy.requested", failed[0].Name)
	assert.Equal(t, "health check", failed[1].Name)
	assert.Equal(t, line.Line, failed[1].StatusMessage)
	assert.Equal(t, []processor.SpanEvent{{
		Name:       "exception",
		Offset:     failed[1].Offset + failed[1].Duration,
		Attributes: []processor.TraceAttribute{stringAttribute("exception.message", line.Line)},
	}}, failed[1].Events)
}

func Test_httpAttributes(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []processor.TraceAttribute{
		{Name: "http.request.method", Value: "GET", Type: processor.TraceValueTypeString},
		{Name: "http.response.status_code", Value: "200", Type: processor.TraceValueTypeInt},
	}, httpAttributes("GET"))
}

func Test_databaseAttributes(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []processor.TraceAttribute{
		{Name: "db.operation.name", Value: "SELECT", Type: processor.TraceValueTypeString},
		{Name: "db.system.name", Value: "postgresql", Type: processor.TraceValueTypeString},
	}, databaseAttributes("SELECT"))
}

func Test_stringAttribute(t *testing.T) {
	t.Parallel()

	assert.Equal(t, processor.TraceAttribute{
		Name:  "user",
		Value: "ada",
		Type:  processor.TraceValueTypeString,
	}, stringAttribute("user", "ada"))
}
