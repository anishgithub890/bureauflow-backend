package ratelimit_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/ratelimit"
)

func countAllowed(t *testing.T, limiter *ratelimit.Limiter, rule ratelimit.Rule, attempts int) (allowed int, last error) {
	t.Helper()
	for range attempts {
		if last = limiter.Check(context.Background(), rule, "user"); last == nil {
			allowed++
		}
	}
	return allowed, last
}

func TestLimiter(t *testing.T) {
	server := miniredis.RunT(t)
	client, err := ratelimit.NewClient("redis://" + server.Addr())
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	now := time.Date(2027, 1, 1, 12, 0, 45, 0, time.UTC)
	limiter := ratelimit.New(client, slog.New(slog.DiscardHandler), func() time.Time { return now })
	rule := ratelimit.Rule{Name: "test", PerMinute: 10}

	allowed, err := countAllowed(t, limiter, rule, 12)
	var limited *ratelimit.Limited
	assert.Equal(t, 10, allowed)
	require.ErrorAs(t, err, &limited)
	assert.Equal(t, 15, limited.Seconds(), "until the minute ends")

	now = now.Add(time.Minute)
	allowed, _ = countAllowed(t, limiter, rule, 1)
	assert.Equal(t, 1, allowed, "a new minute starts fresh")

	server.Close()
	allowed, _ = countAllowed(t, limiter, rule, 12)
	assert.Equal(t, 5, allowed, "stricter without Redis")
	allowed, err = countAllowed(t, limiter, ratelimit.Rule{Name: "s", PerMinute: 10, Sensitive: true}, 1)
	assert.Zero(t, allowed)
	assert.ErrorContains(t, err, "temporarily_unavailable")
}

func TestNewClientRefusesBadURL(t *testing.T) {
	_, err := ratelimit.NewClient("not a url")

	assert.Error(t, err)
}
