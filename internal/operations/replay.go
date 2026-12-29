package operations

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/operations/store"
	"bureauflow/internal/platform/database"
)

// ErrNotDead means there is no given-up event with this ID.
var ErrNotDead = errors.New("no dead event has this ID")

// Replay puts an event that was given up back into the queue. The reason goes to the
// tenant's audit log, because the event may now cause notifications.
func Replay(ctx context.Context, db *database.DB, id uuid.UUID, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("a reason is required")
	}
	var organizationID uuid.UUID
	err := db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		organizationID, err = store.New(tx).EventTenant(ctx, id)
		return err
	})
	if err == nil {
		err = db.InSystemTx(ctx, organizationID, func(ctx context.Context, tx pgx.Tx) error {
			eventType, err := store.New(tx).ReplayEvent(ctx, id)
			if err != nil {
				return err
			}
			return audit.Record(ctx, tx, audit.Entry{
				OrganizationID: organizationID, Action: "event.replay", EntityType: "event", EntityID: id,
				After: map[string]any{"event_type": eventType, "reason": reason},
			})
		})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotDead
	}
	if err != nil {
		return fmt.Errorf("replay event: %w", err)
	}
	return nil
}
