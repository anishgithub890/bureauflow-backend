// Command worker processes events that the API stored with each business change.
package main

import (
	"context"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/platform/service"
)

const (
	pollInterval = time.Second
	eventLease   = time.Minute
)

func main() { os.Exit(service.Main("worker", os.Args[1:], register)) }

func register(ctx context.Context, rt service.Runtime) error {
	ctx, cancel := context.WithCancel(ctx)
	worker := outbox.NewWorker(rt.DB, rt.Logger, ignore, pollInterval, eventLease)
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.Run(ctx)
	}()
	rt.OnStop(func() error {
		cancel()
		<-done
		return nil
	})
	return nil
}

// ignore completes events that nothing reacts to yet. Notifications arrive in slice 6;
// they will not be sent for older events.
func ignore(context.Context, pgx.Tx, outbox.Delivery) error { return nil }
