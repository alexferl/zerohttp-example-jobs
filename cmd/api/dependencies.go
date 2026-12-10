package main

import (
	"context"
	"errors"
	"log"

	zctracer "github.com/alexferl/zerohttp-contrib/middleware/tracer/otel"
	"github.com/alexferl/zerohttp/metrics"

	"github.com/alexferl/zerohttp-example-jobs/internal/api"
	"github.com/alexferl/zerohttp-example-jobs/internal/config"
	"github.com/alexferl/zerohttp-example-jobs/internal/jobs"
)

// newDependencies wires Redis, the jobs service, the shared metrics registry,
// and the optional OpenTelemetry tracer.
func newDependencies(ctx context.Context, cfg config.Config) (api.Options, func() error, error) {
	opts := api.Options{}
	var closers []func() error

	closeAll := func() error {
		errs := make([]error, 0, len(closers))
		for _, closer := range closers {
			errs = append(errs, closer())
		}
		return errors.Join(errs...)
	}

	var registry metrics.Registry
	if cfg.Metrics.Enabled {
		registry = metrics.NewRegistry()
		opts.MetricsRegistry = registry
	}

	jobService, err := jobs.New(ctx, jobs.Config{
		RedisAddr:     cfg.Redis.Addr,
		RedisPassword: cfg.Redis.Password,
		RedisDB:       cfg.Redis.DB,
		ChannelPrefix: cfg.Redis.ChannelPrefix,
		StreamKey:     cfg.Runner.StreamKey,
		StreamMaxLen:  cfg.Runner.StreamMaxLen,
		StepDelay:     cfg.Runner.StepDelay,
		Metrics:       registry,
		OnError: func(err error) {
			log.Printf("jobs: %v", err)
		},
	})
	if err != nil {
		_ = closeAll()
		return api.Options{}, nil, err
	}
	opts.Jobs = jobService
	closers = append(closers, jobService.Close)

	if cfg.Tracer.Enabled {
		tracerImpl, shutdown, err := zctracer.NewGRPCDefault(
			ctx, cfg.Tracer.ServiceName, cfg.Tracer.Endpoint, cfg.Tracer.Insecure,
		)
		if err != nil {
			_ = closeAll()
			return api.Options{}, nil, err
		}
		opts.Tracer = tracerImpl
		closers = append(closers, func() error {
			shutdown()
			return nil
		})
	}

	if len(closers) == 0 {
		return opts, nil, nil
	}
	return opts, closeAll, nil
}
