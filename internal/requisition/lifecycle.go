package requisition

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/budget"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/idempotency"
	"bureauflow/internal/platform/numbering"
	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/requisition/store"
	"bureauflow/internal/workflow"
)

// Submit reserves budget and starts approval, or changes nothing at all.
func (s *Service) Submit(ctx context.Context, scope database.Scope, key string, id uuid.UUID, version int) (view openapi.Requisition, err error) {
	request := idempotency.Request{Scope: scope, Operation: "requisition.submit", Key: key, Content: []any{id, version}}
	err = s.guard.Do(ctx, scope, authorization.RequisitionSubmit, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		view, err = idempotency.Do(ctx, tx, request, func() (openapi.Requisition, error) {
			if err := s.submit(ctx, tx, scope, actor, id, version); err != nil {
				return openapi.Requisition{}, err
			}
			return s.load(ctx, tx, actor, id)
		})
		return err
	})
	return view, err
}

func (s *Service) submit(ctx context.Context, tx pgx.Tx, scope database.Scope, actor authorization.Actor, id uuid.UUID, version int) error {
	row, err := s.lockOwn(ctx, tx, actor, id)
	if err != nil {
		return err
	}
	if err := requireDraft(row, version); err != nil {
		return err
	}
	if err := s.checkReferences(ctx, tx, actor, row.ProjectID, row.CostCategoryID, row.SiteID); err != nil {
		return err
	}
	if err := requireLines(ctx, tx, row, scope.OrganizationID); err != nil {
		return err
	}
	budgetID, err := s.ledger.Find(ctx, tx, scope.OrganizationID, row.ProjectID, row.CostCategoryID)
	if err != nil {
		return err
	}
	if err := s.approvals.Start(ctx, tx, scope.OrganizationID, subjectOf(row)); err != nil {
		return err
	}

	// The budget is locked late because it is the most contended row.
	mayRead := actor.Can(authorization.BudgetRead)
	if err := s.ledger.RequireAvailable(ctx, tx, scope.OrganizationID, budgetID, row.GrossMinor, mayRead); err != nil {
		return err
	}
	number, err := numbering.Next(ctx, tx, scope.OrganizationID, numbering.Requisition)
	if err != nil {
		return err
	}
	err = store.New(tx).MarkSubmitted(ctx, store.MarkSubmittedParams{
		Number: number, BudgetID: budgetID, OrganizationID: scope.OrganizationID, ID: id,
	})
	if err != nil {
		return fmt.Errorf("submit requisition: %w", err)
	}
	if err := s.ledger.Reserve(ctx, tx, scope, budgetID, id, row.GrossMinor); err != nil {
		return err
	}
	details := map[string]any{"number": number, "project_id": row.ProjectID, "gross_minor": row.GrossMinor}
	return recordAndPublish(ctx, tx, scope, "requisition.submit", "requisition.submitted", id, details)
}

// requireLines refuses empty requisitions and confirms that the header matches the lines.
func requireLines(ctx context.Context, tx pgx.Tx, row store.LockRequisitionRow, organizationID uuid.UUID) error {
	lines, err := store.New(tx).LinesOf(ctx, store.LinesOfParams{OrganizationID: organizationID, RequisitionID: row.ID})
	if err != nil {
		return fmt.Errorf("load lines: %w", err)
	}
	if len(lines) == 0 {
		return invalid("lines", "add at least one line before submitting")
	}
	total, err := sum(lines)
	if err != nil {
		return err
	}
	if total.Net != row.NetMinor || total.Tax != row.TaxMinor || total.Gross != row.GrossMinor {
		return fmt.Errorf("requisition %s: stored total differs from its lines", row.ID)
	}
	return nil
}

