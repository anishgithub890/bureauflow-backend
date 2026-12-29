package quotation

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/idempotency"
	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/quotation/store"
	"bureauflow/internal/requisition"
)

// Record fixes a complete draft, so that it can be compared and selected.
func (s *Service) Record(ctx context.Context, scope database.Scope, id uuid.UUID, version int) (view openapi.Quotation, err error) {
	err = s.guard.Do(ctx, scope, authorization.QuotationManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		purchase, row, err := s.lock(ctx, tx, scope.OrganizationID, id)
		if err != nil {
			return err
		}
		if err := requireDraft(row, version); err != nil {
			return err
		}
		if err := s.suppliers.RequireActive(ctx, tx, scope.OrganizationID, row.SupplierID); err != nil {
			return err
		}
		if err := requireComplete(ctx, tx, scope.OrganizationID, purchase.ID, id); err != nil {
			return err
		}
		if err := store.New(tx).MarkRecorded(ctx, store.MarkRecordedParams{OrganizationID: scope.OrganizationID, ID: id}); err != nil {
			return fmt.Errorf("record quotation: %w", err)
		}
		if err := record(ctx, tx, scope, "quotation.record", id, map[string]any{"gross_minor": row.GrossMinor}); err != nil {
			return err
		}
		view, err = load(ctx, tx, scope.OrganizationID, id, nil)
		return err
	})
	return view, err
}

func requireComplete(ctx context.Context, tx pgx.Tx, organizationID, requisitionID, id uuid.UUID) error {
	requested, err := requestedLines(ctx, tx, organizationID, requisitionID)
	if err != nil {
		return err
	}
	lines, err := store.New(tx).LinesOf(ctx, store.LinesOfParams{OrganizationID: organizationID, QuotationIds: []uuid.UUID{id}})
	if err != nil {
		return fmt.Errorf("load quotation lines: %w", err)
	}
	// Each goods line answers a different requested line, so counting is enough.
	goods, _ := offersOf(lines)
	if missing := len(requested) - len(goods); missing > 0 {
		return apperr.Rule("quotation_incomplete", fmt.Sprintf("%d of %d requested lines have no price yet.", missing, len(requested)))
	}
	return nil
}

// Select chooses the quotation to order, replacing an earlier choice.
func (s *Service) Select(ctx context.Context, scope database.Scope, key string, id uuid.UUID, reason string) (view openapi.Quotation, err error) {
	reason, err = apperr.RequiredText("reason", reason)
	if err != nil {
		return view, err
	}
	request := idempotency.Request{Scope: scope, Operation: "quotation.select", Key: key, Content: []any{id, reason}}
	err = s.guard.Do(ctx, scope, authorization.QuotationManage, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		view, err = idempotency.Do(ctx, tx, request, func() (openapi.Quotation, error) {
			if err := s.choose(ctx, tx, scope, actor, id, reason); err != nil {
				return openapi.Quotation{}, err
			}
			return load(ctx, tx, scope.OrganizationID, id, nil)
		})
		return err
	})
	return view, err
}

func (s *Service) choose(ctx context.Context, tx pgx.Tx, scope database.Scope, actor authorization.Actor, id uuid.UUID, reason string) error {
	purchase, row, err := s.lock(ctx, tx, scope.OrganizationID, id)
	if err != nil {
		return err
	}
	if err := s.requireSelectable(ctx, tx, scope.OrganizationID, purchase.ID, row); err != nil {
		return err
	}
	selectionID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("create selection ID: %w", err)
	}
	queries := store.New(tx)
	err = queries.Deselect(ctx, store.DeselectParams{OrganizationID: scope.OrganizationID, RequisitionID: purchase.ID})
	if err != nil {
		return fmt.Errorf("replace earlier selection: %w", err)
	}
	if err := queries.MarkSelected(ctx, store.MarkSelectedParams{OrganizationID: scope.OrganizationID, ID: id}); err != nil {
		return fmt.Errorf("select quotation: %w", err)
	}
	err = queries.InsertSelection(ctx, store.InsertSelectionParams{
		ID: selectionID, OrganizationID: scope.OrganizationID, RequisitionID: purchase.ID,
		QuotationID: id, Reason: reason, SelectedBy: scope.UserID,
	})
	if err != nil {
		return fmt.Errorf("record selection: %w", err)
	}
	if err := s.reserveDifference(ctx, tx, scope, actor, purchase, selectionID, row.GrossMinor); err != nil {
		return err
	}
	details := map[string]any{"requisition_id": purchase.ID, "gross_minor": row.GrossMinor, "reason": reason}
	if err := record(ctx, tx, scope, "quotation.select", id, details); err != nil {
		return err
	}
	return outbox.Append(ctx, tx, outbox.Event{
		OrganizationID: scope.OrganizationID, Type: "quotation.selected", AggregateID: id, Payload: details,
	})
}

func (s *Service) requireSelectable(ctx context.Context, tx pgx.Tx, organizationID, requisitionID uuid.UUID, row store.LockQuotationRow) error {
	switch row.State {
	case stateRecorded, stateNotSelected:
	case stateSelected:
		return apperr.Conflict("invalid_state", "This quotation is already selected.")
	default:
		return apperr.Conflict("invalid_state", "Record this quotation before selecting it.")
	}
	ordered, err := s.orders.HasLiveOrder(ctx, tx, organizationID, requisitionID)
	if err != nil {
		return err
	}
	if ordered {
		return apperr.Conflict("invalid_state", "Cancel the purchase order of this requisition first.")
	}
	if row.IsExpired {
		return apperr.Rule("quotation_expired", "This quotation is no longer valid. Ask the supplier for a new one.")
	}
	return s.suppliers.RequireActive(ctx, tx, organizationID, row.SupplierID)
}

// reserveDifference covers a quote above the reservation. A cheaper quote keeps the whole
// reservation until the order is issued.
func (s *Service) reserveDifference(ctx context.Context, tx pgx.Tx, scope database.Scope, actor authorization.Actor, purchase requisition.Purchase, selectionID uuid.UUID, gross int64) error {
	difference := gross - purchase.ReservedMinor
	if difference <= 0 {
		return nil
	}
	mayRead := actor.Can(authorization.BudgetRead)
	if err := s.ledger.RequireAvailable(ctx, tx, scope.OrganizationID, purchase.BudgetID, difference, mayRead); err != nil {
		return err
	}
	return s.ledger.ReserveMore(ctx, tx, scope, purchase.BudgetID, purchase.ID, selectionID, difference)
}
