package datasource

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/guregu/null/v5"
	"github.com/jellydator/xync"
	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/metricutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// _testCacheFrom starts the window the cache tests query, between step
// boundaries so a few seconds later still falls in the same step.
var _testCacheFrom = time.Date(2024, 1, 1, 12, 0, 10, 0, time.UTC)

// recordingMetrics answers range queries with res, recording the ranges
// it was asked for, and counts the label name reads it passes through.
type recordingMetrics struct {
	Metrics

	res        *processor.PrometheusQueryResult
	ranges     []processor.TimeRange
	labelReads int
}

func (rm *recordingMetrics) QueryRange(_ context.Context, _ string, tr processor.TimeRange) (*processor.PrometheusQueryResult, error) {
	rm.ranges = append(rm.ranges, tr)

	return rm.res, nil
}

func (rm *recordingMetrics) LabelNames(context.Context, []string, processor.TimeRange) (*processor.PrometheusLabelNamesResult, error) {
	rm.labelReads++

	return &processor.PrometheusLabelNamesResult{}, nil
}

// recordingPostgreSQL answers queries with res, recording the ranges it was
// asked for.
type recordingPostgreSQL struct {
	PostgreSQL

	res    *processor.PostgreSQLQueryResult
	ranges []processor.TimeRange
}

func (rp *recordingPostgreSQL) Query(_ context.Context, _ string, tr processor.TimeRange, _ map[string]string) (*processor.PostgreSQLQueryResult, error) {
	rp.ranges = append(rp.ranges, tr)

	return rp.res, nil
}

// recordingMySQL answers queries with res, recording the ranges it was
// asked for.
type recordingMySQL struct {
	MySQL

	res    *processor.MySQLQueryResult
	ranges []processor.TimeRange
}

func (rm *recordingMySQL) Query(_ context.Context, _ string, tr processor.TimeRange, _ map[string]string) (*processor.MySQLQueryResult, error) {
	rm.ranges = append(rm.ranges, tr)

	return rm.res, nil
}

// recordingLogs answers every log read with fixed results, recording the
// ranges it was asked for.
type recordingLogs struct {
	status processor.ConnectionStatus
	lines  *processor.LogsResult
	volume *processor.QueryResult
	fields *processor.LogFieldsResult
	values *processor.LogFieldValuesResult
	ranges []processor.TimeRange
}

func (rl *recordingLogs) TestConnection(context.Context) (processor.ConnectionStatus, error) {
	return rl.status, nil
}

func (rl *recordingLogs) Logs(_ context.Context, _ string, tr processor.TimeRange, _ processor.LogsPage) (*processor.LogsResult, error) {
	rl.ranges = append(rl.ranges, tr)

	return rl.lines, nil
}

func (rl *recordingLogs) LogsVolume(_ context.Context, _ string, tr processor.TimeRange) (*processor.QueryResult, error) {
	rl.ranges = append(rl.ranges, tr)

	return rl.volume, nil
}

func (rl *recordingLogs) LogFields(_ context.Context, _ string, tr processor.TimeRange) (*processor.LogFieldsResult, error) {
	rl.ranges = append(rl.ranges, tr)

	return rl.fields, nil
}

func (rl *recordingLogs) LogFieldValues(_ context.Context, _, _ string, tr processor.TimeRange) (*processor.LogFieldValuesResult, error) {
	rl.ranges = append(rl.ranges, tr)

	return rl.values, nil
}

// recordingTraces answers every trace read with a fixed result, recording
// the traces, the queries and the ranges it was asked for.
type recordingTraces struct {
	Traces

	ids     []processor.TraceID
	fields  []string
	queries []string
	ranges  []processor.TimeRange
}

func (rt *recordingTraces) Trace(_ context.Context, id processor.TraceID) (*processor.Trace, error) {
	rt.ids = append(rt.ids, id)

	return &processor.Trace{
		ID:    id,
		Start: _testCacheFrom,
		Spans: []processor.Span{{ID: "a", Offset: 1<<62 + 1, Duration: -1}},
	}, nil
}

func (rt *recordingTraces) SearchTraces(_ context.Context, q string, tr processor.TimeRange) (*processor.TracesResult, error) {
	rt.queries = append(rt.queries, q)
	rt.ranges = append(rt.ranges, tr)

	return &processor.TracesResult{Traces: []processor.TraceSummary{{ID: "a", Start: _testCacheFrom}}, HasMore: true}, nil
}

func (rt *recordingTraces) TraceFields(_ context.Context, q string, tr processor.TimeRange) (*processor.TraceFieldsResult, error) {
	rt.queries = append(rt.queries, q)
	rt.ranges = append(rt.ranges, tr)

	return &processor.TraceFieldsResult{Fields: []string{"name"}}, nil
}

