// Package service holds the start-up and shutdown sequence shared by the API and worker.
package service

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/go-chi/chi/v5"

	"bureauflow/internal/platform/config"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/httpserver"
)

const healthcheckArg = "healthcheck"

// Runtime gives a program what the shared start-up has prepared.
type Runtime struct {
	Router chi.Router
	DB     *database.DB
	Logger *slog.Logger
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

	router := httpserver.NewRouter(logger, db.Ping)
	var stops []func() error
	defer func() {
		for _, stop := range slices.Backward(stops) {
			if err := stop(); err != nil {
				logger.WarnContext(ctx, "clean up", "error", err)
			}
		}
	}()
	err = register(ctx, Runtime{
		Router: router, DB: db, Logger: logger,
		OnStop: func(stop func() error) { stops = append(stops, stop) },
	})
	if err != nil {
		return err
	}

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	logger.InfoContext(ctx, "started", "addr", listener.Addr().String())
	defer logger.InfoContext(context.WithoutCancel(ctx), "stopped")
	return httpserver.Serve(ctx, listener, router)
}

func healthcheck(ctx context.Context) error {
	cfg, err := config.LoadService()
	if err != nil {
		return err
	}
	return httpserver.Probe(ctx, cfg.HTTPAddr)
}
