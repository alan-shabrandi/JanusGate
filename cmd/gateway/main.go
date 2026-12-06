package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"janusgate/internal/auth"
	"janusgate/internal/config"
	"janusgate/internal/health"
	"janusgate/internal/metrics"
	"janusgate/internal/middleware"
	"janusgate/internal/ratelimit"
	"janusgate/internal/router"
	internalTrace "janusgate/internal/trace"
	"janusgate/internal/upstream"
)

type rateLimiterInitializer interface {
	EnsureInitialized() error
	Close() error
}

func initializeRateLimiterWithFactory[T rateLimiterInitializer](
	redisCfg config.RedisConfig,
	routes []config.RouteConfig,
	newLimiter func(config.RedisConfig) T,
) (T, error) {
	limiter := newLimiter(redisCfg)

	if !config.HasEnabledRateLimit(routes) {
		return limiter, nil
	}

	if err := limiter.EnsureInitialized(); err != nil {
		_ = limiter.Close()

		var zero T
		return zero, fmt.Errorf(
			"failed to initialize Redis rate limiter: %w",
			err,
		)
	}

	return limiter, nil
}

func initializeRateLimiter(
	redisCfg config.RedisConfig,
	routes []config.RouteConfig,
) (*ratelimit.LazyRedisLimiter, error) {
	return initializeRateLimiterWithFactory(
		redisCfg,
		routes,
		ratelimit.NewLazyRedisLimiter,
	)
}