func (rt *recordingTraces) TraceFieldValues(_ context.Context, field, q string, tr processor.TimeRange) (*processor.TraceFieldValuesResult, error) {
	rt.fields = append(rt.fields, field)
	rt.queries = append(rt.queries, q)
	rt.ranges = append(rt.ranges, tr)

	return &processor.TraceFieldValuesResult{Values: []string{`"api"`}}, nil
}

// stubCache returns a cache keeping answers in a map that starts as kept.
// Reads fail with getErr and writes with setErr when they are set.
func stubCache(kept map[string][]byte, getErr, setErr error) *queryCacheMock {
	var mu sync.Mutex

	if kept == nil {
		kept = make(map[string][]byte)
	}

	return &queryCacheMock{
		GetFunc: func(_ context.Context, key string) ([]byte, error) {
			if getErr != nil {
				return nil, getErr
			}

			mu.Lock()
			defer mu.Unlock()

			data, ok := kept[key]
			if !ok {
				return nil, errutil.ErrNotFound
			}

			return data, nil
		},
		SetFunc: func(_ context.Context, key string, value []byte) error {
			if setErr != nil {
				return setErr
			}

			mu.Lock()
			defer mu.Unlock()

			kept[key] = value

			return nil
		},
	}
}

// prepCacheManager builds a manager answering queries out of cache, its
// lookups counted in the registry it returns.
func prepCacheManager(t *testing.T, cache *queryCacheMock) (*Manager, *prometheus.Registry) {
	t.Helper()

	rg := prometheus.NewRegistry()

	m := prepManager(t, nil)
	m.cache = cache
	m.metrics = newMetrics(metricutil.NewFactory("test", rg))

	return m, rg
}

// lookups reads how many cache lookups were answered as result, or -1
// when none was.
func lookups(t *testing.T, rg *prometheus.Registry, result string) float64 {
	t.Helper()

	return testutil.MetricValue(t, rg, "test_datasource_cache_lookups_total", map[string]string{_resultLabel: result})
}

func Test_cachedMetrics_QueryRange(t *testing.T) {
	t.Parallel()

	inner := &recordingMetrics{
		res: &processor.PrometheusQueryResult{
			Type: model.ValMatrix,
			Result: model.Matrix{
				{
					Metric: model.Metric{"job": "api"},
					Values: []model.SamplePair{{Timestamp: 1704110400000, Value: 1}},
				},
			},
		},
	}

	m, _ := prepCacheManager(t, stubCache(nil, nil, nil))
	cp := cachedMetrics{Metrics: inner, m: m, ds: DataSource{ID: xid.New()}}

	tr := processor.TimeRange{From: _testCacheFrom, To: _testCacheFrom.Add(time.Hour)}

	fresh, err := cp.QueryRange(t.Context(), "up", tr)
	require.NoError(t, err)

	// a viewer a few seconds later in the same step reads the same answer,
	// which comes back as the matrix the assistant's caps rely on.
	later := processor.TimeRange{From: tr.From.Add(5 * time.Second), To: tr.To.Add(5 * time.Second)}

	kept, err := cp.QueryRange(t.Context(), "up", later)
	require.NoError(t, err)
	assert.Equal(t, fresh, kept)
	assert.IsType(t, model.Matrix{}, kept.Result)

	_, err = cp.QueryRange(t.Context(), "rate(up[5m])", tr)
	require.NoError(t, err)

	// the client aligns the range itself, so it is given the one asked.
	assert.Equal(t, []processor.TimeRange{tr, tr}, inner.ranges)

	// what the cache does not cover reaches the data source every time.
	for range 2 {
		_, err = cp.LabelNames(t.Context(), nil, tr)
		require.NoError(t, err)
	}

	assert.Equal(t, 2, inner.labelReads)
}

