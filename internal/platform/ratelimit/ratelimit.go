// Package ratelimit counts requests per key in fixed time windows. See ADR 0013.
package ratelimit

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"bureauflow/internal/platform/apperr"
)

const (
	window = time.Minute
	// Redis must answer quickly; otherwise the fallback takes over.
	redisTimeout = 250 * time.Millisecond
	// The fallback counts per process, so it is stricter.
	fallbackDivisor = 2
)

// Rule limits one kind of request.
type Rule struct {
	Name      string
	PerMinute int
	// Sensitive requests are refused while Redis is down instead of using the fallback.
	Sensitive bool
}

// Limited is returned when a caller must wait.
type Limited struct{ RetryAfter time.Duration }

func (e *Limited) Error() string { return "rate limited, retry after " + e.RetryAfter.String() }

// Seconds is the value for the Retry-After header.
func (e *Limited) Seconds() int { return int(math.Ceil(e.RetryAfter.Seconds())) }

// Limiter counts in Redis and falls back to this process when Redis is down.
type Limiter struct {
	client *redis.Client
	logger *slog.Logger
	now    func() time.Time

	mu     sync.Mutex
	bucket int64
	counts map[string]int
}

// NewClient configures Redis to fail fast.
func NewClient(url string) (*redis.Client, error) {
	options, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse Redis URL: %w", err)
	}
	options.DialTimeout, options.ReadTimeout, options.WriteTimeout = redisTimeout, redisTimeout, redisTimeout
	options.MaxRetries = -1
	options.ContextTimeoutEnabled = true
	return redis.NewClient(options), nil
}

// New returns a limiter. now is replaceable in tests.
func New(client *redis.Client, logger *slog.Logger, now func() time.Time) *Limiter {
	return &Limiter{client: client, logger: logger, now: now, counts: map[string]int{}}
}

// Check counts one request. It returns *Limited when the caller is over the limit and an
// unavailable error for sensitive requests that cannot be counted safely.
func (l *Limiter) Check(ctx context.Context, rule Rule, caller string) error {
	now := l.now()
	bucket := now.UnixNano() / int64(window)
	retryAfter := window - time.Duration(now.UnixNano()%int64(window))
	key := fmt.Sprintf("ratelimit:%s:%s:%d", rule.Name, caller, bucket)

	limit := rule.PerMinute
	count, err := l.countInRedis(ctx, key)
	if err != nil {
		l.logger.WarnContext(ctx, "rate limits: Redis is unavailable", "rule", rule.Name, "error", err)
		if rule.Sensitive {
			return apperr.Unavailable("Please try again in a few minutes.")
		}
		count, limit = l.countLocally(bucket, key), max(rule.PerMinute/fallbackDivisor, 1)
	}
	if count > limit {
		return &Limited{RetryAfter: retryAfter}
	}
	return nil
}

func (l *Limiter) countInRedis(ctx context.Context, key string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	pipe := l.client.TxPipeline()
	count := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, window)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	return int(count.Val()), nil
}

// countLocally forgets everything when a new window starts, so memory stays bounded.
func (l *Limiter) countLocally(bucket int64, key string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.bucket != bucket {
		l.bucket, l.counts = bucket, map[string]int{}
	}
	l.counts[key]++
	return l.counts[key]
}
