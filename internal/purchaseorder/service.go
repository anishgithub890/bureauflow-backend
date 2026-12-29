// Package purchaseorder turns a selected quotation into an order: approved, issued to the
// supplier, and committed in the budget.
package purchaseorder

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/budget"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/idempotency"
	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/platform/patch"
	"bureauflow/internal/purchaseorder/store"
	"bureauflow/internal/requisition"
	"bureauflow/internal/supplier"
	"bureauflow/internal/workflow"
)

const (
	stateDraft             = "DRAFT"
	statePendingApproval   = "PENDING_APPROVAL"
	stateApproved          = "APPROVED"
	stateIssued            = "ISSUED"
	statePartiallyReceived = "PARTIALLY_RECEIVED"
	stateReceived          = "RECEIVED"
	stateClosed            = "CLOSED"
	stateCancelled         = "CANCELLED"
)

// Service implements the use cases of this module.
type Service struct {
	guard        *authorization.Guard
	requisitions requisition.Directory
	suppliers    supplier.Directory
	ledger       budget.Ledger
	approvals    workflow.Engine
	live         LiveOrders
	directory    Directory
	invoices     SettlementChecker
}

// NewService returns a Service.
func NewService(guard *authorization.Guard, invoices SettlementChecker) *Service {
	return &Service{guard: guard, invoices: invoices}
}

// LiveOrders implements requisition.OrderGuard and quotation.OrderGuard.
type LiveOrders struct{}

// HasLiveOrder tells whether a requisition has an order that is not cancelled. The answer
// holds only while the caller keeps the requisition locked.
func (LiveOrders) HasLiveOrder(ctx context.Context, tx pgx.Tx, organizationID, requisitionID uuid.UUID) (bool, error) {
	exists, err := store.New(tx).LiveOrderExists(ctx, store.LiveOrderExistsParams{OrganizationID: organizationID, RequisitionID: requisitionID})
	if err != nil {
		return false, fmt.Errorf("look for purchase order: %w", err)
	}
	return exists, nil
}

// Filter narrows a list. Nil fields match everything.
type Filter struct {
	State                                *openapi.PurchaseOrderState
	ProjectID, SupplierID, RequisitionID *uuid.UUID
	Search                               *string // part of the number, requisition number or supplier name
}

// List returns one page of the orders the caller may see.
func (s *Service) List(ctx context.Context, scope database.Scope, filter Filter, page pagination.Page) (list []openapi.PurchaseOrderSummary, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.PORead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		rows, err := store.New(tx).ListOrders(ctx, store.ListOrdersParams{
			OrganizationID: scope.OrganizationID, AssignedTo: actor.AssignedTo(authorization.PORead),
			State: (*string)(filter.State), ProjectID: filter.ProjectID, SupplierID: filter.SupplierID,
			RequisitionID: filter.RequisitionID, Search: filter.Search,
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list purchase orders: %w", err)
		}
		rows, next, err = pagination.Cut(page, rows, func(r store.ListOrdersRow) (time.Time, uuid.UUID) { return r.CreatedAt, r.ID })
		list = make([]openapi.PurchaseOrderSummary, len(rows))
		for i, row := range rows {
			list[i] = toSummary(row)
		}
		return err
	})
	return list, next, err
}

// Get returns one order with its lines and approvals.
func (s *Service) Get(ctx context.Context, scope database.Scope, id uuid.UUID) (view openapi.PurchaseOrder, err error) {
	err = s.guard.Do(ctx, scope, authorization.PORead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		view, err = s.load(ctx, tx, scope.OrganizationID, id, actor.AssignedTo(authorization.PORead))
		return err
	})
	return view, err
}

// Create drafts an order from the selected quotation.
func (s *Service) Create(ctx context.Context, scope database.Scope, key string, input openapi.PurchaseOrderCreate) (view openapi.PurchaseOrder, err error) {
	request := idempotency.Request{Scope: scope, Operation: "purchase_order.create", Key: key, Content: input}
	err = s.guard.Do(ctx, scope, authorization.POManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		view, err = idempotency.Do(ctx, tx, request, func() (openapi.PurchaseOrder, error) {
			id, err := s.create(ctx, tx, scope, input)
			if err != nil {
				return openapi.PurchaseOrder{}, err
			}
			return s.load(ctx, tx, scope.OrganizationID, id, nil)
		})
		return err
	})
	return view, err
}

