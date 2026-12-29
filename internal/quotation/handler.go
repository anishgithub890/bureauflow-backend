package quotation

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

// ListQuotations implements openapi.StrictServerInterface.
func (h *Handler) ListQuotations(ctx context.Context, r openapi.ListQuotationsRequestObject) (openapi.ListQuotationsResponseObject, error) {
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
	return openapi.ListQuotations200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// CreateQuotation implements openapi.StrictServerInterface.
func (h *Handler) CreateQuotation(ctx context.Context, r openapi.CreateQuotationRequestObject) (openapi.CreateQuotationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Create(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.CreateQuotation201JSONResponse{Data: view}, nil
}

// GetQuotation implements openapi.StrictServerInterface.
func (h *Handler) GetQuotation(ctx context.Context, r openapi.GetQuotationRequestObject) (openapi.GetQuotationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Get(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.GetQuotation200JSONResponse{Data: view}, nil
}

// UpdateQuotation implements openapi.StrictServerInterface.
func (h *Handler) UpdateQuotation(ctx context.Context, r openapi.UpdateQuotationRequestObject) (openapi.UpdateQuotationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Update(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.UpdateQuotation200JSONResponse{Data: view}, nil
}

// RecordQuotation implements openapi.StrictServerInterface.
func (h *Handler) RecordQuotation(ctx context.Context, r openapi.RecordQuotationRequestObject) (openapi.RecordQuotationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Record(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, r.Body.Version)
	if err != nil {
		return nil, err
	}
	return openapi.RecordQuotation200JSONResponse{Data: view}, nil
}

// SelectQuotation implements openapi.StrictServerInterface.
func (h *Handler) SelectQuotation(ctx context.Context, r openapi.SelectQuotationRequestObject) (openapi.SelectQuotationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Select(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Reason)
	if err != nil {
		return nil, err
	}
	return openapi.SelectQuotation200JSONResponse{Data: view}, nil
}