func Test_cachedPostgreSQL_Query(t *testing.T) {
	t.Parallel()

	// a fill only comes from a query or a kept answer, so the result is
	// decoded. The kept answer must still fill.
	var res processor.PostgreSQLQueryResult

	require.NoError(t, json.Unmarshal([]byte(`{
		"columns": ["time", "host", "value"],
		"rows": [["2024-01-01T12:00:00Z", "web-1", 10.5], ["2024-01-01T12:01:00Z", "web-2", 20.5]],
		"fill": {"interval": 60, "from": 1704110400, "to": 1704110460}
	}`), &res))

	inner := &recordingPostgreSQL{res: &res}

	m, _ := prepCacheManager(t, stubCache(nil, nil, nil))
	cp := cachedPostgreSQL{PostgreSQL: inner, m: m, ds: DataSource{ID: xid.New()}}

	tr := processor.TimeRange{From: _testCacheFrom, To: _testCacheFrom.Add(time.Hour)}

	fresh, err := cp.Query(t.Context(), "SELECT $env", tr, map[string]string{"env": "prod"})
	require.NoError(t, err)

	// a viewer a few seconds later on the same grid reads the same answer.
	later := processor.TimeRange{From: tr.From.Add(3 * time.Second), To: tr.To.Add(3 * time.Second)}

	kept, err := cp.Query(t.Context(), "SELECT $env", later, map[string]string{"env": "prod"})
	require.NoError(t, err)

	// the kept answer draws the same chart as the fresh one.
	freshRes, err := fresh.Transform(processor.ChartTypeLine)
	require.NoError(t, err)

	keptRes, err := kept.Transform(processor.ChartTypeLine)
	require.NoError(t, err)

	assert.Equal(t, freshRes, keptRes)

	// the fill adds the bucket the rows lack.
	require.NotEmpty(t, keptRes.Data)
	assert.Len(t, keptRes.Data[0].Metrics, 2)

	// another query is another answer.
	_, err = cp.Query(t.Context(), "SELECT 2", tr, map[string]string{"env": "prod"})
	require.NoError(t, err)

	// so is the same query with another variable value.
	_, err = cp.Query(t.Context(), "SELECT $env", tr, map[string]string{"env": "dev"})
	require.NoError(t, err)

	assert.Equal(t, []processor.TimeRange{tr.AlignTo(_cacheGrid), tr.AlignTo(_cacheGrid), tr.AlignTo(_cacheGrid)}, inner.ranges)
}

func Test_cachedMySQL_Query(t *testing.T) {
	t.Parallel()

	// a fill only comes from a query or a kept answer, so the result is
	// decoded. The kept answer must still fill.
	var res processor.MySQLQueryResult

	require.NoError(t, json.Unmarshal([]byte(`{
		"columns": ["time", "code", "day", "total", "ratio"],
		"columnTypes": ["BIGINT", "VARCHAR", "DATE", "DECIMAL", "FLOAT"],
		"rows": [[1704110400, "200", "2024-01-01T00:00:00Z", "10.50", 1.5]],
		"fill": {"previous": true, "interval": 60, "from": 1704110400, "to": 1704110460}
	}`), &res))

	inner := &recordingMySQL{res: &res}

	m, _ := prepCacheManager(t, stubCache(nil, nil, nil))
	cm := cachedMySQL{MySQL: inner, m: m, ds: DataSource{ID: xid.New()}}

	tr := processor.TimeRange{From: _testCacheFrom, To: _testCacheFrom.Add(time.Hour)}

	fresh, err := cm.Query(t.Context(), "SELECT $env", tr, map[string]string{"env": "prod"})
	require.NoError(t, err)

	// a viewer a few seconds later on the same grid reads the same answer.
	later := processor.TimeRange{From: tr.From.Add(3 * time.Second), To: tr.To.Add(3 * time.Second)}

	kept, err := cm.Query(t.Context(), "SELECT $env", later, map[string]string{"env": "prod"})
	require.NoError(t, err)

	// the column types travel with the answer, so the VARCHAR of numbers
	// stays a label rather than turning into a series, and the date label
	// reads the same.
	assert.Equal(t, inner.res.ColumnTypes, kept.ColumnTypes)

	freshRes, err := fresh.Transform(processor.ChartTypeLine)
	require.NoError(t, err)

	keptRes, err := kept.Transform(processor.ChartTypeLine)
	require.NoError(t, err)

	assert.Equal(t, freshRes, keptRes)

	// the fill adds the bucket the rows lack.
	require.NotEmpty(t, keptRes.Data)
	assert.Len(t, keptRes.Data[0].Metrics, 2)

	// another query is another answer.
	_, err = cm.Query(t.Context(), "SELECT 2", tr, map[string]string{"env": "prod"})
	require.NoError(t, err)

	// so is the same query with another variable value.
	_, err = cm.Query(t.Context(), "SELECT $env", tr, map[string]string{"env": "dev"})
	require.NoError(t, err)

	assert.Equal(t, []processor.TimeRange{tr.AlignTo(_cacheGrid), tr.AlignTo(_cacheGrid), tr.AlignTo(_cacheGrid)}, inner.ranges)
}

