package supplier

import (
	"context"

	"bureauflow/internal/identity"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/supplier/store"
)

// Handler maps HTTP requests to the Service.
type Handler struct{ service *Service }

// NewHandler returns a Handler.
func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// ListSuppliers implements openapi.StrictServerInterface.
func (h *Handler) ListSuppliers(ctx context.Context, r openapi.ListSuppliersRequestObject) (openapi.ListSuppliersResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	filter := Filter{IsActive: r.Params.IsActive, Search: r.Params.Q}
	suppliers, next, err := h.service.List(ctx, principal.Scope(r.Params.XOrganizationId), filter, page)
	if err != nil {
		return nil, err
	}
	data := make([]openapi.Supplier, len(suppliers))
	for i, supplier := range suppliers {
		data[i] = toSupplier(supplier)
	}
	return openapi.ListSuppliers200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// CreateSupplier implements openapi.StrictServerInterface.
func (h *Handler) CreateSupplier(ctx context.Context, r openapi.CreateSupplierRequestObject) (openapi.CreateSupplierResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	supplier, err := h.service.Create(ctx, principal.Scope(r.Params.XOrganizationId), *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.CreateSupplier201JSONResponse{Data: toSupplier(supplier)}, nil
}

// GetSupplier implements openapi.StrictServerInterface.
func (h *Handler) GetSupplier(ctx context.Context, r openapi.GetSupplierRequestObject) (openapi.GetSupplierResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	supplier, err := h.service.Get(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.GetSupplier200JSONResponse{Data: toSupplier(supplier)}, nil
}

// UpdateSupplier implements openapi.StrictServerInterface.
func (h *Handler) UpdateSupplier(ctx context.Context, r openapi.UpdateSupplierRequestObject) (openapi.UpdateSupplierResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	supplier, err := h.service.Update(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.UpdateSupplier200JSONResponse{Data: toSupplier(supplier)}, nil
}

func toSupplier(s store.ListSuppliersRow) openapi.Supplier {
	return openapi.Supplier{
		Id: s.ID, Code: s.Code, Name: s.Name, ContactName: s.ContactName, Email: s.Email, Phone: s.Phone,
		Address: s.Address, TaxNumber: s.TaxNumber, PaymentTerms: s.PaymentTerms, IsActive: s.IsActive,
		Version: int(s.Version), CreatedAt: s.CreatedAt,
	}
}
