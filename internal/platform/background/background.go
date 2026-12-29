// Package background repeats work that no request is waiting for.
package background

import (
	"context"
	"log/slog"
	"time"
)

// Every runs step at once and then after each interval until ctx ends. Problems are logged
// and the step runs again at the next interval.
func Every(ctx context.Context, logger *slog.Logger, name string, interval time.Duration, step func(context.Context) error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := step(ctx); err != nil && ctx.Err() == nil {
			logger.ErrorContext(ctx, name, "error", err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

// Drain calls next until it finds nothing more to do, fails or ctx ends.
func Drain(ctx context.Context, next func(context.Context) (found bool, err error)) error {
	for ctx.Err() == nil {
		found, err := next(ctx)
		if err != nil || !found {
			return err
		}
	}
	return nil
}
