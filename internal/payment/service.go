// Package payment records payments that were made at the bank. It moves no money and never
// changes a budget: the invoice was counted as spending when it was authorized.
package payment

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
	"bureauflow/internal/invoice"
	"bureauflow/internal/openapi"
	"bureauflow/internal/payment/store"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/calendar"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/idempotency"
	"bureauflow/internal/platform/money"
	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/purchaseorder"
)

const (
	stateRecorded       = "RECORDED"
	referenceConstraint = "payments_reference_key"
)

// Service implements the use cases of this module.
type Service struct {
	guard    *authorization.Guard
	invoices invoice.Directory
	orders   purchaseorder.Directory
}

// NewService returns a Service.
func NewService(guard *authorization.Guard) *Service { return &Service{guard: guard} }

// List returns one page of the payments of an invoice.
func (s *Service) List(ctx context.Context, scope database.Scope, invoiceID uuid.UUID, page pagination.Page) (list []openapi.Payment, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.InvoiceRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		err := s.invoices.RequireVisible(ctx, tx, scope.OrganizationID, invoiceID, actor.AssignedTo(authorization.InvoiceRead))
		if err != nil {
			return err
		}
		rows, err := store.New(tx).ListPayments(ctx, store.ListPaymentsParams{
			OrganizationID: scope.OrganizationID, InvoiceID: &invoiceID,
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list payments: %w", err)
		}
		rows, next, err = pagination.Cut(page, rows, func(r store.ListPaymentsRow) (time.Time, uuid.UUID) { return r.CreatedAt, r.ID })
		list = make([]openapi.Payment, len(rows))
		for i, row := range rows {
			list[i] = toPayment(row)
		}
		return err
	})
	return list, next, err
}

// Record notes a payment of an authorized invoice, in full or in part.
func (s *Service) Record(ctx context.Context, scope database.Scope, key string, invoiceID uuid.UUID, input openapi.PaymentInput) (openapi.Payment, error) {
	reference, err := apperr.RequiredText("reference", input.Reference)
	if err != nil {
		return openapi.Payment{}, err
	}
	request := idempotency.Request{Scope: scope, Operation: "payment.record", Key: key, Content: []any{invoiceID, input}}
	return s.once(ctx, request, func(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
		payable, err := s.invoices.LockPayable(ctx, tx, scope.OrganizationID, invoiceID)
		if err != nil {
			return uuid.Nil, err
		}
		if payable.AuthorizedBy == scope.UserID {
			return uuid.Nil, apperr.SeparationOfDuties("Someone else must record the payment of an invoice that you authorized.")
		}
		if err := calendar.RequireNotFuture(ctx, tx, scope.OrganizationID, "paid_on", input.PaidOn.Time); err != nil {
			return uuid.Nil, err
		}
		if owed := payable.GrossMinor - payable.PaidMinor; input.AmountMinor > owed {
			return uuid.Nil, apperr.Rule("overpayment", "Only "+money.Format(owed)+" of this invoice is still owed.")
		}
		id, err := uuid.NewV7()
		if err != nil {
			return uuid.Nil, fmt.Errorf("create payment ID: %w", err)
		}
		err = store.New(tx).InsertPayment(ctx, store.InsertPaymentParams{
			ID: id, OrganizationID: scope.OrganizationID, InvoiceID: invoiceID, AmountMinor: input.AmountMinor,
			PaidOn: input.PaidOn.Time, Reference: reference, RecordedBy: scope.UserID,
		})
		if database.IsUniqueViolation(err, referenceConstraint) {
			return uuid.Nil, apperr.Conflict("duplicate", "A payment with this reference is already recorded on this invoice.")
		}
		if err != nil {
			return uuid.Nil, fmt.Errorf("record payment: %w", err)
		}
		err = s.invoices.SetPaid(ctx, tx, scope.OrganizationID, payable, payable.PaidMinor+input.AmountMinor)
		if err != nil {
			return uuid.Nil, err
		}
		return id, recordAndPublish(ctx, tx, scope, "payment.record", "payment.recorded", id, map[string]any{
			"invoice_id": invoiceID, "amount_minor": input.AmountMinor, "reference": reference,
		})
	})
}

