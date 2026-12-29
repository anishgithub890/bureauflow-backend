package invoice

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

// ListInvoices implements openapi.StrictServerInterface.
func (h *Handler) ListInvoices(ctx context.Context, r openapi.ListInvoicesRequestObject) (openapi.ListInvoicesResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	filter := Filter{
		State: r.Params.State, SupplierID: r.Params.SupplierId, OrderID: r.Params.PurchaseOrderId, ProjectID: r.Params.ProjectId, Search: r.Params.Q,
	}
	data, next, err := h.service.List(ctx, principal.Scope(r.Params.XOrganizationId), filter, page)
	if err != nil {
		return nil, err
	}
	return openapi.ListInvoices200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// CreateInvoice implements openapi.StrictServerInterface.
func (h *Handler) CreateInvoice(ctx context.Context, r openapi.CreateInvoiceRequestObject) (openapi.CreateInvoiceResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Create(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.CreateInvoice201JSONResponse{Data: view}, nil
}

// GetInvoice implements openapi.StrictServerInterface.
func (h *Handler) GetInvoice(ctx context.Context, r openapi.GetInvoiceRequestObject) (openapi.GetInvoiceResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Get(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.GetInvoice200JSONResponse{Data: view}, nil
}

// UpdateInvoice implements openapi.StrictServerInterface.
func (h *Handler) UpdateInvoice(ctx context.Context, r openapi.UpdateInvoiceRequestObject) (openapi.UpdateInvoiceResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Update(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.UpdateInvoice200JSONResponse{Data: view}, nil
}

// MatchInvoice implements openapi.StrictServerInterface.
func (h *Handler) MatchInvoice(ctx context.Context, r openapi.MatchInvoiceRequestObject) (openapi.MatchInvoiceResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Match(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.MatchInvoice200JSONResponse{Data: view}, nil
}

// VoidInvoice implements openapi.StrictServerInterface.
func (h *Handler) VoidInvoice(ctx context.Context, r openapi.VoidInvoiceRequestObject) (openapi.VoidInvoiceResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Void(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Reason)
	if err != nil {
		return nil, err
	}
	return openapi.VoidInvoice200JSONResponse{Data: view}, nil
}

// AuthorizeInvoice implements openapi.StrictServerInterface.
func (h *Handler) AuthorizeInvoice(ctx context.Context, r openapi.AuthorizeInvoiceRequestObject) (openapi.AuthorizeInvoiceResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Authorize(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.AuthorizeInvoice200JSONResponse{Data: view}, nil
}

// ReverseInvoice implements openapi.StrictServerInterface.
func (h *Handler) ReverseInvoice(ctx context.Context, r openapi.ReverseInvoiceRequestObject) (openapi.ReverseInvoiceResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Reverse(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Reason)
	if err != nil {
		return nil, err
	}
	return openapi.ReverseInvoice200JSONResponse{Data: view}, nil
}