// Cancel withdraws a requisition and releases what it reserved.
func (s *Service) Cancel(ctx context.Context, scope database.Scope, key string, id uuid.UUID, reason string) (view openapi.Requisition, err error) {
	reason, err = apperr.RequiredText("reason", reason)
	if err != nil {
		return view, err
	}
	request := idempotency.Request{Scope: scope, Operation: "requisition.cancel", Key: key, Content: []any{id, reason}}
	err = s.guard.Do(ctx, scope, authorization.RequisitionCancel, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		view, err = idempotency.Do(ctx, tx, request, func() (openapi.Requisition, error) {
			row, err := s.lockOwn(ctx, tx, actor, id)
			if err != nil {
				return openapi.Requisition{}, err
			}
			switch row.State {
			case stateDraft, stateInReview, stateApproved:
			default:
				return openapi.Requisition{}, apperr.Conflict("invalid_state", "This requisition can no longer be cancelled.")
			}
			if err := s.requireNoOrder(ctx, tx, scope.OrganizationID, id); err != nil {
				return openapi.Requisition{}, err
			}
			if err := s.approvals.Cancel(ctx, tx, scope.OrganizationID, openapi.SubjectTypeREQUISITION, id); err != nil {
				return openapi.Requisition{}, err
			}
			if err := closeRequisition(ctx, tx, scope, row, stateCancelled); err != nil {
				return openapi.Requisition{}, err
			}
			details := map[string]any{"from": row.State, "reason": reason}
			err = recordAndPublish(ctx, tx, scope, "requisition.cancel", "requisition.cancelled", id, details)
			if err != nil {
				return openapi.Requisition{}, err
			}
			return s.load(ctx, tx, actor, id)
		})
		return err
	})
	return view, err
}

func (s *Service) requireNoOrder(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) error {
	exists, err := s.orders.HasLiveOrder(ctx, tx, organizationID, id)
	if err != nil {
		return err
	}
	if exists {
		return apperr.Conflict("invalid_state", "Cancel the purchase order of this requisition first.")
	}
	return nil
}

// Approvals reacts to decisions about requisitions. It implements workflow.SubjectHandler.
type Approvals struct{}

// LockSubject locks a requisition and names the people who may not approve it.
func (Approvals) LockSubject(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (workflow.Subject, error) {
	row, err := lock(ctx, tx, organizationID, id)
	if err != nil {
		return workflow.Subject{}, err
	}
	return subjectOf(row), nil
}

// OnApproved keeps the reservation until an order replaces it.
func (Approvals) OnApproved(ctx context.Context, tx pgx.Tx, scope database.Scope, id uuid.UUID) error {
	if err := setState(ctx, tx, scope.OrganizationID, id, stateApproved); err != nil {
		return err
	}
	return record(ctx, tx, scope, "requisition.approve", id, map[string]any{"state": stateApproved})
}

// OnRejected gives the reserved budget back.
func (Approvals) OnRejected(ctx context.Context, tx pgx.Tx, scope database.Scope, id uuid.UUID, reason string) error {
	row, err := lock(ctx, tx, scope.OrganizationID, id)
	if err != nil {
		return err
	}
	if err := closeRequisition(ctx, tx, scope, row, stateRejected); err != nil {
		return err
	}
	return record(ctx, tx, scope, "requisition.reject", id, map[string]any{"state": stateRejected, "reason": reason})
}

// closeRequisition releases first: the database refuses to close a requisition that still
// holds a reservation.
func closeRequisition(ctx context.Context, tx pgx.Tx, scope database.Scope, row store.LockRequisitionRow, state string) error {
	if row.ReservedMinor > 0 && row.BudgetID != nil {
		if err := (budget.Ledger{}).Release(ctx, tx, scope, *row.BudgetID, row.ID, row.ReservedMinor); err != nil {
			return err
		}
	}
	return setState(ctx, tx, scope.OrganizationID, row.ID, state)
}

func setState(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, state string) error {
	err := store.New(tx).SetState(ctx, store.SetStateParams{State: state, OrganizationID: organizationID, ID: id})
	if err != nil {
		return fmt.Errorf("set requisition to %s: %w", state, err)
	}
	return nil
}

func subjectOf(row store.LockRequisitionRow) workflow.Subject {
	return workflow.Subject{
		Type: openapi.SubjectTypeREQUISITION, ID: row.ID, ProjectID: row.ProjectID, Excluded: []uuid.UUID{row.RequesterID},
	}
}

func recordAndPublish(ctx context.Context, tx pgx.Tx, scope database.Scope, action, event string, id uuid.UUID, details map[string]any) error {
	if err := record(ctx, tx, scope, action, id, details); err != nil {
		return err
	}
	return outbox.Append(ctx, tx, outbox.Event{
		OrganizationID: scope.OrganizationID, Type: event, AggregateID: id, Payload: details,
	})
}
