package purchaseorder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/idempotency"
	"bureauflow/internal/platform/numbering"
	"bureauflow/internal/purchaseorder/store"
	"bureauflow/internal/workflow"
)

// action changes an order inside a transaction.
type action func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error

// once runs a change at most once per key and returns the order as it is afterwards.
func (s *Service) once(ctx context.Context, request idempotency.Request, permission authorization.Permission, id uuid.UUID, change action) (view openapi.PurchaseOrder, err error) {
	err = s.guard.Do(ctx, request.Scope, permission, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		view, err = idempotency.Do(ctx, tx, request, func() (openapi.PurchaseOrder, error) {
			if err := change(ctx, tx, actor); err != nil {
				return openapi.PurchaseOrder{}, err
			}
			return s.load(ctx, tx, request.Scope.OrganizationID, id, nil)
		})
		return err
	})
	return view, err
}

// Submit starts the approval of a draft.
func (s *Service) Submit(ctx context.Context, scope database.Scope, key string, id uuid.UUID, version int) (openapi.PurchaseOrder, error) {
	request := idempotency.Request{Scope: scope, Operation: "purchase_order.submit", Key: key, Content: []any{id, version}}
	return s.once(ctx, request, authorization.POManage, id, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		row, err := lock(ctx, tx, scope.OrganizationID, id)
		if err != nil {
			return err
		}
		if err := requireDraft(row, version); err != nil {
			return err
		}
		if row.DeliveryDate == nil {
			return apperr.Invalid(apperr.Field{Field: "delivery_date", Message: "add a delivery date before submitting"})
		}
		if err := s.suppliers.RequireActive(ctx, tx, scope.OrganizationID, row.SupplierID); err != nil {
			return err
		}
		if err := s.approvals.Start(ctx, tx, scope.OrganizationID, subjectOf(row)); err != nil {
			return err
		}
		if err := setState(ctx, tx, scope.OrganizationID, id, statePendingApproval); err != nil {
			return err
		}
		return recordAndPublish(ctx, tx, scope, "purchase_order.submit", "po.submitted", id, map[string]any{"gross_minor": row.GrossMinor})
	})
}

// Issue commits the budget, gives the order its number and fixes what it prints.
func (s *Service) Issue(ctx context.Context, scope database.Scope, key string, id uuid.UUID) (openapi.PurchaseOrder, error) {
	request := idempotency.Request{Scope: scope, Operation: "purchase_order.issue", Key: key, Content: id}
	return s.once(ctx, request, authorization.POIssue, id, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		return s.issue(ctx, tx, scope, id)
	})
}