func (s *Service) create(ctx context.Context, tx pgx.Tx, scope database.Scope, input openapi.PurchaseOrderCreate) (uuid.UUID, error) {
	purchase, quote, err := s.lockSelection(ctx, tx, scope.OrganizationID, input.QuotationId)
	if err != nil {
		return uuid.Nil, err
	}
	if err := s.suppliers.RequireActive(ctx, tx, scope.OrganizationID, quote.SupplierID); err != nil {
		return uuid.Nil, err
	}
	address, err := siteAddress(ctx, tx, scope.OrganizationID, purchase.ID)
	if err != nil {
		return uuid.Nil, err
	}
	deliveryDate := quote.DeliveryDate
	if input.DeliveryDate != nil {
		deliveryDate = &input.DeliveryDate.Time
	}
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("create purchase order ID: %w", err)
	}
	queries := store.New(tx)
	err = queries.InsertOrder(ctx, store.InsertOrderParams{
		ID: id, OrganizationID: scope.OrganizationID, RequisitionID: purchase.ID, SelectionID: quote.SelectionID,
		SupplierID: quote.SupplierID, BudgetID: purchase.BudgetID, DeliveryDate: deliveryDate,
		DeliveryAddress: patch.Text(input.DeliveryAddress, address), Notes: patch.Text(input.Notes, ""),
		NetMinor: quote.NetMinor, TaxMinor: quote.TaxMinor, GrossMinor: quote.GrossMinor, CreatedBy: scope.UserID,
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("create purchase order: %w", err)
	}
	copied, err := queries.CopyLines(ctx, store.CopyLinesParams{
		PurchaseOrderID: id, OrganizationID: scope.OrganizationID, QuotationID: input.QuotationId,
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("copy quotation lines: %w", err)
	}
	if copied == 0 {
		return uuid.Nil, fmt.Errorf("quotation %s has no lines", input.QuotationId)
	}
	return id, record(ctx, tx, scope, "purchase_order.create", id, map[string]any{
		"requisition_id": purchase.ID, "quotation_id": input.QuotationId, "gross_minor": quote.GrossMinor,
	})
}

// lockSelection locks the requisition behind a quotation and confirms that the quotation
// is its selected one and has not been ordered.
func (s *Service) lockSelection(ctx context.Context, tx pgx.Tx, organizationID, quotationID uuid.UUID) (requisition.Purchase, store.SelectedQuotationRow, error) {
	var none store.SelectedQuotationRow
	queries := store.New(tx)
	requisitionID, err := queries.QuotationRequisition(ctx, store.QuotationRequisitionParams{OrganizationID: organizationID, ID: quotationID})
	if errors.Is(err, pgx.ErrNoRows) {
		return requisition.Purchase{}, none, apperr.Invalid(apperr.Field{Field: "quotation_id", Message: "is not a quotation"})
	}
	if err != nil {
		return requisition.Purchase{}, none, fmt.Errorf("find quotation: %w", err)
	}
	purchase, err := s.requisitions.LockApproved(ctx, tx, organizationID, requisitionID)
	if err != nil {
		return purchase, none, err
	}
	ordered, err := s.live.HasLiveOrder(ctx, tx, organizationID, requisitionID)
	if err != nil {
		return purchase, none, err
	}
	if ordered {
		return purchase, none, apperr.Conflict("invalid_state", "This requisition already has a purchase order.")
	}
	quote, err := queries.SelectedQuotation(ctx, store.SelectedQuotationParams{OrganizationID: organizationID, ID: quotationID})
	if errors.Is(err, pgx.ErrNoRows) {
		return purchase, none, apperr.Conflict("invalid_state", "Select this quotation before ordering.")
	}
	if err != nil {
		return purchase, none, fmt.Errorf("load quotation: %w", err)
	}
	return purchase, quote, nil
}

func siteAddress(ctx context.Context, tx pgx.Tx, organizationID, requisitionID uuid.UUID) (string, error) {
	site, err := store.New(tx).SiteOfRequisition(ctx, store.SiteOfRequisitionParams{OrganizationID: organizationID, RequisitionID: requisitionID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("load site: %w", err)
	}
	if site.Address == "" {
		return site.Name, nil
	}
	return site.Address, nil
}

// Update edits the delivery details of a draft. The lines can never be edited.
func (s *Service) Update(ctx context.Context, scope database.Scope, id uuid.UUID, change openapi.PurchaseOrderPatch) (view openapi.PurchaseOrder, err error) {
	err = s.guard.Do(ctx, scope, authorization.POManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		row, err := lock(ctx, tx, scope.OrganizationID, id)
		if err != nil {
			return err
		}
		if err := requireDraft(row, change.Version); err != nil {
			return err
		}
		deliveryDate := row.DeliveryDate
		if change.DeliveryDate != nil {
			deliveryDate = &change.DeliveryDate.Time
		}
		err = store.New(tx).UpdateDraft(ctx, store.UpdateDraftParams{
			DeliveryDate: deliveryDate, DeliveryAddress: patch.Text(change.DeliveryAddress, row.DeliveryAddress),
			Notes: patch.Text(change.Notes, row.Notes), OrganizationID: scope.OrganizationID, ID: id,
		})
		if err != nil {
			return fmt.Errorf("update purchase order: %w", err)
		}
		if err := record(ctx, tx, scope, "purchase_order.update", id, map[string]any{"delivery_date": deliveryDate}); err != nil {
			return err
		}
		view, err = s.load(ctx, tx, scope.OrganizationID, id, nil)
		return err
	})
	return view, err
}

func lock(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (store.LockOrderRow, error) {
	row, err := store.New(tx).LockOrder(ctx, store.LockOrderParams{OrganizationID: organizationID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return row, apperr.NotFound()
	}
	if err != nil {
		return row, fmt.Errorf("lock purchase order: %w", err)
	}
	return row, nil
}

func requireDraft(row store.LockOrderRow, version int) error {
	if row.State != stateDraft {
		return apperr.Conflict("invalid_state", "Only a draft can be changed or submitted.")
	}
	if int(row.Version) != version {
		return apperr.Conflict("stale_version", "This purchase order has changed since you loaded it. Reload it and try again.")
	}
	return nil
}

func setState(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, state string) error {
	err := store.New(tx).SetState(ctx, store.SetStateParams{State: state, OrganizationID: organizationID, ID: id})
	if err != nil {
		return fmt.Errorf("set purchase order to %s: %w", state, err)
	}
	return nil
}

func record(ctx context.Context, tx pgx.Tx, scope database.Scope, action string, id uuid.UUID, after map[string]any) error {
	return audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: action,
		EntityType: "purchase_order", EntityID: id, After: after,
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

func toDate(date *time.Time) *openapi_types.Date {
	if date == nil {
		return nil
	}
	return &openapi_types.Date{Time: *date}
}
