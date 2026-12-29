// Package invoice checks what suppliers bill against what was ordered and received, and
// turns authorized invoices into spending.
package invoice

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/budget"
	"bureauflow/internal/invoice/store"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/idempotency"
	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/platform/patch"
	"bureauflow/internal/purchaseorder"
	"bureauflow/internal/receiving"
)

const (
	stateDraft         = "DRAFT"
	stateMatchPending  = "MATCH_PENDING"
	stateMatched       = "MATCHED"
	stateException     = "EXCEPTION"
	stateAuthorized    = "AUTHORIZED"
	statePartiallyPaid = "PARTIALLY_PAID"
	statePaid          = "PAID"
	stateVoided        = "VOIDED"
	stateReversed      = "REVERSED"

	numberConstraint = "invoices_number_key"
)

// Service implements the use cases of this module.
type Service struct {
	guard  *authorization.Guard
	orders purchaseorder.Directory
	goods  receiving.Directory
	ledger budget.Ledger
}

// NewService returns a Service.
func NewService(guard *authorization.Guard) *Service { return &Service{guard: guard} }

// Filter narrows a list. Nil fields match everything.
type Filter struct {
	State                          *openapi.InvoiceState
	SupplierID, OrderID, ProjectID *uuid.UUID
	Search                         *string // part of the number, order number or supplier name
}

// List returns one page of the invoices the caller may see.
func (s *Service) List(ctx context.Context, scope database.Scope, filter Filter, page pagination.Page) (list []openapi.InvoiceSummary, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.InvoiceRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		rows, err := store.New(tx).ListInvoices(ctx, store.ListInvoicesParams{
			OrganizationID: scope.OrganizationID, AssignedTo: actor.AssignedTo(authorization.InvoiceRead),
			State: (*string)(filter.State), SupplierID: filter.SupplierID, PurchaseOrderID: filter.OrderID, ProjectID: filter.ProjectID,
			Search: filter.Search, BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list invoices: %w", err)
		}
		rows, next, err = pagination.Cut(page, rows, func(r store.ListInvoicesRow) (time.Time, uuid.UUID) { return r.CreatedAt, r.ID })
		list = make([]openapi.InvoiceSummary, len(rows))
		for i, row := range rows {
			list[i] = toSummary(row)
		}
		return err
	})
	return list, next, err
}

// Get returns one invoice with its lines and latest match.
func (s *Service) Get(ctx context.Context, scope database.Scope, id uuid.UUID) (view openapi.Invoice, err error) {
	err = s.guard.Do(ctx, scope, authorization.InvoiceRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		view, err = load(ctx, tx, scope.OrganizationID, id, actor.AssignedTo(authorization.InvoiceRead))
		return err
	})
	return view, err
}

// Create enters a supplier's invoice. It may still disagree with the order; matching
// finds out.
func (s *Service) Create(ctx context.Context, scope database.Scope, key string, input openapi.InvoiceInput) (view openapi.Invoice, err error) {
	number, err := apperr.RequiredText("supplier_number", input.SupplierNumber)
	if err != nil {
		return view, err
	}
	request := idempotency.Request{Scope: scope, Operation: "invoice.create", Key: key, Content: input}
	err = s.guard.Do(ctx, scope, authorization.InvoiceEnter, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		view, err = idempotency.Do(ctx, tx, request, func() (openapi.Invoice, error) {
			id, err := s.create(ctx, tx, scope, number, input)
			if err != nil {
				return openapi.Invoice{}, err
			}
			return load(ctx, tx, scope.OrganizationID, id, nil)
		})
		return err
	})
	return view, err
}

func (s *Service) create(ctx context.Context, tx pgx.Tx, scope database.Scope, number string, input openapi.InvoiceInput) (uuid.UUID, error) {
	order, err := s.orders.Lock(ctx, tx, scope.OrganizationID, input.PurchaseOrderId, nil)
	var missing *apperr.Error
	if errors.As(err, &missing) && missing.Status == http.StatusNotFound {
		return uuid.Nil, invalid("purchase_order_id", "is not a purchase order")
	}
	if err != nil {
		return uuid.Nil, err
	}
	if err := order.RequireOpen(); err != nil {
		return uuid.Nil, err
	}
	var dueDate *time.Time
	if input.DueDate != nil {
		dueDate = &input.DueDate.Time
	}
	if err := requireDueAfter(input.InvoiceDate.Time, dueDate); err != nil {
		return uuid.Nil, err
	}
	lines, totals, err := calculate(order, input.Lines)
	if err != nil {
		return uuid.Nil, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("create invoice ID: %w", err)
	}
	err = store.New(tx).InsertInvoice(ctx, store.InsertInvoiceParams{
		ID: id, OrganizationID: scope.OrganizationID, PurchaseOrderID: order.ID, SupplierID: order.SupplierID,
		SupplierNumber: number, InvoiceDate: input.InvoiceDate.Time, DueDate: dueDate,
		StatedNetMinor: input.StatedNetMinor, StatedTaxMinor: input.StatedTaxMinor, StatedGrossMinor: input.StatedGrossMinor,
		NetMinor: totals.Net, TaxMinor: totals.Tax, GrossMinor: totals.Gross, EnteredBy: scope.UserID,
	})
	if err != nil {
		return uuid.Nil, translate(err)
	}
	if err := insertLines(ctx, tx, scope.OrganizationID, order.ID, id, lines); err != nil {
		return uuid.Nil, err
	}
	return id, record(ctx, tx, scope, "invoice.create", id, map[string]any{
		"purchase_order_id": order.ID, "supplier_number": number, "gross_minor": totals.Gross,
	})
}