func (s *Service) issue(ctx context.Context, tx pgx.Tx, scope database.Scope, id uuid.UUID) error {
	queries := store.New(tx)
	requisitionID, err := queries.RequisitionOf(ctx, store.RequisitionOfParams{OrganizationID: scope.OrganizationID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.NotFound()
	}
	if err != nil {
		return fmt.Errorf("find purchase order: %w", err)
	}
	purchase, err := s.requisitions.LockApproved(ctx, tx, scope.OrganizationID, requisitionID)
	if err != nil {
		return err
	}
	row, err := lock(ctx, tx, scope.OrganizationID, id)
	if err != nil {
		return err
	}
	if row.State != stateApproved {
		return apperr.Conflict("invalid_state", "Only an approved purchase order can be issued.")
	}
	if err := s.suppliers.RequireActive(ctx, tx, scope.OrganizationID, row.SupplierID); err != nil {
		return err
	}
	printed, err := printedDetails(ctx, queries, scope.OrganizationID, row.SupplierID)
	if err != nil {
		return err
	}

	// The commitment comes first: a requisition cannot close while it holds a reservation.
	err = s.ledger.Commit(ctx, tx, scope, row.BudgetID, purchase.ID, id, purchase.ReservedMinor, row.GrossMinor)
	if err != nil {
		return err
	}
	number, err := numbering.Next(ctx, tx, scope.OrganizationID, numbering.PurchaseOrder)
	if err != nil {
		return err
	}
	err = queries.MarkIssued(ctx, store.MarkIssuedParams{
		Number: number, IssuedBy: scope.UserID, IssuedDetails: printed, OrganizationID: scope.OrganizationID, ID: id,
	})
	if err != nil {
		return fmt.Errorf("issue purchase order: %w", err)
	}
	err = queries.CommitLines(ctx, store.CommitLinesParams{OrganizationID: scope.OrganizationID, PurchaseOrderID: id})
	if err != nil {
		return fmt.Errorf("commit lines: %w", err)
	}
	if err := s.requisitions.MarkOrdered(ctx, tx, scope, purchase.ID); err != nil {
		return err
	}
	details := map[string]any{"number": number, "supplier_id": row.SupplierID, "gross_minor": row.GrossMinor}
	return recordAndPublish(ctx, tx, scope, "purchase_order.issue", "po.issued", id, details)
}

func printedDetails(ctx context.Context, queries *store.Queries, organizationID, supplierID uuid.UUID) ([]byte, error) {
	d, err := queries.PrintedDetails(ctx, store.PrintedDetailsParams{OrganizationID: organizationID, SupplierID: supplierID})
	if err != nil {
		return nil, fmt.Errorf("load printed details: %w", err)
	}
	raw, err := json.Marshal(openapi.PrintedDetails{
		Buyer: openapi.PrintedBuyer{Name: d.BuyerName, Address: d.BuyerAddress, TaxNumber: d.BuyerTaxNumber},
		Supplier: openapi.PrintedSupplier{
			Code: d.Code, Name: d.Name, ContactName: d.ContactName, Email: d.Email, Phone: d.Phone,
			Address: d.Address, TaxNumber: d.TaxNumber, PaymentTerms: d.PaymentTerms,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("encode printed details: %w", err)
	}
	return raw, nil
}

// Cancel withdraws an order. Before issue the requisition keeps its reservation and can be
// ordered again; after issue the commitment is released.
func (s *Service) Cancel(ctx context.Context, scope database.Scope, key string, id uuid.UUID, reason string) (openapi.PurchaseOrder, error) {
	reason, err := apperr.RequiredText("reason", reason)
	if err != nil {
		return openapi.PurchaseOrder{}, err
	}
	request := idempotency.Request{Scope: scope, Operation: "purchase_order.cancel", Key: key, Content: []any{id, reason}}
	return s.once(ctx, request, authorization.POManage, id, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		row, err := lock(ctx, tx, scope.OrganizationID, id)
		if err != nil {
			return err
		}
		switch row.State {
		case stateDraft, statePendingApproval, stateApproved:
			err = s.approvals.Cancel(ctx, tx, scope.OrganizationID, openapi.SubjectTypePURCHASEORDER, id)
		case stateIssued:
			err = s.releaseCommitment(ctx, tx, scope, actor, row)
		default:
			err = apperr.Conflict("invalid_state", "This purchase order can no longer be cancelled.")
		}
		if err != nil {
			return err
		}
		if err := setState(ctx, tx, scope.OrganizationID, id, stateCancelled); err != nil {
			return err
		}
		details := map[string]any{"from": row.State, "reason": reason}
		return recordAndPublish(ctx, tx, scope, "purchase_order.cancel", "po.cancelled", id, details)
	})
}

func (s *Service) releaseCommitment(ctx context.Context, tx pgx.Tx, scope database.Scope, actor authorization.Actor, row store.LockOrderRow) error {
	if err := actor.Require(authorization.POIssue); err != nil {
		return err
	}
	if err := s.ledger.ReleaseCommitment(ctx, tx, scope, row.BudgetID, row.ID, row.GrossMinor); err != nil {
		return err
	}
	err := store.New(tx).ReleaseLines(ctx, store.ReleaseLinesParams{OrganizationID: scope.OrganizationID, PurchaseOrderID: row.ID})
	if err != nil {
		return fmt.Errorf("release lines: %w", err)
	}
	return nil
}

// Approvals reacts to decisions about orders. It implements workflow.SubjectHandler.
type Approvals struct{}

// LockSubject locks an order and names the people who may not approve it.
func (Approvals) LockSubject(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (workflow.Subject, error) {
	row, err := lock(ctx, tx, organizationID, id)
	if err != nil {
		return workflow.Subject{}, err
	}
	return subjectOf(row), nil
}

// OnApproved allows the order to be issued.
func (Approvals) OnApproved(ctx context.Context, tx pgx.Tx, scope database.Scope, id uuid.UUID) error {
	if err := setState(ctx, tx, scope.OrganizationID, id, stateApproved); err != nil {
		return err
	}
	return record(ctx, tx, scope, "purchase_order.approve", id, map[string]any{"state": stateApproved})
}

// OnRejected returns the order to draft, so it can be corrected or cancelled.
func (Approvals) OnRejected(ctx context.Context, tx pgx.Tx, scope database.Scope, id uuid.UUID, reason string) error {
	if err := setState(ctx, tx, scope.OrganizationID, id, stateDraft); err != nil {
		return err
	}
	return record(ctx, tx, scope, "purchase_order.reject", id, map[string]any{"state": stateDraft, "reason": reason})
}

// subjectOf excludes everyone who shaped the order: the requester, the person who chose
// the quotation and the person who created the order.
func subjectOf(row store.LockOrderRow) workflow.Subject {
	return workflow.Subject{
		Type: openapi.SubjectTypePURCHASEORDER, ID: row.ID, ProjectID: row.ProjectID,
		Excluded: []uuid.UUID{row.RequesterID, row.SelectedBy, row.CreatedBy},
	}
}
