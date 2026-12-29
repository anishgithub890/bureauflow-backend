package requisition

import (
	"errors"
	"fmt"

	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/money"
	"bureauflow/internal/requisition/store"
)

// calculate checks the lines and works out every amount. Totals sent by a client are
// never used. The result has no IDs yet.
func calculate(inputs []openapi.RequisitionLineInput) ([]store.InsertLineParams, money.Totals, error) {
	lines := make([]store.InsertLineParams, len(inputs))
	var total money.Totals
	for i, input := range inputs {
		line, totals, err := calculateLine(fmt.Sprintf("lines.%d", i), input)
		if err != nil {
			return nil, money.Totals{}, err
		}
		if total, err = total.Add(totals); err != nil {
			return nil, money.Totals{}, invalid("lines", "the total is too large")
		}
		line.Position = int16(i + 1) //nolint:gosec // the API contract allows 200 lines
		lines[i] = line
	}
	return lines, total, nil
}

func calculateLine(field string, input openapi.RequisitionLineInput) (line store.InsertLineParams, totals money.Totals, err error) {
	description, err := apperr.RequiredText(field+".description", input.Description)
	if err != nil {
		return line, totals, err
	}
	unit, err := apperr.RequiredText(field+".unit", input.Unit)
	if err != nil {
		return line, totals, err
	}
	quantity, err := money.ParseQuantity(input.Quantity)
	if err != nil {
		return line, totals, invalid(field+".quantity", "must be a positive number with at most three decimals")
	}
	totals, err = money.Line(quantity, input.UnitPriceMinor, input.TaxRateBps)
	if errors.Is(err, money.ErrTooLarge) {
		return line, totals, invalid(field, "the line total is too large")
	}
	if err != nil {
		return line, totals, err
	}
	if totals.Net == 0 {
		return line, totals, invalid(field, "the line total must be at least one fils")
	}
	return store.InsertLineParams{
		Description: description, Unit: unit, Quantity: input.Quantity, UnitPriceMinor: input.UnitPriceMinor,
		TaxRateBps: int32(input.TaxRateBps), //nolint:gosec // the API contract allows at most 10,000
		NetMinor:   totals.Net, TaxMinor: totals.Tax, GrossMinor: totals.Gross,
	}, totals, nil
}

func invalid(field, message string) error {
	return apperr.Invalid(apperr.Field{Field: field, Message: message})
}
