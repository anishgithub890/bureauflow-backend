package workflow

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

// ListWorkflows implements openapi.StrictServerInterface.
func (h *Handler) ListWorkflows(ctx context.Context, r openapi.ListWorkflowsRequestObject) (openapi.ListWorkflowsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	policies, err := h.service.Policies(ctx, principal.Scope(r.Params.XOrganizationId))
	if err != nil {
		return nil, err
	}
	return openapi.ListWorkflows200JSONResponse{Data: policies}, nil
}

// PublishWorkflowVersion implements openapi.StrictServerInterface.
func (h *Handler) PublishWorkflowVersion(ctx context.Context, r openapi.PublishWorkflowVersionRequestObject) (openapi.PublishWorkflowVersionResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	published, err := h.service.Publish(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, r.Body.Steps)
	if err != nil {
		return nil, err
	}
	return openapi.PublishWorkflowVersion201JSONResponse{Data: published}, nil
}

// ListApprovalTasks implements openapi.StrictServerInterface.
func (h *Handler) ListApprovalTasks(ctx context.Context, r openapi.ListApprovalTasksRequestObject) (openapi.ListApprovalTasksResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	tasks, next, err := h.service.Inbox(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.State, page)
	if err != nil {
		return nil, err
	}
	return openapi.ListApprovalTasks200JSONResponse{Data: tasks, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// ApproveTask implements openapi.StrictServerInterface.
func (h *Handler) ApproveTask(ctx context.Context, r openapi.ApproveTaskRequestObject) (openapi.ApproveTaskResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	var reason *string
	if r.Body != nil {
		reason = r.Body.Reason
	}
	task, err := h.service.Approve(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, reason)
	if err != nil {
		return nil, err
	}
	return openapi.ApproveTask200JSONResponse{Data: task}, nil
}

// RejectTask implements openapi.StrictServerInterface.
func (h *Handler) RejectTask(ctx context.Context, r openapi.RejectTaskRequestObject) (openapi.RejectTaskResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	task, err := h.service.Reject(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.IdempotencyKey, r.Id, r.Body.Reason)
	if err != nil {
		return nil, err
	}
	return openapi.RejectTask200JSONResponse{Data: task}, nil
}

// RefreshTaskCandidates implements openapi.StrictServerInterface.
func (h *Handler) RefreshTaskCandidates(ctx context.Context, r openapi.RefreshTaskCandidatesRequestObject) (openapi.RefreshTaskCandidatesResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	task, err := h.service.RefreshCandidates(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.RefreshTaskCandidates200JSONResponse{Data: task}, nil
}
