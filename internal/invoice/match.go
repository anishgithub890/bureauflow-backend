package invoice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/invoice/store"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/money"
	"bureauflow/internal/purchaseorder"
)

// Match compares an invoice with its order and receipts and stores the result.
func (s *Service) Match(ctx context.Context, scope database.Scope, id uuid.UUID) (view openapi.Invoice, err error) {
	err = s.guard.DoAsMember(ctx, scope, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		if !actor.Can(authorization.InvoiceAuthorize) {
			if err := actor.Require(authorization.InvoiceEnter); err != nil {
				return err
			}
		}
		order, row, err := lock(ctx, tx, scope.OrganizationID, id)
		if err != nil {
			return err
		}
		if err := requireBeforeAuthorization(row); err != nil {
			return err
		}
		if _, err := match(ctx, tx, scope, order, row); err != nil {
			return err
		}
		view, err = load(ctx, tx, scope.OrganizationID, id, nil)
		return err
	})
	return view, err
}

// match runs the three-way match and stores its result. It returns the number of
// mismatches. The caller holds the order and the invoice.
func match(ctx context.Context, tx pgx.Tx, scope database.Scope, order purchaseorder.Order, row store.LockInvoiceRow) (int, error) {
	lines, err := linesOf(ctx, tx, scope.OrganizationID, row.ID)
	if err != nil {
		return 0, err
	}
	mismatches, err := compare(order, row, lines)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(mismatches)
	if err != nil {
		return 0, fmt.Errorf("encode mismatches: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return 0, fmt.Errorf("create match ID: %w", err)
	}
	result := stateMatched
	if len(mismatches) > 0 {
		result = stateException
	}
	err = store.New(tx).InsertMatch(ctx, store.InsertMatchParams{
		ID: id, OrganizationID: scope.OrganizationID, InvoiceID: row.ID, Result: result, Mismatches: raw, RunBy: scope.UserID,
	})
	if err != nil {
		return 0, fmt.Errorf("record match: %w", err)
	}
	if row.State != stateMatchPending {
		if err := setState(ctx, tx, scope.OrganizationID, row.ID, stateMatchPending); err != nil {
			return 0, err
		}
	}
	if err := setState(ctx, tx, scope.OrganizationID, row.ID, result); err != nil {
		return 0, err
	}
	details := map[string]any{"result": result, "mismatches": len(mismatches)}
	if result == stateMatched {
		return 0, record(ctx, tx, scope, "invoice.match", row.ID, details)
	}
	return len(mismatches), recordAndPublish(ctx, tx, scope, "invoice.match", "invoice.exception", row.ID, details)
}

// compare lists every difference between an invoice and its order and receipts. Nothing is
// tolerated. The supplier and the currency always are those of the order.
func compare(order purchaseorder.Order, row store.LockInvoiceRow, lines []store.LinesOfRow) ([]openapi.InvoiceMismatch, error) {
	mismatches := []openapi.InvoiceMismatch{}
	for i, line := range lines {
		ordered, ok := order.Line(line.PurchaseOrderLineID)
		if !ok {
			return nil, fmt.Errorf("invoice line %s is not on order %s", line.ID, order.ID)
		}
		found, err := compareLine(fmt.Sprintf("lines.%d.", i), ordered, line)
		if err != nil {
			return nil, err
		}
		mismatches = append(mismatches, found...)
	}
	for _, total := range []struct {
		field              string
		calculated, stated int64
	}{
		{"stated_net_minor", row.NetMinor, row.StatedNetMinor},
		{"stated_tax_minor", row.TaxMinor, row.StatedTaxMinor},
		{"stated_gross_minor", row.GrossMinor, row.StatedGrossMinor},
	} {
		if total.calculated != total.stated {
			mismatches = append(mismatches, openapi.InvoiceMismatch{
				Code: openapi.TotalMismatch, Field: total.field, Expected: decimal(total.calculated), Actual: decimal(total.stated),
			})
		}
	}
	return mismatches, nil
}

func compareLine(prefix string, ordered purchaseorder.Line, line store.LinesOfRow) ([]openapi.InvoiceMismatch, error) {
	var found []openapi.InvoiceMismatch
	add := func(code openapi.MismatchCode, field, expected, actual string) {
		found = append(found, openapi.InvoiceMismatch{
			Code: code, Field: prefix + field, PurchaseOrderLineId: &ordered.ID, Expected: expected, Actual: actual,
		})
	}
	quantity, err := money.ParseQuantity(line.Quantity)
	if err != nil {
		return nil, fmt.Errorf("stored quantity %q: %w", line.Quantity, err)
	}
	if excess := quantity - ordered.Billable(); excess > 0 {
		excessText := excess.String()
		add(openapi.QuantityExceedsReceipt, "quantity", ordered.Billable().String(), quantity.String())
		found[0].ExcessQuantity = &excessText
		// Billed at a low price, a quantity can be too large to value at the ordered price.
		value, err := money.Line(excess, ordered.UnitPriceMinor, 0)
		if err == nil {
			found[0].ExcessNetMinor = &value.Net
		} else if !errors.Is(err, money.ErrTooLarge) {
			return nil, err
		}
	}
	if !strings.EqualFold(ordered.Unit, line.Unit) {
		add(openapi.UnitMismatch, "unit", ordered.Unit, line.Unit)
	}
	if ordered.UnitPriceMinor != line.UnitPriceMinor {
		add(openapi.PriceMismatch, "unit_price_minor", decimal(ordered.UnitPriceMinor), decimal(line.UnitPriceMinor))
	}
	if ordered.TaxRateBps != int(line.TaxRateBps) {
		add(openapi.TaxMismatch, "tax_rate_bps", decimal(int64(ordered.TaxRateBps)), decimal(int64(line.TaxRateBps)))
	}
	return found, nil
}

func decimal(value int64) string { return strconv.FormatInt(value, 10) }

func setState(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, state string) error {
	err := store.New(tx).SetState(ctx, store.SetStateParams{State: state, OrganizationID: organizationID, ID: id})
	if err != nil {
		return fmt.Errorf("set invoice to %s: %w", state, err)
	}
	return nil
}
