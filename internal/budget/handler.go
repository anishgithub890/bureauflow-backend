package budget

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

// ListBudgets implements openapi.StrictServerInterface.
func (h *Handler) ListBudgets(ctx context.Context, r openapi.ListBudgetsRequestObject) (openapi.ListBudgetsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	data, next, err := h.service.List(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.ProjectId, page)
	if err != nil {
		return nil, err
	}
	return openapi.ListBudgets200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// CreateBudget implements openapi.StrictServerInterface.
func (h *Handler) CreateBudget(ctx context.Context, r openapi.CreateBudgetRequestObject) (openapi.CreateBudgetResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	created, err := h.service.Create(ctx, principal.Scope(r.Params.XOrganizationId), r.Body.ProjectId, r.Body.CostCategoryId)
	if err != nil {
		return nil, err
	}
	return openapi.CreateBudget201JSONResponse{Data: created}, nil
}

// ListBudgetMovements implements openapi.StrictServerInterface.
func (h *Handler) ListBudgetMovements(ctx context.Context, r openapi.ListBudgetMovementsRequestObject) (openapi.ListBudgetMovementsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	data, next, err := h.service.Movements(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, page)
	if err != nil {
		return nil, err
	}
	return openapi.ListBudgetMovements200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// ListBudgetAdjustments implements openapi.StrictServerInterface.
func (h *Handler) ListBudgetAdjustments(ctx context.Context, r openapi.ListBudgetAdjustmentsRequestObject) (openapi.ListBudgetAdjustmentsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	data, next, err := h.service.Adjustments(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, page)
	if err != nil {
		return nil, err
	}
	return openapi.ListBudgetAdjustments200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// ProposeBudgetAdjustment implements openapi.StrictServerInterface.
func (h *Handler) ProposeBudgetAdjustment(ctx context.Context, r openapi.ProposeBudgetAdjustmentRequestObject) (openapi.ProposeBudgetAdjustmentResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	proposed, err := h.service.Propose(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.AmountMinor, r.Body.Reason)
	if err != nil {
		return nil, err
	}
	return openapi.ProposeBudgetAdjustment201JSONResponse{Data: proposed}, nil
}

// ApproveBudgetAdjustment implements openapi.StrictServerInterface.
func (h *Handler) ApproveBudgetAdjustment(ctx context.Context, r openapi.ApproveBudgetAdjustmentRequestObject) (openapi.ApproveBudgetAdjustmentResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	decided, err := h.service.Approve(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.ApproveBudgetAdjustment200JSONResponse{Data: decided}, nil
}

// RejectBudgetAdjustment implements openapi.StrictServerInterface.
func (h *Handler) RejectBudgetAdjustment(ctx context.Context, r openapi.RejectBudgetAdjustmentRequestObject) (openapi.RejectBudgetAdjustmentResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	decided, err := h.service.Reject(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Reason)
	if err != nil {
		return nil, err
	}
	return openapi.RejectBudgetAdjustment200JSONResponse{Data: decided}, nil
}
