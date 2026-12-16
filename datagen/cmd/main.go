// Package main runs the demo data generator: it serves mock engineering
// metrics for VictoriaMetrics to scrape, backfills their history there,
// fills the demo databases with rows and writes demo logs to VictoriaLogs
// and OpenSearch.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/oxynote/oxynote/datagen/internal/gen"
	"github.com/oxynote/oxynote/datagen/internal/mariademo"
	"github.com/oxynote/oxynote/datagen/internal/osdemo"
	"github.com/oxynote/oxynote/datagen/internal/pgdemo"
	"github.com/oxynote/oxynote/datagen/internal/server"
	"github.com/oxynote/oxynote/datagen/internal/vlogsdemo"
	"github.com/oxynote/oxynote/datagen/internal/vmdemo"
	"github.com/oxynote/oxynote/server/core/pkg/metricutil"
	"github.com/prometheus/client_golang/prometheus"
)

func main() {
	log := newLogger()

	metrics := metricutil.NewFactory(
		"engineering",
		prometheus.NewRegistry(),
		metricutil.WithCustomHost("demo"),
	)

	mgr := gen.NewManager(metrics, log)

	termCtx, termCancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer termCancel()

	// the history goes in before the metrics are served. Otherwise a scrape
	// could record a backfilled value at the current time.
	if url := os.Getenv("DATAGEN_VICTORIAMETRICS_URL"); url != "" {
		if err := vmdemo.NewImporter(log, &http.Client{}, url).Fill(termCtx, mgr); err != nil {
			log.Error("vmdemo backfill failed", slog.String("error", err.Error()))
		}
	}

	srv := server.New(log, metrics)

	var wg sync.WaitGroup

	wg.Go(srv.Listen)
	wg.Go(func() {
		mgr.Run(termCtx)
	})

	if dsn := os.Getenv("DATAGEN_POSTGRES_DSN"); dsn != "" {
		pg := pgdemo.NewGenerator(dsn, log)

		wg.Go(func() {
			if err := pg.Run(termCtx); err != nil {
				log.Error("pgdemo generator failed", slog.String("error", err.Error()))
			}
		})
	}

	if dsn := os.Getenv("DATAGEN_MARIADB_DSN"); dsn != "" {
		maria := mariademo.NewGenerator(dsn, log)

		wg.Go(func() {
			if err := maria.Run(termCtx); err != nil {
				log.Error("mariademo generator failed", slog.String("error", err.Error()))
			}
		})
	}

	if url := os.Getenv("DATAGEN_VICTORIALOGS_URL"); url != "" {
		vlogs := vlogsdemo.NewGenerator(log, url)

		wg.Go(func() {
			if err := vlogs.Run(termCtx); err != nil {
				log.Error("cannot run vlogsdemo generator", slog.String("error", err.Error()))
			}
		})
	}

	if url := os.Getenv("DATAGEN_OPENSEARCH_URL"); url != "" {
		opensearch := osdemo.NewGenerator(log, url)

		wg.Go(func() {
			if err := opensearch.Run(termCtx); err != nil {
				log.Error("cannot run osdemo generator", slog.String("error", err.Error()))
			}
		})
	}

	<-termCtx.Done()

	cerr := srv.Close()
	if cerr != nil {
		log.Error("failed to close server", slog.String("error", cerr.Error()))
	}

	wg.Wait()
}

// newLogger initializes a new logger.
func newLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stdout, nil))
}
