package receiving

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/receiving/store"
)

func load(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, assignedTo *uuid.UUID) (openapi.Receipt, error) {
	views, err := loadAll(ctx, tx, store.ListReceiptsParams{OrganizationID: organizationID, ID: &id, AssignedTo: assignedTo, RowLimit: 1})
	if err != nil {
		return openapi.Receipt{}, err
	}
	if len(views) == 0 {
		return openapi.Receipt{}, apperr.NotFound()
	}
	return views[0], nil
}

// loadAll returns receipts, newest first, with their lines.
func loadAll(ctx context.Context, tx pgx.Tx, filter store.ListReceiptsParams) ([]openapi.Receipt, error) {
	queries := store.New(tx)
	rows, err := queries.ListReceipts(ctx, filter)
	if err != nil {
		return nil, fmt.Errorf("list receipts: %w", err)
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	lines, err := queries.LinesOf(ctx, store.LinesOfParams{OrganizationID: filter.OrganizationID, ReceiptIds: ids})
	if err != nil {
		return nil, fmt.Errorf("load receipt lines: %w", err)
	}
	linesOf := make(map[uuid.UUID][]openapi.ReceiptLine, len(rows))
	for _, l := range lines {
		linesOf[l.GoodsReceiptID] = append(linesOf[l.GoodsReceiptID], openapi.ReceiptLine{
			Id: l.ID, PurchaseOrderLineId: l.PurchaseOrderLineID, Position: int(l.Position), Description: l.Description, Unit: l.Unit,
			AcceptedQuantity: l.AcceptedQty, RejectedQuantity: l.RejectedQty, RejectionReason: l.RejectionReason,
		})
	}
	views := make([]openapi.Receipt, len(rows))
	for i, row := range rows {
		views[i] = toReceipt(row, linesOf[row.ID])
	}
	return views, nil
}

func toReceipt(r store.ListReceiptsRow, lines []openapi.ReceiptLine) openapi.Receipt {
	view := openapi.Receipt{
		Id: r.ID, Number: r.Number, PurchaseOrderId: r.PurchaseOrderID, State: openapi.ReceiptState(r.State),
		ReceivedOn: openapi_types.Date{Time: r.ReceivedOn}, DeliveryNote: r.DeliveryNote, Remarks: r.Remarks,
		ReceivedBy: openapi.UserRef{Id: r.ReceivedBy, DisplayName: r.ReceivedByName},
		Version:    int(r.Version), CreatedAt: r.CreatedAt, PostedAt: r.PostedAt, Lines: lines,
	}
	if r.ReversedBy != nil && r.ReversedByName != nil && r.ReversedAt != nil && r.ReversalReason != nil {
		view.Reversal = &openapi.Reversal{
			Reason: *r.ReversalReason, ReversedAt: *r.ReversedAt,
			ReversedBy: openapi.UserRef{Id: *r.ReversedBy, DisplayName: *r.ReversedByName},
		}
	}
	return view
}
