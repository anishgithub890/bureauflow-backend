// Package quotation records what suppliers offer for an approved requisition and which
// offer was chosen.
package quotation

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
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/platform/patch"
	"bureauflow/internal/quotation/store"
	"bureauflow/internal/requisition"
	"bureauflow/internal/supplier"
)

const (
	stateDraft       = "DRAFT"
	stateRecorded    = "RECORDED"
	stateSelected    = "SELECTED"
	stateNotSelected = "NOT_SELECTED"
)

// OrderGuard tells whether a requisition has a purchase order that is not cancelled. The
// purchaseorder module implements it.
type OrderGuard interface {
	HasLiveOrder(ctx context.Context, tx pgx.Tx, organizationID, requisitionID uuid.UUID) (bool, error)
}

// Service implements the use cases of this module.
type Service struct {
	guard        *authorization.Guard
	requisitions requisition.Directory
	suppliers    supplier.Directory
	ledger       budget.Ledger
	orders       OrderGuard
}

// NewService returns a Service.
func NewService(guard *authorization.Guard, orders OrderGuard) *Service {
	return &Service{guard: guard, orders: orders}
}

// List returns one page of the quotations of a requisition.
func (s *Service) List(ctx context.Context, scope database.Scope, requisitionID uuid.UUID, page pagination.Page) (list []openapi.Quotation, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.QuotationRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		assignedTo := actor.AssignedTo(authorization.QuotationRead)
		visible, err := store.New(tx).RequisitionVisible(ctx, store.RequisitionVisibleParams{
			OrganizationID: scope.OrganizationID, ID: requisitionID, AssignedTo: assignedTo,
		})
		if err != nil {
			return fmt.Errorf("check requisition: %w", err)
		}
		if !visible {
			return apperr.NotFound()
		}
		rows, err := loadAll(ctx, tx, store.ListQuotationsParams{
			OrganizationID: scope.OrganizationID, RequisitionID: &requisitionID, AssignedTo: assignedTo,
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return err
		}
		list, next, err = pagination.Cut(page, rows, func(q openapi.Quotation) (time.Time, uuid.UUID) { return q.CreatedAt, q.Id })
		return err
	})
	return list, next, err
}

// Get returns one quotation.
func (s *Service) Get(ctx context.Context, scope database.Scope, id uuid.UUID) (view openapi.Quotation, err error) {
	err = s.guard.Do(ctx, scope, authorization.QuotationRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		view, err = load(ctx, tx, scope.OrganizationID, id, actor.AssignedTo(authorization.QuotationRead))
		return err
	})
	return view, err
}

// Create saves a draft for an approved requisition. It may still lack prices.
func (s *Service) Create(ctx context.Context, scope database.Scope, requisitionID uuid.UUID, input openapi.QuotationInput) (view openapi.Quotation, err error) {
	id, err := uuid.NewV7()
	if err != nil {
		return view, fmt.Errorf("create quotation ID: %w", err)
	}
	err = s.guard.Do(ctx, scope, authorization.QuotationManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		if _, err := s.requisitions.LockApproved(ctx, tx, scope.OrganizationID, requisitionID); err != nil {
			return err
		}
		if err := s.suppliers.RequireActive(ctx, tx, scope.OrganizationID, input.SupplierId); err != nil {
			return err
		}
		requested, err := requestedLines(ctx, tx, scope.OrganizationID, requisitionID)
		if err != nil {
			return err
		}
		lines, totals, err := calculate(requested, input.Lines, patch.Or(input.Charges, nil))
		if err != nil {
			return err
		}
		err = store.New(tx).InsertQuotation(ctx, store.InsertQuotationParams{
			ID: id, OrganizationID: scope.OrganizationID, RequisitionID: requisitionID, SupplierID: input.SupplierId,
			Reference: patch.Text(input.Reference, ""), Terms: patch.Text(input.Terms, ""),
			ValidUntil: fromDate(input.ValidUntil), DeliveryDate: fromDate(input.DeliveryDate),
			NetMinor: totals.Net, TaxMinor: totals.Tax, GrossMinor: totals.Gross, CreatedBy: scope.UserID,
		})
		if err != nil {
			return fmt.Errorf("create quotation: %w", err)
		}
		if err := insertLines(ctx, tx, scope.OrganizationID, id, lines); err != nil {
			return err
		}
		after := map[string]any{"requisition_id": requisitionID, "supplier_id": input.SupplierId, "gross_minor": totals.Gross}
		if err := record(ctx, tx, scope, "quotation.create", id, after); err != nil {
			return err
		}
		view, err = load(ctx, tx, scope.OrganizationID, id, nil)
		return err
	})
	return view, err
}

