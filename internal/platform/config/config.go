// Package config loads settings from the environment and refuses invalid ones.
package config

import (
	"fmt"
	"log/slog"

	"github.com/caarlos0/env/v11"
)

// Service holds the settings shared by the API and the worker.
type Service struct {
	DatabaseURL string     `env:"DATABASE_URL,required,notEmpty"`
	HTTPAddr    string     `env:"HTTP_ADDR" envDefault:":8080"`
	MetricsAddr string     `env:"METRICS_ADDR"` // no metrics without it; never publish this port
	LogLevel    slog.Level `env:"LOG_LEVEL" envDefault:"INFO"`
	DBMaxConns  int32      `env:"DB_MAX_CONNS" envDefault:"10"`
}

// Migrate holds the settings of the migration job.
type Migrate struct {
	DatabaseURL string `env:"DATABASE_URL,required,notEmpty"`
}

// LoadService reads and validates the service settings.
func LoadService() (Service, error) {
	cfg, err := env.ParseAs[Service]()
	if err != nil {
		return Service{}, fmt.Errorf("load configuration: %w", err)
	}
	if cfg.DBMaxConns < 1 {
		return Service{}, fmt.Errorf("load configuration: DB_MAX_CONNS must be at least 1, got %d", cfg.DBMaxConns)
	}
	return cfg, nil
}

// LoadMigrate reads and validates the migration job settings.
func LoadMigrate() (Migrate, error) {
	cfg, err := env.ParseAs[Migrate]()
	if err != nil {
		return Migrate{}, fmt.Errorf("load configuration: %w", err)
	}
	return cfg, nil
}
