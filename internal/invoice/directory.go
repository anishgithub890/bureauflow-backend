package invoice

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/invoice/store"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/purchaseorder"
)

// Directory answers and records what other modules need about invoices. It implements
// purchaseorder.SettlementChecker and receiving.MatchInvalidator.
type Directory struct{}

// HasUnsettledInvoice tells whether an order has an invoice that is neither paid nor
// withdrawn. The answer holds while the caller keeps the order locked.
func (Directory) HasUnsettledInvoice(ctx context.Context, tx pgx.Tx, organizationID, orderID uuid.UUID) (bool, error) {
	exists, err := store.New(tx).UnsettledExists(ctx, store.UnsettledExistsParams{OrganizationID: organizationID, PurchaseOrderID: orderID})
	if err != nil {
		return false, fmt.Errorf("look for unsettled invoices: %w", err)
	}
	return exists, nil
}

// ReceiptsChanged marks the matches of an order as out of date.
func (Directory) ReceiptsChanged(ctx context.Context, tx pgx.Tx, organizationID, orderID uuid.UUID) error {
	return outdateMatches(ctx, tx, organizationID, orderID)
}

func outdateMatches(ctx context.Context, tx pgx.Tx, organizationID, orderID uuid.UUID) error {
	err := store.New(tx).OutdateMatches(ctx, store.OutdateMatchesParams{OrganizationID: organizationID, PurchaseOrderID: orderID})
	if err != nil {
		return fmt.Errorf("mark matches as out of date: %w", err)
	}
	return nil
}

// Payable is an authorized invoice, locked together with its order.
type Payable struct {
	Order                 purchaseorder.Order
	ID, AuthorizedBy      uuid.UUID
	GrossMinor, PaidMinor int64
}

// RequireVisible returns not found unless the invoice exists. A non-nil assignedTo limits
// it to that member's projects.
func (Directory) RequireVisible(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, assignedTo *uuid.UUID) error {
	rows, err := store.New(tx).ListInvoices(ctx, store.ListInvoicesParams{OrganizationID: organizationID, ID: &id, AssignedTo: assignedTo, RowLimit: 1})
	if err != nil {
		return fmt.Errorf("check invoice: %w", err)
	}
	if len(rows) == 0 {
		return apperr.NotFound()
	}
	return nil
}

// LockPayable locks an invoice and its order until the transaction ends.
func (Directory) LockPayable(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (Payable, error) {
	order, row, err := lock(ctx, tx, organizationID, id)
	if err != nil {
		return Payable{}, err
	}
	switch row.State {
	case stateAuthorized, statePartiallyPaid, statePaid:
	default:
		return Payable{}, apperr.Conflict("invalid_state", "Only an authorized invoice can be paid.")
	}
	if row.AuthorizedBy == nil {
		return Payable{}, fmt.Errorf("authorized invoice %s names nobody who authorized it", id)
	}
	return Payable{Order: order, ID: id, AuthorizedBy: *row.AuthorizedBy, GrossMinor: row.GrossMinor, PaidMinor: row.PaidMinor}, nil
}

// SetPaid stores the new paid total and the state that follows from it.
func (Directory) SetPaid(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, payable Payable, paidMinor int64) error {
	state := statePartiallyPaid
	switch paidMinor {
	case 0:
		state = stateAuthorized
	case payable.GrossMinor:
		state = statePaid
	}
	err := store.New(tx).SetPaid(ctx, store.SetPaidParams{State: state, PaidMinor: paidMinor, OrganizationID: organizationID, ID: payable.ID})
	if err != nil {
		return fmt.Errorf("set invoice to %s: %w", state, err)
	}
	return nil
}
