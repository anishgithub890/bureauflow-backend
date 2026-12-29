// Package audit records who changed what. Entries are written in the same transaction as
// the change and can never be edited by the application.
package audit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit/store"
	"bureauflow/internal/platform/httpserver"
	"bureauflow/internal/platform/pagination"
)

// Entry describes one change. Before and After must not contain secrets.
type Entry struct {
	OrganizationID uuid.UUID
	ActorID        uuid.UUID // uuid.Nil if the system did it
	Action         string
	EntityType     string
	EntityID       uuid.UUID
	Before, After  map[string]any
}

// Record adds an entry to the caller's transaction.
func Record(ctx context.Context, tx pgx.Tx, entry Entry) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("create audit ID: %w", err)
	}
	before, err := encode(entry.Before)
	if err != nil {
		return err
	}
	after, err := encode(entry.After)
	if err != nil {
		return err
	}
	var actorID *uuid.UUID
	if entry.ActorID != uuid.Nil {
		actorID = &entry.ActorID
	}
	err = store.New(tx).InsertAuditLog(ctx, store.InsertAuditLogParams{
		ID: id, OrganizationID: entry.OrganizationID, ActorID: actorID,
		Action: entry.Action, EntityType: entry.EntityType, EntityID: entry.EntityID,
		CorrelationID: httpserver.TraceID(ctx), Before: before, After: after,
	})
	if err != nil {
		return fmt.Errorf("record audit entry: %w", err)
	}
	return nil
}

// StoredEntry is an entry read back from the database.
type StoredEntry = store.ListAuditLogsRow

// List returns entries, newest first, including the extra row that pagination.Cut expects.
func List(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, entityID *uuid.UUID, page pagination.Page) ([]StoredEntry, error) {
	rows, err := store.New(tx).ListAuditLogs(ctx, store.ListAuditLogsParams{
		OrganizationID: organizationID, EntityID: entityID,
		BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
	})
	if err != nil {
		return nil, fmt.Errorf("list audit entries: %w", err)
	}
	return rows, nil
}

func encode(values map[string]any) ([]byte, error) {
	if values == nil {
		return nil, nil
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("encode audit values: %w", err)
	}
	return raw, nil
}

// Decode reads the values stored with an entry.
func Decode(raw []byte) (*map[string]any, error) {
	if raw == nil {
		return nil, nil
	}
	var values map[string]any
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, fmt.Errorf("decode audit values: %w", err)
	}
	return &values, nil
}
