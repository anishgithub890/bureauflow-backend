package requisition

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
)

// OrderGuard tells whether a requisition has a purchase order that is not cancelled. The
// purchaseorder module implements it.
type OrderGuard interface {
	HasLiveOrder(ctx context.Context, tx pgx.Tx, organizationID, requisitionID uuid.UUID) (bool, error)
}

// Purchase is an approved requisition that is ready to be bought.
type Purchase struct {
	ID, BudgetID  uuid.UUID
	ReservedMinor int64
}

// Directory lets other modules buy what a requisition asks for.
type Directory struct{}

// LockApproved locks a requisition until the transaction ends and refuses it unless it is
// approved and not ordered yet.
func (Directory) LockApproved(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (Purchase, error) {
	row, err := lock(ctx, tx, organizationID, id)
	if err != nil {
		return Purchase{}, err
	}
	if row.State != stateApproved {
		return Purchase{}, apperr.Conflict("invalid_state", "The requisition must be approved and not ordered yet.")
	}
	if row.BudgetID == nil {
		return Purchase{}, fmt.Errorf("approved requisition %s has no budget", id)
	}
	return Purchase{ID: row.ID, BudgetID: *row.BudgetID, ReservedMinor: row.ReservedMinor}, nil
}

// MarkOrdered closes a requisition whose order has just been issued.
func (Directory) MarkOrdered(ctx context.Context, tx pgx.Tx, scope database.Scope, id uuid.UUID) error {
	if err := setState(ctx, tx, scope.OrganizationID, id, stateOrdered); err != nil {
		return err
	}
	return record(ctx, tx, scope, "requisition.order", id, map[string]any{"state": stateOrdered})
}

// RequireVisible returns not found unless the actor may read the requisition.
func (Directory) RequireVisible(ctx context.Context, tx pgx.Tx, actor authorization.Actor, id uuid.UUID) error {
	_, err := find(ctx, tx, actor, id)
	return err
}

// RequireOwn also returns forbidden unless the actor is the requester.
func (Directory) RequireOwn(ctx context.Context, tx pgx.Tx, actor authorization.Actor, id uuid.UUID) error {
	row, err := find(ctx, tx, actor, id)
	if err != nil {
		return err
	}
	if row.RequesterID != actor.UserID {
		return errNotRequester()
	}
	return nil
}
