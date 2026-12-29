package receiving

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/money"
	"bureauflow/internal/platform/patch"
	"bureauflow/internal/purchaseorder"
	"bureauflow/internal/receiving/store"
)

type line struct {
	orderLineID        uuid.UUID
	accepted, rejected money.Quantity
	reason             string
}

// parseLines checks the lines of a receipt against its order. Whether so much is still
// outstanding is checked on posting, because it can change until then.
func parseLines(order purchaseorder.Order, input []openapi.ReceiptLineInput) ([]line, error) {
	seen := make(map[uuid.UUID]bool, len(input))
	lines := make([]line, len(input))
	for i, l := range input {
		field := fmt.Sprintf("lines.%d.", i)
		if _, known := order.Line(l.PurchaseOrderLineId); !known {
			return nil, invalid(field+"purchase_order_line_id", "is not a line of this order")
		}
		if seen[l.PurchaseOrderLineId] {
			return nil, invalid(field+"purchase_order_line_id", "is already on another line")
		}
		seen[l.PurchaseOrderLineId] = true
		accepted, err := money.ParseQuantityOrZero(l.AcceptedQuantity)
		if err != nil {
			return nil, invalid(field+"accepted_quantity", "is not a valid quantity")
		}
		rejected, err := money.ParseQuantityOrZero(patch.Or(l.RejectedQuantity, "0"))
		if err != nil {
			return nil, invalid(field+"rejected_quantity", "is not a valid quantity")
		}
		if accepted == 0 && rejected == 0 {
			return nil, invalid(field+"accepted_quantity", "accept or reject something, or leave the line out")
		}
		reason := patch.Text(l.RejectionReason, "")
		if rejected > 0 && reason == "" {
			return nil, invalid(field+"rejection_reason", "is required when something is rejected")
		}
		lines[i] = line{orderLineID: l.PurchaseOrderLineId, accepted: accepted, rejected: rejected, reason: reason}
	}
	return lines, nil
}

func insertLines(ctx context.Context, tx pgx.Tx, organizationID, orderID, receiptID uuid.UUID, lines []line) error {
	queries := store.New(tx)
	for _, l := range lines {
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("create line ID: %w", err)
		}
		err = queries.InsertLine(ctx, store.InsertLineParams{
			ID: id, OrganizationID: organizationID, PurchaseOrderID: orderID, GoodsReceiptID: receiptID,
			PurchaseOrderLineID: l.orderLineID, AcceptedQty: l.accepted.String(), RejectedQty: l.rejected.String(),
			RejectionReason: l.reason,
		})
		if err != nil {
			return fmt.Errorf("add receipt line: %w", err)
		}
	}
	return nil
}

func invalid(field, message string) error {
	return apperr.Invalid(apperr.Field{Field: field, Message: message})
}
