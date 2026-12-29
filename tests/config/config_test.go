package config_test

import (
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/config"
)

func TestLoadServiceAppliesDefaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost/db")

	cfg, err := config.LoadService()

	require.NoError(t, err)
	assert.Equal(t, ":8080", cfg.HTTPAddr)
	assert.Equal(t, slog.LevelInfo, cfg.LogLevel)
	assert.Equal(t, int32(10), cfg.DBMaxConns)
}

func TestLoadServiceRefusesMissingDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")

	_, err := config.LoadService()

	assert.ErrorContains(t, err, "DATABASE_URL")
}

func TestLoadServiceRefusesInvalidValues(t *testing.T) {
	for name, value := range map[string]string{"LOG_LEVEL": "loud", "DB_MAX_CONNS": "0"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://u:p@localhost/db")
			t.Setenv(name, value)

			_, err := config.LoadService()

			assert.Error(t, err)
		})
	}
}
