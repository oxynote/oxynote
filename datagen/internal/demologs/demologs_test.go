package demologs

import (
	"encoding/json"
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

func Test_NewGenerator(t *testing.T) {
	t.Parallel()

	r := mockmetrics.NewRand(1)

	g := NewGenerator(r)
	require.NotNil(t, g)

	assert.Equal(t, r, g.r)
}

func Test_Generator_NewTick(t *testing.T) {
	t.Parallel()

	var (
		g    = NewGenerator(mockmetrics.NewRand(1))
		now  = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		span = time.Minute
	)

	for range 100 {
		logs := g.NewTick(now, span)
		require.NotEmpty(t, logs)
		require.LessOrEqual(t, len(logs), MaxTickLogs)

		for _, l := range logs {
			assert.False(t, l.Time.After(now))
			assert.True(t, l.Time.After(now.Add(-span)))
		}
	}
}

func Test_Generator_newLog(t *testing.T) {
	t.Parallel()

	var (
		g   = NewGenerator(mockmetrics.NewRand(1))
		now = time.Date(2026, 1, 1, 12, 0, 0, 0, time.FixedZone("x", 3600))
	)

	services := map[string]bool{}
	envs := map[string]bool{}

	for range 500 {
		l := g.newLog(now)

		services[l.Service] = true
		envs[l.Env] = true

		assert.Equal(t, now.UTC(), l.Time)
		assert.Equal(t, time.UTC, l.Time.Location())
		assert.True(t, strings.HasPrefix(l.Host, l.Service+"-"))
		assert.NotEmpty(t, l.Message)
	}

	assert.Len(t, services, len(_services))
	assert.Len(t, envs, 2)
}

func Test_Generator_newLevel(t *testing.T) {
	t.Parallel()

	g := NewGenerator(mockmetrics.NewRand(1))
	counts := map[string]int{}

	for range 5000 {
		counts[g.newLevel()]++
	}

	assert.Len(t, counts, 4)
	assert.Greater(t, counts["info"], counts["warn"])
	assert.Greater(t, counts["warn"], counts["error"])
}

func Test_Generator_newMessage(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Service string
		Check   func(t *testing.T, message string)
	}{
		"JSON line": {
			Service: _serviceAPI,
			Check: func(t *testing.T, message string) {
				t.Helper()

				var line map[string]any

				require.NoError(t, json.Unmarshal([]byte(message), &line))
				assert.Equal(t, "error", line["level"])
				assert.InDelta(t, 501, line["status"], 2)
			},
		},
		"Logfmt line": {
			Service: _serviceWorker,
			Check: func(t *testing.T, message string) {
				t.Helper()

				assert.Contains(t, message, `level=error msg="job finished" job=`)
			},
		},
		"Plain line": {
			Service: _serviceGateway,
			Check: func(t *testing.T, message string) {
				t.Helper()

				assert.Contains(t, message, `"GET /`)
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			g := NewGenerator(mockmetrics.NewRand(1))

			c.Check(t, g.newMessage(c.Service, "error"))
		})
	}
}

func Test_Generator_newStatus(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Level  string
		Result []int
	}{
		"Error": {Level: "error", Result: []int{500, 503}},
		"Warn":  {Level: "warn", Result: []int{404, 429}},
		"Info":  {Level: "info", Result: []int{200, 201}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			g := NewGenerator(mockmetrics.NewRand(1))

			for range 50 {
				assert.Contains(t, c.Result, g.newStatus(c.Level))
			}
		})
	}
}