func main() {
	runtime.SetMutexProfileFraction(0)
	runtime.SetBlockProfileRate(0)
	configPath := flag.String(
		"config",
		"config.yaml",
		"Path to configuration file",
	)

	pprofAddr := flag.String(
		"pprof",
		"localhost:6060",
		"Address for pprof server",
	)

	flag.Parse()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start internal profiling server.
	pprofServer := &http.Server{
		Addr:              *pprofAddr,
		Handler:           http.DefaultServeMux,
		ReadHeaderTimeout: 3 * time.Second,
	}

	go func() {
		slog.Info(
			"Starting Internal Profiling Server (pprof)...",
			"addr", *pprofAddr,
		)

		if err := pprofServer.ListenAndServe(); err != nil &&
			err != http.ErrServerClosed {
			slog.Warn(
				"Internal pprof server stopped unexpectedly",
				"error", err,
			)
		}
	}()

	// Load initial configuration.
	cfg, mgr, err := config.Load(*configPath)
	if err != nil {
		slog.Error("Failed to load config", "error", err)
		os.Exit(1)
	}

	holder := config.NewHolder(cfg)
	registry := upstream.NewRegistry()

	// Initialize metrics.
	m := metrics.Init(nil)

	metricsServer := metrics.NewServer(9090, nil)
	metricsServer.Start()

	// Initialize upstream health checker.
	healthChecker := health.NewChecker(registry, 10*time.Second)
	healthChecker.RegisterRoutesUpstreams(cfg.Routes)
	healthChecker.Start(ctx)

	// Initialize the JWT manager only when a route requires authentication.
	// The variable stays an interface so that "no manager" is a true nil.
	var jwtMgr auth.TokenManager

	if config.AnyRouteRequiresAuth(cfg.Routes) {
		mgr, err := auth.NewJWTManager(cfg.Auth.JWTSecret, "")
		if err != nil {
			slog.Error("Failed to initialize JWT Manager", "error", err)
			os.Exit(1)
		}

		jwtMgr = mgr
	}

	// Initialize Redis only if rate limiting is enabled.
	redisLimiter, err := initializeRateLimiter(cfg.Redis, cfg.Routes)
	if err != nil {
		slog.Error("Failed to initialize Redis rate limiter", "error", err)
		os.Exit(1)
	}

	defer func() {
		if err := redisLimiter.Close(); err != nil {
			slog.Error("Failed to close Redis limiter", "error", err)
		}
	}()

	if config.HasEnabledRateLimit(cfg.Routes) {
		slog.Info(
			"Redis initialized because rate limiting is enabled",
		)
	} else {
		slog.Info(
			"No routes require rate limiting. Skipping Redis initialization",
		)
	}

	// Initialize router.
	rt := router.NewRouter(
		cfg.Routes,
		jwtMgr,
		registry,
		redisLimiter,
	)

	// Apply new configuration.
	// Redis is initialized before activating routes that require it.
	applyConfig := func(newCfg *config.Config) error {
		if config.HasEnabledRateLimit(newCfg.Routes) {
			if err := redisLimiter.EnsureInitialized(); err != nil {
				return fmt.Errorf(
					"failed to initialize Redis during config reload: %w",
					err,
				)
			}
		}

		// Build and atomically replace routing table.
		if err := rt.LoadRoutes(newCfg.Routes); err != nil {
			return fmt.Errorf(
				"failed to apply routes: %w",
				err,
			)
		}

		// Update upstream health checker.
		healthChecker.RegisterRoutesUpstreams(newCfg.Routes)

		slog.Info("Routes and HealthChecker updated successfully")

		return nil
	}

	// Start background configuration watcher.
	watcher, err := config.NewBackgroundWatcher(
		*configPath,
		mgr,
		holder,
	)

	if err != nil {
		slog.Warn(
			"Failed to initialize background config watcher",
			"error", err,
		)
	} else if err := watcher.Start(ctx, applyConfig); err != nil {
		slog.Error(
			"Failed to start background watcher",
			"error", err,
		)
	} else {
		defer func() {
			if err := watcher.Stop(); err != nil {
				slog.Error(
					"Failed to stop config watcher",
					"error", err,
				)
			}
		}()
	}

	// Initialize OpenTelemetry tracing.
	// This must happen before constructing the tracing middleware.
	traceShutdown, traceErr := internalTrace.InitTracer(
		ctx,
		internalTrace.Config{
			ServiceName: "janusgate",
			Environment: "development",
			Endpoint:    "localhost:4317",
			Insecure:    true,
			SampleRatio: 1.0,
		},
	)

	if traceErr != nil {
		// Tracing is an observability feature.
		// Its initialization failure should not prevent the gateway
		// from serving requests.
		slog.Error(
			"Failed to initialize OpenTelemetry tracing. Continuing without tracing.",
			"error", traceErr,
		)
	} else {
		slog.Info(
			"OpenTelemetry tracing initialized",
			"service", "janusgate",
			"endpoint", "localhost:4317",
			"environment", "development",
		)

		// Flush and shut down the tracer provider on application exit.
		// This defer runs after the HTTP server has completed shutdown.
		defer func() {
			shutdownCtx, shutdownCancel := context.WithTimeout(
				context.Background(),
				5*time.Second,
			)
			defer shutdownCancel()

			if err := traceShutdown(shutdownCtx); err != nil {
				slog.Error(
					"Failed to shut down OpenTelemetry tracer",
					"error", err,
				)
			} else {
				slog.Info("OpenTelemetry tracer shut down successfully")
			}
		}()
	}

	// Global middleware chain.
	// The tracer provider has already been initialized.
	globalChain := middleware.New(
		middleware.Recovery,
		middleware.RequestID(),
		middleware.Trace(),
		middleware.Logger,
		middleware.Metrics(m),
	)

	serverHandler := globalChain.Then(rt)

	// Initialize HTTP gateway server.
	serverAddr := fmt.Sprintf(":%d", cfg.Server.Port)

	server := &http.Server{
		Addr:              serverAddr,
		Handler:           serverHandler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       cfg.Server.ReadTimeout,
		WriteTimeout:      cfg.Server.WriteTimeout,
		IdleTimeout:       cfg.Server.IdleTimeout,
	}
	// Start gateway server.
	go func() {
		slog.Info(
			"Starting JanusGate API Gateway...",
			"addr", serverAddr,
		)

		if err := server.ListenAndServe(); err != nil &&
			err != http.ErrServerClosed {
			slog.Error("Server error", "error", err)
			os.Exit(1)
		}
	}()

	// Handle operating system signals.
	sigChan := make(chan os.Signal, 1)

	signal.Notify(
		sigChan,
		syscall.SIGINT,
		syscall.SIGTERM,
		syscall.SIGHUP,
	)

	defer signal.Stop(sigChan)

	for sig := range sigChan {
		switch sig {

		case syscall.SIGHUP:
			slog.Info(
				"SIGHUP received, reloading configuration...",
			)

			// Reload and apply configuration atomically
			// with respect to other Manager reload operations.
			_, err := mgr.ReloadWith(
				func(newCfg *config.Config) error {
					if err := applyConfig(newCfg); err != nil {
						return err
					}

					// Commit new configuration only after success.
					holder.Update(newCfg)

					return nil
				},
			)

			if err != nil {
				slog.Error(
					"Failed to reload and apply config on SIGHUP. Previous config retained.",
					"error", err,
				)
				continue
			}

			slog.Info(
				"Configuration successfully reloaded via SIGHUP",
			)

		case syscall.SIGINT, syscall.SIGTERM:
			slog.Info(
				"Shutdown signal received. Shutting down JanusGate gracefully...",
			)

			// Stop background tasks.
			cancel()

			shutdownCtx, shutdownCancel := context.WithTimeout(
				context.Background(),
				5*time.Second,
			)

			// Stop accepting new connections and drain active requests.
			if err := server.Shutdown(shutdownCtx); err != nil {
				slog.Error(
					"Gateway server forced to shutdown",
					"error", err,
				)
			}

			if err := pprofServer.Shutdown(shutdownCtx); err != nil {
				slog.Error(
					"Failed to shut down pprof server",
					"error", err,
				)
			}

			if err := metricsServer.Shutdown(shutdownCtx); err != nil {
				slog.Error(
					"Failed to shut down metrics server",
					"error", err,
				)
			}

			shutdownCancel()

			slog.Info("JanusGate stopped.")
			return
		}
	}
}
