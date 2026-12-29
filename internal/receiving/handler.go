package receiving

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

// ListReceipts implements openapi.StrictServerInterface.
func (h *Handler) ListReceipts(ctx context.Context, r openapi.ListReceiptsRequestObject) (openapi.ListReceiptsResponseObject, error) {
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
	return openapi.ListReceipts200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// CreateReceipt implements openapi.StrictServerInterface.
func (h *Handler) CreateReceipt(ctx context.Context, r openapi.CreateReceiptRequestObject) (openapi.CreateReceiptResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Create(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.CreateReceipt201JSONResponse{Data: view}, nil
}

// GetReceipt implements openapi.StrictServerInterface.
func (h *Handler) GetReceipt(ctx context.Context, r openapi.GetReceiptRequestObject) (openapi.GetReceiptResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Get(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.GetReceipt200JSONResponse{Data: view}, nil
}

// UpdateReceipt implements openapi.StrictServerInterface.
func (h *Handler) UpdateReceipt(ctx context.Context, r openapi.UpdateReceiptRequestObject) (openapi.UpdateReceiptResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Update(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.UpdateReceipt200JSONResponse{Data: view}, nil
}

// PostReceipt implements openapi.StrictServerInterface.
func (h *Handler) PostReceipt(ctx context.Context, r openapi.PostReceiptRequestObject) (openapi.PostReceiptResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Post(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Version)
	if err != nil {
		return nil, err
	}
	return openapi.PostReceipt200JSONResponse{Data: view}, nil
}

// ReverseReceipt implements openapi.StrictServerInterface.
func (h *Handler) ReverseReceipt(ctx context.Context, r openapi.ReverseReceiptRequestObject) (openapi.ReverseReceiptResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Reverse(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Reason)
	if err != nil {
		return nil, err
	}
	return openapi.ReverseReceipt200JSONResponse{Data: view}, nil
}
