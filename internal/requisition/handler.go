package requisition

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

// ListRequisitions implements openapi.StrictServerInterface.
func (h *Handler) ListRequisitions(ctx context.Context, r openapi.ListRequisitionsRequestObject) (openapi.ListRequisitionsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	filter := Filter{State: r.Params.State, ProjectID: r.Params.ProjectId, Search: r.Params.Q}
	data, next, err := h.service.List(ctx, principal.Scope(r.Params.XOrganizationId), filter, page)
	if err != nil {
		return nil, err
	}
	return openapi.ListRequisitions200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// CreateRequisition implements openapi.StrictServerInterface.
func (h *Handler) CreateRequisition(ctx context.Context, r openapi.CreateRequisitionRequestObject) (openapi.CreateRequisitionResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Create(ctx, principal.Scope(r.Params.XOrganizationId), *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.CreateRequisition201JSONResponse{Data: view}, nil
}

// GetRequisition implements openapi.StrictServerInterface.
func (h *Handler) GetRequisition(ctx context.Context, r openapi.GetRequisitionRequestObject) (openapi.GetRequisitionResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Get(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.GetRequisition200JSONResponse{Data: view}, nil
}

// UpdateRequisition implements openapi.StrictServerInterface.
func (h *Handler) UpdateRequisition(ctx context.Context, r openapi.UpdateRequisitionRequestObject) (openapi.UpdateRequisitionResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Update(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.UpdateRequisition200JSONResponse{Data: view}, nil
}

// SubmitRequisition implements openapi.StrictServerInterface.
func (h *Handler) SubmitRequisition(ctx context.Context, r openapi.SubmitRequisitionRequestObject) (openapi.SubmitRequisitionResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Submit(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Version)
	if err != nil {
		return nil, err
	}
	return openapi.SubmitRequisition200JSONResponse{Data: view}, nil
}

// CancelRequisition implements openapi.StrictServerInterface.
func (h *Handler) CancelRequisition(ctx context.Context, r openapi.CancelRequisitionRequestObject) (openapi.CancelRequisitionResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Cancel(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Reason)
	if err != nil {
		return nil, err
	}
	return openapi.CancelRequisition200JSONResponse{Data: view}, nil
}
