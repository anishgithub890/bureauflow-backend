package main

import (
	"fmt"

	"github.com/caarlos0/env/v11"

	"bureauflow/internal/identity"
	"bureauflow/internal/platform/mail"
	"bureauflow/internal/platform/storage"
)

// apiConfig holds the settings only the API needs.
type apiConfig struct {
	Identity   identity.Config
	Mail       mail.Config
	Storage    storage.Config
	RedisURL   string `env:"REDIS_URL,required,notEmpty"`
	WebBaseURL string `env:"WEB_BASE_URL,required,notEmpty"`
}

func loadConfig() (apiConfig, error) {
	cfg, err := env.ParseAs[apiConfig]()
	if err != nil {
		return apiConfig{}, fmt.Errorf("load API configuration: %w", err)
	}
	return cfg, nil
}
