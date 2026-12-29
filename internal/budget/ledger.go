package budget

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/budget/store"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/money"
)

const (
	sourceAdjustment  = "ADJUSTMENT"
	sourceRequisition = "REQUISITION"

	movementAllocate = "ALLOCATE"
	movementReserve  = "RESERVE"
	movementRelease  = "RELEASE_RESERVATION"
)

// Ledger moves budget for other modules, inside their transactions. A database trigger
// applies each movement to the balances and refuses to overspend.
type Ledger struct{}

// Find returns the active budget of a project and cost category.
func (Ledger) Find(ctx context.Context, tx pgx.Tx, organizationID, projectID, categoryID uuid.UUID) (uuid.UUID, error) {
	id, err := store.New(tx).FindActiveBudget(ctx, store.FindActiveBudgetParams{
		OrganizationID: organizationID, ProjectID: projectID, CostCategoryID: categoryID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, apperr.Rule("budget_not_found", "This project has no active budget for the cost category.")
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("find budget: %w", err)
	}
	return id, nil
}

// RequireAvailable locks the budget until the transaction ends and refuses amounts it
// cannot cover. The balance is revealed only if mayRead is true.
func (Ledger) RequireAvailable(ctx context.Context, tx pgx.Tx, organizationID, budgetID uuid.UUID, amount int64, mayRead bool) error {
	budget, err := store.New(tx).LockBudget(ctx, store.LockBudgetParams{OrganizationID: organizationID, ID: budgetID})
	if err != nil {
		return fmt.Errorf("lock budget: %w", err)
	}
	if amount > budget.AvailableMinor {
		return exceeded(amount-budget.AvailableMinor, budget.AvailableMinor, mayRead)
	}
	return nil
}

func exceeded(shortfall, available int64, mayRead bool) error {
	refusal := &apperr.Error{
		Status: http.StatusUnprocessableEntity, Code: "budget_exceeded",
		Detail:         "This request exceeds the available budget by " + money.Format(shortfall) + ".",
		ShortfallMinor: &shortfall,
	}
	if mayRead {
		refusal.AvailableMinor = &available
	}
	return refusal
}

// Reserve sets money aside for a submitted requisition.
func (Ledger) Reserve(ctx context.Context, tx pgx.Tx, scope database.Scope, budgetID, requisitionID uuid.UUID, amount int64) error {
	return insert(ctx, tx, scope, store.InsertMovementParams{
		BudgetID: budgetID, MovementType: movementReserve, SourceType: sourceRequisition,
		SourceID: requisitionID, RequisitionID: &requisitionID, ReservedDelta: amount,
	})
}

// Release returns everything a requisition still has reserved.
func (Ledger) Release(ctx context.Context, tx pgx.Tx, scope database.Scope, budgetID, requisitionID uuid.UUID, amount int64) error {
	return insert(ctx, tx, scope, store.InsertMovementParams{
		BudgetID: budgetID, MovementType: movementRelease, SourceType: sourceRequisition,
		SourceID: requisitionID, RequisitionID: &requisitionID, ReservedDelta: -amount,
	})
}

func insert(ctx context.Context, tx pgx.Tx, scope database.Scope, movement store.InsertMovementParams) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("create movement ID: %w", err)
	}
	movement.ID, movement.OrganizationID, movement.ActorID = id, scope.OrganizationID, scope.UserID
	if err := store.New(tx).InsertMovement(ctx, movement); err != nil {
		return fmt.Errorf("record %s: %w", movement.MovementType, err)
	}
	return nil
}
