// Package receiving records which goods arrived for an order and which invoices use them.
package receiving

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/calendar"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/platform/patch"
	"bureauflow/internal/purchaseorder"
	"bureauflow/internal/receiving/store"
)

const (
	stateDraft  = "DRAFT"
	statePosted = "POSTED"
)

// MatchInvalidator learns that the accepted goods of an order changed. The invoice module
// implements it.
type MatchInvalidator interface {
	ReceiptsChanged(ctx context.Context, tx pgx.Tx, organizationID, orderID uuid.UUID) error
}

// Service implements the use cases of this module.
type Service struct {
	guard   *authorization.Guard
	orders  purchaseorder.Directory
	matches MatchInvalidator
}

// NewService returns a Service.
func NewService(guard *authorization.Guard, matches MatchInvalidator) *Service {
	return &Service{guard: guard, matches: matches}
}

// List returns one page of the receipts of an order.
func (s *Service) List(ctx context.Context, scope database.Scope, orderID uuid.UUID, page pagination.Page) (list []openapi.Receipt, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.PORead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		assignedTo := actor.AssignedTo(authorization.PORead)
		if err := s.orders.RequireVisible(ctx, tx, scope.OrganizationID, orderID, assignedTo); err != nil {
			return err
		}
		rows, err := loadAll(ctx, tx, store.ListReceiptsParams{
			OrganizationID: scope.OrganizationID, PurchaseOrderID: &orderID, AssignedTo: assignedTo,
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return err
		}
		list, next, err = pagination.Cut(page, rows, func(r openapi.Receipt) (time.Time, uuid.UUID) { return r.CreatedAt, r.Id })
		return err
	})
	return list, next, err
}

// Get returns one receipt.
func (s *Service) Get(ctx context.Context, scope database.Scope, id uuid.UUID) (view openapi.Receipt, err error) {
	err = s.guard.Do(ctx, scope, authorization.PORead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		view, err = load(ctx, tx, scope.OrganizationID, id, actor.AssignedTo(authorization.PORead))
		return err
	})
	return view, err
}

// Create saves a draft. It changes nothing on the order until it is posted.
func (s *Service) Create(ctx context.Context, scope database.Scope, orderID uuid.UUID, input openapi.ReceiptInput) (view openapi.Receipt, err error) {
	id, err := uuid.NewV7()
	if err != nil {
		return view, fmt.Errorf("create receipt ID: %w", err)
	}
	err = s.guard.Do(ctx, scope, authorization.ReceiptPost, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		order, err := s.orders.Lock(ctx, tx, scope.OrganizationID, orderID, actor.AssignedTo(authorization.ReceiptPost))
		if err != nil {
			return err
		}
		if err := order.RequireAwaitingGoods(); err != nil {
			return err
		}
		if err := calendar.RequireNotFuture(ctx, tx, scope.OrganizationID, "received_on", input.ReceivedOn.Time); err != nil {
			return err
		}
		lines, err := parseLines(order, input.Lines)
		if err != nil {
			return err
		}
		err = store.New(tx).InsertReceipt(ctx, store.InsertReceiptParams{
			ID: id, OrganizationID: scope.OrganizationID, PurchaseOrderID: orderID, ReceivedOn: input.ReceivedOn.Time,
			DeliveryNote: patch.Text(input.DeliveryNote, ""), Remarks: patch.Text(input.Remarks, ""), ReceivedBy: scope.UserID,
		})
		if err != nil {
			return fmt.Errorf("create receipt: %w", err)
		}
		if err := insertLines(ctx, tx, scope.OrganizationID, orderID, id, lines); err != nil {
			return err
		}
		if err := record(ctx, tx, scope, "receipt.create", id, map[string]any{"purchase_order_id": orderID}); err != nil {
			return err
		}
		view, err = load(ctx, tx, scope.OrganizationID, id, nil)
		return err
	})
	return view, err
}

// Update edits a draft. Fields that were not sent keep their value.
func (s *Service) Update(ctx context.Context, scope database.Scope, id uuid.UUID, change openapi.ReceiptPatch) (view openapi.Receipt, err error) {
	err = s.guard.Do(ctx, scope, authorization.ReceiptPost, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		order, current, err := s.lock(ctx, tx, scope.OrganizationID, id, actor)
		if err != nil {
			return err
		}
		if err := requireDraft(current, change.Version); err != nil {
			return err
		}
		receivedOn := current.ReceivedOn
		if change.ReceivedOn != nil {
			receivedOn = change.ReceivedOn.Time
		}
		if err := calendar.RequireNotFuture(ctx, tx, scope.OrganizationID, "received_on", receivedOn); err != nil {
			return err
		}
		queries := store.New(tx)
		err = queries.UpdateDraft(ctx, store.UpdateDraftParams{
			ReceivedOn: receivedOn, DeliveryNote: patch.Text(change.DeliveryNote, current.DeliveryNote),
			Remarks: patch.Text(change.Remarks, current.Remarks), OrganizationID: scope.OrganizationID, ID: id,
		})
		if err != nil {
			return fmt.Errorf("update receipt: %w", err)
		}
		if change.Lines != nil {
			lines, err := parseLines(order, *change.Lines)
			if err != nil {
				return err
			}
			err = queries.DeleteLines(ctx, store.DeleteLinesParams{OrganizationID: scope.OrganizationID, GoodsReceiptID: id})
			if err != nil {
				return fmt.Errorf("remove receipt lines: %w", err)
			}
			if err := insertLines(ctx, tx, scope.OrganizationID, order.ID, id, lines); err != nil {
				return err
			}
		}
		if err := record(ctx, tx, scope, "receipt.update", id, map[string]any{"received_on": receivedOn}); err != nil {
			return err
		}
		view, err = load(ctx, tx, scope.OrganizationID, id, nil)
		return err
	})
	return view, err
}

// lock takes the order first and then the receipt.
func (s *Service) lock(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, actor authorization.Actor) (purchaseorder.Order, store.LockReceiptRow, error) {
	queries := store.New(tx)
	var none store.LockReceiptRow
	orderID, err := queries.OrderOf(ctx, store.OrderOfParams{OrganizationID: organizationID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return purchaseorder.Order{}, none, apperr.NotFound()
	}
	if err != nil {
		return purchaseorder.Order{}, none, fmt.Errorf("find receipt: %w", err)
	}
	order, err := s.orders.Lock(ctx, tx, organizationID, orderID, actor.AssignedTo(authorization.ReceiptPost))
	if err != nil {
		return order, none, err
	}
	row, err := queries.LockReceipt(ctx, store.LockReceiptParams{OrganizationID: organizationID, ID: id})
	if err != nil {
		return order, none, fmt.Errorf("lock receipt: %w", err)
	}
	return order, row, nil
}

func requireDraft(row store.LockReceiptRow, version int) error {
	if row.State != stateDraft {
		return apperr.Conflict("invalid_state", "This receipt is already posted. Reverse it to correct a mistake.")
	}
	if int(row.Version) != version {
		return apperr.Conflict("stale_version", "This receipt has changed since you loaded it. Reload it and try again.")
	}
	return nil
}

func record(ctx context.Context, tx pgx.Tx, scope database.Scope, action string, id uuid.UUID, after map[string]any) error {
	return audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: action,
		EntityType: "goods_receipt", EntityID: id, After: after,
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
