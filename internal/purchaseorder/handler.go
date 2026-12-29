package purchaseorder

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

// ListPurchaseOrders implements openapi.StrictServerInterface.
func (h *Handler) ListPurchaseOrders(ctx context.Context, r openapi.ListPurchaseOrdersRequestObject) (openapi.ListPurchaseOrdersResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	filter := Filter{
		State: r.Params.State, ProjectID: r.Params.ProjectId, SupplierID: r.Params.SupplierId, RequisitionID: r.Params.RequisitionId, Search: r.Params.Q,
	}
	data, next, err := h.service.List(ctx, principal.Scope(r.Params.XOrganizationId), filter, page)
	if err != nil {
		return nil, err
	}
	return openapi.ListPurchaseOrders200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// CreatePurchaseOrder implements openapi.StrictServerInterface.
func (h *Handler) CreatePurchaseOrder(ctx context.Context, r openapi.CreatePurchaseOrderRequestObject) (openapi.CreatePurchaseOrderResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Create(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.CreatePurchaseOrder201JSONResponse{Data: view}, nil
}

// GetPurchaseOrder implements openapi.StrictServerInterface.
func (h *Handler) GetPurchaseOrder(ctx context.Context, r openapi.GetPurchaseOrderRequestObject) (openapi.GetPurchaseOrderResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Get(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.GetPurchaseOrder200JSONResponse{Data: view}, nil
}

// UpdatePurchaseOrder implements openapi.StrictServerInterface.
func (h *Handler) UpdatePurchaseOrder(ctx context.Context, r openapi.UpdatePurchaseOrderRequestObject) (openapi.UpdatePurchaseOrderResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Update(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.UpdatePurchaseOrder200JSONResponse{Data: view}, nil
}

// SubmitPurchaseOrder implements openapi.StrictServerInterface.
func (h *Handler) SubmitPurchaseOrder(ctx context.Context, r openapi.SubmitPurchaseOrderRequestObject) (openapi.SubmitPurchaseOrderResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Submit(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Version)
	if err != nil {
		return nil, err
	}
	return openapi.SubmitPurchaseOrder200JSONResponse{Data: view}, nil
}

// IssuePurchaseOrder implements openapi.StrictServerInterface.
func (h *Handler) IssuePurchaseOrder(ctx context.Context, r openapi.IssuePurchaseOrderRequestObject) (openapi.IssuePurchaseOrderResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Issue(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.IssuePurchaseOrder200JSONResponse{Data: view}, nil
}

// CancelPurchaseOrder implements openapi.StrictServerInterface.
func (h *Handler) CancelPurchaseOrder(ctx context.Context, r openapi.CancelPurchaseOrderRequestObject) (openapi.CancelPurchaseOrderResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Cancel(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Reason)
	if err != nil {
		return nil, err
	}
	return openapi.CancelPurchaseOrder200JSONResponse{Data: view}, nil
}

// ShortClosePurchaseOrder implements openapi.StrictServerInterface.
func (h *Handler) ShortClosePurchaseOrder(ctx context.Context, r openapi.ShortClosePurchaseOrderRequestObject) (openapi.ShortClosePurchaseOrderResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.ShortClose(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Reason)
	if err != nil {
		return nil, err
	}
	return openapi.ShortClosePurchaseOrder200JSONResponse{Data: view}, nil
}

// ClosePurchaseOrder implements openapi.StrictServerInterface.
func (h *Handler) ClosePurchaseOrder(ctx context.Context, r openapi.ClosePurchaseOrderRequestObject) (openapi.ClosePurchaseOrderResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Close(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.ClosePurchaseOrder200JSONResponse{Data: view}, nil
}
