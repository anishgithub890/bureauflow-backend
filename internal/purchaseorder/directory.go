package purchaseorder

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/money"
	"bureauflow/internal/purchaseorder/store"
)

// Directory lets receipts, invoices and payments work on orders.
type Directory struct{}

// RequireVisible returns not found unless the order exists. A non-nil assignedTo limits it
// to that member's projects.
func (Directory) RequireVisible(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, assignedTo *uuid.UUID) error {
	visible, err := store.New(tx).OrderVisible(ctx, store.OrderVisibleParams{OrganizationID: organizationID, ID: id, AssignedTo: assignedTo})
	if err != nil {
		return fmt.Errorf("check purchase order: %w", err)
	}
	if !visible {
		return apperr.NotFound()
	}
	return nil
}

// Lock locks an order and its lines until the transaction ends. Everything that changes a
// receipt, an invoice or a payment holds this lock. assignedTo works as in RequireVisible.
func (Directory) Lock(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, assignedTo *uuid.UUID) (Order, error) {
	queries := store.New(tx)
	row, err := queries.LockOrder(ctx, store.LockOrderParams{OrganizationID: organizationID, ID: id, AssignedTo: assignedTo})
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, apperr.NotFound()
	}
	if err != nil {
		return Order{}, fmt.Errorf("lock purchase order: %w", err)
	}
	rows, err := queries.LockLines(ctx, store.LockLinesParams{OrganizationID: organizationID, PurchaseOrderID: id})
	if err != nil {
		return Order{}, fmt.Errorf("lock order lines: %w", err)
	}
	lines := make([]Line, len(rows))
	for i, l := range rows {
		if lines[i], err = toLine(l); err != nil {
			return Order{}, err
		}
	}
	slices.SortFunc(lines, func(a, b Line) int { return cmp.Compare(a.Position, b.Position) })
	return Order{ID: row.ID, SupplierID: row.SupplierID, BudgetID: row.BudgetID, State: row.State, Lines: lines}, nil
}

func toLine(l store.LockLinesRow) (Line, error) {
	line := Line{
		ID: l.ID, Position: int(l.Position), Description: l.Description, Unit: l.Unit,
		UnitPriceMinor: l.UnitPriceMinor, TaxRateBps: int(l.TaxRateBps), CommittedMinor: l.CommittedMinor,
	}
	for _, field := range []struct {
		target *money.Quantity
		text   string
	}{{&line.Ordered, l.Quantity}, {&line.Accepted, l.AcceptedQty}, {&line.ShortClosed, l.ShortClosedQty}, {&line.Invoiced, l.InvoicedQty}} {
		quantity, err := money.ParseQuantityOrZero(field.text)
		if err != nil {
			return Line{}, fmt.Errorf("stored quantity %q: %w", field.text, err)
		}
		*field.target = quantity
	}
	return line, nil
}

// Save stores what changed between the locked order and its new version.
func (Directory) Save(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, before, after Order) error {
	queries := store.New(tx)
	for i, line := range after.Lines {
		if line == before.Lines[i] {
			continue
		}
		err := queries.SaveLine(ctx, store.SaveLineParams{
			AcceptedQty: line.Accepted.String(), ShortClosedQty: line.ShortClosed.String(), InvoicedQty: line.Invoiced.String(),
			CommittedMinor: line.CommittedMinor, OrganizationID: organizationID, ID: line.ID,
		})
		if err != nil {
			return fmt.Errorf("save order line %d: %w", line.Position, err)
		}
	}
	if after.State == before.State {
		return nil
	}
	return setState(ctx, tx, organizationID, after.ID, after.State)
}

// ReopenIfClosed makes a closed order open again after one of its payments was reversed.
func (Directory) ReopenIfClosed(ctx context.Context, tx pgx.Tx, scope database.Scope, order Order) error {
	if order.State != stateClosed {
		return nil
	}
	if err := setState(ctx, tx, scope.OrganizationID, order.ID, stateReceived); err != nil {
		return err
	}
	return recordAndPublish(ctx, tx, scope, "purchase_order.reopen", "po.reopened", order.ID, map[string]any{"state": stateReceived})
}
