package attachment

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

// InitiateAttachment implements openapi.StrictServerInterface.
func (h *Handler) InitiateAttachment(ctx context.Context, r openapi.InitiateAttachmentRequestObject) (openapi.InitiateAttachmentResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.Initiate(ctx, principal.Scope(r.Params.XOrganizationId), *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.InitiateAttachment201JSONResponse{Data: result}, nil
}

// CompleteAttachment implements openapi.StrictServerInterface.
func (h *Handler) CompleteAttachment(ctx context.Context, r openapi.CompleteAttachmentRequestObject) (openapi.CompleteAttachmentResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.Complete(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.CompleteAttachment200JSONResponse{Data: result}, nil
}

// GetAttachment implements openapi.StrictServerInterface.
func (h *Handler) GetAttachment(ctx context.Context, r openapi.GetAttachmentRequestObject) (openapi.GetAttachmentResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.Get(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.GetAttachment200JSONResponse{Data: result}, nil
}

// DownloadAttachment implements openapi.StrictServerInterface.
func (h *Handler) DownloadAttachment(ctx context.Context, r openapi.DownloadAttachmentRequestObject) (openapi.DownloadAttachmentResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.Download(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.DownloadAttachment200JSONResponse{Data: result}, nil
}

func (h *Handler) list(ctx context.Context, organizationID uuid.UUID, doc document, cursor *string, limit *int) (response openapi.AttachmentListResponse, err error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return response, err
	}
	page, err := pagination.Parse(cursor, limit)
	if err != nil {
		return response, err
	}
	list, next, err := h.service.List(ctx, principal.Scope(organizationID), doc, page)
	return openapi.AttachmentListResponse{Data: list, Meta: openapi.PageMeta{NextCursor: next}}, err
}

// ListRequisitionAttachments implements openapi.StrictServerInterface.
func (h *Handler) ListRequisitionAttachments(ctx context.Context, r openapi.ListRequisitionAttachmentsRequestObject) (openapi.ListRequisitionAttachmentsResponseObject, error) {
	response, err := h.list(ctx, r.Params.XOrganizationId, document{Requisition: &r.Id}, r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	return openapi.ListRequisitionAttachments200JSONResponse(response), nil
}

// ListPurchaseOrderAttachments implements openapi.StrictServerInterface.
func (h *Handler) ListPurchaseOrderAttachments(ctx context.Context, r openapi.ListPurchaseOrderAttachmentsRequestObject) (openapi.ListPurchaseOrderAttachmentsResponseObject, error) {
	response, err := h.list(ctx, r.Params.XOrganizationId, document{PurchaseOrder: &r.Id}, r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	return openapi.ListPurchaseOrderAttachments200JSONResponse(response), nil
}

// ListReceiptAttachments implements openapi.StrictServerInterface.
func (h *Handler) ListReceiptAttachments(ctx context.Context, r openapi.ListReceiptAttachmentsRequestObject) (openapi.ListReceiptAttachmentsResponseObject, error) {
	response, err := h.list(ctx, r.Params.XOrganizationId, document{GoodsReceipt: &r.Id}, r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	return openapi.ListReceiptAttachments200JSONResponse(response), nil
}

// ListInvoiceAttachments implements openapi.StrictServerInterface.
func (h *Handler) ListInvoiceAttachments(ctx context.Context, r openapi.ListInvoiceAttachmentsRequestObject) (openapi.ListInvoiceAttachmentsResponseObject, error) {
	response, err := h.list(ctx, r.Params.XOrganizationId, document{Invoice: &r.Id}, r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	return openapi.ListInvoiceAttachments200JSONResponse(response), nil
}
