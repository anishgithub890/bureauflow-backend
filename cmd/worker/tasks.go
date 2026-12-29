package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"bureauflow/internal/operations"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/service"
)

// run starts the worker, or does one of the tasks for operators:
//
//	worker reconcile                    check all totals once; fails if one differs
//	worker replay <event-id> <reason>   try a dead event again
func run(args []string) int {
	switch {
	case len(args) == 1 && args[0] == "reconcile":
		return service.RunTask("reconcile", func(ctx context.Context, db *database.DB, logger *slog.Logger) error {
			differences, err := operations.NewReconciler(db, logger, prometheus.NewRegistry()).Run(ctx)
			if err == nil && differences > 0 {
				err = fmt.Errorf("%d totals differ", differences)
			}
			return err
		})
	case len(args) > 0 && args[0] == "replay":
		return service.RunTask("replay", func(ctx context.Context, db *database.DB, logger *slog.Logger) error {
			const wanted = 3
			if len(args) != wanted {
				return errors.New(`usage: worker replay <event-id> "<reason>"`)
			}
			id, err := uuid.Parse(args[1])
			if err != nil {
				return fmt.Errorf("event ID: %w", err)
			}
			if err := operations.Replay(ctx, db, id, args[2]); err != nil {
				return err
			}
			logger.InfoContext(ctx, "the event is in the queue again", "event_id", id)
			return nil
		})
	default:
		return service.Main("worker", args, register)
	}
}
