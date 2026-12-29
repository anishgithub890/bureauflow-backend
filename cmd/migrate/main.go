// Command migrate applies pending database migrations and exits.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"bureauflow/internal/platform/config"
	"bureauflow/migrations"
)

func main() { os.Exit(run()) }

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", "migrate")

	cfg, err := config.LoadMigrate()
	if err != nil {
		logger.ErrorContext(ctx, "failed", "error", err)
		return 1
	}
	version, err := migrations.Up(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.ErrorContext(ctx, "failed", "error", err)
		return 1
	}
	logger.InfoContext(ctx, "schema is up to date", "version", version)
	return 0
}
