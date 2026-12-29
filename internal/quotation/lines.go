package quotation

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/money"
	"bureauflow/internal/quotation/store"
)

const (
	chargeUnit     = "lot"
	chargeQuantity = "1"
)

// calculate prices the requested lines, in their own order, followed by the charges.
// Quantity and unit always come from the requisition. The result has no IDs yet.
func calculate(requested []store.RequisitionLinesRow, goods []openapi.QuotationLineInput, charges []openapi.QuotationChargeInput) ([]store.InsertLineParams, money.Totals, error) {
	offers, err := byRequestedLine(requested, goods)
	if err != nil {
		return nil, money.Totals{}, err
	}
	lines := make([]store.InsertLineParams, 0, len(goods)+len(charges))
	var total money.Totals
	add := func(field string, line store.InsertLineParams, taxRateBps int) error {
		priced, totals, err := price(field, line, taxRateBps)
		if err != nil {
			return err
		}
		if total, err = total.Add(totals); err != nil {
			return invalid("lines", "the total is too large")
		}
		priced.Position = int16(len(lines) + 1) //nolint:gosec // the API contract allows 205 lines
		lines = append(lines, priced)
		return nil
	}
	for _, line := range requested {
		index, offered := offers[line.ID]
		if !offered {
			continue
		}
		description := line.Description
		if goods[index].Description != nil {
			description = *goods[index].Description
		}
		err := add(fmt.Sprintf("lines.%d", index), store.InsertLineParams{
			Kind: string(openapi.GOODS), RequisitionLineID: &line.ID, Description: description,
			Unit: line.Unit, Quantity: line.Quantity, UnitPriceMinor: goods[index].UnitPriceMinor,
		}, goods[index].TaxRateBps)
		if err != nil {
			return nil, money.Totals{}, err
		}
	}
	for i, charge := range charges {
		err := add(fmt.Sprintf("charges.%d", i), store.InsertLineParams{
			Kind: string(openapi.CHARGE), Description: charge.Description,
			Unit: chargeUnit, Quantity: chargeQuantity, UnitPriceMinor: charge.UnitPriceMinor,
		}, charge.TaxRateBps)
		if err != nil {
			return nil, money.Totals{}, err
		}
	}
	return lines, total, nil
}

// byRequestedLine maps each requested line to the index of its offer.
func byRequestedLine(requested []store.RequisitionLinesRow, goods []openapi.QuotationLineInput) (map[uuid.UUID]int, error) {
	known := make(map[uuid.UUID]bool, len(requested))
	for _, line := range requested {
		known[line.ID] = true
	}
	offers := make(map[uuid.UUID]int, len(goods))
	for i, offer := range goods {
		field := fmt.Sprintf("lines.%d.requisition_line_id", i)
		if !known[offer.RequisitionLineId] {
			return nil, invalid(field, "is not a line of this requisition")
		}
		if _, repeated := offers[offer.RequisitionLineId]; repeated {
			return nil, invalid(field, "is already priced by another line")
		}
		offers[offer.RequisitionLineId] = i
	}
	return offers, nil
}

func price(field string, line store.InsertLineParams, taxRateBps int) (store.InsertLineParams, money.Totals, error) {
	description, err := apperr.RequiredText(field+".description", line.Description)
	if err != nil {
		return line, money.Totals{}, err
	}
	quantity, err := money.ParseQuantity(line.Quantity)
	if err != nil {
		return line, money.Totals{}, fmt.Errorf("stored quantity %q: %w", line.Quantity, err)
	}
	totals, err := money.Line(quantity, line.UnitPriceMinor, taxRateBps)
	if errors.Is(err, money.ErrTooLarge) {
		return line, totals, invalid(field, "the line total is too large")
	}
	if err != nil {
		return line, totals, err
	}
	if totals.Net == 0 {
		return line, totals, invalid(field, "the line total must be at least one fils")
	}
	line.Description = description
	line.TaxRateBps = int32(taxRateBps) //nolint:gosec // the API contract allows at most 10,000
	line.NetMinor, line.TaxMinor, line.GrossMinor = totals.Net, totals.Tax, totals.Gross
	return line, totals, nil
}

// replaceLines prices everything again. A list the client did not send keeps its offers.
func replaceLines(ctx context.Context, tx pgx.Tx, organizationID, requisitionID, id uuid.UUID, change openapi.QuotationPatch) (money.Totals, error) {
	queries := store.New(tx)
	current, err := queries.LinesOf(ctx, store.LinesOfParams{OrganizationID: organizationID, QuotationIds: []uuid.UUID{id}})
	if err != nil {
		return money.Totals{}, fmt.Errorf("load quotation lines: %w", err)
	}
	goods, charges := offersOf(current)
	if change.Lines != nil {
		goods = *change.Lines
	}
	if change.Charges != nil {
		charges = *change.Charges
	}
	requested, err := requestedLines(ctx, tx, organizationID, requisitionID)
	if err != nil {
		return money.Totals{}, err
	}
	lines, totals, err := calculate(requested, goods, charges)
	if err != nil {
		return money.Totals{}, err
	}
	err = queries.DeleteLines(ctx, store.DeleteLinesParams{OrganizationID: organizationID, QuotationID: id})
	if err != nil {
		return money.Totals{}, fmt.Errorf("remove quotation lines: %w", err)
	}
	return totals, insertLines(ctx, tx, organizationID, id, lines)
}

func offersOf(lines []store.LinesOfRow) (goods []openapi.QuotationLineInput, charges []openapi.QuotationChargeInput) {
	for _, line := range lines {
		if line.RequisitionLineID == nil {
			charges = append(charges, openapi.QuotationChargeInput{
				Description: line.Description, UnitPriceMinor: line.UnitPriceMinor, TaxRateBps: int(line.TaxRateBps),
			})
			continue
		}
		goods = append(goods, openapi.QuotationLineInput{
			RequisitionLineId: *line.RequisitionLineID, Description: &line.Description,
			UnitPriceMinor: line.UnitPriceMinor, TaxRateBps: int(line.TaxRateBps),
		})
	}
	return goods, charges
}

func requestedLines(ctx context.Context, tx pgx.Tx, organizationID, requisitionID uuid.UUID) ([]store.RequisitionLinesRow, error) {
	lines, err := store.New(tx).RequisitionLines(ctx, store.RequisitionLinesParams{OrganizationID: organizationID, RequisitionID: requisitionID})
	if err != nil {
		return nil, fmt.Errorf("load requested lines: %w", err)
	}
	return lines, nil
}

func insertLines(ctx context.Context, tx pgx.Tx, organizationID, quotationID uuid.UUID, lines []store.InsertLineParams) error {
	queries := store.New(tx)
	for _, line := range lines {
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("create line ID: %w", err)
		}
		line.ID, line.OrganizationID, line.QuotationID = id, organizationID, quotationID
		if err := queries.InsertLine(ctx, line); err != nil {
			return fmt.Errorf("add line %d: %w", line.Position, err)
		}
	}
	return nil
}

func invalid(field, message string) error {
	return apperr.Invalid(apperr.Field{Field: field, Message: message})
}
