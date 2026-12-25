package demologs

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oxynote/oxynote/datagen/internal/mockmetrics"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_Between(t *testing.T) {
	t.Parallel()

	from := time.Date(2026, 1, 1, 12, 0, 20, 0, time.UTC)
	to := from.Add(24 * time.Hour)

	logs := Between(from, to)
	assert.GreaterOrEqual(t, len(logs), 24*60)
	assert.LessOrEqual(t, len(logs), (24*60+1)*_maxTickLogs)
	assert.False(t, logs[0].Time.Before(from))
	assert.True(t, logs[len(logs)-1].Time.Before(to))
	assert.True(t, slices.IsSortedFunc(logs, func(a, b Log) int { return a.Time.Compare(b.Time) }))

	traced := 0
	ids := map[string]bool{}

	for _, l := range logs {
		if l.TraceID != "" {
			traced++
			ids[l.TraceID] = true
		}
	}

	assert.Len(t, ids, traced)

	// periods that follow one another hold every log once, also when one
	// ends at the very time of a log.
	parts := Between(from, logs[7].Time)
	assert.Len(t, parts, 7)

	for at := logs[7].Time; at.Before(to); at = at.Add(5 * time.Second) {
		parts = append(parts, Between(at, slices.MinFunc([]time.Time{at.Add(5 * time.Second), to}, time.Time.Compare))...)
	}

	assert.Equal(t, logs, parts)
	assert.Empty(t, Between(from, from))
}

func Test_newTick(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	for i := range 100 {
		at := start.Add(time.Duration(i) * _tick)

		logs := newTick(at)
		require.NotEmpty(t, logs)
		require.LessOrEqual(t, len(logs), _maxTickLogs)
		assert.Equal(t, logs, newTick(at))
		assert.False(t, logs[0].Time.Before(at))
		assert.True(t, logs[len(logs)-1].Time.Before(at.Add(_tick)))
	}
}

func Test_newLog(t *testing.T) {
	t.Parallel()

	var (
		r   = mockmetrics.NewRand(1)
		now = time.Date(2026, 1, 1, 12, 0, 0, 0, time.FixedZone("x", 3600))
	)

	services := map[string]bool{}
	envs := map[string]bool{}

	for range 500 {
		l := newLog(r, now)

		services[l.Service] = true
		envs[l.Env] = true

		assert.Equal(t, now.UTC(), l.Time)
		assert.Equal(t, time.UTC, l.Time.Location())
		assert.True(t, strings.HasPrefix(l.Host, l.Service+"-"))

		switch l.Service {
		case ServiceAPI:
			var line struct {
				Level      string `json:"level"`
				Method     string `json:"method"`
				Path       string `json:"path"`
				Status     int    `json:"status"`
				DurationMs int64  `json:"duration_ms"` //nolint:tagliatelle // the demo log's field
				TraceID    string `json:"trace_id"`    //nolint:tagliatelle // the demo log's field
			}

			require.NoError(t, json.Unmarshal([]byte(l.Message), &line))
			assert.Equal(t, l.Level, line.Level)
			assert.Equal(t, l.Operation, line.Method+" "+line.Path)
			assert.Equal(t, l.Status, line.Status)
			assert.Equal(t, l.Duration.Milliseconds(), line.DurationMs)
			assert.Equal(t, l.TraceID, line.TraceID)
			assert.Len(t, l.TraceID, 16)
		case _serviceWorker:
			assert.Contains(t, l.Message, fmt.Sprintf(`level=%s msg="job finished" job=%s attempt=`, l.Level, l.Operation))
			assert.Contains(t, l.Message, fmt.Sprintf(" duration_ms=%d trace_id=%s", l.Duration.Milliseconds(), l.TraceID))
			assert.Contains(t, _jobs, l.Operation)
			assert.Zero(t, l.Status)
			assert.Len(t, l.TraceID, 16)
		default:
			assert.Contains(t, l.Message, `"GET /`)
			assert.Empty(t, l.TraceID)
		}
	}

	assert.Len(t, services, len(_services))
	assert.Len(t, envs, 2)
}

func Test_newLevel(t *testing.T) {
	t.Parallel()

	r := mockmetrics.NewRand(1)
	counts := map[string]int{}

	for range 5000 {
		counts[newLevel(r)]++
	}

	assert.Len(t, counts, 4)
	assert.Greater(t, counts["info"], counts["warn"])
	assert.Greater(t, counts["warn"], counts[LevelError])
}

func Test_newStatus(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Level  string
		Result []int
	}{
		"Error": {Level: LevelError, Result: []int{500, 503}},
		"Warn":  {Level: "warn", Result: []int{404, 429}},
		"Info":  {Level: "info", Result: []int{200, 201}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			r := mockmetrics.NewRand(1)

			for range 50 {
				assert.Contains(t, c.Result, newStatus(r, c.Level))
			}
		})
	}
}
