package main

import (
	"net/http"
	"testing"

	"github.com/oxynote/oxynote/datagen/internal/demologs"
	"github.com/oxynote/oxynote/datagen/internal/osdemo"
	"github.com/oxynote/oxynote/datagen/internal/tempodemo"
	"github.com/oxynote/oxynote/datagen/internal/vlogsdemo"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_newLogger(t *testing.T) {
	t.Parallel()

	log := newLogger()
	require.NotNil(t, log)
	assert.NotNil(t, log.Handler())
}

func Test_demoStores(t *testing.T) {
	client := &http.Client{Timeout: _requestTimeout}

	cc := map[string]struct {
		Env    map[string]string
		Result map[string]demologs.Store
		Err    error
	}{
		"Tempo without its OTLP address": {
			Env: map[string]string{"DATAGEN_TEMPO_URL": "http://tempo"},
			Err: ErrTempoHalfConfigured,
		},
		"OTLP address without Tempo": {
			Env: map[string]string{"DATAGEN_TEMPO_OTLP_URL": "http://otlp"},
			Err: ErrTempoHalfConfigured,
		},
		"No stores": {
			Result: map[string]demologs.Store{},
		},
		"Every store": {
			Env: map[string]string{
				"DATAGEN_VICTORIALOGS_URL":  "http://victorialogs",
				"DATAGEN_OPENSEARCH_URL":    "http://opensearch",
				"DATAGEN_ELASTICSEARCH_URL": "http://elasticsearch",
				"DATAGEN_TEMPO_URL":         "http://tempo",
				"DATAGEN_TEMPO_OTLP_URL":    "http://otlp",
			},
			Result: map[string]demologs.Store{
				"victorialogs":  vlogsdemo.NewStore(client, "http://victorialogs"),
				"opensearch":    osdemo.NewStore(client, "http://opensearch"),
				"elasticsearch": osdemo.NewStore(client, "http://elasticsearch"),
				"tempo":         tempodemo.NewStore(client, "http://tempo", "http://otlp"),
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			for _, key := range []string{"DATAGEN_VICTORIALOGS_URL", "DATAGEN_OPENSEARCH_URL", "DATAGEN_ELASTICSEARCH_URL", "DATAGEN_TEMPO_URL", "DATAGEN_TEMPO_OTLP_URL"} {
				t.Setenv(key, c.Env[key])
			}

			res, err := demoStores()
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}
