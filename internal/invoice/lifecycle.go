package invoice

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/invoice/store"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/idempotency"
	"bureauflow/internal/platform/money"
	"bureauflow/internal/purchaseorder"
)

type action func(ctx context.Context, tx pgx.Tx, actor authorization.Actor, order purchaseorder.Order, row store.LockInvoiceRow) error

// outcome is stored for repeated requests. A failed match must be saved, so it cannot be
// an error that rolls everything back.
type outcome struct {
	Invoice    openapi.Invoice
	Mismatches int
}

// once locks the order and the invoice and runs a change at most once per key.
func (s *Service) once(ctx context.Context, request idempotency.Request, permission authorization.Permission, id uuid.UUID, change action) (openapi.Invoice, error) {
	organizationID := request.Scope.OrganizationID
	var result outcome
	err := s.guard.Do(ctx, request.Scope, permission, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) (err error) {
		result, err = idempotency.Do(ctx, tx, request, func() (done outcome, err error) {
			order, row, err := lock(ctx, tx, organizationID, id)
			if err != nil {
				return done, err
			}
			err = change(ctx, tx, actor, order, row)
			var failed matchFailed
			if errors.As(err, &failed) {
				done.Mismatches = int(failed)
			} else if err != nil {
				return done, err
			}
			done.Invoice, err = load(ctx, tx, organizationID, id, nil)
			return done, err
		})
		return err
	})
	if err == nil && result.Mismatches > 0 {
		err = apperr.Rule("match_failed", fmt.Sprintf("The invoice no longer matches its order and receipts: %d differences.", result.Mismatches))
	}
	return result.Invoice, err
}

// matchFailed carries the number of mismatches out of authorize.
type matchFailed int

func (m matchFailed) Error() string { return fmt.Sprintf("%d mismatches", int(m)) }

// Void discards an invoice before it is authorized.
func (s *Service) Void(ctx context.Context, scope database.Scope, key string, id uuid.UUID, reason string) (openapi.Invoice, error) {
	reason, err := apperr.RequiredText("reason", reason)
	if err != nil {
		return openapi.Invoice{}, err
	}
	request := idempotency.Request{Scope: scope, Operation: "invoice.void", Key: key, Content: []any{id, reason}}
	return s.once(ctx, request, authorization.InvoiceEnter, id, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor, _ purchaseorder.Order, row store.LockInvoiceRow) error {
		if err := requireBeforeAuthorization(row); err != nil {
			return err
		}
		return withdraw(ctx, tx, scope, id, stateVoided, reason, "invoice.void", "invoice.voided")
	})
}

func withdraw(ctx context.Context, tx pgx.Tx, scope database.Scope, id uuid.UUID, state, reason, action, event string) error {
	err := store.New(tx).Withdraw(ctx, store.WithdrawParams{
		State: state, Reason: reason, ReversedBy: scope.UserID, OrganizationID: scope.OrganizationID, ID: id,
	})
	if err != nil {
		return fmt.Errorf("set invoice to %s: %w", state, err)
	}
	return recordAndPublish(ctx, tx, scope, action, event, id, map[string]any{"reason": reason})
}

// Authorize approves an invoice for payment and turns its commitment into spending.
func (s *Service) Authorize(ctx context.Context, scope database.Scope, key string, id uuid.UUID) (openapi.Invoice, error) {
	request := idempotency.Request{Scope: scope, Operation: "invoice.authorize", Key: key, Content: id}
	return s.once(ctx, request, authorization.InvoiceAuthorize, id, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor, order purchaseorder.Order, row store.LockInvoiceRow) error {
		return s.authorize(ctx, tx, scope, actor, order, row)
	})
}

func (s *Service) authorize(ctx context.Context, tx pgx.Tx, scope database.Scope, actor authorization.Actor, order purchaseorder.Order, row store.LockInvoiceRow) error {
	if row.State != stateMatched && row.State != stateMatchPending {
		return apperr.Conflict("invalid_state", "Only a matched invoice can be authorized.")
	}
	if row.EnteredBy == scope.UserID {
		return apperr.SeparationOfDuties("Someone else must authorize an invoice that you entered.")
	}
	mismatches, err := match(ctx, tx, scope, order, row)
	if err != nil {
		return err
	}
	if mismatches > 0 {
		return matchFailed(mismatches)
	}
	lines, err := linesOf(ctx, tx, scope.OrganizationID, row.ID)
	if err != nil {
		return err
	}
	billed, err := billedParts(lines)
	if err != nil {
		return err
	}
	changed, released, err := order.Invoice(billed)
	if err != nil {
		return err
	}
	if err := s.allocate(ctx, tx, scope.OrganizationID, order.ID, lines, released); err != nil {
		return err
	}
	if err := s.orders.Save(ctx, tx, scope.OrganizationID, order, changed); err != nil {
		return err
	}
	queries := store.New(tx)
	err = queries.MarkAuthorized(ctx, store.MarkAuthorizedParams{AuthorizedBy: scope.UserID, OrganizationID: scope.OrganizationID, ID: row.ID})
	if err != nil {
		return fmt.Errorf("authorize invoice: %w", err)
	}
	if err := outdateMatches(ctx, tx, scope.OrganizationID, order.ID); err != nil {
		return err
	}
	releasedMinor := order.CommittedMinor() - changed.CommittedMinor()
	if err := s.requireDifference(ctx, tx, scope, actor, order.BudgetID, row.GrossMinor-releasedMinor); err != nil {
		return err
	}
	if err := s.ledger.Recognize(ctx, tx, scope, order.BudgetID, row.ID, releasedMinor, row.GrossMinor); err != nil {
		return err
	}
	details := map[string]any{"purchase_order_id": order.ID, "gross_minor": row.GrossMinor}
	return recordAndPublish(ctx, tx, scope, "invoice.authorize", "invoice.authorized", row.ID, details)
}