func Test_cachedLogs_TestConnection(t *testing.T) {
	t.Parallel()

	cl := cachedLogs{client: &recordingLogs{status: processor.ConnectionStatusUnreachable}}

	cs, err := cl.TestConnection(t.Context())
	require.NoError(t, err)
	assert.Equal(t, processor.ConnectionStatusUnreachable, cs)
}

func Test_cachedLogs_Logs(t *testing.T) {
	t.Parallel()

	cursor := &processor.Cursor{}
	require.NoError(t, cursor.UnmarshalText([]byte("ns:1704110400000000000")))

	inner := &recordingLogs{
		lines: &processor.LogsResult{
			Status: processor.QueryStatusOK,
			Lines: []processor.LogLine{
				{
					ID:     "a",
					Time:   time.Date(2024, 1, 1, 12, 30, 0, 0, time.UTC),
					Level:  processor.LogLevelInfo,
					Line:   "started",
					Labels: map[string]string{"app": "api"},
					Fields: map[string]string{},
				},
			},
			NextCursor: null.ValueFrom(*cursor),
		},
	}

	m, _ := prepCacheManager(t, stubCache(nil, nil, nil))
	cl := cachedLogs{client: inner, m: m, ds: DataSource{ID: xid.New()}}

	tr := processor.TimeRange{From: _testCacheFrom, To: _testCacheFrom.Add(time.Hour)}

	// error
	_, err := cl.Logs(t.Context(), `{app="api"}`, tr, processor.LogsPage{Limit: 10, Cursor: null.ValueFrom(processor.Cursor{})})
	assert.Error(t, err)
	assert.Empty(t, inner.ranges)

	// success
	page := processor.LogsPage{Limit: 10, Cursor: null.ValueFrom(*cursor)}

	fresh, err := cl.Logs(t.Context(), `{app="api"}`, tr, page)
	require.NoError(t, err)

	// a viewer a few seconds later on the same grid reads the same answer.
	later := processor.TimeRange{From: tr.From.Add(3 * time.Second), To: tr.To.Add(3 * time.Second)}

	kept, err := cl.Logs(t.Context(), `{app="api"}`, later, page)
	require.NoError(t, err)
	assert.Equal(t, fresh, kept)

	// a page of another size is another answer, and so is another query.
	_, err = cl.Logs(t.Context(), `{app="api"}`, tr, processor.LogsPage{Limit: 20, Cursor: page.Cursor})
	require.NoError(t, err)

	_, err = cl.Logs(t.Context(), `{app="web"}`, tr, page)
	require.NoError(t, err)

	// so is a page read in another order.
	_, err = cl.Logs(t.Context(), `{app="api"}`, tr, processor.LogsPage{Limit: 10, Cursor: page.Cursor, Order: processor.LogsOrderAsc})
	require.NoError(t, err)

	assert.Equal(t, []processor.TimeRange{tr.AlignTo(_cacheGrid), tr.AlignTo(_cacheGrid), tr.AlignTo(_cacheGrid), tr.AlignTo(_cacheGrid)}, inner.ranges)
}

func Test_cachedLogs_LogsVolume(t *testing.T) {
	t.Parallel()

	inner := &recordingLogs{
		volume: &processor.QueryResult{
			Status: processor.QueryStatusOK,
			Data: []processor.QueryResultSeries{
				{Labels: map[string]string{"level": "info"}, Metrics: [][2]any{{int64(1704110460), float64(3)}}},
			},
		},
	}

	m, _ := prepCacheManager(t, stubCache(nil, nil, nil))
	cl := cachedLogs{client: inner, m: m, ds: DataSource{ID: xid.New()}}

	tr := processor.TimeRange{From: _testCacheFrom, To: _testCacheFrom.Add(time.Hour)}

	fresh, err := cl.LogsVolume(t.Context(), `{app="api"}`, tr)
	require.NoError(t, err)

	// a viewer a few seconds later on the same grid reads the same answer.
	later := processor.TimeRange{From: tr.From.Add(3 * time.Second), To: tr.To.Add(3 * time.Second)}

	kept, err := cl.LogsVolume(t.Context(), `{app="api"}`, later)
	require.NoError(t, err)

	// numbers come back from JSON as float64, so the answer is compared
	// as the response it is sent as.
	freshJSON, err := json.Marshal(fresh)
	require.NoError(t, err)

	keptJSON, err := json.Marshal(kept)
	require.NoError(t, err)

	assert.JSONEq(t, string(freshJSON), string(keptJSON))

	// another query is another answer.
	_, err = cl.LogsVolume(t.Context(), `{app="web"}`, tr)
	require.NoError(t, err)

	assert.Equal(t, []processor.TimeRange{tr.AlignTo(_cacheGrid), tr.AlignTo(_cacheGrid)}, inner.ranges)
}

