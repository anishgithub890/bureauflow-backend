package receiving

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/platform/money"
	"bureauflow/internal/receiving/store"
)

// Allocation is received goods that one invoice pays for.
type Allocation struct {
	OrderLineID, ReceiptLineID uuid.UUID
	Quantity                   money.Quantity
}

// Directory lets invoices use received goods. The caller holds the lock of the order.
type Directory struct{}

// Allocate takes the wanted quantities, by order line, from the oldest receipts first. It
// fails if the receipts do not hold enough free goods.
func (Directory) Allocate(ctx context.Context, tx pgx.Tx, organizationID, orderID uuid.UUID, wanted map[uuid.UUID]money.Quantity) ([]Allocation, error) {
	queries := store.New(tx)
	rows, err := queries.LockFreeGoods(ctx, store.LockFreeGoodsParams{OrganizationID: organizationID, PurchaseOrderID: orderID})
	if err != nil {
		return nil, fmt.Errorf("lock received goods: %w", err)
	}
	taken := make(map[uuid.UUID]money.Quantity, len(wanted))
	var allocations []Allocation
	for _, row := range rows {
		free, err := money.ParseQuantity(row.FreeQty)
		if err != nil {
			return nil, fmt.Errorf("stored quantity %q: %w", row.FreeQty, err)
		}
		quantity := min(free, wanted[row.PurchaseOrderLineID]-taken[row.PurchaseOrderLineID])
		if quantity <= 0 {
			continue
		}
		taken[row.PurchaseOrderLineID] += quantity
		if err := changeAllocated(ctx, queries, organizationID, row.ID, quantity.String()); err != nil {
			return nil, err
		}
		allocations = append(allocations, Allocation{OrderLineID: row.PurchaseOrderLineID, ReceiptLineID: row.ID, Quantity: quantity})
	}
	for lineID, quantity := range wanted {
		if taken[lineID] != quantity {
			return nil, fmt.Errorf("receipts of order line %s hold %s, wanted %s", lineID, taken[lineID], quantity)
		}
	}
	return allocations, nil
}

// Release makes allocated goods free again.
func (Directory) Release(ctx context.Context, tx pgx.Tx, organizationID, receiptLineID uuid.UUID, quantity string) error {
	return changeAllocated(ctx, store.New(tx), organizationID, receiptLineID, "-"+quantity)
}

func changeAllocated(ctx context.Context, queries *store.Queries, organizationID, receiptLineID uuid.UUID, change string) error {
	err := queries.ChangeAllocated(ctx, store.ChangeAllocatedParams{Change: change, OrganizationID: organizationID, ID: receiptLineID})
	if err != nil {
		return fmt.Errorf("allocate received goods: %w", err)
	}
	return nil
}

// RequireVisible returns not found unless the receipt exists. A non-nil assignedTo limits it
// to that member's projects.
func (Directory) RequireVisible(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, assignedTo *uuid.UUID) error {
	_, err := load(ctx, tx, organizationID, id, assignedTo)
	return err
}
