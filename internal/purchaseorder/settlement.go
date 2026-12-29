package purchaseorder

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
	"bureauflow/internal/purchaseorder/store"
)

// SettlementChecker tells whether an order has an invoice that is neither paid nor
// withdrawn. The invoice module implements it.
type SettlementChecker interface {
	HasUnsettledInvoice(ctx context.Context, tx pgx.Tx, organizationID, orderID uuid.UUID) (bool, error)
}

// ShortClose ends the delivery of everything outstanding.
func (s *Service) ShortClose(ctx context.Context, scope database.Scope, key string, id uuid.UUID, reason string) (openapi.PurchaseOrder, error) {
	reason, err := apperr.RequiredText("reason", reason)
	if err != nil {
		return openapi.PurchaseOrder{}, err
	}
	request := idempotency.Request{Scope: scope, Operation: "purchase_order.short_close", Key: key, Content: []any{id, reason}}
	return s.once(ctx, request, authorization.POIssue, id, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		order, err := s.directory.Lock(ctx, tx, scope.OrganizationID, id, nil)
		if err != nil {
			return err
		}
		changed, released, err := order.ShortClose()
		if err != nil {
			return err
		}
		shortCloseID, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("create short-close ID: %w", err)
		}
		err = store.New(tx).InsertShortClose(ctx, store.InsertShortCloseParams{
			ID: shortCloseID, OrganizationID: scope.OrganizationID, PurchaseOrderID: id, Reason: reason, ActorID: scope.UserID,
		})
		if err != nil {
			return fmt.Errorf("record short-close: %w", err)
		}
		if released > 0 {
			if err := s.ledger.ReleaseShortClosed(ctx, tx, scope, order.BudgetID, shortCloseID, released); err != nil {
				return err
			}
		}
		if err := s.directory.Save(ctx, tx, scope.OrganizationID, order, changed); err != nil {
			return err
		}
		details := map[string]any{"reason": reason, "released_minor": released}
		return recordAndPublish(ctx, tx, scope, "purchase_order.short_close", "po.short_closed", id, details)
	})
}

// Close ends an order that is received, invoiced and paid.
func (s *Service) Close(ctx context.Context, scope database.Scope, key string, id uuid.UUID) (openapi.PurchaseOrder, error) {
	request := idempotency.Request{Scope: scope, Operation: "purchase_order.close", Key: key, Content: id}
	return s.once(ctx, request, authorization.POManage, id, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		order, err := s.directory.Lock(ctx, tx, scope.OrganizationID, id, nil)
		if err != nil {
			return err
		}
		if err := order.RequireOpen(); err != nil {
			return err
		}
		unsettled, err := s.invoices.HasUnsettledInvoice(ctx, tx, scope.OrganizationID, id)
		if err != nil {
			return err
		}
		if unsettled {
			return apperr.Rule("open_obligations", "An invoice of this order is not paid yet.")
		}
		closed, err := order.Close()
		if err != nil {
			return err
		}
		if err := s.directory.Save(ctx, tx, scope.OrganizationID, order, closed); err != nil {
			return err
		}
		return recordAndPublish(ctx, tx, scope, "purchase_order.close", "po.closed", id, map[string]any{"state": stateClosed})
	})
}

// cancelIssued releases what is still committed to an issued order. In this state nothing
// is accepted, so only an invoice that was entered too early can stand in the way.
func (s *Service) cancelIssued(ctx context.Context, tx pgx.Tx, scope database.Scope, actor authorization.Actor, id uuid.UUID) error {
	if err := actor.Require(authorization.POIssue); err != nil {
		return err
	}
	unsettled, err := s.invoices.HasUnsettledInvoice(ctx, tx, scope.OrganizationID, id)
	if err != nil {
		return err
	}
	if unsettled {
		return apperr.Conflict("invalid_state", "Void the invoice of this order first.")
	}
	order, err := s.directory.Lock(ctx, tx, scope.OrganizationID, id, nil)
	if err != nil {
		return err
	}
	if committed := order.CommittedMinor(); committed > 0 {
		if err := s.ledger.ReleaseCommitment(ctx, tx, scope, order.BudgetID, id, committed); err != nil {
			return err
		}
	}
	released, err := order.change(func(line Line) (Line, error) {
		line.CommittedMinor = 0
		return line, nil
	})
	if err != nil {
		return err
	}
	return s.directory.Save(ctx, tx, scope.OrganizationID, order, released)
}