// Update corrects an invoice before it is authorized. Only the person who entered it may
// do so, which keeps it clear who must not authorize it.
func (s *Service) Update(ctx context.Context, scope database.Scope, id uuid.UUID, change openapi.InvoicePatch) (view openapi.Invoice, err error) {
	err = s.guard.Do(ctx, scope, authorization.InvoiceEnter, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		order, current, err := lock(ctx, tx, scope.OrganizationID, id)
		if err != nil {
			return err
		}
		if current.EnteredBy != scope.UserID {
			return apperr.Forbidden("Only the person who entered an invoice may correct it.")
		}
		if err := requireBeforeAuthorization(current); err != nil {
			return err
		}
		if int(current.Version) != change.Version {
			return apperr.Conflict("stale_version", "This invoice has changed since you loaded it. Reload it and try again.")
		}
		merged, err := merge(scope.OrganizationID, current, change)
		if err != nil {
			return err
		}
		var lines []store.InsertLineParams
		if change.Lines != nil {
			calculated, totals, err := calculate(order, *change.Lines)
			if err != nil {
				return err
			}
			lines = calculated
			merged.NetMinor, merged.TaxMinor, merged.GrossMinor = totals.Net, totals.Tax, totals.Gross
		}
		queries := store.New(tx)
		if err := queries.UpdateInvoice(ctx, merged); err != nil {
			return translate(err)
		}
		if change.Lines != nil {
			err := queries.DeleteLines(ctx, store.DeleteLinesParams{OrganizationID: scope.OrganizationID, InvoiceID: id})
			if err != nil {
				return fmt.Errorf("remove invoice lines: %w", err)
			}
			if err := insertLines(ctx, tx, scope.OrganizationID, order.ID, id, lines); err != nil {
				return err
			}
		}
		details := map[string]any{"supplier_number": merged.SupplierNumber, "gross_minor": merged.GrossMinor}
		if err := record(ctx, tx, scope, "invoice.update", id, details); err != nil {
			return err
		}
		view, err = load(ctx, tx, scope.OrganizationID, id, nil)
		return err
	})
	return view, err
}

// merge keeps the fields that were not sent. An earlier match is then out of date.
func merge(organizationID uuid.UUID, current store.LockInvoiceRow, change openapi.InvoicePatch) (store.UpdateInvoiceParams, error) {
	number, err := patch.Required("supplier_number", change.SupplierNumber, current.SupplierNumber)
	if err != nil {
		return store.UpdateInvoiceParams{}, err
	}
	invoiceDate := current.InvoiceDate
	if change.InvoiceDate != nil {
		invoiceDate = change.InvoiceDate.Time
	}
	dueDate := patch.Date(change.DueDate, current.DueDate)
	if err := requireDueAfter(invoiceDate, dueDate); err != nil {
		return store.UpdateInvoiceParams{}, err
	}
	state := stateMatchPending
	if current.State == stateDraft {
		state = stateDraft
	}
	return store.UpdateInvoiceParams{
		SupplierNumber: number, InvoiceDate: invoiceDate, DueDate: dueDate, State: state,
		StatedNetMinor:   patch.Or(change.StatedNetMinor, current.StatedNetMinor),
		StatedTaxMinor:   patch.Or(change.StatedTaxMinor, current.StatedTaxMinor),
		StatedGrossMinor: patch.Or(change.StatedGrossMinor, current.StatedGrossMinor),
		NetMinor:         current.NetMinor, TaxMinor: current.TaxMinor, GrossMinor: current.GrossMinor,
		OrganizationID: organizationID, ID: current.ID,
	}, nil
}

func requireDueAfter(invoiceDate time.Time, dueDate *time.Time) error {
	if dueDate != nil && dueDate.Before(invoiceDate) {
		return invalid("due_date", "must not be before the invoice date")
	}
	return nil
}

func requireBeforeAuthorization(row store.LockInvoiceRow) error {
	switch row.State {
	case stateDraft, stateMatchPending, stateMatched, stateException:
		return nil
	default:
		return apperr.Conflict("invalid_state", "This is only possible before the invoice is authorized or voided.")
	}
}

// lock takes the order first and then the invoice.
func lock(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (purchaseorder.Order, store.LockInvoiceRow, error) {
	queries := store.New(tx)
	var none store.LockInvoiceRow
	orderID, err := queries.OrderOf(ctx, store.OrderOfParams{OrganizationID: organizationID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return purchaseorder.Order{}, none, apperr.NotFound()
	}
	if err != nil {
		return purchaseorder.Order{}, none, fmt.Errorf("find invoice: %w", err)
	}
	order, err := purchaseorder.Directory{}.Lock(ctx, tx, organizationID, orderID, nil)
	if err != nil {
		return order, none, err
	}
	row, err := queries.LockInvoice(ctx, store.LockInvoiceParams{OrganizationID: organizationID, ID: id})
	if err != nil {
		return order, none, fmt.Errorf("lock invoice: %w", err)
	}
	return order, row, nil
}

func translate(err error) error {
	if database.IsUniqueViolation(err, numberConstraint) {
		return apperr.Conflict("duplicate", "An invoice with this number from this supplier already exists.")
	}
	return fmt.Errorf("save invoice: %w", err)
}

func record(ctx context.Context, tx pgx.Tx, scope database.Scope, action string, id uuid.UUID, after map[string]any) error {
	return audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: action,
		EntityType: "invoice", EntityID: id, After: after,
	})
}

func recordAndPublish(ctx context.Context, tx pgx.Tx, scope database.Scope, action, event string, id uuid.UUID, details map[string]any) error {
	if err := record(ctx, tx, scope, action, id, details); err != nil {
		return err
	}
	return outbox.Append(ctx, tx, outbox.Event{
		OrganizationID: scope.OrganizationID, Type: event, AggregateID: id, Payload: details,
	})
}