func Test_cachedLogs_LogFields(t *testing.T) {
	t.Parallel()

	inner := &recordingLogs{
		fields: &processor.LogFieldsResult{
			Fields: []processor.LogField{{Name: "app", Kind: processor.LogFieldKindLabel}},
		},
	}

	m, _ := prepCacheManager(t, stubCache(nil, nil, nil))
	cl := cachedLogs{client: inner, m: m, ds: DataSource{ID: xid.New()}}

	tr := processor.TimeRange{From: _testCacheFrom, To: _testCacheFrom.Add(time.Hour)}

	fresh, err := cl.LogFields(t.Context(), "", tr)
	require.NoError(t, err)

	// a viewer a few seconds later on the same grid reads the same answer.
	later := processor.TimeRange{From: tr.From.Add(3 * time.Second), To: tr.To.Add(3 * time.Second)}

	kept, err := cl.LogFields(t.Context(), "", later)
	require.NoError(t, err)
	assert.Equal(t, fresh, kept)

	// another query is another answer.
	_, err = cl.LogFields(t.Context(), `{app="web"}`, tr)
	require.NoError(t, err)

	assert.Equal(t, []processor.TimeRange{tr.AlignTo(_cacheGrid), tr.AlignTo(_cacheGrid)}, inner.ranges)
}

func Test_cachedLogs_LogFieldValues(t *testing.T) {
	t.Parallel()

	inner := &recordingLogs{
		values: &processor.LogFieldValuesResult{
			Values: []processor.LogFieldValue{{Value: "api", Count: null.IntFrom(3)}},
		},
	}

	m, _ := prepCacheManager(t, stubCache(nil, nil, nil))
	cl := cachedLogs{client: inner, m: m, ds: DataSource{ID: xid.New()}}

	tr := processor.TimeRange{From: _testCacheFrom, To: _testCacheFrom.Add(time.Hour)}

	fresh, err := cl.LogFieldValues(t.Context(), "app", "", tr)
	require.NoError(t, err)

	// a viewer a few seconds later on the same grid reads the same answer.
	later := processor.TimeRange{From: tr.From.Add(3 * time.Second), To: tr.To.Add(3 * time.Second)}

	kept, err := cl.LogFieldValues(t.Context(), "app", "", later)
	require.NoError(t, err)
	assert.Equal(t, fresh, kept)

	// another field is another answer, and so is another query.
	_, err = cl.LogFieldValues(t.Context(), "level", "", tr)
	require.NoError(t, err)

	_, err = cl.LogFieldValues(t.Context(), "app", `{app="web"}`, tr)
	require.NoError(t, err)

	assert.Equal(t, []processor.TimeRange{tr.AlignTo(_cacheGrid), tr.AlignTo(_cacheGrid), tr.AlignTo(_cacheGrid)}, inner.ranges)
}

func Test_cachedTraces_Trace(t *testing.T) {
	t.Parallel()

	inner := &recordingTraces{}

	m, _ := prepCacheManager(t, stubCache(nil, nil, nil))
	ct := cachedTraces{Traces: inner, m: m, ds: DataSource{ID: xid.New()}}

	fresh, err := ct.Trace(t.Context(), "a")
	require.NoError(t, err)

	kept, err := ct.Trace(t.Context(), "a")
	require.NoError(t, err)
	assert.Equal(t, fresh, kept)

	// another trace is another answer.
	other, err := ct.Trace(t.Context(), "b")
	require.NoError(t, err)
	assert.Equal(t, processor.TraceID("b"), other.ID)
	assert.Equal(t, []processor.TraceID{"a", "b"}, inner.ids)
}

func Test_cachedTraces_SearchTraces(t *testing.T) {
	t.Parallel()

	inner := &recordingTraces{}

	m, _ := prepCacheManager(t, stubCache(nil, nil, nil))
	ct := cachedTraces{Traces: inner, m: m, ds: DataSource{ID: xid.New()}}

	// the source is asked for this window, also off the grid.
	tr := processor.TimeRange{From: _testCacheFrom.Add(time.Second), To: _testCacheFrom.Add(time.Hour)}

	fresh, err := ct.SearchTraces(t.Context(), "{}", tr)
	require.NoError(t, err)

	kept, err := ct.SearchTraces(t.Context(), "{}", tr)
	require.NoError(t, err)
	assert.Equal(t, fresh, kept)

	// another query is another answer, and so is another window.
	_, err = ct.SearchTraces(t.Context(), "{ status = error }", tr)
	require.NoError(t, err)

	// a part of a second asks for the whole one.
	later := processor.TimeRange{From: tr.From, To: tr.To.Add(time.Second)}

	_, err = ct.SearchTraces(t.Context(), "{}", processor.TimeRange{From: tr.From, To: tr.To.Add(time.Millisecond)})
	require.NoError(t, err)

	assert.Equal(t, []string{"{}", "{ status = error }", "{}"}, inner.queries)
	assert.Equal(t, []processor.TimeRange{tr, tr, later}, inner.ranges)
}

