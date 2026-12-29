package quotation

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/quotation/store"
)

func load(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, assignedTo *uuid.UUID) (openapi.Quotation, error) {
	views, err := loadAll(ctx, tx, store.ListQuotationsParams{OrganizationID: organizationID, ID: &id, AssignedTo: assignedTo, RowLimit: 1})
	if err != nil {
		return openapi.Quotation{}, err
	}
	if len(views) == 0 {
		return openapi.Quotation{}, apperr.NotFound()
	}
	return views[0], nil
}

// loadAll returns quotations, newest first, with their lines and current selection.
func loadAll(ctx context.Context, tx pgx.Tx, filter store.ListQuotationsParams) ([]openapi.Quotation, error) {
	queries := store.New(tx)
	rows, err := queries.ListQuotations(ctx, filter)
	if err != nil {
		return nil, fmt.Errorf("list quotations: %w", err)
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	lines, err := queries.LinesOf(ctx, store.LinesOfParams{OrganizationID: filter.OrganizationID, QuotationIds: ids})
	if err != nil {
		return nil, fmt.Errorf("load quotation lines: %w", err)
	}
	selections, err := queries.CurrentSelections(ctx, store.CurrentSelectionsParams{OrganizationID: filter.OrganizationID, QuotationIds: ids})
	if err != nil {
		return nil, fmt.Errorf("load selections: %w", err)
	}
	linesOf := make(map[uuid.UUID][]openapi.PriceLine, len(rows))
	for _, line := range lines {
		linesOf[line.QuotationID] = append(linesOf[line.QuotationID], toLine(line))
	}
	selectionOf := make(map[uuid.UUID]openapi.QuotationSelection, len(selections))
	for _, selection := range selections {
		selectionOf[selection.QuotationID] = openapi.QuotationSelection{
			Reason: selection.Reason, SelectedAt: selection.CreatedAt,
			SelectedBy: openapi.UserRef{Id: selection.SelectedBy, DisplayName: selection.SelectedByName},
		}
	}
	views := make([]openapi.Quotation, len(rows))
	for i, row := range rows {
		views[i] = toQuotation(row, linesOf[row.ID])
		if selection, ok := selectionOf[row.ID]; ok && row.State == stateSelected {
			views[i].Selection = &selection
		}
	}
	return views, nil
}

func toQuotation(q store.ListQuotationsRow, lines []openapi.PriceLine) openapi.Quotation {
	if lines == nil {
		lines = []openapi.PriceLine{}
	}
	return openapi.Quotation{
		Id: q.ID, RequisitionId: q.RequisitionID, Supplier: openapi.SupplierRef{Id: q.SupplierID, Name: q.SupplierName},
		Reference: q.Reference, State: openapi.QuotationState(q.State), ValidUntil: toDate(q.ValidUntil),
		DeliveryDate: toDate(q.DeliveryDate), Terms: q.Terms, Currency: openapi.AED,
		NetMinor: q.NetMinor, TaxMinor: q.TaxMinor, GrossMinor: q.GrossMinor,
		CreatedBy: openapi.UserRef{Id: q.CreatedBy, DisplayName: q.CreatedByName},
		Version:   int(q.Version), CreatedAt: q.CreatedAt, RecordedAt: q.RecordedAt, Lines: lines,
	}
}

func toLine(l store.LinesOfRow) openapi.PriceLine {
	return openapi.PriceLine{
		Id: l.ID, Position: int(l.Position), Kind: openapi.PriceLineKind(l.Kind), RequisitionLineId: l.RequisitionLineID,
		Description: l.Description, Unit: l.Unit, Quantity: l.Quantity, UnitPriceMinor: l.UnitPriceMinor,
		TaxRateBps: int(l.TaxRateBps), NetMinor: l.NetMinor, TaxMinor: l.TaxMinor, GrossMinor: l.GrossMinor,
	}
}

func toDate(date *time.Time) *openapi_types.Date {
	if date == nil {
		return nil
	}
	return &openapi_types.Date{Time: *date}
}
