// Package service holds the start-up and shutdown sequence shared by the API and worker.
package service

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/errgroup"

	"bureauflow/internal/platform/config"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/httpserver"
	"bureauflow/internal/platform/telemetry"
)

const (
	healthcheckArg    = "healthcheck"
	traceFlushTimeout = 3 * time.Second
)

// Runtime gives a program what the shared start-up has prepared.
type Runtime struct {
	Router chi.Router
	DB     *database.DB
	Logger *slog.Logger
	// Metrics collects what the program measures about itself.
	Metrics *prometheus.Registry
	// OnStop registers a function to call after the last request has finished.
	OnStop func(func() error)
}

// Register sets up a program's own routes and connections.
type Register func(ctx context.Context, runtime Runtime) error

// Main runs a program until it receives SIGINT or SIGTERM and returns its exit code.
// With the argument "healthcheck" it probes the running instance instead.
func Main(name string, args []string, register Register) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	run := func() error { return Run(ctx, name, register) }
	if len(args) == 1 && args[0] == healthcheckArg {
		run = func() error { return healthcheck(ctx) }
	}
	if err := run(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("stopped", "service", name, "error", err)
		return 1
	}
	return 0
}

// Run starts the program and blocks until ctx ends.
func Run(ctx context.Context, name string, register Register) error {
	cfg, err := config.LoadService()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel})).With("service", name)

	db, err := database.Open(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
	if err != nil {
		return err
	}
	defer db.Close()

	stopTracing, err := telemetry.StartTracing(ctx, name)
	if err != nil {
		return err
	}
	metrics := telemetry.NewRegistry(db.Stats)
	observe, err := telemetry.ObserveRequests(metrics)
	if err != nil {
		return fmt.Errorf("measure requests: %w", err)
	}
	router := httpserver.NewRouter(logger, db.Ping, observe)
	stops := []func() error{func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), traceFlushTimeout)
		defer cancel()
		return stopTracing(ctx)
	}}
	defer func() {
		for _, stop := range slices.Backward(stops) {
			if err := stop(); err != nil {
				logger.WarnContext(ctx, "clean up", "error", err)
			}
		}
	}()
	err = register(ctx, Runtime{
		Router: router, DB: db, Logger: logger, Metrics: metrics,
		OnStop: func(stop func() error) { stops = append(stops, stop) },
	})
	if err != nil {
		return err
	}

	defer logger.InfoContext(context.WithoutCancel(ctx), "stopped")
	return serve(ctx, logger, map[string]http.Handler{cfg.HTTPAddr: router, cfg.MetricsAddr: telemetry.Handler(metrics)})
}

// serve runs one server for each address until ctx ends or one of them fails. Handlers
// without an address are left out.
func serve(ctx context.Context, logger *slog.Logger, handlers map[string]http.Handler) error {
	group, ctx := errgroup.WithContext(ctx)
	for addr, handler := range handlers {
		if addr == "" {
			continue
		}
		group.Go(func() error {
			listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
			if err != nil {
				return fmt.Errorf("listen: %w", err)
			}
			logger.InfoContext(ctx, "started", "addr", listener.Addr().String())
			return httpserver.Serve(ctx, listener, handler)
		})
	}
	return group.Wait()
}

// RunTask connects to the database, runs task once and returns the exit code.
func RunTask(name string, task func(ctx context.Context, db *database.DB, logger *slog.Logger) error) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", name)
	err := func() error {
		cfg, err := config.LoadService()
		if err != nil {
			return err
		}
		db, err := database.Open(ctx, cfg.DatabaseURL, 1)
		if err != nil {
			return err
		}
		defer db.Close()
		return task(ctx, db, logger)
	}()
	if err != nil {
		logger.ErrorContext(ctx, "failed", "error", err)
		return 1
	}
	return 0
}

func healthcheck(ctx context.Context) error {
	cfg, err := config.LoadService()
	if err != nil {
		return err
	}
	return httpserver.Probe(ctx, cfg.HTTPAddr)
}
