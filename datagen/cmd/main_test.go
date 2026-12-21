package main

import (
	"net/http"
	"testing"

	"github.com/oxynote/oxynote/datagen/internal/demologs"
	"github.com/oxynote/oxynote/datagen/internal/osdemo"
	"github.com/oxynote/oxynote/datagen/internal/tempodemo"
	"github.com/oxynote/oxynote/datagen/internal/vlogsdemo"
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

func Test_logStores(t *testing.T) {
	for _, key := range []string{"DATAGEN_VICTORIALOGS_URL", "DATAGEN_OPENSEARCH_URL", "DATAGEN_TEMPO_URL"} {
		t.Setenv(key, "")
	}

	assert.Empty(t, logStores())

	t.Setenv("DATAGEN_VICTORIALOGS_URL", "http://victorialogs")
	t.Setenv("DATAGEN_OPENSEARCH_URL", "http://opensearch")
	t.Setenv("DATAGEN_TEMPO_URL", "http://tempo")
	t.Setenv("DATAGEN_TEMPO_OTLP_URL", "http://otlp")

	client := &http.Client{Timeout: _requestTimeout}

	assert.Equal(t, map[string]demologs.Store{
		"victorialogs": vlogsdemo.NewStore(client, "http://victorialogs"),
		"opensearch":   osdemo.NewStore(client, "http://opensearch"),
		"tempo":        tempodemo.NewStore(client, "http://tempo", "http://otlp"),
	}, logStores())
}
