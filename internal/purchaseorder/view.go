package purchaseorder

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/purchaseorder/store"
)

func (s *Service) load(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, assignedTo *uuid.UUID) (openapi.PurchaseOrder, error) {
	queries := store.New(tx)
	rows, err := queries.ListOrders(ctx, store.ListOrdersParams{OrganizationID: organizationID, ID: &id, AssignedTo: assignedTo, RowLimit: 1})
	if err != nil {
		return openapi.PurchaseOrder{}, fmt.Errorf("load purchase order: %w", err)
	}
	if len(rows) == 0 {
		return openapi.PurchaseOrder{}, apperr.NotFound()
	}
	lines, err := queries.LinesOf(ctx, store.LinesOfParams{OrganizationID: organizationID, PurchaseOrderID: id})
	if err != nil {
		return openapi.PurchaseOrder{}, fmt.Errorf("load order lines: %w", err)
	}
	history, err := s.approvals.History(ctx, tx, organizationID, openapi.SubjectTypePURCHASEORDER, id)
	if err != nil {
		return openapi.PurchaseOrder{}, err
	}
	return toOrder(rows[0], lines, history)
}

func toSummary(o store.ListOrdersRow) openapi.PurchaseOrderSummary {
	return openapi.PurchaseOrderSummary{
		Id: o.ID, Number: o.Number, State: openapi.PurchaseOrderState(o.State), RequisitionId: o.RequisitionID,
		RequisitionNumber: requisitionNumber(o), ProjectId: o.ProjectID,
		Supplier:     openapi.SupplierRef{Id: o.SupplierID, Name: o.SupplierName},
		DeliveryDate: toDate(o.DeliveryDate), Currency: openapi.AED, GrossMinor: o.GrossMinor,
		Version: int(o.Version), CreatedAt: o.CreatedAt, IssuedAt: o.IssuedAt,
	}
}

func toOrder(o store.ListOrdersRow, rows []store.LinesOfRow, history []openapi.ApprovalTask) (openapi.PurchaseOrder, error) {
	lines := make([]openapi.PurchaseOrderLine, len(rows))
	for i, l := range rows {
		lines[i] = openapi.PurchaseOrderLine{
			Id: l.ID, Position: int(l.Position), Kind: openapi.PriceLineKind(l.Kind), RequisitionLineId: l.RequisitionLineID,
			Description: l.Description, Unit: l.Unit, Quantity: l.Quantity, UnitPriceMinor: l.UnitPriceMinor,
			TaxRateBps: int(l.TaxRateBps), NetMinor: l.NetMinor, TaxMinor: l.TaxMinor, GrossMinor: l.GrossMinor,
			AcceptedQuantity: l.AcceptedQty, ShortClosedQuantity: l.ShortClosedQty, InvoicedQuantity: l.InvoicedQty,
		}
	}
	order := openapi.PurchaseOrder{
		Id: o.ID, Number: o.Number, State: openapi.PurchaseOrderState(o.State), RequisitionId: o.RequisitionID,
		RequisitionNumber: requisitionNumber(o), ProjectId: o.ProjectID, QuotationId: o.QuotationID,
		Supplier:     openapi.SupplierRef{Id: o.SupplierID, Name: o.SupplierName},
		DeliveryDate: toDate(o.DeliveryDate), DeliveryAddress: o.DeliveryAddress, Notes: o.Notes, Currency: openapi.AED,
		NetMinor: o.NetMinor, TaxMinor: o.TaxMinor, GrossMinor: o.GrossMinor,
		CreatedBy: openapi.UserRef{Id: o.CreatedBy, DisplayName: o.CreatedByName},
		Version:   int(o.Version), CreatedAt: o.CreatedAt, IssuedAt: o.IssuedAt, Lines: lines, Approvals: history,
	}
	if o.IssuedBy == nil || o.IssuedByName == nil {
		return order, nil
	}
	order.IssuedBy = &openapi.UserRef{Id: *o.IssuedBy, DisplayName: *o.IssuedByName}
	var printed openapi.PrintedDetails
	if err := json.Unmarshal(o.IssuedDetails, &printed); err != nil {
		return openapi.PurchaseOrder{}, fmt.Errorf("read printed details of order %s: %w", o.ID, err)
	}
	order.IssuedDetails = &printed
	return order, nil
}

// requisitionNumber is always set: only submitted requisitions can be ordered.
func requisitionNumber(o store.ListOrdersRow) string {
	if o.RequisitionNumber == nil {
		return ""
	}
	return *o.RequisitionNumber
}