func Test_cachedTraces_TraceFields(t *testing.T) {
	t.Parallel()

	inner := &recordingTraces{}

	m, _ := prepCacheManager(t, stubCache(nil, nil, nil))
	ct := cachedTraces{Traces: inner, m: m, ds: DataSource{ID: xid.New()}}

	tr := processor.TimeRange{From: _testCacheFrom.Add(time.Second), To: _testCacheFrom.Add(time.Hour)}

	fresh, err := ct.TraceFields(t.Context(), "", tr)
	require.NoError(t, err)

	kept, err := ct.TraceFields(t.Context(), "", tr)
	require.NoError(t, err)
	assert.Equal(t, fresh, kept)

	// another query is another answer, and a part of a second asks for the
	// whole one.
	_, err = ct.TraceFields(t.Context(), "{ status = error }", processor.TimeRange{From: tr.From, To: tr.To.Add(time.Millisecond)})
	require.NoError(t, err)

	assert.Equal(t, []string{"", "{ status = error }"}, inner.queries)
	assert.Equal(t, []processor.TimeRange{tr, {From: tr.From, To: tr.To.Add(time.Second)}}, inner.ranges)
}

func Test_cachedTraces_TraceFieldValues(t *testing.T) {
	t.Parallel()

	inner := &recordingTraces{}

	m, _ := prepCacheManager(t, stubCache(nil, nil, nil))
	ct := cachedTraces{Traces: inner, m: m, ds: DataSource{ID: xid.New()}}

	tr := processor.TimeRange{From: _testCacheFrom.Add(time.Second), To: _testCacheFrom.Add(time.Hour)}

	fresh, err := ct.TraceFieldValues(t.Context(), "name", "", tr)
	require.NoError(t, err)

	kept, err := ct.TraceFieldValues(t.Context(), "name", "", tr)
	require.NoError(t, err)
	assert.Equal(t, fresh, kept)

	// another field is another answer, and so is another query.
	_, err = ct.TraceFieldValues(t.Context(), "status", "", tr)
	require.NoError(t, err)

	_, err = ct.TraceFieldValues(t.Context(), "name", "{ status = error }", tr)
	require.NoError(t, err)

	assert.Equal(t, []string{"name", "status", "name"}, inner.fields)
	assert.Equal(t, []string{"", "", "{ status = error }"}, inner.queries)
	assert.Equal(t, []processor.TimeRange{tr, tr, tr}, inner.ranges)
}

