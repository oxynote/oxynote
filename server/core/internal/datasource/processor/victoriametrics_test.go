package processor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/orlangure/gnomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// _victoriaMetricsMatcher selects the vm_test_ series of the samples.
	_victoriaMetricsMatcher = `{__name__=~"vm_test_.*"}`

	// _victoriaMetricsFillerCount is how many filler metrics are seeded
	// besides the vm_test_ metrics.
	_victoriaMetricsFillerCount = 150

	// _victoriaMetricsSeries is how many series the samples hold.
	_victoriaMetricsSeries = _victoriaMetricsFillerCount + 3

	// _victoriaMetricsOddLevelsOffset is how far from the window the samples
	// of the odd levels are.
	_victoriaMetricsOddLevelsOffset = -72 * time.Hour

	// _victoriaMetricsReadyInterval is how often the samples are checked
	// for being readable after they were imported.
	_victoriaMetricsReadyInterval = 200 * time.Millisecond
)

// _victoriaMetricsVersions are the VictoriaMetrics image tags the
// integration tests run against: the oldest supported release and the
// newest.
var _victoriaMetricsVersions = []string{"v1.130.0", "v1.159.0"}

// _victoriaMetricsAddrs maps a VictoriaMetrics version to the address of
// its container.
var _victoriaMetricsAddrs = map[string]string{}

// startVictoriaMetrics starts a VictoriaMetrics container of the given
// version holding the samples. It returns once every series can be read.
func startVictoriaMetrics(version string) (*gnomock.Container, error) {
	return gnomock.StartCustom(
		"docker.io/victoriametrics/victoria-metrics:"+version,
		gnomock.DefaultTCP(8428),
		gnomock.WithTimeout(3*time.Minute),
		gnomock.WithHealthCheck(func(ctx context.Context, c *gnomock.Container) error {
			_, err := containerRequest(ctx, http.MethodGet, "http://"+c.DefaultAddress()+"/health", "", nil)

			return err
		}),
		gnomock.WithInit(func(ctx context.Context, c *gnomock.Container) error {
			return importVictoriaMetricsSamples(ctx, c.DefaultAddress())
		}),
	)
}

// importVictoriaMetricsSamples imports a sample every 15s of the logs
// window for two request counters and a gauge, with their help and type,
// plus one sample each for the filler metrics. The gauge also has one
// sample for each odd level, days earlier, since label lookups cover whole
// days. It returns once every series can be read.
func importVictoriaMetricsSamples(ctx context.Context, addr string) error {
	var body bytes.Buffer

	body.WriteString("# HELP vm_test_requests_total Requests served.\n# TYPE vm_test_requests_total counter\n")
	body.WriteString("# HELP vm_test_up Whether the job is up.\n# TYPE vm_test_up gauge\n")

	for i, t := 0, _logsWindow.From; t.Before(_logsWindow.To); i, t = i+1, t.Add(15*time.Second) {
		fmt.Fprintf(&body, "vm_test_requests_total{job=\"api\",code=\"200\"} %d %d\n", i*10, t.UnixMilli())
		fmt.Fprintf(&body, "vm_test_requests_total{job=\"api\",code=\"500\"} %d %d\n", i, t.UnixMilli())
		fmt.Fprintf(&body, "vm_test_up{job=\"api\"} 1 %d\n", t.UnixMilli())
	}

	for i := range _victoriaMetricsFillerCount {
		fmt.Fprintf(&body, "vm_fill_%03d{job=\"fill\"} 1 %d\n", i, _logsWindow.From.UnixMilli())
	}

	for _, level := range _oddLevels {
		fmt.Fprintf(&body, "vm_test_up{level=%q} 1 %d\n", level, _logsWindow.From.Add(_victoriaMetricsOddLevelsOffset).UnixMilli())
	}

	if _, err := containerRequest(ctx, http.MethodPost, "http://"+addr+"/api/v1/import/prometheus", "", body.Bytes()); err != nil {
		return err
	}

	params := url.Values{
		"match[]": {`{job=~"api|fill"}`},
		"start":   {_logsWindow.From.Format(time.RFC3339)},
		"end":     {_logsWindow.To.Format(time.RFC3339)},
	}

	// imported samples become readable once VictoriaMetrics flushes them.
	return backoff.Retry(func() error {
		if _, err := containerRequest(ctx, http.MethodPost, "http://"+addr+"/internal/force_flush", "", nil); err != nil {
			return backoff.Permanent(err)
		}

		res, err := containerRequest(ctx, http.MethodGet, "http://"+addr+"/api/v1/series?"+params.Encode(), "", nil)
		if err != nil {
			return backoff.Permanent(err)
		}

		var series struct {
			Data []map[string]string `json:"data"`
		}

		if err := json.Unmarshal(res, &series); err != nil {
			return backoff.Permanent(err)
		}

		if len(series.Data) != _victoriaMetricsSeries {
			return fmt.Errorf("victoriametrics holds %d series, want %d", len(series.Data), _victoriaMetricsSeries)
		}

		return nil
	}, backoff.WithContext(backoff.NewConstantBackOff(_victoriaMetricsReadyInterval), ctx))
}

// victoriaMetricsMetricNames returns every metric name seeded into the
// VictoriaMetrics test containers, sorted.
func victoriaMetricsMetricNames() []string {
	names := make([]string, 0, _victoriaMetricsFillerCount+2)

	for i := range _victoriaMetricsFillerCount {
		names = append(names, fmt.Sprintf("vm_fill_%03d", i))
	}

	names = append(names, "vm_test_requests_total", "vm_test_up")
	slices.Sort(names)

	return names
}

// prepVictoriaMetricsInput returns an input pointing at the container of
// the given version.
func prepVictoriaMetricsInput(t *testing.T, version string) *InputMock {
	t.Helper()

	return prepPrometheusInput(t, "http://"+_victoriaMetricsAddrs[version], nil)
}

func Test_NewVictoriaMetrics(t *testing.T) {
	t.Parallel()

	inp := &InputMock{}

	vm := NewVictoriaMetrics(inp)
	require.NotNil(t, vm)
	assert.Same(t, inp, vm.inp)
}
