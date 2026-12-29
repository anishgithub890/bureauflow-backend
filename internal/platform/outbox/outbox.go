// Package outbox stores events in the same transaction as the change they describe and
// processes them later, at least once. See ADR 0010.
package outbox

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/platform/httpserver"
	"bureauflow/internal/platform/outbox/store"
)

// Event says that something happened. Payload must not contain secrets.
type Event struct {
	OrganizationID uuid.UUID
	Type           string
	AggregateID    uuid.UUID
	Payload        map[string]any
}

// Append adds an event to the caller's transaction.
func Append(ctx context.Context, tx pgx.Tx, event Event) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("create event ID: %w", err)
	}
	payload, err := json.Marshal(event.Payload)
	if err != nil {
		return fmt.Errorf("encode event: %w", err)
	}
	err = store.New(tx).Append(ctx, store.AppendParams{
		ID: id, OrganizationID: event.OrganizationID, EventType: event.Type,
		AggregateID: event.AggregateID, Payload: payload, CorrelationID: httpserver.TraceID(ctx),
	})
	if err != nil {
		return fmt.Errorf("append event: %w", err)
	}
	return nil
}
