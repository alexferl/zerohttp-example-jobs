package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	zh "github.com/alexferl/zerohttp"
	"github.com/alexferl/zerohttp/healthcheck"
	"github.com/alexferl/zerohttp/log"
	"github.com/alexferl/zerohttp/metrics"
	"github.com/alexferl/zerohttp/middleware/compress"
	"github.com/alexferl/zerohttp/middleware/requestbodysize"
	"github.com/alexferl/zerohttp/middleware/tracer"
	"github.com/alexferl/zerohttp/openapi"
	"github.com/alexferl/zerohttp/pprof"
	"github.com/alexferl/zerohttp/trace"

	"github.com/alexferl/zerohttp-example-jobs/internal/config"
)

// Options supplies dependencies. Jobs is required; it owns the Redis client,
// broadcaster, and workers used by the handlers.
type Options struct {
	Jobs Jobs

	// MetricsRegistry, when set, is shared with the jobs broadcaster so its
	// counters and gauges appear alongside the application metrics.
	MetricsRegistry metrics.Registry

	// Tracer enables OpenTelemetry tracing when non-nil.
	Tracer trace.Tracer
}

// New builds the application server. It returns an error if the OpenAPI
// document cannot be collected from the registered routes.
func New(cfg config.Config, opts Options) (*zh.Server, error) {
	if opts.Jobs == nil {
		return nil, errors.New("api: Jobs is required")
	}

	metricsAddr := cfg.Metrics.Addr
	if metricsAddr == "" {
		metricsAddr = config.DefaultMetricsAddr
	}

	appCfg := zh.Config{
		Addr: cfg.Server.Addr,
		Metrics: metrics.Config{
			Enabled:       new(cfg.Metrics.Enabled),
			Registry:      opts.MetricsRegistry,
			Endpoint:      "/metrics",
			ServerAddr:    new(metricsAddr),
			ExcludedPaths: []string{"/livez", "/readyz", "/startupz"},
		},
	}
	if opts.Tracer != nil {
		appCfg.Tracer = tracer.Config{TracerField: opts.Tracer}
	}

	app := zh.New(appCfg)

	if cfg.Server.CompressEnabled {
		app.Use(compress.New())
	}
	// Cap request bodies before they reach a handler. JSON payloads in this
	// API are small; 1 MiB is the middleware default.
	app.Use(requestbodysize.New(requestbodysize.DefaultConfig))

	h := &Handler{Jobs: opts.Jobs}
	h.RegisterRoutes(app)

	// Kubernetes-style probes. Readiness pings Redis so a rolling deploy does
	// not route traffic to an instance that cannot serve jobs or streams.
	healthcheck.New(app, healthcheck.Config{
		ReadinessHandler: func(w http.ResponseWriter, r *http.Request) error {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()

			if err := opts.Jobs.Ping(ctx); err != nil {
				return zh.NewProblemDetail(http.StatusServiceUnavailable, "Redis unavailable.")
			}
			return zh.Render.Text(w, http.StatusOK, "ok")
		},
	})

	// Optional runtime profiling. pprof's basic auth is on by default, and its
	// generated password is only available here, so log it.
	if cfg.Pprof.Enabled {
		pp := pprof.New(app, pprof.Config{})
		app.Logger().Info("pprof profiling enabled",
			log.F("endpoint", "/debug/pprof"),
			log.F("username", pp.Auth.Username),
			log.F("password", pp.Auth.Password),
		)
	}

	doc, err := openapi.Collect(app, openapi.Config{
		Info: openapi.Info{
			Title:       config.AppName,
			Description: "Simulated pipeline jobs with live SSE logs, replay, and Redis Pub/Sub fan-out.",
			Version:     "0.1.0",
		},
		Tags: []openapi.Tag{
			{
				Name:        "jobs",
				Description: "Create, inspect, cancel, and stream simulated pipeline jobs.",
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("collect openapi: %w", err)
	}
	app.GET("/api/openapi.json", doc.Handler())

	// Registered after OpenAPI collection: SSE and HTML routes do not belong in
	// the generated document.
	h.RegisterStreamRoute(app)
	app.GET("/", zh.HandlerFunc(serveIndex))
	app.GET("/index.html", zh.HandlerFunc(serveIndex))
	app.GET("/static/app.css", zh.HandlerFunc(serveCSS))
	app.GET("/static/app.js", zh.HandlerFunc(serveJS))

	return app, nil
}
