package receiving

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
	"bureauflow/internal/platform/money"
	"bureauflow/internal/platform/numbering"
	"bureauflow/internal/purchaseorder"
	"bureauflow/internal/receiving/store"
)

// Post adds the accepted goods to the order. Rejected goods are only noted.
func (s *Service) Post(ctx context.Context, scope database.Scope, key string, id uuid.UUID, version int) (openapi.Receipt, error) {
	request := idempotency.Request{Scope: scope, Operation: "receipt.post", Key: key, Content: []any{id, version}}
	return s.once(ctx, request, id, func(ctx context.Context, tx pgx.Tx, order purchaseorder.Order, row store.LockReceiptRow) error {
		if err := requireDraft(row, version); err != nil {
			return err
		}
		accepted, _, err := goodsOf(ctx, tx, scope.OrganizationID, id)
		if err != nil {
			return err
		}
		changed, err := order.Receive(accepted)
		if err != nil {
			return err
		}
		if err := s.saveOrder(ctx, tx, scope.OrganizationID, order, changed); err != nil {
			return err
		}
		number, err := numbering.Next(ctx, tx, scope.OrganizationID, numbering.GoodsReceipt)
		if err != nil {
			return err
		}
		err = store.New(tx).MarkPosted(ctx, store.MarkPostedParams{Number: number, OrganizationID: scope.OrganizationID, ID: id})
		if err != nil {
			return fmt.Errorf("post receipt: %w", err)
		}
		details := map[string]any{"number": number, "purchase_order_id": order.ID}
		return recordAndPublish(ctx, tx, scope, "receipt.post", "receipt.posted", id, details)
	})
}

// Reverse takes the goods of a posted receipt back out of the order.
func (s *Service) Reverse(ctx context.Context, scope database.Scope, key string, id uuid.UUID, reason string) (openapi.Receipt, error) {
	reason, err := apperr.RequiredText("reason", reason)
	if err != nil {
		return openapi.Receipt{}, err
	}
	request := idempotency.Request{Scope: scope, Operation: "receipt.reverse", Key: key, Content: []any{id, reason}}
	return s.once(ctx, request, id, func(ctx context.Context, tx pgx.Tx, order purchaseorder.Order, row store.LockReceiptRow) error {
		if row.State != statePosted {
			return apperr.Conflict("invalid_state", "Only a posted receipt can be reversed.")
		}
		accepted, allocated, err := goodsOf(ctx, tx, scope.OrganizationID, id)
		if err != nil {
			return err
		}
		if allocated {
			return apperr.Conflict("invalid_state", "An authorized invoice uses these goods. Reverse that invoice first.")
		}
		changed, err := order.Return(accepted)
		if err != nil {
			return err
		}
		if err := s.saveOrder(ctx, tx, scope.OrganizationID, order, changed); err != nil {
			return err
		}
		err = store.New(tx).MarkReversed(ctx, store.MarkReversedParams{
			Reason: reason, ReversedBy: scope.UserID, OrganizationID: scope.OrganizationID, ID: id,
		})
		if err != nil {
			return fmt.Errorf("reverse receipt: %w", err)
		}
		details := map[string]any{"purchase_order_id": order.ID, "reason": reason}
		return recordAndPublish(ctx, tx, scope, "receipt.reverse", "receipt.reversed", id, details)
	})
}

type action func(ctx context.Context, tx pgx.Tx, order purchaseorder.Order, row store.LockReceiptRow) error

// once locks the order and the receipt and runs a change at most once per key.
func (s *Service) once(ctx context.Context, request idempotency.Request, id uuid.UUID, change action) (view openapi.Receipt, err error) {
	organizationID := request.Scope.OrganizationID
	err = s.guard.Do(ctx, request.Scope, authorization.ReceiptPost, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		view, err = idempotency.Do(ctx, tx, request, func() (openapi.Receipt, error) {
			order, row, err := s.lock(ctx, tx, organizationID, id, actor)
			if err != nil {
				return openapi.Receipt{}, err
			}
			if err := change(ctx, tx, order, row); err != nil {
				return openapi.Receipt{}, err
			}
			return load(ctx, tx, organizationID, id, nil)
		})
		return err
	})
	return view, err
}

func (s *Service) saveOrder(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, before, after purchaseorder.Order) error {
	if err := s.orders.Save(ctx, tx, organizationID, before, after); err != nil {
		return err
	}
	return s.matches.ReceiptsChanged(ctx, tx, organizationID, after.ID)
}

// goodsOf returns what a receipt accepted, by order line, and whether an invoice uses any of it.
func goodsOf(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (accepted map[uuid.UUID]money.Quantity, allocated bool, err error) {
	rows, err := store.New(tx).LinesOf(ctx, store.LinesOfParams{OrganizationID: organizationID, ReceiptIds: []uuid.UUID{id}})
	if err != nil {
		return nil, false, fmt.Errorf("load receipt lines: %w", err)
	}
	accepted = make(map[uuid.UUID]money.Quantity, len(rows))
	for _, row := range rows {
		quantity, err := money.ParseQuantityOrZero(row.AcceptedQty)
		if err != nil {
			return nil, false, fmt.Errorf("stored quantity %q: %w", row.AcceptedQty, err)
		}
		accepted[row.PurchaseOrderLineID] = quantity
		allocated = allocated || row.IsAllocated
	}
	return accepted, allocated, nil
}