// Reverse undoes a payment record. The record stays, but no longer counts as paid.
func (s *Service) Reverse(ctx context.Context, scope database.Scope, key string, id uuid.UUID, reason string) (openapi.Payment, error) {
	reason, err := apperr.RequiredText("reason", reason)
	if err != nil {
		return openapi.Payment{}, err
	}
	request := idempotency.Request{Scope: scope, Operation: "payment.reverse", Key: key, Content: []any{id, reason}}
	return s.once(ctx, request, func(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
		return id, s.reverse(ctx, tx, scope, id, reason)
	})
}

func (s *Service) reverse(ctx context.Context, tx pgx.Tx, scope database.Scope, id uuid.UUID, reason string) error {
	queries := store.New(tx)
	invoiceID, err := queries.InvoiceOf(ctx, store.InvoiceOfParams{OrganizationID: scope.OrganizationID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.NotFound()
	}
	if err != nil {
		return fmt.Errorf("find payment: %w", err)
	}
	payable, err := s.invoices.LockPayable(ctx, tx, scope.OrganizationID, invoiceID)
	if err != nil {
		return err
	}
	row, err := queries.LockPayment(ctx, store.LockPaymentParams{OrganizationID: scope.OrganizationID, ID: id})
	if err != nil {
		return fmt.Errorf("lock payment: %w", err)
	}
	if row.State != stateRecorded {
		return apperr.Conflict("invalid_state", "This payment is already reversed.")
	}
	err = queries.MarkReversed(ctx, store.MarkReversedParams{
		Reason: reason, ReversedBy: scope.UserID, OrganizationID: scope.OrganizationID, ID: id,
	})
	if err != nil {
		return fmt.Errorf("reverse payment: %w", err)
	}
	if err := s.invoices.SetPaid(ctx, tx, scope.OrganizationID, payable, payable.PaidMinor-row.AmountMinor); err != nil {
		return err
	}
	if err := s.orders.ReopenIfClosed(ctx, tx, scope, payable.Order); err != nil {
		return err
	}
	return recordAndPublish(ctx, tx, scope, "payment.reverse", "payment.reversed", id, map[string]any{
		"invoice_id": invoiceID, "amount_minor": row.AmountMinor, "reason": reason,
	})
}

// once runs a change at most once per key and returns the payment it names.
func (s *Service) once(ctx context.Context, request idempotency.Request, change func(ctx context.Context, tx pgx.Tx) (uuid.UUID, error)) (view openapi.Payment, err error) {
	err = s.guard.Do(ctx, request.Scope, authorization.PaymentRecord, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		view, err = idempotency.Do(ctx, tx, request, func() (openapi.Payment, error) {
			id, err := change(ctx, tx)
			if err != nil {
				return openapi.Payment{}, err
			}
			rows, err := store.New(tx).ListPayments(ctx, store.ListPaymentsParams{OrganizationID: request.Scope.OrganizationID, ID: &id, RowLimit: 1})
			if err != nil {
				return openapi.Payment{}, fmt.Errorf("load payment: %w", err)
			}
			if len(rows) == 0 {
				return openapi.Payment{}, apperr.NotFound()
			}
			return toPayment(rows[0]), nil
		})
		return err
	})
	return view, err
}

func recordAndPublish(ctx context.Context, tx pgx.Tx, scope database.Scope, action, event string, id uuid.UUID, details map[string]any) error {
	err := audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: action,
		EntityType: "payment", EntityID: id, After: details,
	})
	if err != nil {
		return err
	}
	return outbox.Append(ctx, tx, outbox.Event{
		OrganizationID: scope.OrganizationID, Type: event, AggregateID: id, Payload: details,
	})
}

func toPayment(p store.ListPaymentsRow) openapi.Payment {
	view := openapi.Payment{
		Id: p.ID, InvoiceId: p.InvoiceID, State: openapi.PaymentState(p.State), AmountMinor: p.AmountMinor, Currency: openapi.AED,
		PaidOn: openapi_types.Date{Time: p.PaidOn}, Reference: p.Reference, CreatedAt: p.CreatedAt,
		RecordedBy: openapi.UserRef{Id: p.RecordedBy, DisplayName: p.RecordedByName},
	}
	if p.ReversedBy != nil && p.ReversedByName != nil && p.ReversedAt != nil && p.ReversalReason != nil {
		view.Reversal = &openapi.Reversal{
			Reason: *p.ReversalReason, ReversedAt: *p.ReversedAt,
			ReversedBy: openapi.UserRef{Id: *p.ReversedBy, DisplayName: *p.ReversedByName},
		}
	}
	return view
}
