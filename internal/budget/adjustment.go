package budget

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/budget/store"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/idempotency"
	"bureauflow/internal/platform/money"
	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/platform/pagination"
)

const (
	statePending  = "PENDING"
	stateApproved = "APPROVED"
	stateRejected = "REJECTED"
)

// Adjustments returns one page of a budget's adjustments.
func (s *Service) Adjustments(ctx context.Context, scope database.Scope, budgetID uuid.UUID, page pagination.Page) (adjustments []openapi.BudgetAdjustment, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.BudgetRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		if err := requireVisible(ctx, tx, actor, authorization.BudgetRead, budgetID); err != nil {
			return err
		}
		rows, err := store.New(tx).ListAdjustments(ctx, store.ListAdjustmentsParams{
			OrganizationID: scope.OrganizationID, BudgetID: &budgetID,
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list adjustments: %w", err)
		}
		rows, next, err = pagination.Cut(page, rows, func(a store.ListAdjustmentsRow) (time.Time, uuid.UUID) { return a.CreatedAt, a.ID })
		adjustments = views(rows, toAdjustment)
		return err
	})
	return adjustments, next, err
}

// Propose asks for more or less budget. Someone else must approve it.
func (s *Service) Propose(ctx context.Context, scope database.Scope, key string, budgetID uuid.UUID, amount int64, reason string) (proposed openapi.BudgetAdjustment, err error) {
	reason, err = apperr.RequiredText("reason", reason)
	if err != nil {
		return proposed, err
	}
	if amount == 0 {
		return proposed, apperr.Invalid(apperr.Field{Field: "amount_minor", Message: "must not be zero"})
	}
	request := idempotency.Request{Scope: scope, Operation: "budget_adjustment.propose", Key: key, Content: []any{budgetID, amount, reason}}
	err = s.guard.Do(ctx, scope, authorization.BudgetAdjust, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		proposed, err = idempotency.Do(ctx, tx, request, func() (openapi.BudgetAdjustment, error) {
			if err := requireVisible(ctx, tx, actor, authorization.BudgetAdjust, budgetID); err != nil {
				return openapi.BudgetAdjustment{}, err
			}
			id, err := uuid.NewV7()
			if err != nil {
				return openapi.BudgetAdjustment{}, fmt.Errorf("create adjustment ID: %w", err)
			}
			err = store.New(tx).InsertAdjustment(ctx, store.InsertAdjustmentParams{
				ID: id, OrganizationID: scope.OrganizationID, BudgetID: budgetID,
				AmountMinor: amount, Reason: reason, ProposedBy: scope.UserID,
			})
			if err != nil {
				return openapi.BudgetAdjustment{}, fmt.Errorf("propose adjustment: %w", err)
			}
			err = record(ctx, tx, scope, "budget_adjustment.propose", id, map[string]any{"budget_id": budgetID, "amount_minor": amount})
			if err != nil {
				return openapi.BudgetAdjustment{}, err
			}
			err = outbox.Append(ctx, tx, outbox.Event{
				OrganizationID: scope.OrganizationID, Type: "budget_adjustment.proposed", AggregateID: id,
				Payload: map[string]any{"budget_id": budgetID},
			})
			if err != nil {
				return openapi.BudgetAdjustment{}, err
			}
			return loadAdjustment(ctx, tx, scope.OrganizationID, id)
		})
		return err
	})
	return proposed, err
}

// Approve applies an adjustment proposed by someone else.
func (s *Service) Approve(ctx context.Context, scope database.Scope, key string, id uuid.UUID) (openapi.BudgetAdjustment, error) {
	request := idempotency.Request{Scope: scope, Operation: "budget_adjustment.approve", Key: key, Content: id}
	return s.decide(ctx, scope, request, id, func(ctx context.Context, tx pgx.Tx, adjustment store.LockAdjustmentRow) error {
		if err := requireRoom(ctx, tx, scope.OrganizationID, adjustment); err != nil {
			return err
		}
		if err := setDecision(ctx, tx, scope, id, stateApproved, nil); err != nil {
			return err
		}
		return insert(ctx, tx, scope, store.InsertMovementParams{
			BudgetID: adjustment.BudgetID, MovementType: movementAllocate, SourceType: sourceAdjustment,
			SourceID: id, AllocatedDelta: adjustment.AmountMinor,
		})
	})
}

// Reject closes an adjustment without changing the budget.
func (s *Service) Reject(ctx context.Context, scope database.Scope, key string, id uuid.UUID, reason string) (openapi.BudgetAdjustment, error) {
	reason, err := apperr.RequiredText("reason", reason)
	if err != nil {
		return openapi.BudgetAdjustment{}, err
	}
	request := idempotency.Request{Scope: scope, Operation: "budget_adjustment.reject", Key: key, Content: []any{id, reason}}
	return s.decide(ctx, scope, request, id, func(ctx context.Context, tx pgx.Tx, _ store.LockAdjustmentRow) error {
		return setDecision(ctx, tx, scope, id, stateRejected, &reason)
	})
}

