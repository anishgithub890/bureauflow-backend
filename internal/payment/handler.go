package payment

import (
	"context"

	"bureauflow/internal/identity"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/pagination"
)

// Handler maps HTTP requests to the Service.
type Handler struct{ service *Service }

// NewHandler returns a Handler.
func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// ListPayments implements openapi.StrictServerInterface.
func (h *Handler) ListPayments(ctx context.Context, r openapi.ListPaymentsRequestObject) (openapi.ListPaymentsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	data, next, err := h.service.List(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, page)
	if err != nil {
		return nil, err
	}
	return openapi.ListPayments200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// RecordPayment implements openapi.StrictServerInterface.
func (h *Handler) RecordPayment(ctx context.Context, r openapi.RecordPaymentRequestObject) (openapi.RecordPaymentResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Record(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.RecordPayment201JSONResponse{Data: view}, nil
}

// ReversePayment implements openapi.StrictServerInterface.
func (h *Handler) ReversePayment(ctx context.Context, r openapi.ReversePaymentRequestObject) (openapi.ReversePaymentResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Reverse(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Reason)
	if err != nil {
		return nil, err
	}
	return openapi.ReversePayment200JSONResponse{Data: view}, nil
}
