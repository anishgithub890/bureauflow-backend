package outbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/platform/database"
	idempotency "bureauflow/internal/platform/idempotency/store"
	"bureauflow/internal/platform/outbox/store"
)

const (
	maxAttempts     = 10
	maxErrorLength  = 500
	firstRetryDelay = 2 * time.Second
	maxRetryDelay   = time.Hour
	cleanupInterval = time.Hour

	statePending = "PENDING"
	stateDead    = "DEAD"
)

var errLeaseLost = errors.New("the lease ended before the event was finished")

// Delivery is an event being processed.
type Delivery = store.ClaimRow

// Handler reacts to an event inside its tenant's transaction. Its database changes commit
// together with the event's completion. Anything else it does may be repeated.
type Handler func(ctx context.Context, tx pgx.Tx, event Delivery) error

// Worker processes events.
type Worker struct {
	db     *database.DB
	logger *slog.Logger
	handle Handler
	// Poll is the pause when nothing is due. Lease is how long one event may take before
	// another worker may try it.
	poll, lease time.Duration
}

// NewWorker returns a Worker.
func NewWorker(db *database.DB, logger *slog.Logger, handle Handler, poll, lease time.Duration) *Worker {
	return &Worker{db: db, logger: logger, handle: handle, poll: poll, lease: lease}
}

// Run processes events until ctx ends. Problems are logged and retried.
func (w *Worker) Run(ctx context.Context) {
	poll, cleanup := time.NewTicker(w.poll), time.NewTicker(cleanupInterval)
	defer poll.Stop()
	defer cleanup.Stop()
	for {
		if err := w.drain(ctx); err != nil && ctx.Err() == nil {
			w.logger.ErrorContext(ctx, "outbox: cannot process events", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-cleanup.C:
			if err := w.Cleanup(ctx); err != nil && ctx.Err() == nil {
				w.logger.ErrorContext(ctx, "outbox: clean up", "error", err)
			}
		case <-poll.C:
		}
	}
}

func (w *Worker) drain(ctx context.Context) error {
	for ctx.Err() == nil {
		found, err := w.ProcessNext(ctx)
		if err != nil || !found {
			return err
		}
	}
	return nil
}

// ProcessNext handles one due event and reports whether there was one. An error means the
// outcome could not be stored; the event returns when its lease ends.
func (w *Worker) ProcessNext(ctx context.Context) (found bool, err error) {
	token := uuid.New()
	var event Delivery
	err = w.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		event, err = store.New(tx).Claim(ctx, store.ClaimParams{LeaseToken: token, LeaseSeconds: w.lease.Seconds()})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim event: %w", err)
	}
	if event.Attempts > maxAttempts {
		// Earlier attempts never reported back, so the event itself may crash the worker.
		return true, w.fail(ctx, event, token, errors.New("gave up after repeated crashes"))
	}
	if err := w.process(ctx, event, token); err != nil {
		if errors.Is(err, errLeaseLost) || ctx.Err() != nil {
			return true, err
		}
		return true, w.fail(ctx, event, token, err)
	}
	return true, nil
}

func (w *Worker) process(ctx context.Context, event Delivery, token uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, w.lease)
	defer cancel()
	return w.db.InSystemTx(ctx, event.OrganizationID, func(ctx context.Context, tx pgx.Tx) error {
		if err := w.handle(ctx, tx, event); err != nil {
			return err
		}
		finished, err := store.New(tx).Finish(ctx, store.FinishParams{ID: event.ID, LeaseToken: token})
		if err != nil {
			return fmt.Errorf("finish event: %w", err)
		}
		if finished == 0 {
			return errLeaseLost
		}
		return nil
	})
}

func (w *Worker) fail(ctx context.Context, event Delivery, token uuid.UUID, cause error) error {
	state, level := statePending, slog.LevelWarn
	if event.Attempts >= maxAttempts {
		state, level = stateDead, slog.LevelError
	}
	w.logger.Log(ctx, level, "outbox: event failed", "event_id", event.ID, "event_type", event.EventType,
		"attempt", event.Attempts, "state", state, "trace_id", event.CorrelationID, "error", cause)
	message := []rune(cause.Error())
	return w.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.New(tx).Fail(ctx, store.FailParams{
			State: state, LastError: string(message[:min(len(message), maxErrorLength)]),
			DelaySeconds: retryDelay(int(event.Attempts)).Seconds(), ID: event.ID, LeaseToken: token,
		})
		if err != nil {
			return fmt.Errorf("record failure: %w", err)
		}
		return nil
	})
}

// retryDelay doubles with each attempt. Jitter spreads out events that failed together.
func retryDelay(attempt int) time.Duration {
	ceiling := min(firstRetryDelay<<min(attempt, 16), maxRetryDelay)
	return ceiling/2 + rand.N(ceiling/2) //nolint:gosec // timing jitter, not a secret
}

// Cleanup deletes old processed events and expired idempotency keys.
func (w *Worker) Cleanup(ctx context.Context) error {
	return w.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		events, err := store.New(tx).DeleteProcessed(ctx)
		if err != nil {
			return fmt.Errorf("delete processed events: %w", err)
		}
		keys, err := idempotency.New(tx).DeleteExpired(ctx)
		if err != nil {
			return fmt.Errorf("delete expired idempotency keys: %w", err)
		}
		w.logger.InfoContext(ctx, "outbox: cleaned up", "events", events, "idempotency_keys", keys)
		return nil
	})
}
