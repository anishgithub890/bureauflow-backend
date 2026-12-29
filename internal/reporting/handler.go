package reporting

import (
	"bytes"
	"context"

	"bureauflow/internal/identity"
	"bureauflow/internal/openapi"
)

// Handler translates HTTP requests into use cases.
type Handler struct{ service *Service }

// NewHandler returns a Handler.
func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// GetDashboard implements openapi.StrictServerInterface.
func (h *Handler) GetDashboard(ctx context.Context, r openapi.GetDashboardRequestObject) (openapi.GetDashboardResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	data, err := h.service.Dashboard(ctx, principal.Scope(r.Params.XOrganizationId))
	if err != nil {
		return nil, err
	}
	return openapi.GetDashboard200JSONResponse{Data: data}, nil
}

// GetSpendReport implements openapi.StrictServerInterface.
func (h *Handler) GetSpendReport(ctx context.Context, r openapi.GetSpendReportRequestObject) (openapi.GetSpendReportResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	data, err := h.service.Spend(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.ProjectId)
	if err != nil {
		return nil, err
	}
	return openapi.GetSpendReport200JSONResponse{Data: data}, nil
}

// GetOverdueReport implements openapi.StrictServerInterface.
func (h *Handler) GetOverdueReport(ctx context.Context, r openapi.GetOverdueReportRequestObject) (openapi.GetOverdueReportResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	data, err := h.service.Overdue(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.ProjectId)
	if err != nil {
		return nil, err
	}
	return openapi.GetOverdueReport200JSONResponse{Data: data}, nil
}

// ExportSpendReport implements openapi.StrictServerInterface.
func (h *Handler) ExportSpendReport(ctx context.Context, r openapi.ExportSpendReportRequestObject) (openapi.ExportSpendReportResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	file, err := h.service.ExportSpend(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.ProjectId)
	if err != nil {
		return nil, err
	}
	return openapi.ExportSpendReport200TextcsvResponse{
		Body: bytes.NewReader(file), ContentLength: int64(len(file)),
		Headers: openapi.ExportSpendReport200ResponseHeaders{ContentDisposition: attachment("spend")},
	}, nil
}

// ExportOverdueReport implements openapi.StrictServerInterface.
func (h *Handler) ExportOverdueReport(ctx context.Context, r openapi.ExportOverdueReportRequestObject) (openapi.ExportOverdueReportResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	file, err := h.service.ExportOverdue(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.ProjectId)
	if err != nil {
		return nil, err
	}
	return openapi.ExportOverdueReport200TextcsvResponse{
		Body: bytes.NewReader(file), ContentLength: int64(len(file)),
		Headers: openapi.ExportOverdueReport200ResponseHeaders{ContentDisposition: attachment("overdue")},
	}, nil
}

func attachment(report string) *string {
	header := `attachment; filename="bureauflow-` + report + `.csv"`
	return &header
}