// Update edits a draft. Fields that were not sent keep their value.
func (s *Service) Update(ctx context.Context, scope database.Scope, id uuid.UUID, change openapi.QuotationPatch) (view openapi.Quotation, err error) {
	err = s.guard.Do(ctx, scope, authorization.QuotationManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		purchase, current, err := s.lock(ctx, tx, scope.OrganizationID, id)
		if err != nil {
			return err
		}
		if err := requireDraft(current, change.Version); err != nil {
			return err
		}
		merged := store.UpdateDraftParams{
			SupplierID: patch.Or(change.SupplierId, current.SupplierID), Reference: patch.Text(change.Reference, current.Reference),
			ValidUntil: patch.Date(change.ValidUntil, current.ValidUntil), DeliveryDate: patch.Date(change.DeliveryDate, current.DeliveryDate),
			Terms: patch.Text(change.Terms, current.Terms), NetMinor: current.NetMinor, TaxMinor: current.TaxMinor,
			GrossMinor: current.GrossMinor, OrganizationID: scope.OrganizationID, ID: id,
		}
		if err := s.suppliers.RequireActive(ctx, tx, scope.OrganizationID, merged.SupplierID); err != nil {
			return err
		}
		if change.Lines != nil || change.Charges != nil {
			totals, err := replaceLines(ctx, tx, scope.OrganizationID, purchase.ID, id, change)
			if err != nil {
				return err
			}
			merged.NetMinor, merged.TaxMinor, merged.GrossMinor = totals.Net, totals.Tax, totals.Gross
		}
		if err := store.New(tx).UpdateDraft(ctx, merged); err != nil {
			return fmt.Errorf("update quotation: %w", err)
		}
		after := map[string]any{"supplier_id": merged.SupplierID, "gross_minor": merged.GrossMinor}
		if err := record(ctx, tx, scope, "quotation.update", id, after); err != nil {
			return err
		}
		view, err = load(ctx, tx, scope.OrganizationID, id, nil)
		return err
	})
	return view, err
}

// lock takes the requisition first and then the quotation. Everything that changes a
// quotation holds the requisition, so an order can rely on the selection it read.
func (s *Service) lock(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (requisition.Purchase, store.LockQuotationRow, error) {
	queries := store.New(tx)
	requisitionID, err := queries.RequisitionOf(ctx, store.RequisitionOfParams{OrganizationID: organizationID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return requisition.Purchase{}, store.LockQuotationRow{}, apperr.NotFound()
	}
	if err != nil {
		return requisition.Purchase{}, store.LockQuotationRow{}, fmt.Errorf("find quotation: %w", err)
	}
	purchase, err := s.requisitions.LockApproved(ctx, tx, organizationID, requisitionID)
	if err != nil {
		return requisition.Purchase{}, store.LockQuotationRow{}, err
	}
	row, err := queries.LockQuotation(ctx, store.LockQuotationParams{OrganizationID: organizationID, ID: id})
	if err != nil {
		return requisition.Purchase{}, store.LockQuotationRow{}, fmt.Errorf("lock quotation: %w", err)
	}
	return purchase, row, nil
}

func requireDraft(row store.LockQuotationRow, version int) error {
	if row.State != stateDraft {
		return apperr.Conflict("invalid_state", "This quotation is already recorded. Enter a new one to correct it.")
	}
	if int(row.Version) != version {
		return apperr.Conflict("stale_version", "This quotation has changed since you loaded it. Reload it and try again.")
	}
	return nil
}

func record(ctx context.Context, tx pgx.Tx, scope database.Scope, action string, id uuid.UUID, after map[string]any) error {
	return audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: action,
		EntityType: "quotation", EntityID: id, After: after,
	})
}

func fromDate(date *openapi_types.Date) *time.Time {
	if date == nil {
		return nil
	}
	return &date.Time
}
