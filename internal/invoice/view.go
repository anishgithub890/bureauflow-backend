package invoice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"bureauflow/internal/invoice/store"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
)

func load(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, assignedTo *uuid.UUID) (openapi.Invoice, error) {
	rows, err := store.New(tx).ListInvoices(ctx, store.ListInvoicesParams{OrganizationID: organizationID, ID: &id, AssignedTo: assignedTo, RowLimit: 1})
	if err != nil {
		return openapi.Invoice{}, fmt.Errorf("load invoice: %w", err)
	}
	if len(rows) == 0 {
		return openapi.Invoice{}, apperr.NotFound()
	}
	lines, err := linesOf(ctx, tx, organizationID, id)
	if err != nil {
		return openapi.Invoice{}, err
	}
	latest, err := latestMatch(ctx, tx, organizationID, id)
	if err != nil {
		return openapi.Invoice{}, err
	}
	view := toInvoice(rows[0], lines)
	view.Match = latest
	return view, nil
}

func latestMatch(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (*openapi.InvoiceMatch, error) {
	row, err := store.New(tx).LatestMatch(ctx, store.LatestMatchParams{OrganizationID: organizationID, InvoiceID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // not matched yet
	}
	if err != nil {
		return nil, fmt.Errorf("load match: %w", err)
	}
	match := openapi.InvoiceMatch{
		Result: openapi.InvoiceMatchResult(row.Result), RunAt: row.CreatedAt,
		RunBy: openapi.UserRef{Id: row.RunBy, DisplayName: row.RunByName},
	}
	if err := json.Unmarshal(row.Mismatches, &match.Mismatches); err != nil {
		return nil, fmt.Errorf("read mismatches of invoice %s: %w", id, err)
	}
	return &match, nil
}

func toSummary(i store.ListInvoicesRow) openapi.InvoiceSummary {
	return openapi.InvoiceSummary{
		Id: i.ID, PurchaseOrderId: i.PurchaseOrderID, PurchaseOrderNumber: orderNumber(i), ProjectId: i.ProjectID,
		Supplier: openapi.SupplierRef{Id: i.SupplierID, Name: i.SupplierName}, SupplierNumber: i.SupplierNumber,
		InvoiceDate: openapi_types.Date{Time: i.InvoiceDate}, DueDate: toDate(i.DueDate), State: openapi.InvoiceState(i.State),
		Currency: openapi.AED, GrossMinor: i.GrossMinor, PaidMinor: i.PaidMinor, PossibleDuplicate: i.PossibleDuplicate,
		EnteredBy: openapi.UserRef{Id: i.EnteredBy, DisplayName: i.EnteredByName}, Version: int(i.Version), CreatedAt: i.CreatedAt,
	}
}

func toInvoice(i store.ListInvoicesRow, rows []store.LinesOfRow) openapi.Invoice {
	lines := make([]openapi.InvoiceLine, len(rows))
	for n, l := range rows {
		lines[n] = openapi.InvoiceLine{
			Id: l.ID, PurchaseOrderLineId: l.PurchaseOrderLineID, Position: int(l.Position), Description: l.Description,
			Quantity: l.Quantity, Unit: l.Unit, UnitPriceMinor: l.UnitPriceMinor, TaxRateBps: int(l.TaxRateBps),
			NetMinor: l.NetMinor, TaxMinor: l.TaxMinor, GrossMinor: l.GrossMinor,
			OrderedQuantity: l.OrderedQty, AcceptedQuantity: l.AcceptedQty, InvoicedQuantity: l.InvoicedQty,
		}
	}
	s := toSummary(i)
	view := openapi.Invoice{
		Id: s.Id, PurchaseOrderId: s.PurchaseOrderId, PurchaseOrderNumber: s.PurchaseOrderNumber, ProjectId: s.ProjectId,
		Supplier: s.Supplier, SupplierNumber: s.SupplierNumber, InvoiceDate: s.InvoiceDate, DueDate: s.DueDate, State: s.State,
		Currency: s.Currency, GrossMinor: s.GrossMinor, PaidMinor: s.PaidMinor, PossibleDuplicate: s.PossibleDuplicate,
		EnteredBy: s.EnteredBy, Version: s.Version, CreatedAt: s.CreatedAt,
		NetMinor: i.NetMinor, TaxMinor: i.TaxMinor, StatedNetMinor: i.StatedNetMinor, StatedTaxMinor: i.StatedTaxMinor,
		StatedGrossMinor: i.StatedGrossMinor, AuthorizedAt: i.AuthorizedAt, Lines: lines,
	}
	if i.AuthorizedBy != nil && i.AuthorizedByName != nil {
		view.AuthorizedBy = &openapi.UserRef{Id: *i.AuthorizedBy, DisplayName: *i.AuthorizedByName}
	}
	if i.ReversedBy != nil && i.ReversedByName != nil && i.ReversedAt != nil && i.ReversalReason != nil {
		view.Reversal = &openapi.Reversal{
			Reason: *i.ReversalReason, ReversedAt: *i.ReversedAt,
			ReversedBy: openapi.UserRef{Id: *i.ReversedBy, DisplayName: *i.ReversedByName},
		}
	}
	return view
}

// orderNumber is always set: only issued orders have invoices.
func orderNumber(i store.ListInvoicesRow) string {
	if i.PurchaseOrderNumber == nil {
		return ""
	}
	return *i.PurchaseOrderNumber
}

func toDate(date *time.Time) *openapi_types.Date {
	if date == nil {
		return nil
	}
	return &openapi_types.Date{Time: *date}
}
