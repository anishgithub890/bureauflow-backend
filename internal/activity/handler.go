package activity

import (
	"context"

	"github.com/google/uuid"

	"bureauflow/internal/identity"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/pagination"
)

// Handler translates HTTP requests into use cases.
type Handler struct{ service *Service }

// NewHandler returns a Handler.
func NewHandler(service *Service) *Handler { return &Handler{service: service} }

func (h *Handler) comments(ctx context.Context, organizationID uuid.UUID, document Document, cursor *string, limit *int) (response openapi.CommentListResponse, err error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return response, err
	}
	page, err := pagination.Parse(cursor, limit)
	if err != nil {
		return response, err
	}
	comments, next, err := h.service.Comments(ctx, principal.Scope(organizationID), document, page)
	return openapi.CommentListResponse{Data: comments, Meta: openapi.PageMeta{NextCursor: next}}, err
}

func (h *Handler) comment(ctx context.Context, organizationID uuid.UUID, key string, document Document, body string) (response openapi.CommentResponse, err error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return response, err
	}
	comment, err := h.service.Comment(ctx, principal.Scope(organizationID), key, document, body)
	return openapi.CommentResponse{Data: comment}, err
}

func (h *Handler) timeline(ctx context.Context, organizationID uuid.UUID, document Document, cursor *string, limit *int) (response openapi.TimelineResponse, err error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return response, err
	}
	page, err := pagination.Parse(cursor, limit)
	if err != nil {
		return response, err
	}
	entries, next, err := h.service.Timeline(ctx, principal.Scope(organizationID), document, page)
	return openapi.TimelineResponse{Data: entries, Meta: openapi.PageMeta{NextCursor: next}}, err
}

// ListRequisitionComments implements openapi.StrictServerInterface.
func (h *Handler) ListRequisitionComments(ctx context.Context, r openapi.ListRequisitionCommentsRequestObject) (openapi.ListRequisitionCommentsResponseObject, error) {
	response, err := h.comments(ctx, r.Params.XOrganizationId, Document{Requisition: &r.Id}, r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	return openapi.ListRequisitionComments200JSONResponse(response), nil
}

// CreateRequisitionComment implements openapi.StrictServerInterface.
func (h *Handler) CreateRequisitionComment(ctx context.Context, r openapi.CreateRequisitionCommentRequestObject) (openapi.CreateRequisitionCommentResponseObject, error) {
	response, err := h.comment(ctx, r.Params.XOrganizationId, r.Params.IdempotencyKey, Document{Requisition: &r.Id}, r.Body.Body)
	if err != nil {
		return nil, err
	}
	return openapi.CreateRequisitionComment201JSONResponse(response), nil
}

// ListRequisitionTimeline implements openapi.StrictServerInterface.
func (h *Handler) ListRequisitionTimeline(ctx context.Context, r openapi.ListRequisitionTimelineRequestObject) (openapi.ListRequisitionTimelineResponseObject, error) {
	response, err := h.timeline(ctx, r.Params.XOrganizationId, Document{Requisition: &r.Id}, r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	return openapi.ListRequisitionTimeline200JSONResponse(response), nil
}

// ListPurchaseOrderComments implements openapi.StrictServerInterface.
func (h *Handler) ListPurchaseOrderComments(ctx context.Context, r openapi.ListPurchaseOrderCommentsRequestObject) (openapi.ListPurchaseOrderCommentsResponseObject, error) {
	response, err := h.comments(ctx, r.Params.XOrganizationId, Document{PurchaseOrder: &r.Id}, r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	return openapi.ListPurchaseOrderComments200JSONResponse(response), nil
}

// CreatePurchaseOrderComment implements openapi.StrictServerInterface.
func (h *Handler) CreatePurchaseOrderComment(ctx context.Context, r openapi.CreatePurchaseOrderCommentRequestObject) (openapi.CreatePurchaseOrderCommentResponseObject, error) {
	response, err := h.comment(ctx, r.Params.XOrganizationId, r.Params.IdempotencyKey, Document{PurchaseOrder: &r.Id}, r.Body.Body)
	if err != nil {
		return nil, err
	}
	return openapi.CreatePurchaseOrderComment201JSONResponse(response), nil
}

// ListPurchaseOrderTimeline implements openapi.StrictServerInterface.
func (h *Handler) ListPurchaseOrderTimeline(ctx context.Context, r openapi.ListPurchaseOrderTimelineRequestObject) (openapi.ListPurchaseOrderTimelineResponseObject, error) {
	response, err := h.timeline(ctx, r.Params.XOrganizationId, Document{PurchaseOrder: &r.Id}, r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	return openapi.ListPurchaseOrderTimeline200JSONResponse(response), nil
}

// ListInvoiceComments implements openapi.StrictServerInterface.
func (h *Handler) ListInvoiceComments(ctx context.Context, r openapi.ListInvoiceCommentsRequestObject) (openapi.ListInvoiceCommentsResponseObject, error) {
	response, err := h.comments(ctx, r.Params.XOrganizationId, Document{Invoice: &r.Id}, r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	return openapi.ListInvoiceComments200JSONResponse(response), nil
}

// CreateInvoiceComment implements openapi.StrictServerInterface.
func (h *Handler) CreateInvoiceComment(ctx context.Context, r openapi.CreateInvoiceCommentRequestObject) (openapi.CreateInvoiceCommentResponseObject, error) {
	response, err := h.comment(ctx, r.Params.XOrganizationId, r.Params.IdempotencyKey, Document{Invoice: &r.Id}, r.Body.Body)
	if err != nil {
		return nil, err
	}
	return openapi.CreateInvoiceComment201JSONResponse(response), nil
}

// ListInvoiceTimeline implements openapi.StrictServerInterface.
func (h *Handler) ListInvoiceTimeline(ctx context.Context, r openapi.ListInvoiceTimelineRequestObject) (openapi.ListInvoiceTimelineResponseObject, error) {
	response, err := h.timeline(ctx, r.Params.XOrganizationId, Document{Invoice: &r.Id}, r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	return openapi.ListInvoiceTimeline200JSONResponse(response), nil
}
