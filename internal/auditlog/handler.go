// Package auditlog lets authorized members read the audit history. It is separate from
// package audit because every module writes entries, including those it depends on.
package auditlog

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/identity"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/pagination"
)

// Handler serves the audit history.
type Handler struct{ guard *authorization.Guard }

// NewHandler returns a Handler.
func NewHandler(guard *authorization.Guard) *Handler { return &Handler{guard: guard} }

// ListAuditLogs implements openapi.StrictServerInterface.
func (h *Handler) ListAuditLogs(ctx context.Context, r openapi.ListAuditLogsRequestObject) (openapi.ListAuditLogsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	var records []audit.StoredEntry
	var next *string
	scope := principal.Scope(r.Params.XOrganizationId)
	err = h.guard.Do(ctx, scope, authorization.AuditRead, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		rows, err := audit.List(ctx, tx, scope.OrganizationID, r.Params.EntityId, page)
		if err != nil {
			return err
		}
		records, next, err = pagination.Cut(page, rows, func(e audit.StoredEntry) (time.Time, uuid.UUID) { return e.CreatedAt, e.ID })
		return err
	})
	if err != nil {
		return nil, err
	}
	data := make([]openapi.AuditLog, len(records))
	for i, record := range records {
		if data[i], err = toAuditLog(record); err != nil {
			return nil, err
		}
	}
	return openapi.ListAuditLogs200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

func toAuditLog(e audit.StoredEntry) (openapi.AuditLog, error) {
	before, err := audit.Decode(e.Before)
	if err != nil {
		return openapi.AuditLog{}, fmt.Errorf("entry %s: %w", e.ID, err)
	}
	after, err := audit.Decode(e.After)
	if err != nil {
		return openapi.AuditLog{}, fmt.Errorf("entry %s: %w", e.ID, err)
	}
	entry := openapi.AuditLog{
		Id: e.ID, Action: e.Action, EntityType: e.EntityType, EntityId: e.EntityID,
		CorrelationId: e.CorrelationID, Before: before, After: after, CreatedAt: e.CreatedAt,
	}
	if e.ActorID != nil && e.ActorName != nil {
		entry.Actor = &openapi.UserRef{Id: *e.ActorID, DisplayName: *e.ActorName}
	}
	return entry, nil
}