func Test_cachedQuery(t *testing.T) {
	t.Parallel()

	rows := &processor.PostgreSQLQueryResult{
		Columns: []string{"time", "value"},
		Rows:    [][]any{{1704110400.0, 10.0}},
	}

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	cc := map[string]struct {
		// Kept is what the cache holds before the calls.
		Kept   map[string][]byte
		GetErr error
		SetErr error

		// Context is the callers' context, and Callers how many of them
		// ask at once.
		Context context.Context
		Callers int

		Answer  *processor.PostgreSQLQueryResult
		CallErr error

		Result *processor.PostgreSQLQueryResult
		Err    error
		Calls  int

		// TestHeld holds the data source's connection test for as long as
		// the callers run.
		TestHeld bool

		// Sets counts the answers written to the cache, a failed write
		// included.
		Sets int

		// Forgotten indicates whether the runner's passing test is dropped.
		Forgotten bool

		// Hits, Misses and Shared count the lookups answered each way,
		// -1 standing for none.
		Hits   float64
		Misses float64
		Shared float64
		Log    string
	}{
		"Answer kept a moment ago": {
			Kept:    map[string][]byte{"key": []byte(`{"columns":["time","value"],"rows":[[1704110400,10]]}`)},
			Callers: 1,
			Result:  rows,
			Hits:    1,
			Misses:  -1,
			Shared:  -1,
		},
		"First call keeps its answer": {
			Callers: 1,
			Answer:  rows,
			Result:  rows,
			Calls:   1,
			Sets:    1,
			Hits:    -1,
			Misses:  1,
			Shared:  -1,
		},
		"Error is not kept": {
			Callers: 1,
			CallErr: assert.AnError,
			Err:     assert.AnError,
			Calls:   1,
			Hits:    -1,
			Misses:  1,
			Shared:  -1,
		},
		// a metric that starts reporting shows at once rather than after
		// the empty answer expires.
		"Answer without data is not kept": {
			Callers: 1,
			Answer:  &processor.PostgreSQLQueryResult{Columns: []string{"value"}},
			Result:  &processor.PostgreSQLQueryResult{Columns: []string{"value"}},
			Calls:   1,
			Hits:    -1,
			Misses:  1,
			Shared:  -1,
		},
		"Cache that cannot be read": {
			GetErr:  assert.AnError,
			Callers: 1,
			Answer:  rows,
			Result:  rows,
			Calls:   1,
			Sets:    1,
			Hits:    -1,
			Misses:  1,
			Shared:  -1,
			Log:     "cannot read the query cache",
		},
		"Kept answer that no longer decodes": {
			Kept:    map[string][]byte{"key": []byte(`{`)},
			Callers: 1,
			Answer:  rows,
			Result:  rows,
			Calls:   1,
			Sets:    1,
			Hits:    -1,
			Misses:  1,
			Shared:  -1,
			Log:     "cannot decode a cached query answer",
		},
		"Cache that cannot be written": {
			SetErr:  assert.AnError,
			Callers: 1,
			Answer:  rows,
			Result:  rows,
			Calls:   1,
			Sets:    1,
			Hits:    -1,
			Misses:  1,
			Shared:  -1,
			Log:     "cannot write the query cache",
		},
		"Answer that cannot be encoded": {
			Callers: 1,
			Answer:  &processor.PostgreSQLQueryResult{Columns: []string{"value"}, Rows: [][]any{{math.Inf(1)}}},
			Result:  &processor.PostgreSQLQueryResult{Columns: []string{"value"}, Rows: [][]any{{math.Inf(1)}}},
			Calls:   1,
			Hits:    -1,
			Misses:  1,
			Shared:  -1,
			Log:     "cannot encode a query answer for the cache",
		},
		// the calls waiting on the query would get the cancellation too.
		"A caller that gave up does not cancel the query": {
			Context: cancelled,
			Callers: 1,
			Answer:  rows,
			Result:  rows,
			Calls:   1,
			Sets:    1,
			Hits:    -1,
			Misses:  1,
			Shared:  -1,
		},
		"Calls at once share one query": {
			Callers: 5,
			Answer:  rows,
			Result:  rows,
			Calls:   1,
			Sets:    1,
			Hits:    -1,
			Misses:  1,
			Shared:  4,
		},
		"Calls at once share one failing query": {
			Callers: 5,
			CallErr: assert.AnError,
			Err:     assert.AnError,
			Calls:   1,
			Hits:    -1,
			Misses:  1,
			Shared:  4,
		},
		"A data source found down is tested again": {
			Callers:   1,
			CallErr:   processor.ConnectionStatusUnreachable.Error(),
			Err:       processor.ConnectionStatusUnreachable.Error(),
			Calls:     1,
			Hits:      -1,
			Misses:    1,
			Shared:    -1,
			Forgotten: true,
		},
		// only the caller that ran the query waits for the test to end; the
		// ones sharing its answer have it already.
		"Calls sharing a failing query do not wait on the connection test": {
			Callers:   5,
			CallErr:   processor.ConnectionStatusUnreachable.Error(),
			TestHeld:  true,
			Err:       processor.ConnectionStatusUnreachable.Error(),
			Calls:     1,
			Hits:      -1,
			Misses:    1,
			Shared:    4,
			Forgotten: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			// the bubble lets the test wait until every caller is either
			// inside the query or waiting on it before letting it answer.
			synctest.Test(t, func(t *testing.T) {
				ctx := c.Context
				if ctx == nil {
					ctx = t.Context()
				}

				cache := stubCache(c.Kept, c.GetErr, c.SetErr)
				m, rg := prepCacheManager(t, cache)

				w, buf := testutil.NewBuffer()
				m.log = slog.New(slog.NewTextHandler(w, nil))

				r := prepStubRunner(m, &stubClient{}, timeutil.Now())
				r.testedAt = timeutil.Now()
				r.tested = processor.ConnectionStatusSuccess

				var (
					mu    sync.Mutex
					calls int
					done  int
				)

				release := make(chan struct{})

				call := func(ctx context.Context) (*processor.PostgreSQLQueryResult, error) {
					mu.Lock()
					calls++
					mu.Unlock()

					<-release

					if err := ctx.Err(); err != nil {
						return nil, err
					}

					return c.Answer, c.CallErr
				}

				results := make([]*processor.PostgreSQLQueryResult, c.Callers)
				errs := make([]error, c.Callers)

				supv := xync.NewSupervisor()

				for i := range c.Callers {
					supv.Go(func(context.Context) {
						results[i], errs[i] = cachedQuery(ctx, m, r.ds.ID, "key", call)

						mu.Lock()
						done++
						mu.Unlock()
					})
				}

				if c.TestHeld {
					unlock, lerr := m.tests.Lock(ctx, r.ds.ID)
					require.NoError(t, lerr)

					synctest.Wait()
					close(release)
					synctest.Wait()

					assert.Equal(t, c.Callers-1, done)

					unlock()
				} else {
					synctest.Wait()
					close(release)
				}

				supv.Wait()

				require.NoError(t, w.Flush())

				for i := range c.Callers {
					testutil.AssertEqualError(t, c.Err, errs[i])
					assert.Equal(t, c.Result, results[i])
				}

				assert.Equal(t, c.Calls, calls)
				assert.Equal(t, c.Forgotten, r.testedAt.IsZero())
				assert.Len(t, cache.SetCalls(), c.Sets)
				assert.InDelta(t, c.Hits, lookups(t, rg, _lookupHit), 0.0001)
				assert.InDelta(t, c.Misses, lookups(t, rg, _lookupMiss), 0.0001)
				assert.InDelta(t, c.Shared, lookups(t, rg, _lookupShared), 0.0001)

				if c.Log == "" {
					assert.Empty(t, buf.String())
					return
				}

				assert.Contains(t, buf.String(), c.Log)
			})
		})
	}
}