// allocate notes which received goods each line pays for and how much commitment it released.
func (s *Service) allocate(ctx context.Context, tx pgx.Tx, organizationID, orderID uuid.UUID, lines []store.LinesOfRow, billed map[uuid.UUID]purchaseorder.Billed) error {
	queries := store.New(tx)
	wanted := make(map[uuid.UUID]money.Quantity, len(lines))
	lineOf := make(map[uuid.UUID]uuid.UUID, len(lines))
	for _, line := range lines {
		wanted[line.PurchaseOrderLineID] = billed[line.PurchaseOrderLineID].Quantity
		lineOf[line.PurchaseOrderLineID] = line.ID
		err := queries.SetReleased(ctx, store.SetReleasedParams{
			CommittedReleasedMinor: billed[line.PurchaseOrderLineID].ReleasedMinor, OrganizationID: organizationID, ID: line.ID,
		})
		if err != nil {
			return fmt.Errorf("record released commitment: %w", err)
		}
	}
	allocations, err := s.goods.Allocate(ctx, tx, organizationID, orderID, wanted)
	if err != nil {
		return err
	}
	for _, a := range allocations {
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("create allocation ID: %w", err)
		}
		err = queries.InsertAllocation(ctx, store.InsertAllocationParams{
			ID: id, OrganizationID: organizationID, PurchaseOrderLineID: a.OrderLineID,
			InvoiceLineID: lineOf[a.OrderLineID], GoodsReceiptLineID: a.ReceiptLineID, Quantity: a.Quantity.String(),
		})
		if err != nil {
			return fmt.Errorf("allocate received goods: %w", err)
		}
	}
	return nil
}

// requireDifference covers the few fils by which rounding can make the ledger movement use
// more budget than it frees.
func (s *Service) requireDifference(ctx context.Context, tx pgx.Tx, scope database.Scope, actor authorization.Actor, budgetID uuid.UUID, difference int64) error {
	if difference <= 0 {
		return nil
	}
	return s.ledger.RequireAvailable(ctx, tx, scope.OrganizationID, budgetID, difference, actor.Can(authorization.BudgetRead))
}

// Reverse undoes an authorized invoice exactly, as long as nothing is paid on it.
func (s *Service) Reverse(ctx context.Context, scope database.Scope, key string, id uuid.UUID, reason string) (openapi.Invoice, error) {
	reason, err := apperr.RequiredText("reason", reason)
	if err != nil {
		return openapi.Invoice{}, err
	}
	request := idempotency.Request{Scope: scope, Operation: "invoice.reverse", Key: key, Content: []any{id, reason}}
	return s.once(ctx, request, authorization.InvoiceAuthorize, id, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor, order purchaseorder.Order, row store.LockInvoiceRow) error {
		switch row.State {
		case stateAuthorized:
		case statePartiallyPaid, statePaid:
			return apperr.Conflict("invalid_state", "Reverse the payments of this invoice first.")
		default:
			return apperr.Conflict("invalid_state", "Only an authorized invoice can be reversed.")
		}
		if err := s.release(ctx, tx, scope, actor, order, row); err != nil {
			return err
		}
		return withdraw(ctx, tx, scope, id, stateReversed, reason, "invoice.reverse", "invoice.reversed")
	})
}

func (s *Service) release(ctx context.Context, tx pgx.Tx, scope database.Scope, actor authorization.Actor, order purchaseorder.Order, row store.LockInvoiceRow) error {
	lines, err := linesOf(ctx, tx, scope.OrganizationID, row.ID)
	if err != nil {
		return err
	}
	billed, err := billedParts(lines)
	if err != nil {
		return err
	}
	changed, err := order.ReverseInvoice(billed)
	if err != nil {
		return err
	}
	allocations, err := store.New(tx).ReleaseAllocations(ctx, store.ReleaseAllocationsParams{OrganizationID: scope.OrganizationID, InvoiceID: row.ID})
	if err != nil {
		return fmt.Errorf("release received goods: %w", err)
	}
	for _, a := range allocations {
		if err := s.goods.Release(ctx, tx, scope.OrganizationID, a.GoodsReceiptLineID, a.Quantity); err != nil {
			return err
		}
	}
	if err := s.orders.Save(ctx, tx, scope.OrganizationID, order, changed); err != nil {
		return err
	}
	if err := outdateMatches(ctx, tx, scope.OrganizationID, order.ID); err != nil {
		return err
	}
	restored := changed.CommittedMinor() - order.CommittedMinor()
	if err := s.requireDifference(ctx, tx, scope, actor, order.BudgetID, restored-row.GrossMinor); err != nil {
		return err
	}
	return s.ledger.ReverseRecognition(ctx, tx, scope, order.BudgetID, row.ID, restored, row.GrossMinor)
}
