package invoice

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/invoice/store"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/money"
	"bureauflow/internal/purchaseorder"
)

// calculate prices the lines as the supplier billed them. Whether they agree with the
// order is a question for the match. The result has no IDs yet.
func calculate(order purchaseorder.Order, input []openapi.InvoiceLineInput) ([]store.InsertLineParams, money.Totals, error) {
	seen := make(map[uuid.UUID]bool, len(input))
	lines := make([]store.InsertLineParams, len(input))
	var total money.Totals
	for i, l := range input {
		field := fmt.Sprintf("lines.%d", i)
		if _, known := order.Line(l.PurchaseOrderLineId); !known {
			return nil, total, invalid(field+".purchase_order_line_id", "is not a line of this order")
		}
		if seen[l.PurchaseOrderLineId] {
			return nil, total, invalid(field+".purchase_order_line_id", "is already on another line")
		}
		seen[l.PurchaseOrderLineId] = true
		unit, err := apperr.RequiredText(field+".unit", l.Unit)
		if err != nil {
			return nil, total, err
		}
		quantity, err := money.ParseQuantity(l.Quantity)
		if err != nil {
			return nil, total, invalid(field+".quantity", "must be greater than zero, with at most three decimal places")
		}
		priced, err := money.Line(quantity, l.UnitPriceMinor, l.TaxRateBps)
		if errors.Is(err, money.ErrTooLarge) {
			return nil, total, invalid(field, "the line total is too large")
		}
		if err != nil {
			return nil, total, err
		}
		if priced.Net == 0 {
			return nil, total, invalid(field, "the line total must be at least one fils")
		}
		if total, err = total.Add(priced); err != nil {
			return nil, total, invalid("lines", "the total is too large")
		}
		lines[i] = store.InsertLineParams{
			PurchaseOrderLineID: l.PurchaseOrderLineId, Position: int16(i + 1), //nolint:gosec // the API contract allows 205 lines
			Quantity: quantity.String(), Unit: unit, UnitPriceMinor: l.UnitPriceMinor,
			TaxRateBps: int32(l.TaxRateBps), //nolint:gosec // the API contract allows at most 10,000
			NetMinor:   priced.Net, TaxMinor: priced.Tax, GrossMinor: priced.Gross,
		}
	}
	return lines, total, nil
}

func insertLines(ctx context.Context, tx pgx.Tx, organizationID, orderID, invoiceID uuid.UUID, lines []store.InsertLineParams) error {
	queries := store.New(tx)
	for _, line := range lines {
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("create line ID: %w", err)
		}
		line.ID, line.OrganizationID, line.PurchaseOrderID, line.InvoiceID = id, organizationID, orderID, invoiceID
		if err := queries.InsertLine(ctx, line); err != nil {
			return fmt.Errorf("add invoice line %d: %w", line.Position, err)
		}
	}
	return nil
}

func linesOf(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) ([]store.LinesOfRow, error) {
	lines, err := store.New(tx).LinesOf(ctx, store.LinesOfParams{OrganizationID: organizationID, InvoiceID: id})
	if err != nil {
		return nil, fmt.Errorf("load invoice lines: %w", err)
	}
	return lines, nil
}

// billedParts returns what an invoice covers, by order line.
func billedParts(lines []store.LinesOfRow) (map[uuid.UUID]purchaseorder.Billed, error) {
	billed := make(map[uuid.UUID]purchaseorder.Billed, len(lines))
	for _, line := range lines {
		quantity, err := money.ParseQuantity(line.Quantity)
		if err != nil {
			return nil, fmt.Errorf("stored quantity %q: %w", line.Quantity, err)
		}
		billed[line.PurchaseOrderLineID] = purchaseorder.Billed{
			Quantity: quantity, GrossMinor: line.GrossMinor, ReleasedMinor: line.CommittedReleasedMinor,
		}
	}
	return billed, nil
}

func invalid(field, message string) error {
	return apperr.Invalid(apperr.Field{Field: field, Message: message})
}