func Test_variableArgs(t *testing.T) {
	cc := map[string]struct {
		Query  string
		Vars   map[string]string
		Result []string
	}{
		"No variables": {
			Query:  "SELECT $env",
			Result: []string{},
		},
		"Referenced variables in key order": {
			Query:  "SELECT $step, '$env', $a",
			Vars:   map[string]string{"step": "5m", "env": "prod", "a": "", "other": "x"},
			Result: []string{"a=", "env=prod", "step=5m"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, variableArgs(c.Query, c.Vars))
		})
	}
}

func Test_cacheKey(t *testing.T) {
	t.Parallel()

	ds := DataSource{ID: xid.New()}
	tr := processor.TimeRange{From: _testCacheFrom, To: _testCacheFrom.Add(time.Hour)}.Normalize()
	key := cacheKey(ds, "query_range", tr, "up")

	edited := ds
	edited.UpdatedAt = null.TimeFrom(_testCacheFrom)

	cc := map[string]struct {
		DS     DataSource
		Method string
		TR     processor.TimeRange
		Args   []string
		Same   bool
	}{
		"Same query": {
			DS:     ds,
			Method: "query_range",
			TR:     tr,
			Args:   []string{"up"},
			Same:   true,
		},
		// two viewers' "last hour" a few seconds apart align to one step.
		"Range a few seconds later in the same step": {
			DS:     ds,
			Method: "query_range",
			TR:     processor.TimeRange{From: _testCacheFrom.Add(5 * time.Second), To: _testCacheFrom.Add(time.Hour + 5*time.Second)}.Normalize(),
			Args:   []string{"up"},
			Same:   true,
		},
		// the same query on two organizations' data sources never shares.
		"Another data source": {
			DS:     DataSource{ID: xid.New()},
			Method: "query_range",
			TR:     tr,
			Args:   []string{"up"},
		},
		"Edited data source": {
			DS:     edited,
			Method: "query_range",
			TR:     tr,
			Args:   []string{"up"},
		},
		"Another method": {
			DS:     ds,
			Method: "logs_volume",
			TR:     tr,
			Args:   []string{"up"},
		},
		"Another query": {
			DS:     ds,
			Method: "query_range",
			TR:     tr,
			Args:   []string{"down"},
		},
		"Another range": {
			DS:     ds,
			Method: "query_range",
			TR:     processor.TimeRange{From: _testCacheFrom, To: _testCacheFrom.Add(2 * time.Hour)}.Normalize(),
			Args:   []string{"up"},
		},
		"Another argument": {
			DS:     ds,
			Method: "query_range",
			TR:     tr,
			Args:   []string{"up", "10"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			got := cacheKey(c.DS, c.Method, c.TR, c.Args...)

			assert.Regexp(t, "^"+_cacheKeyPrefix+"[0-9a-f]{64}$", got)
			assert.Equal(t, c.Same, got == key)
		})
	}
}