func (s *Service) decide(
	ctx context.Context, scope database.Scope, request idempotency.Request, id uuid.UUID,
	apply func(ctx context.Context, tx pgx.Tx, adjustment store.LockAdjustmentRow) error,
) (decided openapi.BudgetAdjustment, err error) {
	err = s.guard.Do(ctx, scope, authorization.BudgetApprove, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		decided, err = idempotency.Do(ctx, tx, request, func() (view openapi.BudgetAdjustment, err error) {
			adjustment, err := store.New(tx).LockAdjustment(ctx, store.LockAdjustmentParams{OrganizationID: scope.OrganizationID, ID: id})
			if errors.Is(err, pgx.ErrNoRows) {
				return view, apperr.NotFound()
			}
			if err != nil {
				return view, fmt.Errorf("lock adjustment: %w", err)
			}
			if adjustment.ProposedBy == scope.UserID {
				return view, &apperr.Error{
					Status: http.StatusForbidden, Code: "self_approval_forbidden",
					Detail: "Someone else must decide on an adjustment you proposed.",
				}
			}
			if adjustment.State != statePending {
				return view, apperr.Conflict("invalid_state", "This adjustment has already been decided.")
			}
			if err := apply(ctx, tx, adjustment); err != nil {
				return view, err
			}
			if view, err = loadAdjustment(ctx, tx, scope.OrganizationID, id); err != nil {
				return view, err
			}
			details := map[string]any{"budget_id": adjustment.BudgetID, "amount_minor": adjustment.AmountMinor, "state": view.State}
			if err := record(ctx, tx, scope, "budget_adjustment.decide", id, details); err != nil {
				return view, err
			}
			return view, outbox.Append(ctx, tx, outbox.Event{
				OrganizationID: scope.OrganizationID, Type: "budget_adjustment.decided", AggregateID: id, Payload: details,
			})
		})
		return err
	})
	return decided, err
}

// requireRoom locks the budget. A decrease must fit the available amount, and the total
// must stay within what the API can represent.
func requireRoom(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, adjustment store.LockAdjustmentRow) error {
	budget, err := store.New(tx).LockBudget(ctx, store.LockBudgetParams{OrganizationID: organizationID, ID: adjustment.BudgetID})
	if err != nil {
		return fmt.Errorf("lock budget: %w", err)
	}
	if decrease := -adjustment.AmountMinor; decrease > budget.AvailableMinor {
		return exceeded(decrease-budget.AvailableMinor, budget.AvailableMinor, true)
	}
	if adjustment.AmountMinor > money.Max-budget.AllocatedMinor {
		return apperr.Invalid(apperr.Field{Field: "amount_minor", Message: "would make the budget too large"})
	}
	return nil
}

func setDecision(ctx context.Context, tx pgx.Tx, scope database.Scope, id uuid.UUID, state string, reason *string) error {
	err := store.New(tx).DecideAdjustment(ctx, store.DecideAdjustmentParams{
		State: state, DecidedBy: scope.UserID, DecisionReason: reason, OrganizationID: scope.OrganizationID, ID: id,
	})
	if err != nil {
		return fmt.Errorf("decide adjustment: %w", err)
	}
	return nil
}

func loadAdjustment(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (openapi.BudgetAdjustment, error) {
	rows, err := store.New(tx).ListAdjustments(ctx, store.ListAdjustmentsParams{OrganizationID: organizationID, ID: &id, RowLimit: 1})
	if err != nil {
		return openapi.BudgetAdjustment{}, fmt.Errorf("load adjustment: %w", err)
	}
	if len(rows) == 0 {
		return openapi.BudgetAdjustment{}, apperr.NotFound()
	}
	return toAdjustment(rows[0]), nil
}

func record(ctx context.Context, tx pgx.Tx, scope database.Scope, action string, id uuid.UUID, after map[string]any) error {
	return audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: action,
		EntityType: "budget_adjustment", EntityID: id, After: after,
	})
}

func toAdjustment(a store.ListAdjustmentsRow) openapi.BudgetAdjustment {
	view := openapi.BudgetAdjustment{
		Id: a.ID, BudgetId: a.BudgetID, AmountMinor: a.AmountMinor, Reason: a.Reason,
		State:      openapi.BudgetAdjustmentState(a.State),
		ProposedBy: openapi.UserRef{Id: a.ProposedBy, DisplayName: a.ProposedByName},
		CreatedAt:  a.CreatedAt, DecisionReason: a.DecisionReason,
	}
	if a.DecidedBy != nil && a.DecidedByName != nil {
		view.DecidedBy = &openapi.UserRef{Id: *a.DecidedBy, DisplayName: *a.DecidedByName}
	}
	return view
}
